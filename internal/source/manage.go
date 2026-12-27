// Package source reads complete, paginated Manage snapshots.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/oekit/concurrency/retry"
	"github.com/oekit/logx"
	"github.com/oekit/pkg/httpjson"
	"github.com/tuxbuddy/ark/internal/cmdb"
	tuxbuddy "github.com/tuxbuddy/manage-service/sdk"
	"github.com/tuxbuddy/manage-service/sdk/inventory"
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
	keys          tuxbuddy.ProjectKeys
	projects      []uint64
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

// fetch keeps Ark's retry budget, credentials and redirect policy at the edge.
func (s *Sync) fetcher(key tuxbuddy.APIKeySource) inventory.Fetch {
	return func(ctx context.Context, path string) ([]byte, error) {
		return s.fetch(ctx, path, key)
	}
}

func (s *Sync) fetch(ctx context.Context, path string, source tuxbuddy.APIKeySource) ([]byte, error) {
	raw, err := retry.DoValue(ctx, retry.Config{Attempts: 3, Delay: 200 * time.Millisecond, Exponential: true, Jitter: 50 * time.Millisecond}, func(_ int) (httpjson.RawResponse, error) {
		key := s.key
		if source != nil {
			var err error
			key, err = source.Load(ctx)
			if err != nil {
				return httpjson.RawResponse{}, err
			}
		}
		req := httpjson.Request{URL: s.endpoint + path, Header: func(h http.Header) { h.Set("X-API-Key", key) }}
		r, e := httpjson.DoRaw(ctx, s.client, req, inventory.MaxResponseBytes)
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
	if raw.StatusCode != http.StatusOK || raw.Truncated {
		return nil, fmt.Errorf("invalid manage response (HTTP %d)", raw.StatusCode)
	}
	return raw.Body, nil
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

// EnableProjectKeys is a startup option for one independent agents:read key per
// project. Directory contents never select the set of authorized projects.
func (s *Sync) EnableProjectKeys(dir string, projects []uint64) error {
	if dir == "" || len(projects) == 0 || s.source == "" || s.endpoint == "" || s.key != "" {
		return errors.New("invalid project sync configuration")
	}
	s.projects = slices.Clone(projects)
	s.keys = tuxbuddy.ProjectKeyDir(dir)
	s.status.Enabled = true
	return nil
}

func hostIdentity(h cmdb.Host) inventory.Identity {
	return inventory.Identity{ID: h.ID, ProjectID: h.ProjectID, ClusterID: h.ClusterID}
}

func (s *Sync) snapshot(ctx context.Context) ([]cmdb.Host, *cmdb.Inventory, error) {
	if s.source == "" {
		hosts, err := (inventory.Agents[cmdb.Host]{Fetch: s.fetcher(nil), Identify: hostIdentity}).All(ctx, inventory.Query{})
		return hosts, nil, err
	}
	var scopes []inventory.Scope
	if s.keys == nil {
		scopes = []inventory.Scope{{Fetch: s.fetcher(nil)}}
	} else {
		for _, id := range s.projects {
			source, err := s.keys(ctx, int64(id))
			if err != nil {
				return nil, nil, err
			}
			scopes = append(scopes, inventory.Scope{ProjectID: id, Fetch: s.fetcher(source)})
		}
	}
	snap, err := inventory.Collect(ctx, scopes, hostIdentity)
	if err != nil {
		return nil, nil, err
	}
	inv := &cmdb.Inventory{Source: s.source, Approved: s.approved, Projects: map[uint64]string{}, Environments: map[uint64]cmdb.Environment{}}
	for _, p := range snap.Projects {
		inv.Projects[p.ID] = p.Name
	}
	for _, row := range snap.Clusters {
		inv.Environments[row.ID] = cmdb.Environment(row)
	}
	return snap.Agents, inv, nil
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
	hosts, inv, err := s.snapshot(ctx)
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
