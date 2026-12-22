package config

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr, Driver, DSN                                     string
	Issuer, ClientID, Secret, Origin                      string
	OIDCTransportOrigin                                   string
	ManageConsoleOrigin, AccessToken, LogoutKey           string
	ManageAccess                                          bool
	AllowedSubjects                                       []string
	Endpoint, APIKey                                      string
	Interval                                              time.Duration
	Demo                                                  bool
	ManageSource, ContextToken, ContextProjects, Bindings string
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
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
	c := Config{Demo: demo, Addr: env("ARK_ADDR", "127.0.0.1:18086"), Driver: "sqlite", DSN: ":memory:"}
	if demo {
		if !strings.HasPrefix(c.Addr, "127.0.0.1:") {
			return c, errors.New("demo requires a 127.0.0.1 listener")
		}
		return c, nil
	}
	c.Driver = env("ARK_DB_DRIVER", "sqlite")
	c.DSN = os.Getenv("ARK_DB_DSN")
	if c.Driver == "sqlite" && c.DSN == "" {
		c.DSN = "data/ark.db"
	}
	if c.DSN == "" {
		return c, errors.New("ARK_DB_DSN required")
	}
	c.Issuer = os.Getenv("ARK_OIDC_ISSUER")
	c.ClientID = os.Getenv("ARK_OIDC_CLIENT_ID")
	c.Secret = os.Getenv("ARK_OIDC_CLIENT_SECRET")
	c.Origin = strings.TrimRight(os.Getenv("ARK_ORIGIN"), "/")
	// Some existing issuers advertise HTTP endpoints. Require a separate,
	// explicit HTTPS origin for every server-to-server request in that case.
	c.OIDCTransportOrigin = strings.TrimRight(os.Getenv("ARK_OIDC_TRANSPORT_ORIGIN"), "/")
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
	c.ManageSource = os.Getenv("ARK_MANAGE_SOURCE")
	// This is an operator-configured browser destination. Never expose the sync endpoint.
	console := os.Getenv("ARK_MANAGE_CONSOLE_ORIGIN")
	c.ManageConsoleOrigin = strings.TrimSuffix(console, "/")
	if console != "" && (!validConsoleOrigin(c.ManageConsoleOrigin) || strings.EqualFold(c.ManageConsoleOrigin, c.Origin)) {
		return c, errors.New("ARK_MANAGE_CONSOLE_ORIGIN must be a separate HTTPS origin")
	}
	if raw, set := os.LookupEnv("ARK_OIDC_ALLOWED_SUBJECTS"); set {
		for _, item := range strings.Split(raw, ",") {
			sub := strings.TrimSpace(item)
			if sub == "" || sub == "*" || len(sub) > 255 || strings.IndexFunc(sub, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
				return c, errors.New("ARK_OIDC_ALLOWED_SUBJECTS must list non-empty, exact OIDC subject identifiers")
			}
			c.AllowedSubjects = append(c.AllowedSubjects, sub)
		}
	}
	c.ContextToken = os.Getenv("ARK_CONTEXT_TOKEN")
	c.ContextProjects = os.Getenv("ARK_CONTEXT_PROJECTS")
	c.Bindings = os.Getenv("ARK_MANAGE_BINDINGS")
	if c.ContextToken != "" && (len(c.ContextToken) < 32 || c.ManageSource == "" || c.ContextProjects == "") {
		return c, errors.New("set ARK_MANAGE_SOURCE, ARK_CONTEXT_PROJECTS and a dedicated ARK_CONTEXT_TOKEN (32+ bytes)")
	}
	c.Endpoint = strings.TrimRight(os.Getenv("ARK_MANAGE_URL"), "/")
	c.APIKey = os.Getenv("ARK_MANAGE_API_KEY")
	if c.Endpoint != "" || c.APIKey != "" {
		if !validURL(c.Endpoint, false) || c.APIKey == "" {
			return c, errors.New("set both ARK_MANAGE_URL and ARK_MANAGE_API_KEY")
		}
	}
	c.AccessToken = os.Getenv("ARK_ACCESS_TOKEN")
	c.LogoutKey = os.Getenv("ARK_LOGOUT_KEY")
	switch os.Getenv("ARK_AUTHORIZATION") {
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
	if c.LogoutKey != "" && (len(c.LogoutKey) < 32 || c.ManageConsoleOrigin == "" || c.LogoutKey == c.AccessToken || c.LogoutKey == c.APIKey || c.LogoutKey == c.ContextToken || c.LogoutKey == c.Secret) {
		return c, errors.New("unified logout requires ARK_MANAGE_CONSOLE_ORIGIN and a dedicated ARK_LOGOUT_KEY (32+ bytes)")
	}
	c.Interval, err = time.ParseDuration(env("ARK_SYNC_INTERVAL", "5m"))
	if err != nil || c.Interval < time.Second {
		return c, errors.New("invalid ARK_SYNC_INTERVAL")
	}
	return c, nil
}
