// Package source reads complete, paginated Manage snapshots.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/oekit/concurrency/retry"
	"github.com/oekit/logx"
	"github.com/oekit/pkg/httpjson"
	"github.com/tuxbuddy/ark/internal/cmdb"
)

type Status struct {
	cmdb.Stats
	Enabled    bool       `json:"enabled"`
	Running    bool       `json:"running"`
	FinishedAt *time.Time `json:"finished_at"`
	Error      string     `json:"error,omitempty"`
}
type Sync struct {
	store         *cmdb.Store
	endpoint, key string
	source        string
	approved      map[string]string
	client        *http.Client
	mu            sync.Mutex
	status        Status
}

func New(s *cmdb.Store, endpoint, key string) *Sync {
	return &Sync{store: s, endpoint: endpoint, key: key, status: Status{Enabled: endpoint != "" && key != ""}, client: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}
func (s *Sync) Status() Status { s.mu.Lock(); defer s.mu.Unlock(); return s.status }

type response[T any] struct {
	Code *int `json:"code"`
	Data struct {
		List  []T  `json:"list"`
		Page  int  `json:"page"`
		Total *int `json:"total"`
		Size  int  `json:"page_size"`
	} `json:"data"`
}

func fetch[T any](ctx context.Context, s *Sync, path string, unpaged bool) ([]T, error) {
	var result []T
	total, size := -1, 100
	for page := 1; ; page++ {
		req := httpjson.Request{
			URL:    fmt.Sprintf("%s/api/v1/%s?page=%d&page_size=%d", s.endpoint, path, page, size),
			Header: func(h http.Header) { h.Set("X-API-Key", s.key) },
		}
		raw, err := retry.DoValue(ctx, retry.Config{Attempts: 3, Delay: 200 * time.Millisecond, Exponential: true, Jitter: 50 * time.Millisecond}, func(_ int) (httpjson.RawResponse, error) {
			r, e := httpjson.DoRaw(ctx, s.client, req, 4<<20)
			if e != nil {
				return r, errors.New("manage request failed")
			}
			if r.StatusCode == 429 || r.StatusCode >= 500 {
				return r, fmt.Errorf("manage HTTP %d", r.StatusCode)
			}
			return r, nil
		})
		if err != nil {
			return nil, err
		}
		var r response[T]
		if raw.StatusCode != 200 || raw.Truncated || json.Unmarshal(raw.Body, &r) != nil || r.Code == nil || *r.Code != 0 {
			return nil, fmt.Errorf("invalid manage response (HTTP %d)", raw.StatusCode)
		}
		d := r.Data
		if unpaged && d.Total == nil && d.List != nil && page == 1 {
			return d.List, nil
		}
		if d.Page != page || d.Size < 1 || d.Size > 100 || d.Total == nil || *d.Total < 0 || *d.Total > 100000 || d.List == nil {
			return nil, errors.New("invalid manage pagination")
		}
		if page == 1 {
			total, size = *d.Total, d.Size
		}
		if total != *d.Total || size != d.Size || len(d.List) != min(size, total-len(result)) {
			return nil, errors.New("incomplete or changed manage snapshot")
		}
		result = append(result, d.List...)
		if len(result) == total {
			return result, nil
		}
	}
}

func (s *Sync) EnableInventory(source, bindings string) error {
	if bindings != "" {
		if err := json.Unmarshal([]byte(bindings), &s.approved); err != nil {
			return errors.New("invalid ARK_MANAGE_BINDINGS")
		}
	}
	s.source = source
	return nil
}
func (s *Sync) inventory(ctx context.Context) (*cmdb.Inventory, error) {
	if s.source == "" {
		return nil, nil
	}
	inv := &cmdb.Inventory{Source: s.source, Approved: s.approved, Projects: map[uint64]string{}, Environments: map[uint64]cmdb.Environment{}}
	type project struct {
		ID   uint64 `json:"id"`
		Name string `json:"name"`
	}
	ps, err := fetch[project](ctx, s, "projects", false)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if p.ID == 0 || p.Name == "" || inv.Projects[p.ID] != "" {
			return nil, errors.New("invalid Manage project")
		}
		inv.Projects[p.ID] = p.Name
		rows, e := fetch[cmdb.Environment](ctx, s, fmt.Sprintf("projects/%d/clusters", p.ID), true)
		if e != nil {
			return nil, e
		}
		for _, row := range rows {
			if row.ProjectID != p.ID || row.ID == 0 || inv.Environments[row.ID].ID != 0 {
				return nil, errors.New("invalid Manage environment")
			}
			inv.Environments[row.ID] = row
		}
	}
	return inv, nil
}

func (s *Sync) Run(ctx context.Context, actor string) (Status, error) {
	s.mu.Lock()
	if !s.status.Enabled {
		s.mu.Unlock()
		return Status{}, cmdb.Conflict("sync_disabled", "尚未配置 Manage 数据源")
	}
	if s.status.Running {
		s.mu.Unlock()
		return Status{}, cmdb.Conflict("sync_running", "正在同步，请稍后查看")
	}
	s.status.Running = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	hosts, err := fetch[cmdb.Host](ctx, s, "agents", false)
	var inv *cmdb.Inventory
	if err == nil {
		inv, err = s.inventory(ctx)
	}
	var next Status
	next.Enabled = true
	if err == nil {
		next.Stats, err = s.store.ImportInventory(ctx, hosts, actor, inv)
	}
	if err != nil {
		logx.Warn("host sync failed", "error", err)
		next.Error = "同步失败，原有数据已保留。请检查连接、只读密钥和清单完整性"
		err = &cmdb.Problem{Status: 502, Code: "sync_source_unreachable", Message: next.Error}
	} else {
		logx.Info("host sync complete", "total", len(hosts), "created", next.Created, "updated", next.Updated, "unchanged", next.Unchanged, "skipped", next.Skipped)
	}
	now := time.Now().UTC()
	next.FinishedAt = &now
	s.mu.Lock()
	s.status = next
	s.mu.Unlock()
	return next, err
}
func (s *Sync) Loop(ctx context.Context, interval time.Duration) {
	for ctx.Err() == nil {
		_, _ = s.Run(ctx, "manage-service")
		if retry.Wait(ctx, interval) != nil {
			return
		}
	}
}
