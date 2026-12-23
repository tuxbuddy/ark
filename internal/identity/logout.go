package identity

import (
	"bytes"
	"context"
	"html/template"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/oekit/authx/uidgen"
	"gorm.io/gorm"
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

// logoutCookie 登出流程的 HttpOnly Cookie：<state>.<加密 id_token hint>。
// state 用于回调比对；hint 只供登出表单页渲染 POST 正文，不进入 URL。
const logoutCookie = "ark_logout"

// logout 处理 POST /api/v1/auth/logout：吊销本浏览器的 Ark 会话并清 Cookie，
// 返回 next = /api/v1/auth/oidc/logout/start（自动提交 POST 表单页，标准
// RP-Initiated Logout：id_token_hint + post_logout_redirect_uri + state）。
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
	end, err := url.Parse(a.endSession)
	state, e := uidgen.RandomHexE(24)
	if err == nil && e == nil && a.allowedLogoutURL(end) {
		value := state
		if hint := a.openSessionIDToken(s.Hash, s.IDToken); hint != "" {
			if sealed, err := a.sealLogoutHint(state, hint); err == nil {
				value = state + "." + sealed
			}
		}
		cookie(c, logoutCookie, value, 600)
		next = a.cfg.Origin + prefix + "/logout/start"
	}
	c.JSON(200, map[string]any{"code": 0, "data": map[string]string{"next": next}})
}

type logoutField struct{ Name, Value string }
type logoutPage struct {
	Action string
	Fields []logoutField
}

// logoutFormTmpl RP-Initiated Logout 标准 POST 表单：浏览器顶层提交到 zeus
// end_session_endpoint，id_token_hint 只在表单正文，不进入 URL。
var logoutFormTmpl = template.Must(template.New("ark-logout").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>正在退出统一身份登录</title>
</head>
<body>
<p>正在退出统一身份登录，如页面没有自动跳转，请点击下面的按钮。</p>
<form id="ark-logout-form" method="post" action="{{.Action}}">
{{- range .Fields}}
<input type="hidden" name="{{.Name}}" value="{{.Value}}">
{{- end}}
<noscript><button type="submit">继续退出</button></noscript>
</form>
<script>document.getElementById("ark-logout-form").submit();</script>
</body>
</html>
`))

// renderLogoutForm 输出 200 text/html 自动提交表单页（无 store、无来源页、禁框）。
func (a *Auth) renderLogoutForm(c *app.RequestContext, action string, values url.Values) {
	page := logoutPage{Action: action}
	for _, name := range []string{"id_token_hint", "client_id", "post_logout_redirect_uri", "state"} {
		if v := values.Get(name); v != "" {
			page.Fields = append(page.Fields, logoutField{Name: name, Value: v})
		}
	}
	var buf bytes.Buffer
	if err := logoutFormTmpl.Execute(&buf, page); err != nil {
		reject(c, 500, "logout_failed")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Frame-Options", "DENY")
	if u, err := url.Parse(action); err == nil && u.Scheme != "" && u.Host != "" {
		c.Header("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; form-action "+u.Scheme+"://"+u.Host+"; base-uri 'none'")
	}
	c.Data(consts.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

// logoutStart 处理 GET /api/v1/auth/oidc/logout/start：读取登出 Cookie 的 state 与
// 加密 id_token，输出自动提交 POST 表单到 zeus end_session_endpoint；无 hint 时回退 client_id。
func (a *Auth) logoutStart(_ context.Context, c *app.RequestContext) {
	state, sealed, _ := strings.Cut(strings.TrimSpace(string(c.Cookie(logoutCookie))), ".")
	if state == "" || strings.ContainsAny(state, ".<>\"'") {
		reject(c, 400, "invalid_state")
		return
	}
	end, err := url.Parse(a.endSession)
	if err != nil || !a.allowedLogoutURL(end) {
		reject(c, 503, "logout_incomplete")
		return
	}
	values := url.Values{}
	values.Set("post_logout_redirect_uri", a.cfg.Origin+prefix+"/logout/callback")
	values.Set("state", state)
	if hint := a.openLogoutHint(state, sealed); hint != "" {
		values.Set("id_token_hint", hint)
	} else {
		values.Set("client_id", a.cfg.ClientID)
	}
	a.renderLogoutForm(c, end.String(), values)
}

// logoutCallback 处理 GET /api/v1/auth/oidc/logout/callback：校验 state Cookie
// 与 zeus 回传 state 一致后清除 Cookie 并回到站内首页（登录页）。
func (a *Auth) logoutCallback(_ context.Context, c *app.RequestContext) {
	state, _, _ := strings.Cut(strings.TrimSpace(string(c.Cookie(logoutCookie))), ".")
	cookie(c, logoutCookie, "", -1)
	if state == "" || len(c.QueryArgs().PeekAll("state")) != 1 || state != c.Query("state") {
		reject(c, 400, "invalid_state")
		return
	}
	c.Redirect(consts.StatusFound, []byte("/"))
}
