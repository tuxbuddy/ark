package config

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/oekit/registry/nacos"
)

func TestNacosSyncIsolation(t *testing.T) {
	t.Setenv("NACOS_CONFIG_ENABLED", "true")
	t.Setenv("ARK_ENV", "prod")
	t.Setenv("NACOS_CONFIG_ADDR", "nacos.example.org:8848")
	t.Setenv("NACOS_CONFIG_GRPC_PORT", "9848")
	t.Setenv("NACOS_CONFIG_NAMESPACE", "sample")
	t.Setenv("NACOS_CONFIG_DATA_ID", "ark-prod.yaml")
	t.Setenv("NACOS_CONFIG_GROUP", "DEFAULT_GROUP")
	t.Setenv("NACOS_CONFIG_USERNAME", "")
	t.Setenv("NACOS_CONFIG_PASSWORD", "")
	t.Setenv("ARK_MANAGE_PROJECTS", "")
	calls := 0
	fetch := func(b nacos.Bootstrap) ([]byte, error) {
		calls++
		if b.NamespaceId != "sample" || b.Addr != "nacos.example.org:8848" || b.GrpcPort != 9848 || b.DataId != "ark-prod.yaml" || b.Group != "DEFAULT_GROUP" {
			t.Fatal("wrong Nacos target")
		}
		return []byte("sync_interval: 2m\nmanage_projects: '1,2'\n"), nil
	}
	c := Config{Demo: true}
	if err := loadSyncConfig(&c, fetch); err != nil || calls != 0 {
		t.Fatal("demo read Nacos")
	}
	c = Config{Secret: "sentinel", Authorization: "manage", Endpoint: "https://manage.example.org", Interval: 10 * time.Minute}
	if err := loadSyncConfig(&c, fetch); err != nil || calls != 1 || c.Interval != 2*time.Minute || c.ManageProjects != "1,2" || c.Authorization != "manage" || c.Secret != "sentinel" {
		t.Fatal("sync config not applied", err)
	}
	t.Setenv("ARK_MANAGE_PROJECTS", "9")
	c.ManageProjects = "9"
	if err := loadSyncConfig(&c, fetch); err != nil || c.ManageProjects != "9" {
		t.Fatal("remote changed explicit project list")
	}
	for _, raw := range []string{"", "sync_interval: 0s", "sync_interval: 5m\nmanage_url: http://invalid", "sync_interval: 5m\nauthorization: standalone", "sync_interval: 5m\noidc_client_secret: private", "sync_interval: 5m\n---\nmore: true", "sync_interval: 2s\nsync_interval: 1h\n", strings.Repeat(" ", 16385)} {
		err := loadSyncConfig(&c, func(nacos.Bootstrap) ([]byte, error) { return []byte(raw), nil })
		if err == nil || strings.Contains(err.Error(), "private") || c.Interval != 2*time.Minute || c.Authorization != "manage" || c.Endpoint != "https://manage.example.org" || c.Secret != "sentinel" {
			t.Fatal("bad sync config accepted or exposed")
		}
	}
	if err := loadSyncConfig(&c, func(nacos.Bootstrap) ([]byte, error) { return nil, errors.New("private") }); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("failed read was not redacted")
	}
	calls = 0
	for key, value := range map[string]string{"NACOS_CONFIG_DATA_ID": "ark-dev.yaml", "NACOS_CONFIG_ADDR": "bad", "NACOS_CONFIG_GRPC_PORT": "99999", "NACOS_CONFIG_NAMESPACE": "", "NACOS_CONFIG_PASSWORD": "private", "NACOS_CONFIG_ENABLED": "maybe"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			if err := loadSyncConfig(&c, fetch); err == nil || calls != 0 {
				t.Fatal("invalid configuration contacted server")
			}
		})
	}
	t.Setenv("NACOS_CONFIG_ENABLED", "false")
	if err := loadSyncConfig(&c, fetch); err != nil || calls != 0 {
		t.Fatal("Nacos contacted when disabled")
	}
}
