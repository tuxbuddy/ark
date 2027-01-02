package source

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tuxbuddy/ark/internal/cmdb"
)

func TestManage(t *testing.T) {
	ctx := t.Context()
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
	var fail atomic.Bool
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/agents" || r.Header.Get("X-API-Key") != "read-test" {
			t.Error("bad request")
		}
		if requests.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		page := r.URL.Query().Get("page")
		if fail.Load() && page == "2" {
			w.WriteHeader(403)
			return
		}
		name := "host"
		if fail.Load() {
			name = "changed"
		}
		fmt.Fprintf(w, `{"code":0,"data":{"list":[{"id":%s,"hostname":"%s%s","ip":"10.0.0.%s","os_kernel":"6.8","cpu_count":8,"memory_kb":16777216,"last_seen_at":121,"auth_token_prefix":"never"}],"total":2,"page":%s,"page_size":1}}`, page, name, page, page, page)
	}))
	defer server.Close()
	syncer := New(s, server.URL, "read-test")
	result, err := syncer.Run(ctx, "actor")
	if err != nil || result.Created != 2 || requests.Load() != 3 {
		t.Fatal(result, err)
	}
	fail.Store(true)
	_, err = syncer.Run(ctx, "actor")
	failed, statusErr := syncer.Status(ctx)
	if err == nil || statusErr != nil || failed.Error == "" {
		t.Fatal("accepted incomplete sync")
	}
	p, err := s.List(ctx, cmdb.Filter{Type: "host"}, 1, 5)
	if err != nil || p.Total != 2 || p.List[0].Name != "host1" || p.List[0].Attributes["kernel"] != "6.8" || p.List[0].Attributes["auth_token_prefix"] != nil {
		t.Fatal(p, err)
	}
}

func TestAllProjectsOrNoImport(t *testing.T) {
	ctx := t.Context()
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
	dir := t.TempDir()
	key := func(ch string) string { return "msk_" + strings.Repeat(ch, 43) }
	write := func(name, ch string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(key(ch)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("7", "a")
	write("8", "b")
	write("9", "x")
	var fail, rotated atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := "7"
		switch v := r.Header.Get("X-API-Key"); {
		case v == key("a"):
		case v == key("b") && !rotated.Load(), v == key("c") && rotated.Load():
			id = "8"
		default:
			t.Error("unexpected project key")
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/api/v1/projects":
			fmt.Fprintf(w, `{"code":0,"data":{"page":1,"page_size":100,"total":1,"list":[{"id":%s,"name":"project%s"}]}}`, id, id)
		case "/api/v1/projects/" + id + "/clusters":
			fmt.Fprintf(w, `{"code":0,"data":{"list":[{"id":%s0,"project_id":%s,"name":"cluster%s"}]}}`, id, id, id)
		case "/api/v1/agents":
			if r.URL.Query().Get("project_id") != id {
				t.Error("unscoped fetch")
			}
			if fail.Load() && id == "8" {
				w.WriteHeader(403)
				return
			}
			name := "host"
			if fail.Load() {
				name = "partial"
			}
			fmt.Fprintf(w, `{"code":0,"data":{"page":1,"page_size":100,"total":1,"list":[{"id":%s,"hostname":"%s%s","agent_uuid":"agent%s","ip":"192.0.2.%s","project_id":%s,"cluster_id":%s0}]}}`, id, name, id, id, id, id, id)
		default:
			t.Error("unknown request")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s := New(store, server.URL, "")
	if err = s.EnableInventory("test", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.EnableProjectKeys(dir, []uint64{7, 8}); err != nil {
		t.Fatal(err)
	}
	stats, err := s.Run(ctx, "test")
	if err != nil || stats.Created != 2 {
		t.Fatal(stats, err)
	}
	fail.Store(true)
	if _, err = s.Run(ctx, "test"); err == nil {
		t.Fatal("partial snapshot accepted")
	}
	p, err := store.List(ctx, cmdb.Filter{Type: "host"}, 1, 5)
	if err != nil || p.Total != 2 || p.List[0].Name != "host7" {
		t.Fatal("original data not preserved")
	}
	fail.Store(false)
	write("8", "c")
	rotated.Store(true)
	stats, err = s.Run(ctx, "test")
	if err != nil || stats.Unchanged != 2 {
		t.Fatal(stats, err)
	}
}

func TestKubernetesKeyAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	kubeKey := "msk_" + strings.Repeat("z", 43)
	if err := os.WriteFile(filepath.Join(dir, "5"), []byte(kubeKey), 0600); err != nil {
		t.Fatal(err)
	}
	var broken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/projects/5/k8s-inventory" || r.Header.Get("X-API-Key") != kubeKey {
			t.Error("request used wrong endpoint or key")
		}
		if broken.Load() {
			fmt.Fprint(w, `{"code":0,"data":{"project_id":5,"total":1,"items":[]}}`)
			return
		}
		fmt.Fprint(w, `{"code":0,"data":{"project_id":5,"total":1,"items":[{"kind":"k8s_node","project_id":5,"agent_id":2,"uid":"node"}]}}`)
	}))
	defer srv.Close()
	s := New(nil, srv.URL, "")
	if s.EnableKubernetes(dir) == nil {
		t.Fatal("enabled without project keys")
	}
	if err := s.EnableInventory("test", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableProjectKeys(t.TempDir(), []uint64{5}); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableKubernetes(dir); err != nil {
		t.Fatal(err)
	}
	items, err := s.kubernetes(t.Context(), 5)
	if err != nil || len(items) != 1 || items[0].UID != "node" {
		t.Fatal(items, err)
	}
	broken.Store(true)
	if _, err = s.kubernetes(t.Context(), 5); err == nil {
		t.Fatal("accepted truncated snapshot")
	}
}
