package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/tuxbuddy/ark/internal/cmdb"
	"github.com/tuxbuddy/ark/internal/config"
	"github.com/tuxbuddy/ark/internal/identity"
	"github.com/tuxbuddy/ark/internal/source"
)

func TestAPI(t *testing.T) {
	cfg := config.Config{Demo: true, Addr: "127.0.0.1:18086", Interval: time.Minute}
	db, err := cmdb.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	defer pool.Close()
	s, err := cmdb.New(db)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := identity.New(t.Context(), db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, s, source.New(s, "", ""), auth)
	if err != nil {
		t.Fatal(err)
	}
	check := func(method, path, body string, status int, fragment string) {
		t.Helper()
		r := ut.PerformRequest(h.Engine, method, "http://"+cfg.Addr+"/api/v1/"+path, &ut.Body{Body: strings.NewReader(body), Len: len(body)}, ut.Header{Key: "X-Ark-Request", Value: "1"})
		if r.Code != status || !json.Valid(r.Body.Bytes()) || !strings.Contains(r.Body.String(), fragment) {
			t.Fatalf("%d %s", r.Code, r.Body.String())
		}
	}
	check("GET", "ci-types", "", 200, "auto_sync")
	check("GET", "cis?page=-1", "", 400, "invalid_request")
	check("POST", "cis", `{"type":"host","name":"x"}`, 409, "host_not_manual")
	check("POST", "cis", `{"type":"owner","name":"u"}`, 200, `"id":1`)
	check("POST", "cis", `{"type":"cluster","name":"c"}`, 200, `"id":2`)
	check("POST", "cis/2/relations", `{"dst_ci_id":1}`, 200, "belongs_to")
	check("POST", "cis/1/relations", `{"dst_ci_id":2}`, 409, "relation_cycle")
	check("GET", "cis/1", "", 200, `"src_ci_id":2`)
	check("GET", "cis?type=cluster", "", 200, `"parents"`)
	check("PUT", "cis/2", `{"attributes":{"description":"prod"}}`, 200, "prod")
	check("GET", "changes", "", 200, "attributes.description")
	check("DELETE", "cis/2/relations/1", "", 200, `"code":0`)
	check("POST", "sync", "", 409, "sync_disabled")
	check("GET", "sync/batches", "", 200, `"total":0`)
	check("POST", "sync/batches/1/revert", "", 409, "batch_none")
	check("GET", "cis?node_identity=bad", "", 400, "invalid_request")
	check("GET", "cis?node_identity=host_reference&type=host", "", 400, "invalid_request")
	check("GET", "cis?node_identity=node_uid", "", 200, `"total":0`)
	check("GET", "quality", "", 200, `"host_reference":0`)
	check("GET", "cis?freshness=unknown", "", 400, "invalid_request")
	check("GET", "cis?freshness=manual", "", 200, `"total":2`)
	check("GET", "cis/1", "", 200, `"freshness":"manual"`)
	// This observation is recent for the default ten minutes, but older
	// than two configured one-minute intervals.
	if _, err = s.Import(t.Context(), []cmdb.Host{{ID: 1, Hostname: "old-host"}}, "sync"); err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&cmdb.CI{}).Where("discovered = ?", true).UpdateColumn("last_seen", time.Now().UTC().Add(-3*time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	check("GET", "cis?freshness=fresh", "", 200, `"total":0`)
	check("GET", "cis?freshness=stale", "", 200, `"name":"old-host"`)
	check("GET", "cis/3", "", 200, `"freshness":"stale"`)
	check("GET", "quality", "", 200, `"stale_discovered":1`)
}

func TestContextServiceBoundary(t *testing.T) {
	demo := config.Config{Demo: true, Addr: "127.0.0.1:18086"}
	db, e := cmdb.Open("sqlite", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	pool, _ := db.DB()
	defer pool.Close()
	store, e := cmdb.New(db)
	if e != nil {
		t.Fatal(e)
	}
	auth, e := identity.New(t.Context(), db, demo)
	if e != nil {
		t.Fatal(e)
	}
	cfg := config.Config{Addr: demo.Addr, ContextToken: strings.Repeat("a", 40), ContextProjects: "2", ManageSource: "lab"}
	h, e := New(cfg, store, source.New(store, "", ""), auth)
	if e != nil {
		t.Fatal(e)
	}
	body := `{"source":"lab","project_id":"2","targets":[]}`
	for _, tc := range []struct {
		token, project string
		status         int
	}{{"", "2", 401}, {cfg.ContextToken, "8", 403}, {cfg.ContextToken, "2", 400}} {
		payload := strings.Replace(body, `"2"`, `"`+tc.project+`"`, 1)
		r := ut.PerformRequest(h.Engine, "POST", "http://"+cfg.Addr+"/internal/v1/asset-context/batch", &ut.Body{Body: strings.NewReader(payload), Len: len(payload)}, ut.Header{Key: "Authorization", Value: "Bearer " + tc.token})
		if r.Code != tc.status {
			t.Fatalf("got %d want %d", r.Code, tc.status)
		}
	}
}

func TestReadinessAndLiveness(t *testing.T) {
	cfg := config.Config{Demo: true, Addr: "127.0.0.1:18086"}
	db, err := cmdb.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	defer pool.Close()
	store, err := cmdb.New(db)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := identity.New(t.Context(), db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, store, source.New(store, "", ""), auth)
	if err != nil {
		t.Fatal(err)
	}
	check := func(path string, code int, body string) {
		t.Helper()
		r := ut.PerformRequest(h.Engine, "GET", path, nil)
		if r.Code != code || r.Body.String() != body {
			t.Fatal(path, r.Code, r.Body.String())
		}
	}
	check("/readyz", 200, "ok")
	check("/healthz", 200, "ok")
	if err = pool.Close(); err != nil {
		t.Fatal(err)
	}
	check("/readyz", 503, "not ready")
	check("/healthz", 200, "ok")
}
