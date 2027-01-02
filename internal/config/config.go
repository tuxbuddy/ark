package config

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	ekitconfig "github.com/oekit/core/config"
)

const (
	defaultAddr         = "127.0.0.1:18086"
	defaultDriver       = "sqlite"
	defaultSyncInterval = 5 * time.Minute
)

// Config is loaded from etc/config.yaml (or etc/config-{env}.yaml) when present,
// then overlaid with ARK_* environment variables. Precedence is env > YAML > default.
type Config struct {
	Addr string `yaml:"addr" env:"ARK_ADDR" default:"127.0.0.1:18086"`
	Demo bool   `yaml:"demo"`

	Driver string `yaml:"db_driver" env:"ARK_DB_DRIVER" default:"sqlite"`
	DSN    string `yaml:"db_dsn" env:"ARK_DB_DSN"`

	Origin              string `yaml:"origin" env:"ARK_ORIGIN"`
	Issuer              string `yaml:"oidc_issuer" env:"ARK_OIDC_ISSUER"`
	ClientID            string `yaml:"oidc_client_id" env:"ARK_OIDC_CLIENT_ID"`
	Secret              string `yaml:"oidc_client_secret" env:"ARK_OIDC_CLIENT_SECRET"`
	OIDCTransportOrigin string `yaml:"oidc_transport_origin" env:"ARK_OIDC_TRANSPORT_ORIGIN"`
	// AllowedSubjects keeps the explicit-empty ARK_OIDC_ALLOWED_SUBJECTS failure
	// semantics via parseAllowedSubjects below; env still has an env tag so the
	// standard overlay path also works.
	AllowedSubjects []string `yaml:"oidc_allowed_subjects" env:"ARK_OIDC_ALLOWED_SUBJECTS"`

	ManageConsoleOrigin string   `yaml:"manage_console_origin" env:"ARK_MANAGE_CONSOLE_ORIGIN"`
	ManageSource        string   `yaml:"manage_source" env:"ARK_MANAGE_SOURCE"`
	Endpoint            string   `yaml:"manage_url" env:"ARK_MANAGE_URL"`
	APIKey              string   `yaml:"manage_api_key" env:"ARK_MANAGE_API_KEY"`
	KubernetesKeyDir    string   `yaml:"manage_k8s_key_dir" env:"ARK_MANAGE_K8S_KEY_DIR"`
	ProjectKeyDir       string   `yaml:"manage_project_key_dir" env:"ARK_MANAGE_PROJECT_KEY_DIR"`
	ManageProjects      string   `yaml:"manage_projects" env:"ARK_MANAGE_PROJECTS"`
	SyncProjects        []uint64 `yaml:"-"`
	AccessToken         string   `yaml:"access_token" env:"ARK_ACCESS_TOKEN"`
	ContextToken        string   `yaml:"context_token" env:"ARK_CONTEXT_TOKEN"`
	ContextProjects     string   `yaml:"context_projects" env:"ARK_CONTEXT_PROJECTS"`
	Bindings            string   `yaml:"manage_bindings" env:"ARK_MANAGE_BINDINGS"`

	Authorization string `yaml:"authorization" env:"ARK_AUTHORIZATION"`
	// Interval is parsed by the yaml struct tag pass; ARK_SYNC_INTERVAL is read
	// explicitly below to preserve the existing "invalid ARK_SYNC_INTERVAL" error.
	Interval time.Duration `yaml:"sync_interval" default:"5m"`

	// ManageAccess is derived from Authorization after loading.
	ManageAccess bool `yaml:"-"`
}

// LoadOptions controls optional configuration file discovery.
type LoadOptions struct {
	// Path explicitly selects a YAML config file. Empty means auto-discovery:
	// etc/config.yaml, then etc/config-{Env}.yaml.
	Path string
	// Env names the etc/config-{Env}.yaml candidate. Empty falls back to
	// ARK_ENV, then "local".
	Env string
}

func validURL(raw string, https bool) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(raw, "?#\\") && (u.Scheme == "https" || (!https && u.Scheme == "http"))
}
func validConsoleOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !validURL(raw, true) || u.Path != "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && n > 0
	}
	return true
}

func Load(demo bool) (Config, error) {
	return LoadWithOptions(demo, LoadOptions{})
}

// LoadWithOptions loads YAML config when present and keeps env-only operation
// working when no config file exists. -demo / demo: true still isolates the
// process from production database, Manage and OIDC settings.
func LoadWithOptions(demo bool, opts LoadOptions) (Config, error) {
	if demo {
		// Preserve existing -demo behavior: ignore YAML and production env,
		// reading only ARK_ADDR for the loopback listener.
		addr := os.Getenv("ARK_ADDR")
		if addr == "" {
			addr = defaultAddr
		}
		return demoConfig(addr)
	}
	c, err := loadConfigFile(opts)
	if err != nil {
		return Config{}, err
	}
	if err := ekitconfig.ApplyEnvOverlay(&c); err != nil {
		return c, err
	}
	if c.Addr == "" {
		c.Addr = defaultAddr
	}
	if c.Driver == "" {
		c.Driver = defaultDriver
	}
	if c.Demo {
		return demoConfig(c.Addr)
	}
	if err := loadSyncConfig(&c, fetchSyncConfig); err != nil {
		return Config{}, err
	}
	if c.Driver == defaultDriver && c.DSN == "" {
		c.DSN = "data/ark.db"
	}
	if c.DSN == "" {
		return c, errors.New("ARK_DB_DSN required")
	}
	c.Origin = strings.TrimRight(c.Origin, "/")
	// Some existing issuers advertise HTTP endpoints. Require a separate,
	// explicit HTTPS origin for every server-to-server request in that case.
	c.OIDCTransportOrigin = strings.TrimRight(c.OIDCTransportOrigin, "/")
	if c.OIDCTransportOrigin != "" {
		t, e := url.Parse(c.OIDCTransportOrigin)
		if e != nil || !validURL(c.OIDCTransportOrigin, true) || t.Path != "" {
			return c, errors.New("ARK_OIDC_TRANSPORT_ORIGIN must be an HTTPS origin")
		}
	}
	u, err := url.Parse(c.Origin)
	if err != nil || !validURL(c.Origin, true) || u.Path != "" || !validURL(c.Issuer, c.OIDCTransportOrigin == "") || c.ClientID == "" || c.Secret == "" {
		return c, errors.New("set ARK_ORIGIN (HTTPS), ARK_OIDC_ISSUER (HTTPS or explicit HTTPS transport), ARK_OIDC_CLIENT_ID and ARK_OIDC_CLIENT_SECRET, or use -demo locally")
	}
	// This is an operator-configured browser destination. Never expose the sync endpoint.
	console := c.ManageConsoleOrigin
	c.ManageConsoleOrigin = strings.TrimSuffix(console, "/")
	if console != "" && (!validConsoleOrigin(c.ManageConsoleOrigin) || strings.EqualFold(c.ManageConsoleOrigin, c.Origin)) {
		return c, errors.New("ARK_MANAGE_CONSOLE_ORIGIN must be a separate HTTPS origin")
	}
	// ApplyEnvOverlay treats an explicitly empty env value as unset. Ark's
	// documented contract is stricter for ARK_OIDC_ALLOWED_SUBJECTS: set-but-empty
	// must fail startup, so parse the raw env value here and validate YAML lists
	// with the same rules.
	if raw, set := os.LookupEnv("ARK_OIDC_ALLOWED_SUBJECTS"); set {
		c.AllowedSubjects, err = parseAllowedSubjects(strings.Split(raw, ","))
	} else if c.AllowedSubjects != nil {
		c.AllowedSubjects, err = parseAllowedSubjects(c.AllowedSubjects)
	}
	if err != nil {
		return c, err
	}
	if c.ContextToken != "" && (len(c.ContextToken) < 32 || c.ManageSource == "" || c.ContextProjects == "") {
		return c, errors.New("set ARK_MANAGE_SOURCE, ARK_CONTEXT_PROJECTS and a dedicated ARK_CONTEXT_TOKEN (32+ bytes)")
	}
	c.Endpoint = strings.TrimRight(c.Endpoint, "/")
	if c.KubernetesKeyDir != "" && (c.ProjectKeyDir == "" || !filepath.IsAbs(c.KubernetesKeyDir) || filepath.Clean(c.KubernetesKeyDir) == "/" || filepath.Clean(c.ProjectKeyDir) == filepath.Clean(c.KubernetesKeyDir)) {
		return c, errors.New("Kubernetes inventory requires separate project and k8s:read key directories")
	}
	if c.ManageProjects != "" || c.ProjectKeyDir != "" {
		if !validURL(c.Endpoint, false) || c.APIKey != "" || c.ManageSource == "" || !filepath.IsAbs(c.ProjectKeyDir) || filepath.Dir(filepath.Clean(c.ProjectKeyDir)) == filepath.Clean(c.ProjectKeyDir) {
			return c, errors.New("project sync requires Manage URL, source, absolute ARK_MANAGE_PROJECT_KEY_DIR and no global key")
		}
		seen := make(map[uint64]bool)
		for _, raw := range strings.Split(c.ManageProjects, ",") {
			v := strings.TrimSpace(raw)
			id, e := strconv.ParseUint(v, 10, 63)
			if e != nil || id == 0 || seen[id] || v != strconv.FormatUint(id, 10) || len(c.SyncProjects) >= 128 {
				return c, errors.New("ARK_MANAGE_PROJECTS requires 1..128 unique positive IDs")
			}
			seen[id] = true
			c.SyncProjects = append(c.SyncProjects, id)
		}
	} else if c.Endpoint != "" || c.APIKey != "" {
		if !validURL(c.Endpoint, false) || c.APIKey == "" {
			return c, errors.New("set both ARK_MANAGE_URL and ARK_MANAGE_API_KEY")
		}
	}
	// Keep os.Getenv semantics for ARK_AUTHORIZATION (explicit empty means
	// standalone); ApplyEnvOverlay would skip the empty value and keep YAML.
	mode := c.Authorization
	if raw, set := os.LookupEnv("ARK_AUTHORIZATION"); set {
		mode = raw
	}
	c.Authorization = mode
	switch mode {
	case "manage":
		c.ManageAccess = true
		u, e := url.Parse(c.Endpoint)
		if e != nil || c.Endpoint == "" || u.Path != "" || c.ManageSource == "" || len(c.AccessToken) < 32 ||
			c.AccessToken == c.APIKey || c.AccessToken == c.ContextToken || c.AccessToken == c.Secret {
			return c, errors.New("Manage authorization requires a Manage origin, source and a dedicated ARK_ACCESS_TOKEN (32+ bytes)")
		}
	case "", "standalone":
		if c.AccessToken != "" {
			return c, errors.New("set ARK_AUTHORIZATION=manage when supplying ARK_ACCESS_TOKEN")
		}
	default:
		return c, errors.New("unknown ARK_AUTHORIZATION")
	}
	if raw := os.Getenv("ARK_SYNC_INTERVAL"); raw != "" {
		d, e := time.ParseDuration(raw)
		if e != nil || d < time.Second {
			return c, errors.New("invalid ARK_SYNC_INTERVAL")
		}
		c.Interval = d
	} else if c.Interval < time.Second {
		return c, errors.New("invalid ARK_SYNC_INTERVAL")
	}
	return c, nil
}

func demoConfig(addr string) (Config, error) {
	c := Config{Demo: true, Addr: addr, Driver: defaultDriver, DSN: ":memory:"}
	if !strings.HasPrefix(c.Addr, "127.0.0.1:") {
		return c, errors.New("demo requires a 127.0.0.1 listener")
	}
	return c, nil
}

func loadConfigFile(opts LoadOptions) (Config, error) {
	if opts.Path != "" {
		var c Config
		if err := ekitconfig.LoadFile(opts.Path, &c, ekitconfig.WithStrict()); err != nil {
			return Config{}, err
		}
		return c, nil
	}
	env := opts.Env
	if env == "" {
		env = os.Getenv("ARK_ENV")
	}
	if env == "" {
		env = "local"
	}
	if !configFileExists(env) {
		return Config{Addr: defaultAddr, Driver: defaultDriver, Interval: defaultSyncInterval}, nil
	}
	c, err := ekitconfig.LoadBootstrap[Config](env, ekitconfig.WithStrict())
	if err != nil {
		return Config{}, err
	}
	return *c, nil
}

// configFileExists mirrors LoadBootstrap's lookup order so a missing config file
// remains env-only while a present-but-invalid file still fails startup.
func configFileExists(env string) bool {
	for _, path := range []string{"etc/config.yaml", "etc/config-" + env + ".yaml"} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func parseAllowedSubjects(items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, errors.New("ARK_OIDC_ALLOWED_SUBJECTS must list non-empty, exact OIDC subject identifiers")
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		sub := strings.TrimSpace(item)
		if sub == "" || sub == "*" || len(sub) > 255 || strings.IndexFunc(sub, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
			return nil, errors.New("ARK_OIDC_ALLOWED_SUBJECTS must list non-empty, exact OIDC subject identifiers")
		}
		out = append(out, sub)
	}
	return out, nil
}
