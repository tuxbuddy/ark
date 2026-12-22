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
	Hash    string    `gorm:"primaryKey;size:64"`
	User    string    `gorm:"size:256"`
	Realm   string    `gorm:"size:64;index"`
	Subject string    `gorm:"size:64;index"`
	SID     string    `gorm:"column:sid;size:64;index"`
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
	verifier          *oidc.IDTokenVerifier
	aead              cipher.AEAD
	endSession, realm string
	client            *http.Client
	allowedSubjects   map[string]bool
}

func hash(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }
func New(ctx context.Context, db *gorm.DB, cfg config.Config) (*Auth, error) {
	a := &Auth{db: db, cfg: cfg}
	if cfg.Demo {
		return a, nil
	}
	if err := db.AutoMigrate(&session{}, &logoutEvent{}); err != nil {
		return nil, err
	}
	a.realm = hash(cfg.Issuer + "\x00" + cfg.ClientID)
	if cfg.AllowedSubjects != nil {
		a.allowedSubjects = make(map[string]bool, len(cfg.AllowedSubjects))
		for _, subject := range cfg.AllowedSubjects {
			a.allowedSubjects[hash(subject)] = true
		}
	}
	a.client = &http.Client{Timeout: 10 * time.Second}
	if cfg.OIDCTransportOrigin != "" {
		issuer, err := url.Parse(cfg.Issuer)
		if err != nil {
			return nil, err
		}
		target, err := url.Parse(cfg.OIDCTransportOrigin)
		if err != nil || target.Scheme != "https" || target.Host == "" {
			return nil, errors.New("invalid HTTPS transport origin")
		}
		a.client.Transport = &oidcTransport{issuer: issuer, target: target, base: http.DefaultTransport}
		a.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	clientCtx := oidc.ClientContext(ctx, a.client)
	provider, err := oidc.NewProvider(clientCtx, cfg.Issuer)
	if err != nil {
		return nil, err
	}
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
	}
	c.Next(ctx)
}

func (a *Auth) permits(subjectHash string) bool {
	return a.allowedSubjects == nil || a.allowedSubjects[subjectHash]
}

func cookie(c *app.RequestContext, name, value string, ttl int) {
	c.SetCookie(name, value, ttl, "/", "", protocol.CookieSameSiteLaxMode, true, true)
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
	if err = a.db.WithContext(ctx).Create(&s).Error; err != nil {
		c.Redirect(302, []byte(failed))
		return
	}
	cookie(c, sessionCookie, sid, 43200)
	c.Redirect(302, []byte(success))
}

func (a *Auth) logout(ctx context.Context, c *app.RequestContext) {
	if err := a.db.WithContext(ctx).Where("hash = ?", hash(string(c.Cookie(sessionCookie)))).Delete(&session{}).Error; err != nil {
		reject(c, 503, "logout_failed")
		return
	}
	cookie(c, sessionCookie, "", -1)
	next := "/"
	u, err := url.Parse(a.endSession)
	state, e := uidgen.RandomHexE(24)
	if err == nil && e == nil && a.allowedLogoutURL(u) {
		q := u.Query()
		q.Set("client_id", a.cfg.ClientID)
		q.Set("state", state)
		q.Set("post_logout_redirect_uri", a.cfg.Origin+prefix+"/logout/callback")
		u.RawQuery = q.Encode()
		next = u.String()
		cookie(c, "ark_logout", state, 600)
	}
	c.JSON(200, map[string]any{"code": 0, "data": map[string]string{"next": next}})
}
func (a *Auth) logoutCallback(_ context.Context, c *app.RequestContext) {
	state := string(c.Cookie("ark_logout"))
	cookie(c, "ark_logout", "", -1)
	if state == "" || state != c.Query("state") {
		reject(c, 400, "invalid_state")
		return
	}
	c.Redirect(302, []byte("/"))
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
