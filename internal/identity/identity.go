// Package identity integrates a confidential Zeus OIDC client with Ark sessions.
package identity

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/oekit/authx/uidgen"
	"github.com/tuxbuddy/ark/internal/config"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	prefix        = "/api/v1/auth/oidc"
	sessionCookie = "ark_session"
	success       = "/#/sso/callback"
	failed        = success + "?error=login_failed"
	denied        = success + "?error=access_denied"
)

type session struct {
	Principal string `gorm:"size:512"`
	CreatedAt time.Time
	Hash      string `gorm:"primaryKey;size:64"`
	User      string `gorm:"size:256"`
	Realm     string `gorm:"size:64;index"`
	Subject   string `gorm:"size:64;index"`
	SID       string `gorm:"column:sid;size:64;index"`
	// IDToken 登录时 IdP 签发的 id_token（AES-GCM 密文）：用于 RP-Initiated
	// Logout 的 id_token_hint；令牌只留后端，不下发浏览器。
	IDToken string    `gorm:"column:id_token;type:text"`
	Expires time.Time `gorm:"index"`
}
type logoutEvent struct {
	Hash    string    `gorm:"primaryKey;size:64"`
	Expires time.Time `gorm:"index"`
}
type Auth struct {
	cfg               config.Config
	db                *gorm.DB
	oauth             oauth2.Config
	provider          *oidc.Provider
	verifier          *oidc.IDTokenVerifier
	aead              cipher.AEAD
	endSession, realm string
	client            *http.Client
	allowedSubjects   map[string]bool
}

func hash(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }
func Migrate(db *gorm.DB) error {
	return db.AutoMigrate(&session{}, &logoutEvent{})
}

func New(ctx context.Context, db *gorm.DB, cfg config.Config) (*Auth, error) {
	if !cfg.Demo {
		if err := Migrate(db); err != nil {
			return nil, err
		}
	}
	return Prepared(ctx, db, cfg)
}

func Prepared(ctx context.Context, db *gorm.DB, cfg config.Config) (*Auth, error) {
	a := &Auth{db: db, cfg: cfg}
	if cfg.Demo {
		return a, nil
	}
	for _, model := range []any{&session{}, &logoutEvent{}} {
		if err := db.Session(&gorm.Session{QueryFields: true, Context: ctx}).Limit(0).Find(model).Error; err != nil {
			return nil, err
		}
	}
	a.realm = hash(cfg.Issuer + "\x00" + cfg.ClientID)
	if cfg.AllowedSubjects != nil {
		a.allowedSubjects = make(map[string]bool, len(cfg.AllowedSubjects))
		for _, subject := range cfg.AllowedSubjects {
			a.allowedSubjects[hash(subject)] = true
		}
	}
	// 复用连接池并开启 HTTP/2：登录换票、UserInfo、登出端点校验共用该客户端。
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 8
	transport.IdleConnTimeout = 90 * time.Second
	transport.TLSHandshakeTimeout = 5 * time.Second
	a.client = &http.Client{Timeout: 10 * time.Second, Transport: transport}
	if cfg.OIDCTransportOrigin != "" {
		issuer, err := url.Parse(cfg.Issuer)
		if err != nil {
			return nil, err
		}
		target, err := url.Parse(cfg.OIDCTransportOrigin)
		if err != nil || target.Scheme != "https" || target.Host == "" {
			return nil, errors.New("invalid HTTPS transport origin")
		}
		a.client.Transport = &oidcTransport{issuer: issuer, target: target, base: transport}
		a.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	clientCtx := oidc.ClientContext(ctx, a.client)
	provider, err := oidc.NewProvider(clientCtx, cfg.Issuer)
	if err != nil {
		return nil, err
	}
	a.provider = provider
	a.verifier = provider.VerifierContext(clientCtx, &oidc.Config{ClientID: cfg.ClientID, SupportedSigningAlgs: []string{oidc.RS256}})
	a.oauth = oauth2.Config{Endpoint: provider.Endpoint(), ClientID: cfg.ClientID, ClientSecret: cfg.Secret,
		RedirectURL: cfg.Origin + prefix + "/callback", Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}
	var meta struct {
		End string `json:"end_session_endpoint"`
	}
	if err = provider.Claims(&meta); err != nil {
		return nil, err
	}
	a.endSession = meta.End
	key := sha256.Sum256([]byte("ark/flow/v1\x00" + cfg.Secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	a.aead, err = cipher.NewGCMWithRandomNonce(block)
	return a, err
}

func (a *Auth) Routes(h *server.Hertz) {
	if a.cfg.Demo {
		return
	}
	h.GET(prefix+"/login", a.login)
	h.GET(prefix+"/callback", a.callback)
	h.POST(prefix+"/backchannel-logout", a.backchannel)
	h.GET(prefix+"/logout/start", a.logoutStart)
	h.GET(prefix+"/logout/callback", a.logoutCallback)
	h.POST("/api/v1/auth/logout", a.Require, a.logout)
}
func reject(c *app.RequestContext, status int, code string) {
	c.AbortWithStatusJSON(status, map[string]any{"code": code, "message": code})
}
func (a *Auth) Require(ctx context.Context, c *app.RequestContext) {
	if string(c.Method()) != "GET" && string(c.GetHeader("X-Ark-Request")) != "1" {
		reject(c, 403, "request_header_required")
		return
	}
	if a.cfg.Demo {
		if string(c.Host()) != a.cfg.Addr {
			reject(c, 403, "loopback_only")
			return
		}
		c.Set("actor", "演示用户")
	} else {
		var s session
		token := string(c.Cookie(sessionCookie))
		if token == "" {
			reject(c, 401, "unauthorized")
			return
		}
		err := a.db.WithContext(ctx).Where("hash = ? AND realm = ? AND expires > ?", hash(token), a.realm, time.Now()).First(&s).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			reject(c, 401, "unauthorized")
			return
		}
		if err != nil {
			reject(c, 503, "session_unavailable")
			return
		}
		// Check sessions issued before the operator last changed the allowlist too.
		if !a.permits(s.Subject) {
			cookie(c, sessionCookie, "", -1)
			reject(c, 403, "access_denied")
			return
		}
		c.Set("actor", s.User)
		c.Set("identity_session", s)
		if a.cfg.ManageAccess {
			c.Set("manage_subject", a.openSubject(s))
		}
	}
	c.Next(ctx)
}

func (a *Auth) permits(subjectHash string) bool {
	return a.allowedSubjects == nil || a.allowedSubjects[subjectHash]
}

func cookie(c *app.RequestContext, name, value string, ttl int) {
	c.SetCookie(name, value, ttl, "/", "", protocol.CookieSameSiteLaxMode, true, true)
}

// sealSessionIDToken 加密会话关联的 id_token（AAD 绑定会话 hash，防跨会话挪用）。
func (a *Auth) sealSessionIDToken(sessionHash, raw string) (string, error) {
	if raw == "" || sessionHash == "" {
		return "", nil
	}
	sealed := a.aead.Seal(nil, nil, []byte(raw), []byte("idtoken:"+a.realm+":"+sessionHash))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// openSessionIDToken 解密会话关联的 id_token；缺失/篡改/跨会话返回空串。
func (a *Auth) openSessionIDToken(sessionHash, sealed string) string {
	if sessionHash == "" || sealed == "" {
		return ""
	}
	buf, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(buf) == 0 {
		return ""
	}
	raw, err := a.aead.Open(nil, nil, buf, []byte("idtoken:"+a.realm+":"+sessionHash))
	if err != nil {
		return ""
	}
	return string(raw)
}

// sealLogoutHint 加密登出 Cookie 携带的 id_token（AAD 绑定 state）。
func (a *Auth) sealLogoutHint(state, raw string) (string, error) {
	sealed := a.aead.Seal(nil, nil, []byte(raw), []byte("logouthint:"+a.realm+":"+state))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// openLogoutHint 解密登出 Cookie 携带的 id_token；缺失/篡改返回空串（不发起登出）。
func (a *Auth) openLogoutHint(state, sealed string) string {
	if state == "" || sealed == "" {
		return ""
	}
	buf, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(buf) == 0 {
		return ""
	}
	raw, err := a.aead.Open(nil, nil, buf, []byte("logouthint:"+a.realm+":"+state))
	if err != nil {
		return ""
	}
	return string(raw)
}

type flow struct {
	State, Nonce, Verifier, Redirect string
	Expires                          time.Time
}

func (a *Auth) login(_ context.Context, c *app.RequestContext) {
	state, e := uidgen.RandomHexE(24)
	if e != nil {
		reject(c, 500, "login_failed")
		return
	}
	nonce, e := uidgen.RandomHexE(24)
	if e != nil {
		reject(c, 500, "login_failed")
		return
	}
	f := flow{state, nonce, oauth2.GenerateVerifier(), a.oauth.RedirectURL, time.Now().Add(10 * time.Minute)}
	b, _ := json.Marshal(f)
	sealed := a.aead.Seal(nil, nil, b, []byte(a.realm))
	cookie(c, "ark_flow_"+state, base64.RawURLEncoding.EncodeToString(sealed), 600)
	c.Redirect(302, []byte(a.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(f.Verifier))))
}
func (a *Auth) callback(ctx context.Context, c *app.RequestContext) {
	states, codes := c.QueryArgs().PeekAll("state"), c.QueryArgs().PeekAll("code")
	if len(states) != 1 || len(states[0]) != 48 {
		c.Redirect(302, []byte(failed))
		return
	}
	state := string(states[0])
	if _, err := hex.DecodeString(state); err != nil {
		c.Redirect(302, []byte(failed))
		return
	}
	name := "ark_flow_" + state
	ciphertext, err := base64.RawURLEncoding.DecodeString(string(c.Cookie(name)))
	cookie(c, name, "", -1)
	if err != nil || len(codes) != 1 || len(codes[0]) == 0 || c.Query("error") != "" {
		c.Redirect(302, []byte(failed))
		return
	}
	raw, err := a.aead.Open(nil, nil, ciphertext, []byte(a.realm))
	var f flow
	if err != nil || json.Unmarshal(raw, &f) != nil || f.State != state || f.Redirect != a.oauth.RedirectURL || time.Now().After(f.Expires) {
		c.Redirect(302, []byte(failed))
		return
	}
	ctx = oidc.ClientContext(ctx, a.client)
	tok, err := a.oauth.Exchange(ctx, string(codes[0]), oauth2.VerifierOption(f.Verifier))
	if err != nil {
		c.Redirect(302, []byte(failed))
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	id, err := a.verifier.Verify(ctx, rawID)
	if err != nil || id.Subject == "" || id.Nonce != f.Nonce {
		c.Redirect(302, []byte(failed))
		return
	}
	var info struct {
		Username string `json:"preferred_username"`
		SID      string `json:"sid"`
		AZP      string `json:"azp"`
	}
	if id.Claims(&info) != nil || (info.AZP != "" && info.AZP != a.cfg.ClientID) {
		c.Redirect(302, []byte(failed))
		return
	}
	// zeus 对接标准 §4.1.5：用 UserInfo 核对 sub 与 ID Token 一致（令牌只留后端）。
	userInfo, err := a.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
	if err != nil || userInfo.Subject == "" || userInfo.Subject != id.Subject {
		c.Redirect(302, []byte(failed))
		return
	}
	if !a.permits(hash(id.Subject)) {
		cookie(c, sessionCookie, "", -1)
		c.Redirect(302, []byte(denied))
		return
	}
	if info.Username == "" {
		info.Username = id.Subject
	}
	sid, err := uidgen.RandomHexE(32)
	if err != nil {
		c.Redirect(302, []byte(failed))
		return
	}
	s := session{Hash: hash(sid), Realm: a.realm, Subject: hash(id.Subject), SID: hash(info.SID), User: info.Username, Expires: time.Now().Add(12 * time.Hour)}
	// id_token 只用于登出 hint，加密后随会话保存（AAD 绑定会话 hash）。
	if s.IDToken, err = a.sealSessionIDToken(s.Hash, rawID); err != nil {
		c.Redirect(302, []byte(failed))
		return
	}
	if a.cfg.ManageAccess {
		if len(id.Subject) > 255 {
			c.Redirect(302, []byte(failed))
			return
		}
		s.Principal = a.sealSubject(s, id.Subject)
	}
	if err = a.db.WithContext(ctx).Create(&s).Error; err != nil {
		c.Redirect(302, []byte(failed))
		return
	}
	cookie(c, sessionCookie, sid, 43200)
	c.Redirect(302, []byte(success))
}

func (a *Auth) backchannel(ctx context.Context, c *app.RequestContext) {
	raw := c.PostForm("logout_token")
	hdr, _, _ := strings.Cut(raw, ".")
	data, err := base64.RawURLEncoding.DecodeString(hdr)
	var header struct {
		Typ string `json:"typ"`
	}
	if err != nil || json.Unmarshal(data, &header) != nil || header.Typ != "logout+jwt" {
		reject(c, 400, "invalid_logout")
		return
	}
	tok, err := a.verifier.VerifyLogout(oidc.ClientContext(ctx, a.client), raw)
	if err != nil || tok.IssuedAt.IsZero() || tok.IssuedAt.After(time.Now().Add(time.Minute)) || !tok.Expiry.After(tok.IssuedAt) {
		reject(c, 400, "invalid_logout")
		return
	}
	err = a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ev := logoutEvent{Hash: hash(a.realm + ":" + tok.TokenID), Expires: tok.Expiry}
		r := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ev)
		if r.Error != nil || r.RowsAffected == 0 {
			return r.Error
		}
		q := tx.Where("realm = ?", a.realm)
		if tok.SessionID != "" {
			q = q.Where("sid = ?", hash(tok.SessionID))
		} else {
			q = q.Where("subject = ?", hash(tok.Subject))
		}
		return q.Delete(&session{}).Error
	})
	if err != nil {
		reject(c, 503, "logout_failed")
		return
	}
	c.Status(200)
}
func (a *Auth) Cleanup(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			db := a.db.WithContext(ctx)
			db.Where("expires < ?", now).Delete(&session{})
			db.Where("expires < ?", now.Add(-time.Hour)).Delete(&logoutEvent{})
		}
	}
}
