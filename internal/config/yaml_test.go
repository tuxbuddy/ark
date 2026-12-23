package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ekitconfig "github.com/oekit/core/config"
)

const validYAMLConfig = `addr: "127.0.0.1:19090"
demo: false
db_driver: "sqlite"
db_dsn: "/tmp/ark-yaml.db"
origin: "https://ark.example.org/"
oidc_issuer: "https://id.example.org"
oidc_client_id: "ark"
oidc_client_secret: "yaml-secret"
oidc_transport_origin: ""
oidc_allowed_subjects: ["7", "42"]
manage_console_origin: "https://console.example.org/"
manage_source: "prod"
manage_url: "https://manage.example.org/"
manage_api_key: "sync-key"
access_token: "0123456789abcdef0123456789abcdef"
logout_key: "0123456789abcdef0123456789abcdeg"
context_token: "fedcba9876543210fedcba9876543210"
context_projects: "1,2"
manage_bindings: '{"1":"agent-uuid"}'
authorization: "manage"
sync_interval: "10m"
`

func writeYAMLConfig(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, "etc", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func chdirForConfigTest(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
}

func TestLoadYAMLConfig(t *testing.T) {
	dir := t.TempDir()
	writeYAMLConfig(t, dir, "config.yaml", validYAMLConfig)
	chdirForConfigTest(t, dir)

	c, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != "127.0.0.1:19090" || c.Driver != "sqlite" || c.DSN != "/tmp/ark-yaml.db" {
		t.Fatalf("database/addr not loaded: %+v", c)
	}
	if c.Origin != "https://ark.example.org" || c.Issuer != "https://id.example.org" ||
		c.ClientID != "ark" || c.Secret != "yaml-secret" {
		t.Fatalf("oidc config not loaded: %+v", c)
	}
	if len(c.AllowedSubjects) != 2 || c.AllowedSubjects[0] != "7" || c.AllowedSubjects[1] != "42" {
		t.Fatalf("allowed subjects not loaded: %+v", c.AllowedSubjects)
	}
	if c.ManageConsoleOrigin != "https://console.example.org" || c.ManageSource != "prod" ||
		c.Endpoint != "https://manage.example.org" || c.APIKey != "sync-key" {
		t.Fatalf("manage config not loaded: %+v", c)
	}
	if c.ContextProjects != "1,2" || c.Bindings != `{"1":"agent-uuid"}` {
		t.Fatalf("context/bindings not loaded: %+v", c)
	}
	if c.Authorization != "manage" || !c.ManageAccess || c.Interval != 10*time.Minute || c.Demo {
		t.Fatalf("authorization/interval/demo not loaded: %+v", c)
	}
}

func TestYAMLConfigEnvOverlayPrecedence(t *testing.T) {
	dir := t.TempDir()
	writeYAMLConfig(t, dir, "config.yaml", validYAMLConfig)
	chdirForConfigTest(t, dir)
	for k, v := range map[string]string{
		"ARK_ADDR":                  "127.0.0.1:19091",
		"ARK_DB_DSN":                "/tmp/ark-override.db",
		"ARK_ORIGIN":                "https://override.example.org/",
		"ARK_OIDC_CLIENT_SECRET":    "override-secret",
		"ARK_OIDC_ALLOWED_SUBJECTS": "99, 100",
		"ARK_MANAGE_CONSOLE_ORIGIN": "https://console-override.example.org/",
		"ARK_MANAGE_URL":            "https://manage-override.example.org/",
		"ARK_MANAGE_API_KEY":        "override-sync-key",
		"ARK_SYNC_INTERVAL":         "15m",
	} {
		t.Setenv(k, v)
	}

	c, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != "127.0.0.1:19091" || c.DSN != "/tmp/ark-override.db" {
		t.Fatalf("env did not override addr/dsn: %+v", c)
	}
	if c.Origin != "https://override.example.org" || c.Secret != "override-secret" {
		t.Fatalf("env did not override origin/secret: %+v", c)
	}
	if len(c.AllowedSubjects) != 2 || c.AllowedSubjects[0] != "99" || c.AllowedSubjects[1] != "100" {
		t.Fatalf("env did not override allowed subjects: %+v", c.AllowedSubjects)
	}
	if c.ManageConsoleOrigin != "https://console-override.example.org" || c.Endpoint != "https://manage-override.example.org" || c.APIKey != "override-sync-key" {
		t.Fatalf("env did not override manage config: %+v", c)
	}
	if c.Interval != 15*time.Minute {
		t.Fatalf("env did not override sync interval: %v", c.Interval)
	}
	// YAML values that were not overridden remain in effect.
	if c.Driver != "sqlite" || c.Issuer != "https://id.example.org" || c.ClientID != "ark" ||
		c.ManageSource != "prod" || c.ContextProjects != "1,2" || c.Authorization != "manage" || !c.ManageAccess {
		t.Fatalf("non-overridden YAML values lost: %+v", c)
	}
}

func TestAllowedSubjectsExplicitEmptyEnvFailsWithYAML(t *testing.T) {
	dir := t.TempDir()
	writeYAMLConfig(t, dir, "config.yaml", validYAMLConfig)
	chdirForConfigTest(t, dir)
	t.Setenv("ARK_OIDC_ALLOWED_SUBJECTS", "")
	if _, err := Load(false); err == nil || !strings.Contains(err.Error(), "ARK_OIDC_ALLOWED_SUBJECTS") {
		t.Fatalf("expected explicit empty ARK_OIDC_ALLOWED_SUBJECTS failure, got %v", err)
	}
}

func TestYAMLConfigDiscoveryByEnvAndExplicitPath(t *testing.T) {
	dir := t.TempDir()
	writeYAMLConfig(t, dir, "config-prod.yaml", strings.Replace(validYAMLConfig, "127.0.0.1:19090", "127.0.0.1:19092", 1))
	chdirForConfigTest(t, dir)
	t.Setenv("ARK_ENV", "prod")

	c, err := Load(false)
	if err != nil || c.Addr != "127.0.0.1:19092" {
		t.Fatalf("ARK_ENV discovery failed: %v %+v", err, c)
	}

	other := t.TempDir()
	path := filepath.Join(other, "custom.yaml")
	if err := os.WriteFile(path, []byte(strings.Replace(validYAMLConfig, "127.0.0.1:19090", "127.0.0.1:19093", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err = LoadWithOptions(false, LoadOptions{Path: path})
	if err != nil || c.Addr != "127.0.0.1:19093" {
		t.Fatalf("explicit config path failed: %v %+v", err, c)
	}
}

func TestYAMLConfigDemoIsolation(t *testing.T) {
	dir := t.TempDir()
	yaml := strings.Replace(validYAMLConfig, "demo: false", "demo: true", 1)
	yaml = strings.Replace(yaml, "127.0.0.1:19090", "127.0.0.1:19094", 1)
	writeYAMLConfig(t, dir, "config.yaml", yaml)
	chdirForConfigTest(t, dir)

	c, err := Load(false)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Demo || c.Addr != "127.0.0.1:19094" || c.Driver != "sqlite" || c.DSN != ":memory:" ||
		c.Endpoint != "" || c.APIKey != "" || c.ManageConsoleOrigin != "" || c.AllowedSubjects != nil {
		t.Fatalf("demo did not isolate YAML production config: %+v", c)
	}

	// -demo also isolates a production YAML config that has demo: false.
	dir2 := t.TempDir()
	writeYAMLConfig(t, dir2, "config.yaml", strings.Replace(validYAMLConfig, "127.0.0.1:19090", "127.0.0.1:19095", 1))
	chdirForConfigTest(t, dir2)
	t.Setenv("ARK_ADDR", "127.0.0.1:19096")
	c, err = Load(true)
	if err != nil || !c.Demo || c.Addr != "127.0.0.1:19096" || c.DSN != ":memory:" || c.Endpoint != "" || c.AllowedSubjects != nil {
		t.Fatalf("-demo did not isolate YAML config: %v %+v", err, c)
	}

	// -demo must not fail on malformed production YAML either.
	dir3 := t.TempDir()
	writeYAMLConfig(t, dir3, "config.yaml", "origin: [unterminated\n")
	chdirForConfigTest(t, dir3)
	t.Setenv("ARK_ADDR", "127.0.0.1:19097")
	if c, err = Load(true); err != nil || !c.Demo || c.DSN != ":memory:" {
		t.Fatalf("-demo should ignore malformed YAML: %v %+v", err, c)
	}
}

func TestYAMLConfigStrictAndValidation(t *testing.T) {
	dir := t.TempDir()
	writeYAMLConfig(t, dir, "config.yaml", validYAMLConfig+"\nunknown_key: true\n")
	chdirForConfigTest(t, dir)
	if _, err := Load(false); err == nil || !strings.Contains(err.Error(), "unknown_key") {
		t.Fatalf("expected strict unknown-key error, got %v", err)
	}

	dir2 := t.TempDir()
	writeYAMLConfig(t, dir2, "config.yaml", strings.Replace(validYAMLConfig, `sync_interval: "10m"`, `sync_interval: "0s"`, 1))
	chdirForConfigTest(t, dir2)
	if _, err := Load(false); err == nil || !strings.Contains(err.Error(), "invalid ARK_SYNC_INTERVAL") {
		t.Fatalf("expected invalid sync interval error, got %v", err)
	}

	dir3 := t.TempDir()
	writeYAMLConfig(t, dir3, "config.yaml", strings.Replace(validYAMLConfig, `oidc_allowed_subjects: ["7", "42"]`, `oidc_allowed_subjects: []`, 1))
	chdirForConfigTest(t, dir3)
	if _, err := Load(false); err == nil || !strings.Contains(err.Error(), "ARK_OIDC_ALLOWED_SUBJECTS") {
		t.Fatalf("expected empty allowed subjects error, got %v", err)
	}
}

func TestExampleConfigStrictMode(t *testing.T) {
	path := filepath.Join("..", "..", "etc", "config.yaml.example")
	var c Config
	if err := ekitconfig.LoadFile(path, &c, ekitconfig.WithStrict()); err != nil {
		t.Fatalf("etc/config.yaml.example does not pass strict loading: %v", err)
	}
	if c.Addr != defaultAddr || c.Driver != defaultDriver || c.Interval != defaultSyncInterval {
		t.Fatalf("example defaults not bound: %+v", c)
	}
}
