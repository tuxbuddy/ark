package source

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
	if _, err = syncer.Run(ctx, "actor"); err == nil || syncer.Status().Error == "" {
		t.Fatal("accepted incomplete sync")
	}
	p, err := s.List(ctx, cmdb.Filter{Type: "host"}, 1, 5)
	if err != nil || p.Total != 2 || p.List[0].Name != "host1" || p.List[0].Attributes["kernel"] != "6.8" || p.List[0].Attributes["auth_token_prefix"] != nil {
		t.Fatal(p, err)
	}
}
