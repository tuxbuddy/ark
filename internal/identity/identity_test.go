package identity

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"github.com/golang-jwt/jwt/v5"
	"github.com/tuxbuddy/ark/internal/cmdb"
	"github.com/tuxbuddy/ark/internal/config"
	"golang.org/x/oauth2"
)

func TestZeusSession(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mock := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: &key.PublicKey, KeyID: "dev", Algorithm: "RS256"}}}
	var authorization atomic.Value
	var userinfoSub atomic.Value
	var issuer string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			rec := httptest.NewRecorder()
			mock.ServeHTTP(rec, r)
			var doc map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			doc["userinfo_endpoint"] = "http://" + r.Host + "/userinfo"
			doc["end_session_endpoint"] = "http://" + r.Host + "/endsession"
			for k, vv := range rec.Header() {
				for _, v := range vv {
					w.Header().Add(k, v)
				}
			}
			_ = json.NewEncoder(w).Encode(doc)
			return
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer stub" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			sub, _ := userinfoSub.Load().(string)
			if sub == "" {
				sub = "7"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"sub": sub})
			return
		case "/token":
		default:
			mock.ServeHTTP(w, r)
			return
		}
		q := authorization.Load().(url.Values)
		if oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != q.Get("code_challenge") || r.FormValue("redirect_uri") != q.Get("redirect_uri") {
			t.Error("PKCE or redirect mismatch")
		}
		claims, _ := json.Marshal(map[string]any{"iss": issuer, "sub": "7", "preferred_username": "Lin", "sid": r.FormValue("code"), "aud": "ark", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "nonce": q.Get("nonce")})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"access_token": "stub", "id_token": oidctest.SignIDToken(key, "dev", "RS256", string(claims))})
	}))
	defer provider.Close()
	issuer = provider.URL
	mock.SetIssuer(issuer)
	db, e := cmdb.Open("sqlite", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	pool, _ := db.DB()
	defer pool.Close()
	a, e := New(t.Context(), db, config.Config{Issuer: issuer, ClientID: "ark", Secret: "sample", Origin: "https://ark.example.org", AllowedSubjects: []string{"7"}})
	if e != nil {
		t.Fatal(e)
	}
	h := server.New()
	a.Routes(h)
	h.GET("/me", a.Require, func(_ context.Context, c *app.RequestContext) { c.String(200, c.GetString("actor")) })
	get := func(path, cookie string) *ut.ResponseRecorder {
		return ut.PerformRequest(h.Engine, "GET", path, nil, ut.Header{Key: "Cookie", Value: cookie})
	}
	login := func(sid string) string {
		r := get(prefix+"/login", "")
		u, e := url.Parse(string(r.Header().Peek("Location")))
		if e != nil {
			t.Fatal(e)
		}
		q := u.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" || q.Get("redirect_uri") != a.oauth.RedirectURL {
			t.Fatal(q)
		}
		authorization.Store(q)
		cookie := strings.Split(string(r.Header().Peek("Set-Cookie")), ";")[0]
		target := prefix + "/callback?state=" + q.Get("state") + "&code=" + sid
		if string(get(target, "").Header().Peek("Location")) != failed {
			t.Fatal("missing state cookie accepted")
		}
		callback := get(target, cookie)
		if sid == "not-allowed" {
			if string(callback.Header().Peek("Location")) != denied {
				t.Fatal("unlisted subject accepted")
			}
			return ""
		}
		if string(callback.Header().Peek("Location")) != success {
			t.Fatal(callback.Code, string(callback.Header().Peek("Location")))
		}
		var session protocol.Cookie
		session.SetKey("ark_session")
		if callback.Header().Cookie(&session) && session.HTTPOnly() && session.Secure() {
			return "ark_session=" + string(session.Value())
		}
		t.Fatal("no secure session")
		return ""
	}
	s1, s2 := login("one"), login("two")
	if r := get("/me", s1); r.Body.String() != "Lin" {
		t.Fatal(r.Code, r.Body)
	}
	// A display name cannot substitute for the issuer's stable sub. Previously
	// issued sessions must stop granting access when the allowlist changes.
	a.allowedSubjects = map[string]bool{hash("Lin"): true}
	if r := get("/me", s1); r.Code != 403 || !strings.Contains(r.Body.String(), "access_denied") {
		t.Fatal("session for removed subject accepted")
	}
	login("not-allowed")
	// UserInfo sub 与 id_token 不一致时拒绝登录（标准 §4.1.5），不建立会话。
	userinfoSub.Store("other")
	{
		r := get(prefix+"/login", "")
		u, _ := url.Parse(string(r.Header().Peek("Location")))
		authorization.Store(u.Query())
		cookie := strings.Split(string(r.Header().Peek("Set-Cookie")), ";")[0]
		bad := get(prefix+"/callback?state="+u.Query().Get("state")+"&code=mismatch", cookie)
		if string(bad.Header().Peek("Location")) != failed {
			t.Fatalf("userinfo sub mismatch accepted: %q", bad.Header().Peek("Location"))
		}
	}
	userinfoSub.Store("")
	var count int64
	if err := db.Model(&session{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatal("unexpected session created", count, err)
	}
	a.allowedSubjects = nil
	if r := get("/me", s2); r.Code != 200 {
		t.Fatal("unconfigured allowlist changed existing behavior")
	}
	logout := func(nonce bool) int {
		now := time.Now()
		claims := jwt.MapClaims{"iss": issuer, "aud": "ark", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "jti": "event1", "sid": "one", "events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}}}
		if nonce {
			claims["nonce"] = "bad"
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		tok.Header["typ"] = "logout+jwt"
		tok.Header["kid"] = "dev"
		signed, e := tok.SignedString(key)
		if e != nil {
			t.Fatal(e)
		}
		body := "logout_token=" + url.QueryEscape(signed)
		return ut.PerformRequest(h.Engine, "POST", prefix+"/backchannel-logout", &ut.Body{Body: strings.NewReader(body), Len: len(body)}, ut.Header{Key: "Content-Type", Value: "application/x-www-form-urlencoded"}).Code
	}
	if logout(true) != 400 || get("/me", s1).Code != 200 {
		t.Fatal("invalid logout accepted")
	}
	if x, y, z := logout(false), get("/me", s1).Code, get("/me", s2).Code; x != 200 || y != 401 || z != 200 {
		t.Log(x, y, z)
		t.Fatal("sid revocation failed")
	}
	s3 := login("one")
	if logout(false) != 200 || get("/me", s3).Code != 200 {
		t.Fatal("logout replay")
	}
	for _, header := range []string{"", "1"} {
		r := ut.PerformRequest(h.Engine, "POST", "/api/v1/auth/logout", nil, ut.Header{Key: "Cookie", Value: s2}, ut.Header{Key: "X-Ark-Request", Value: header})
		if header == "" && r.Code != 403 || header == "1" && r.Code != 200 {
			t.Fatal(fmt.Sprint(r.Code, r.Body))
		}
	}
	if get("/me", s2).Code != 401 {
		t.Fatal("local session still valid")
	}

}
