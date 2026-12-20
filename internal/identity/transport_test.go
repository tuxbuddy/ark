package identity

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestTLSOrigin(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/oidc/token?q=a" || r.TLS == nil {
			t.Error("incorrect upstream path")
		}
		w.WriteHeader(204)
	}))
	defer target.Close()
	dest, _ := url.Parse(target.URL)
	issuer, _ := url.Parse("http://issuer.test:30892")
	client := target.Client()
	client.Transport = &oidcTransport{issuer: issuer, target: dest, base: client.Transport}
	resp, err := client.Get(issuer.String() + "/oidc/token?q=a")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatal(resp.StatusCode)
	}
	if _, err = client.Get("http://unrelated.test/oidc/token"); err == nil {
		t.Fatal("wrong origin accepted")
	}
}
