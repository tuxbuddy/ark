package identity

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/tuxbuddy/ark/internal/cmdb"
	"github.com/tuxbuddy/ark/internal/config"
	"github.com/tuxbuddy/ark/internal/peerlogout"
)

func browserAuth(t *testing.T) (*Auth, *cmdb.Store) {
	t.Helper()
	db, err := cmdb.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { sqlDB.Close() })
	store, err := cmdb.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&session{}, &logoutEvent{}); err != nil {
		t.Fatal(err)
	}
	b, _ := aes.NewCipher(make([]byte, 32))
	gcm, err := cipher.NewGCMWithRandomNonce(b)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Origin: "https://ark.example.test", Issuer: "https://id.example.test", ClientID: "ark", ManageSource: "prod", ManageConsoleOrigin: "https://m.example.test", AccessToken: strings.Repeat("k", 40), LogoutKey: strings.Repeat("z", 40), ManageAccess: true}
	return &Auth{cfg: cfg, db: db, realm: "realm", aead: gcm, endSession: cfg.Issuer + "/endsession"}, store
}

func addSession(t *testing.T, a *Auth, cookie, sub, sid string, created time.Time) {
	t.Helper()
	s := session{Hash: hash(cookie), Realm: a.realm, User: "operator", Subject: hash(sub), SID: hash(sid), CreatedAt: created, Expires: created.Add(time.Hour)}
	s.Principal = a.sealSubject(s, sub)
	if err := a.db.Create(&s).Error; err != nil {
		t.Fatal(err)
	}
}

func TestRecheckManageRoleOnEveryRequest(t *testing.T) {
	a, store := browserAuth(t)
	addSession(t, a, "browser", "42", "local-sid", time.Now())
	var mode atomic.Value
	mode.Store("member")
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Issuer, Subject, Source string
			Project                 string `json:"project_id"`
		}
		if r.URL.Path != "/internal/v1/ark/access" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+a.cfg.AccessToken || r.Header.Get("Cookie") != "" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Subject != "42" || req.Issuer != a.cfg.Issuer || req.Source != "prod" {
			t.Error("invalid access request")
			w.WriteHeader(403)
			return
		}
		role := mode.Load().(string)
		if role == "offline" {
			w.WriteHeader(500)
			return
		}
		d := Directory{State: "active", Projects: []Project{{ID: "9", Name: "one", Role: role}}, Selected: "9"}
		switch role {
		case "disabled":
			d.State = "disabled"
		case "removed":
			d.Projects = []Project{}
			d.Selected = ""
		case "global":
			d.Global = true
			d.Selected = req.Project
		}
		json.NewEncoder(w).Encode(d)
	}))
	defer m.Close()
	a.cfg.Endpoint = m.URL
	h := server.New()
	a.Routes(h)
	h.GET("/me", a.Require, a.Access("me"), func(ctx context.Context, c *app.RequestContext) { v, _ := c.Get("directory"); c.JSON(200, v) })
	h.GET("/list", a.Require, a.Access("list"), func(ctx context.Context, c *app.RequestContext) {
		p, e := store.List(ctx, cmdb.Filter{}, 1, 10)
		if e != nil {
			t.Error(e)
		}
		c.JSON(200, p)
	})
	write := func(ctx context.Context, c *app.RequestContext) {
		name := "new"
		out, e := store.Create(ctx, "tester", cmdb.Create{Type: "app", Edit: cmdb.Edit{Name: &name}})
		if e != nil {
			t.Error(e)
		}
		c.JSON(200, out)
	}
	h.POST("/create", a.Require, a.Access("create"), write)
	h.POST("/sync", a.Require, a.Access("syncNow"), func(ctx context.Context, c *app.RequestContext) { c.Status(200) })
	check := func(method, path, project string, status int) string {
		t.Helper()
		r := ut.PerformRequest(h.Engine, method, path, nil, ut.Header{Key: "Cookie", Value: "ark_session=browser"}, ut.Header{Key: "X-Ark-Project", Value: project}, ut.Header{Key: "X-Ark-Request", Value: "1"}, ut.Header{Key: "X-Subject", Value: "other"})
		if r.Code != status {
			t.Fatalf("%s expected %d got %d", path, status, r.Code)
		}
		return r.Body.String()
	}
	check("GET", "/list", "9", 200)
	check("GET", "/list", "10", 403)
	check("POST", "/create", "9", 403)
	mode.Store("admin")
	if !strings.Contains(check("POST", "/create", "9", 200), `"manage_project_id":"9"`) {
		t.Fatal("no project stamp")
	}
	check("POST", "/sync", "", 403)
	mode.Store("removed")
	check("GET", "/list", "9", 403)
	check("GET", "/me", "", 200)
	mode.Store("global")
	check("POST", "/sync", "", 200)
	check("POST", "/sync", "9", 403)
	mode.Store("disabled")
	check("GET", "/list", "9", 403)
	mode.Store("offline")
	check("GET", "/list", "9", 503)
	check("POST", "/api/v1/auth/logout", "", 200)
	check("GET", "/list", "9", 401)
}

func TestPeerLogoutOnlyThisBrowser(t *testing.T) {
	a, _ := browserAuth(t)
	h := server.New()
	a.Routes(h)
	old := time.Now().Add(-time.Minute)
	for _, pair := range [][3]string{{"first", "42", "a"}, {"duplicate", "42", "a"}, {"other", "42", "b"}, {"different", "33", "c"}} {
		addSession(t, a, pair[0], pair[1], pair[2], old)
	}
	ticket := func(at time.Time) string {
		raw, err := peerlogout.Seal(a.cfg.LogoutKey, a.cfg.Issuer, "ark", hash("42"), at)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	get := func(raw, cookie string, status int) {
		r := ut.PerformRequest(h.Engine, "GET", peerlogout.Path+"?state="+raw, nil, ut.Header{Key: "Cookie", Value: "ark_session=" + cookie})
		if r.Code != status || (status == 302 && string(r.Header().Peek("Location")) != a.cfg.ManageConsoleOrigin+"/#/manage/login") {
			t.Fatalf("peer result %d", r.Code)
		}
	}
	check := func(cookie string, want int64) {
		var n int64
		if e := a.db.Model(&session{}).Where("hash = ?", hash(cookie)).Count(&n).Error; e != nil || n != want {
			t.Fatalf("%s count %d", cookie, n)
		}
	}
	get("bogus", "first", 400)
	get(ticket(old.Add(-time.Second)), "first", 302)
	get(ticket(time.Now()), "different", 302)
	check("different", 1)
	check("first", 1)
	raw := ticket(time.Now())
	get(raw, "first", 302)
	check("first", 0)
	check("duplicate", 0)
	check("other", 1)
	get(raw, "other", 302)
	check("other", 1)
}
