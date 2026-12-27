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
	t.Setenv("ARK_MANAGE_CONSOLE_ORIGIN", "https://console.example.org")
	t.Setenv("ARK_OIDC_ALLOWED_SUBJECTS", "123")
	c, err := Load(true)
	if err != nil || c.DSN != ":memory:" || c.Endpoint != "" || c.APIKey != "" || c.ManageConsoleOrigin != "" || c.AllowedSubjects != nil {
		t.Fatal("demo did not isolate data")
	}
	t.Setenv("ARK_OIDC_CLIENT_SECRET", "")
	if _, err = Load(false); err == nil {
		t.Fatal("production must require SSO")
	}
}

func TestConsoleOriginAndMaintenanceSubjects(t *testing.T) {
	for k, v := range map[string]string{
		"ARK_DB_DRIVER": "sqlite", "ARK_MANAGE_URL": "", "ARK_MANAGE_API_KEY": "",
		"ARK_ORIGIN": "https://ark.example.org", "ARK_OIDC_ISSUER": "https://id.example.org",
		"ARK_OIDC_CLIENT_ID": "ark", "ARK_OIDC_CLIENT_SECRET": "stub", "ARK_OIDC_ALLOWED_SUBJECTS": "7, 42",
	} {
		t.Setenv(k, v)
	}
	for _, invalid := range []string{
		"/", "https://ark.example.org/", "http://console.example.org", "//bad", "javascript:alert(1)",
		"https://u@console.example.org", "https://console.example.org/a", "https://console.example.org?next=x",
		"https://console.example.org/#", "https://console.example.org:65536", "https://console.example.org:0",
	} {
		t.Setenv("ARK_MANAGE_CONSOLE_ORIGIN", invalid)
		if _, err := Load(false); err == nil {
			t.Errorf("accepted origin %q", invalid)
		}
	}
	t.Setenv("ARK_MANAGE_CONSOLE_ORIGIN", "https://console.example.org:30743/")
	c, err := Load(false)
	if err != nil || c.ManageConsoleOrigin != "https://console.example.org:30743" || len(c.AllowedSubjects) != 2 || c.AllowedSubjects[1] != "42" {
		t.Fatal("invalid console destination or subject list", err)
	}
	for _, invalid := range []string{"", " ", "7,,11", "7,", "*", "x y", "7\n11"} {
		t.Setenv("ARK_OIDC_ALLOWED_SUBJECTS", invalid)
		if _, err := Load(false); err == nil {
			t.Errorf("accepted subject list %q", invalid)
		}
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

func TestManageAuthorizationConfig(t *testing.T) {
	for k, v := range map[string]string{
		"ARK_ORIGIN": "https://ark.example.org", "ARK_OIDC_CLIENT_ID": "ark", "ARK_OIDC_CLIENT_SECRET": "example",
		"ARK_OIDC_ISSUER": "https://id.example.org", "ARK_MANAGE_URL": "https://manage.example.org", "ARK_MANAGE_API_KEY": "sync-key",
		"ARK_MANAGE_SOURCE": "prod", "ARK_AUTHORIZATION": "manage", "ARK_ACCESS_TOKEN": "",
		"ARK_MANAGE_CONSOLE_ORIGIN": "https://manage.example.org",
	} {
		t.Setenv(k, v)
	}
	if _, e := Load(false); e == nil {
		t.Fatal("missing access key accepted")
	}
	const key = "0123456789abcdef0123456789abcdef"
	t.Setenv("ARK_ACCESS_TOKEN", key)
	c, e := Load(false)
	if e != nil || !c.ManageAccess {
		t.Fatal(e)
	}
	for _, mode := range []string{"", "standalone", "manag"} {
		t.Setenv("ARK_AUTHORIZATION", mode)
		if _, e = Load(false); e == nil {
			t.Fatal("downgraded to standalone")
		}
	}
}

func TestProjectKeyConfiguration(t *testing.T) {
	dir := t.TempDir()
	for k, v := range map[string]string{
		"ARK_DB_DRIVER": "sqlite", "ARK_MANAGE_URL": "https://manage.example.org", "ARK_MANAGE_API_KEY": "",
		"ARK_ORIGIN": "https://ark.example.org", "ARK_OIDC_ISSUER": "https://id.example.org",
		"ARK_OIDC_CLIENT_ID": "ark", "ARK_OIDC_CLIENT_SECRET": "test", "ARK_MANAGE_SOURCE": "main",
		"ARK_MANAGE_PROJECTS": "7, 8", "ARK_MANAGE_PROJECT_KEY_DIR": dir,
	} {
		t.Setenv(k, v)
	}
	c, err := Load(false)
	if err != nil || c.ProjectKeyDir != dir || len(c.SyncProjects) != 2 || c.SyncProjects[0] != 7 || c.SyncProjects[1] != 8 {
		t.Fatal(err)
	}
	for _, s := range []string{"", "0", "7,7", "07", "-8", "1,", "*", "abc"} {
		t.Setenv("ARK_MANAGE_PROJECTS", s)
		if _, err = Load(false); err == nil {
			t.Fatal("bad projects", s)
		}
	}
	t.Setenv("ARK_MANAGE_PROJECTS", "7")
	t.Setenv("ARK_MANAGE_API_KEY", "legacy")
	if _, err = Load(false); err == nil {
		t.Fatal("mixed credentials")
	}
	t.Setenv("ARK_MANAGE_API_KEY", "")
	t.Setenv("ARK_MANAGE_PROJECT_KEY_DIR", "relative")
	if _, err = Load(false); err == nil {
		t.Fatal("relative key directory")
	}
}
