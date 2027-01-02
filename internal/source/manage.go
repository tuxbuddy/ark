// Package source reads complete, paginated Manage snapshots.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	kubeKeys      tuxbuddy.ProjectKeys
	projects      []uint64
	source        string
	approved      map[string]string
	client        *http.Client
	enabled       bool
}

func New(s *cmdb.Store, endpoint, key string) *Sync {
	return &Sync{store: s, endpoint: endpoint, key: key, enabled: endpoint != "" && key != "", client: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

const failureMessage = "同步失败，原有数据已保留。请检查连接、只读密钥和清单完整性"

func (s *Sync) Enabled() bool { return s.enabled }

func (s *Sync) Status(ctx context.Context) (Status, error) {
	if !s.enabled {
		return Status{}, nil
	}
	v, err := s.store.SyncResult(ctx)
	if err != nil {
		return Status{}, err
	}
	result := Status{Stats: v.Stats, Enabled: true, Running: v.Running, FinishedAt: v.FinishedAt}
	if v.Failed {
		result.Error = failureMessage
	}
	return result, nil
}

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
	s.enabled = true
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
	if s.kubeKeys != nil {
		for _, id := range s.projects {
			items, err := s.kubernetes(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			inv.Kubernetes = append(inv.Kubernetes, items...)
		}
	}
	return snap.Agents, inv, nil
}

func (s *Sync) Run(ctx context.Context, actor string) (Status, error) {
	return s.run(ctx, actor, 0)
}

func (s *Sync) run(ctx context.Context, actor string, period time.Duration) (Status, error) {
	if !s.enabled {
		return Status{}, cmdb.Conflict("sync_disabled", "尚未配置 Manage 数据源")
	}
	ctx, cancel := context.WithTimeout(ctx, cmdb.SyncTimeout)
	defer cancel()
	lease, err := s.store.ClaimSync(ctx, period)
	if err != nil {
		return Status{}, err
	}
	if lease == nil {
		if period > 0 {
			return Status{}, nil
		}
		return Status{}, cmdb.Conflict("sync_running", "正在同步，请稍后查看")
	}
	hosts, inv, err := s.snapshot(ctx)
	next := Status{Enabled: true}
	if err == nil {
		next.Stats, err = lease.Import(ctx, hosts, actor, inv)
	}
	now := time.Now().UTC()
	next.FinishedAt = &now
	if err != nil {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		if releaseErr := lease.Fail(cleanup); releaseErr != nil {
			logx.Warn("sync result unavailable", "error", releaseErr)
		}
		next.Error = failureMessage
		return next, &cmdb.Problem{Status: 502, Code: "sync_source_unreachable", Message: next.Error}
	}
	logx.Info("host sync complete", "total", len(hosts), "created", next.Created, "updated", next.Updated, "unchanged", next.Unchanged, "skipped", next.Skipped)
	return next, nil
}

func (s *Sync) Loop(ctx context.Context, interval time.Duration) {
	for ctx.Err() == nil {
		if _, err := s.run(ctx, "manage-service", interval); err != nil && ctx.Err() == nil {
			logx.Warn("host sync failed", "error", err)
		}
		if retry.Wait(ctx, min(interval, 15*time.Second)) != nil {
			return
		}
	}
}

// EnableKubernetes is opt-in. This endpoint has its own per-project read scope.
// A missing or incomplete snapshot aborts the import before any CI is changed.
func (s *Sync) EnableKubernetes(dir string) error {
	if dir == "" || s.keys == nil || len(s.projects) == 0 {
		return errors.New("Kubernetes inventory requires project keys")
	}
	s.kubeKeys = tuxbuddy.ProjectKeyDir(dir)
	return nil
}
func (s *Sync) kubernetes(ctx context.Context, project uint64) ([]cmdb.KubernetesItem, error) {
	key, err := s.kubeKeys(ctx, int64(project))
	if err != nil {
		return nil, err
	}
	raw, err := s.fetch(ctx, fmt.Sprintf("/api/v1/projects/%d/k8s-inventory", project), key)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Code *int `json:"code"`
		Data struct {
			ProjectID uint64                `json:"project_id"`
			Total     *int                  `json:"total"`
			Items     []cmdb.KubernetesItem `json:"items"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Code == nil || *envelope.Code != 0 || envelope.Data.ProjectID != project || envelope.Data.Total == nil || envelope.Data.Items == nil || *envelope.Data.Total != len(envelope.Data.Items) || len(envelope.Data.Items) > 10000 {
		return nil, errors.New("invalid Kubernetes snapshot")
	}
	for _, item := range envelope.Data.Items {
		if item.ProjectID != project {
			return nil, errors.New("foreign Kubernetes asset")
		}
	}
	return envelope.Data.Items, nil
}
