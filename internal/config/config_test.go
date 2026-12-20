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
