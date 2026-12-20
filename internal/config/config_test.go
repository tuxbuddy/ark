package config

import "testing"

func TestDemoIsolation(t *testing.T) {
	t.Setenv("ARK_ADDR", "0.0.0.0:8080")
	if _, err := Load(true); err == nil {
		t.Fatal("public demo allowed")
	}
	t.Setenv("ARK_ADDR", "127.0.0.1:8080")
	t.Setenv("ARK_DB_DSN", "production")
	t.Setenv("ARK_MANAGE_URL", "https://example.org")
	t.Setenv("ARK_MANAGE_API_KEY", "example")
	c, err := Load(true)
	if err != nil || c.DSN != ":memory:" || c.Endpoint != "" || c.APIKey != "" {
		t.Fatal("demo did not isolate data")
	}
	t.Setenv("ARK_OIDC_CLIENT_SECRET", "")
	if _, err = Load(false); err == nil {
		t.Fatal("production must require SSO")
	}
}

func TestLegacyIssuerRequiresExplicitHTTPS(t *testing.T) {
	for k, v := range map[string]string{
		"ARK_DB_DRIVER": "sqlite", "ARK_MANAGE_URL": "", "ARK_MANAGE_API_KEY": "", "ARK_SYNC_INTERVAL": "5m",
		"ARK_ORIGIN": "https://ark.example.org", "ARK_OIDC_ISSUER": "http://issuer.example.org:30892",
		"ARK_OIDC_CLIENT_ID": "ark", "ARK_OIDC_CLIENT_SECRET": "stub",
	} {
		t.Setenv(k, v)
	}
	for _, bad := range []string{"", "http://proxy.example.org", "https://proxy.example.org/a", "https://user@proxy.example.org"} {
		t.Setenv("ARK_OIDC_TRANSPORT_ORIGIN", bad)
		if _, e := Load(false); e == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	t.Setenv("ARK_OIDC_TRANSPORT_ORIGIN", "https://proxy.example.org")
	if _, e := Load(false); e != nil {
		t.Fatal(e)
	}
}
