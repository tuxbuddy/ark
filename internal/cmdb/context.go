package cmdb

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"
)

// ContextRequest contains only identities derived from the control plane's
// authorized agent records. Never resolve by a CI number, name or IP.
type ContextRequest struct {
	Source  string   `json:"source"`
	Project string   `json:"project_id"`
	Targets []Target `json:"targets"`
}
type Target struct {
	Agent   string `json:"agent_id"`
	UUID    string `json:"resource_id"`
	Cluster string `json:"cluster_id"`
}
type Application struct {
	Name   string   `json:"name"`
	Owners []string `json:"owners"`
}
type Activity struct {
	At      time.Time `json:"at"`
	Summary string    `json:"summary"`
}
type AssetContext struct {
	Target
	State             string        `json:"state"`
	ProjectName       string        `json:"project_name,omitempty"`
	Environment       string        `json:"environment,omitempty"`
	Status            string        `json:"status,omitempty"`
	Synced            *time.Time    `json:"last_successful_sync_at,omitempty"`
	Applications      []Application `json:"applications"`
	HostOwners        []string      `json:"host_owners"`
	EnvironmentOwners []string      `json:"environment_owners"`
	Recent            []Activity    `json:"recent_changes"`
}

func (s *Store) Contexts(ctx context.Context, req ContextRequest, fresh time.Duration) ([]AssetContext, error) {
	if len(req.Targets) == 0 || len(req.Targets) > 100 || !validID(req.Project) {
		return nil, Bad("查询范围无效")
	}
	var ids []uint64
	for _, t := range req.Targets {
		if !validID(t.Agent) || t.UUID == "" || len(t.UUID) > 128 {
			return nil, Bad("主机标识无效")
		}
		id, _ := strconv.ParseUint(t.Agent, 10, 64)
		ids = append(ids, id)
	}
	out := make([]AssetContext, len(ids))
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var snap Snapshot
		if err := tx.First(&snap, 1).Error; err != nil {
			return err
		}
		if snap.Source != req.Source {
			return ErrMissing
		}
		var bindings []HostBinding
		if err := tx.Where("agent IN ?", ids).Find(&bindings).Error; err != nil {
			return err
		}
		byAgent := map[uint64]HostBinding{}
		var visible []uint
		for _, b := range bindings {
			byAgent[b.Agent] = b
		}
		index := map[uint]int{}
		for i, t := range req.Targets {
			a := AssetContext{Target: t, State: "unlinked", Synced: &snap.At, Applications: []Application{}, HostOwners: []string{}, EnvironmentOwners: []string{}, Recent: []Activity{}}
			b, ok := byAgent[ids[i]]
			switch {
			case time.Since(snap.At) > fresh:
				a.State = "stale"
			case !ok || !b.Seen.Equal(snap.At):
			case fmt.Sprint(b.Project) != req.Project || b.UUID != t.UUID || fmt.Sprint(b.Cluster) != t.Cluster:
				a.State = "restricted"
			default:
				visible = append(visible, b.CIID)
				index[b.CIID] = i
			}
			out[i] = a
		}
		if len(visible) == 0 {
			return nil
		}
		var hosts []CI
		if err := tx.Where("id IN ?", visible).Find(&hosts).Error; err != nil {
			return err
		}
		for _, h := range hosts {
			i := index[h.ID]
			a := &out[i]
			if h.Attributes["manage_source"] != req.Source || h.Attributes["manage_project_id"] != req.Project || h.Attributes["manage_resource_id"] != a.UUID {
				a.State = "restricted"
				continue
			}
			a.State = "linked"
			a.Status = h.Status
			a.ProjectName, _ = h.Attributes["manage_project_name"].(string)
			a.Environment, _ = h.Attributes["manage_cluster_name"].(string)
		}
		// Scope is stamped when a human confirms the edge. Unscoped legacy
		// objects, retired parents and paths through unrelated projects stay private.
		parents := func(children []uint) ([]Relation, error) {
			var edges []Relation
			err := tx.Where("src_ci_id IN ? AND scope = ? AND kind = ?", children, req.Project, "belongs_to").Preload("Target").Order("id").Find(&edges).Error
			return edges, err
		}
		allowed := func(c CI) bool { return c.Status == "active" && c.Attributes["manage_project_id"] == req.Project }
		first, err := parents(visible)
		if err != nil {
			return err
		}
		var parentIDs []uint
		for _, e := range first {
			if allowed(e.Target) {
				parentIDs = append(parentIDs, e.DstID)
			}
		}
		owners := map[uint][]string{}
		if len(parentIDs) > 0 {
			second, err := parents(parentIDs)
			if err != nil {
				return err
			}
			for _, e := range second {
				if allowed(e.Target) && s.codeByID(e.Target.TypeID) == "owner" {
					owners[e.SrcID] = append(owners[e.SrcID], e.Target.Name)
				}
			}
		}
		for _, e := range first {
			a := &out[index[e.SrcID]]
			t := e.Target
			if a.State != "linked" || !allowed(t) {
				continue
			}
			switch s.codeByID(t.TypeID) {
			case "owner":
				a.HostOwners = append(a.HostOwners, t.Name)
			case "app":
				a.Applications = append(a.Applications, Application{t.Name, append([]string{}, owners[t.ID]...)})
			case "cluster":
				if t.Discovered && t.Attributes["manage_source"] == req.Source && t.Attributes["manage_cluster_id"] == a.Cluster {
					a.EnvironmentOwners = append(a.EnvironmentOwners, owners[t.ID]...)
				}
			}
		}
		// Only the single-host view needs a timeline. No actors, arbitrary
		// attribute names, old/new values, or private relationship labels.
		if len(ids) == 1 && out[0].State == "linked" {
			b := byAgent[ids[0]]
			fields := map[string]string{"attributes.ip": "IP 地址更新", "attributes.hostname": "主机名更新", "attributes.os": "操作系统更新", "attributes.kernel": "内核版本更新", "attributes.cpu": "CPU 配置更新", "attributes.memory": "内存配置更新", "attributes.agent_version": "Agent 版本更新", "attributes.manage_cluster_id": "环境归属更新", "attributes.manage_cluster_name": "环境信息更新", "attributes.manage_resource_id": "已核对主机身份", "status": "资产状态更新", "created": "主机建档"}
			var keys []string
			for k := range fields {
				keys = append(keys, k)
			}
			var changes []Change
			// A project stamp alone is insufficient after a round trip. The
			// last transfer is a strict boundary even for equal timestamps.
			// SQLite can store offsets in text, so compare instants in Go.
			lastMove := tx.Model(&Change{}).Select("COALESCE(MAX(id), 0)").
				Where("ci_id = ? AND field = ?", b.CIID, "attributes.manage_project_id")
			if err = tx.Select("field", "created_at").
				Where("ci_id = ? AND scope = ? AND id > (?) AND field IN ?", b.CIID, req.Project, lastMove, keys).
				Order("id DESC").Limit(3).Find(&changes).Error; err != nil {
				return err
			}
			for _, c := range changes {
				if c.CreatedAt.Before(b.Since) {
					continue
				}
				out[0].Recent = append(out[0].Recent, Activity{c.CreatedAt, fields[c.Field]})
			}
		}
		return nil
	})
	return out, err
}
