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
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/tuxbuddy/ark/internal/cmdb"
	"github.com/tuxbuddy/ark/internal/config"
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
	cfg := config.Config{Origin: "https://ark.example.test", Issuer: "https://id.example.test", ClientID: "ark", ManageSource: "prod", ManageConsoleOrigin: "https://m.example.test", AccessToken: strings.Repeat("k", 40), ManageAccess: true}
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

// TestLogoutFormStandardFlow 标准 RP-Initiated Logout：POST logout 返回登出表单页
// 地址；表单页以 POST 提交加密保存的 id_token_hint（不进 URL）；回调校验 state
// 后回首页。无 hint 会话仅本地登出，不发起缺 hint 的登出。
func TestLogoutFormStandardFlow(t *testing.T) {
	a, _ := browserAuth(t)
	h := server.New()
	a.Routes(h)
	now := time.Now()
	withHint := session{Hash: hash("with-hint"), Realm: a.realm, User: "op", Subject: hash("42"), SID: hash("sid-1"),
		CreatedAt: now, Expires: now.Add(time.Hour)}
	rawID := "header.payload.signature"
	sealed, err := a.sealSessionIDToken(withHint.Hash, rawID)
	if err != nil || sealed == "" || strings.Contains(sealed, rawID) {
		t.Fatalf("id_token must be sealed at rest: %q %v", sealed, err)
	}
	withHint.IDToken = sealed
	noHint := session{Hash: hash("no-hint"), Realm: a.realm, User: "op", Subject: hash("42"), SID: hash("sid-2"),
		CreatedAt: now, Expires: now.Add(time.Hour)}
	for _, s := range []*session{&withHint, &noHint} {
		if err := a.db.Create(s).Error; err != nil {
			t.Fatal(err)
		}
	}
	logout := func(cookie string) (*ut.ResponseRecorder, *protocol.Cookie) {
		t.Helper()
		rec := ut.PerformRequest(h.Engine, "POST", "/api/v1/auth/logout", nil,
			ut.Header{Key: "Cookie", Value: "ark_session=" + cookie}, ut.Header{Key: "X-Ark-Request", Value: "1"})
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"next":"https://ark.example.test/api/v1/auth/oidc/logout/start"`) {
			t.Fatalf("logout code=%d body=%s", rec.Code, rec.Body.String())
		}
		var c protocol.Cookie
		c.SetKey("ark_logout")
		if !rec.Header().Cookie(&c) || len(c.Value()) == 0 {
			t.Fatal("logout cookie missing")
		}
		return rec, &c
	}
	// 有 hint：只提交 id_token_hint，不出现 client_id。
	_, c := logout("with-hint")
	state, _, _ := strings.Cut(string(c.Value()), ".")
	page := ut.PerformRequest(h.Engine, "GET", "/api/v1/auth/oidc/logout/start", nil, ut.Header{Key: "Cookie", Value: "ark_logout=" + string(c.Value())})
	body := page.Body.String()
	if page.Code != 200 || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(body, `action="https://id.example.test/endsession"`) ||
		!strings.Contains(body, `name="id_token_hint" value="`+rawID+`"`) || strings.Contains(body, `name="client_id"`) {
		t.Fatalf("logout form mismatch: code=%d body=%s", page.Code, body)
	}
	if strings.Contains(string(page.Header().Peek("Location")), "id_token_hint") {
		t.Fatal("id_token_hint must not appear in URL")
	}
	cb := ut.PerformRequest(h.Engine, "GET", "/api/v1/auth/oidc/logout/callback?state="+state, nil, ut.Header{Key: "Cookie", Value: "ark_logout=" + string(c.Value())})
	if cb.Code != 302 || string(cb.Header().Peek("Location")) != "/" {
		t.Fatalf("logout callback code=%d location=%q", cb.Code, cb.Header().Peek("Location"))
	}
	var n int64
	if err := a.db.Model(&session{}).Where("hash = ?", hash("with-hint")).Count(&n).Error; err != nil || n != 0 {
		t.Fatal("session not revoked", n, err)
	}
	// 无 hint（升级前旧会话）：仅本地登出并回首页，不发起缺 hint 的登出，也不下发登出 Cookie。
	rec2 := ut.PerformRequest(h.Engine, "POST", "/api/v1/auth/logout", nil,
		ut.Header{Key: "Cookie", Value: "ark_session=no-hint"}, ut.Header{Key: "X-Ark-Request", Value: "1"})
	if rec2.Code != 200 || !strings.Contains(rec2.Body.String(), `"next":"/"`) {
		t.Fatalf("no-hint logout code=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var noHintCookie protocol.Cookie
	noHintCookie.SetKey("ark_logout")
	if rec2.Header().Cookie(&noHintCookie) {
		t.Fatal("no-hint logout must not issue logout cookie")
	}
	page2 := ut.PerformRequest(h.Engine, "GET", "/api/v1/auth/oidc/logout/start", nil, ut.Header{Key: "Cookie", Value: "ark_logout=onlystate"})
	if page2.Code != 400 {
		t.Fatalf("logout/start without valid hint code=%d, want 400", page2.Code)
	}
	var n2 int64
	if err := a.db.Model(&session{}).Where("hash = ?", hash("no-hint")).Count(&n2).Error; err != nil || n2 != 0 {
		t.Fatal("no-hint session not revoked locally", n2, err)
	}
}
