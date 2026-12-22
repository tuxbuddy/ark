package identity

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/authx/uidgen"
	"github.com/tuxbuddy/ark/internal/peerlogout"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Repeated SSO entry in a single browser can issue several Ark cookies for
// the same Zeus sid. Revoke all of them, never another device's sessions.
func (a *Auth) revokeBrowser(tx *gorm.DB, s session, before time.Time) error {
	q := tx.Where("realm = ? AND subject = ?", a.realm, s.Subject)
	if s.SID != "" && s.SID != hash("") {
		q = q.Where("sid = ?", s.SID)
	} else {
		q = q.Where("hash = ?", s.Hash)
	}
	// SQLite stores offsets as text. Compare instants in Go for UTC handoffs.
	var candidates []session
	if err := q.Select("hash", "created_at").Find(&candidates).Error; err != nil {
		return err
	}
	var ids []string
	for _, candidate := range candidates {
		if !candidate.CreatedAt.After(before) {
			ids = append(ids, candidate.Hash)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return tx.Where("hash IN ?", ids).Delete(&session{}).Error
}

func (a *Auth) logout(ctx context.Context, c *app.RequestContext) {
	v, _ := c.Get("identity_session")
	s, ok := v.(session)
	if !ok {
		reject(c, 401, "unauthorized")
		return
	}
	now := time.Now()
	if err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return a.revokeBrowser(tx, s, now) }); err != nil {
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
		if a.cfg.LogoutKey != "" {
			ticket, err := peerlogout.Seal(a.cfg.LogoutKey, a.cfg.Issuer, "manage", s.Subject, now)
			if err != nil {
				reject(c, 503, "logout_incomplete")
				return
			}
			state += "." + ticket
		}
		cookie(c, "ark_logout", state, 600)
	} else if a.cfg.LogoutKey != "" {
		reject(c, 503, "logout_incomplete")
		return
	}
	c.JSON(200, map[string]any{"code": 0, "data": map[string]string{"next": next}})
}
func (a *Auth) logoutCallback(_ context.Context, c *app.RequestContext) {
	state, ticket, _ := strings.Cut(string(c.Cookie("ark_logout")), ".")
	cookie(c, "ark_logout", "", -1)
	if state == "" || len(c.QueryArgs().PeekAll("state")) != 1 || state != c.Query("state") {
		reject(c, 400, "invalid_state")
		return
	}
	if a.cfg.LogoutKey != "" {
		if _, err := peerlogout.Open(a.cfg.LogoutKey, a.cfg.Issuer, "manage", ticket, time.Now()); err != nil {
			reject(c, 400, "logout_incomplete")
			return
		}
		c.Redirect(302, []byte(a.cfg.ManageConsoleOrigin+peerlogout.Path+"?state="+ticket))
		return
	}
	c.Redirect(302, []byte("/"))
}

// A top-level navigation sends Ark's own Lax cookie. The encrypted handoff
// contains no bearer credential, client sid or user-supplied redirect URL.
func (a *Auth) peerLogout(ctx context.Context, c *app.RequestContext) {
	t, err := peerlogout.Open(a.cfg.LogoutKey, a.cfg.Issuer, "ark", c.Query("state"), time.Now())
	if err != nil || len(c.QueryArgs().PeekAll("state")) != 1 {
		reject(c, 400, "invalid_state")
		return
	}
	clearCookie := false
	err = a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&logoutEvent{Hash: hash(a.realm + ":" + t.ID), Expires: t.Issued.Add(peerlogout.Lifetime).Local()})
		if r.Error != nil || r.RowsAffected == 0 {
			return r.Error
		}
		token := string(c.Cookie(sessionCookie))
		if token == "" {
			return nil
		}
		var s session
		e := tx.Where("hash = ? AND realm = ?", hash(token), a.realm).First(&s).Error
		if errors.Is(e, gorm.ErrRecordNotFound) {
			return nil
		}
		if e != nil {
			return e
		}
		if s.Subject != t.SubjectHash || s.CreatedAt.After(t.Issued) {
			return nil
		}
		clearCookie = true
		return a.revokeBrowser(tx, s, t.Issued)
	})
	if err != nil {
		reject(c, 503, "logout_failed")
		return
	}
	if clearCookie {
		cookie(c, sessionCookie, "", -1)
	}
	c.Redirect(302, []byte(a.cfg.ManageConsoleOrigin+"/#/manage/login"))
}
