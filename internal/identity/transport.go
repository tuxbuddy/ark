package identity

import (
	"errors"
	"net/http"
	"net/url"
)

// oidcTransport keeps the original OIDC issuer and browser endpoints. Only
// server-side discovery, code exchange and JWKS requests use the TLS gateway.
type oidcTransport struct {
	issuer, target *url.URL
	base           http.RoundTripper
}

func sameOrigin(a, b *url.URL) bool {
	return a != nil && b != nil && a.Host != "" && a.User == nil && a.Scheme == b.Scheme && a.Host == b.Host
}
func (t *oidcTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !sameOrigin(r.URL, t.issuer) || t.target.Scheme != "https" {
		return nil, errors.New("OIDC upstream outside configured issuer")
	}
	req := r.Clone(r.Context())
	req.URL.Scheme, req.URL.Host, req.Host = t.target.Scheme, t.target.Host, t.target.Host
	return t.base.RoundTrip(req)
}
func (a *Auth) allowedLogoutURL(u *url.URL) bool {
	if u.Scheme == "https" && u.Host != "" && u.User == nil {
		return true
	}
	issuer, err := url.Parse(a.cfg.Issuer)
	return err == nil && a.cfg.OIDCTransportOrigin != "" && u.Scheme == "http" && sameOrigin(u, issuer)
}
