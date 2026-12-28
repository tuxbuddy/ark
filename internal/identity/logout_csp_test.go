package identity

import (
	"net/url"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func TestLogoutFormAllowsIssuerAndReturnToArk(t *testing.T) {
	c := app.NewContext(0)
	new(Auth).renderLogoutForm(c, "https://login.example.org:8443/oidc/endsession", url.Values{})
	if c.Response.StatusCode() != 200 {
		t.Fatalf("logout form status = %d", c.Response.StatusCode())
	}
	policy := string(c.Response.Header.Peek("Content-Security-Policy"))
	var directives []string
	for _, directive := range strings.Split(policy, ";") {
		if strings.HasPrefix(strings.TrimSpace(directive), "form-action ") {
			directives = append(directives, strings.TrimSpace(directive))
		}
	}
	if len(directives) != 1 || directives[0] != "form-action 'self' https://login.example.org:8443" {
		t.Fatalf("logout form destinations = %q", directives)
	}
}
