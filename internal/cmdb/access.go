package cmdb

import (
	"context"
	"encoding/json"
	"maps"

	"gorm.io/gorm"
)

// Department is the result of a fresh, authenticated Manage decision. A nil
// scope is reserved for standalone Ark, global administration and the sync job.
type Department struct {
	ID, Source string
	Write      bool
	Hosts      []HostGrant
	Clusters   []string
}
type HostGrant struct {
	ID      string `json:"id"`
	UUID    string `json:"uuid"`
	Cluster string `json:"cluster_id"`
}

type departmentKey struct{}

func WithDepartment(ctx context.Context, d Department) context.Context {
	return context.WithValue(ctx, departmentKey{}, &d)
}
func department(ctx context.Context) *Department {
	d, _ := ctx.Value(departmentKey{}).(*Department)
	return d
}

var ErrForbidden = &Problem{403, "forbidden", "当前部门角色无权执行此操作"}

// Check the live Manage key as well as the inventory's project and source.
// A host transferred or deleted since the last sync must immediately disappear.
// Only constant JSON paths enter the SQL; all values are bound parameters.
func (s *Store) visibleCIs(db *gorm.DB) *gorm.DB {
	q := db.Model(&CI{})
	d := department(db.Statement.Context)
	if d == nil {
		return q
	}
	if !validID(d.ID) || d.Source == "" {
		return q.Where("1=0")
	}
	attr := func(name string) string {
		expr := "JSON_EXTRACT(attributes, '$.manage_" + name + "')"
		if db.Name() == "mysql" {
			return "BINARY JSON_UNQUOTE(" + expr + ")"
		}
		return expr
	}
	cluster := attr("cluster_id")
	host := attr("host_id") + " || ':' || COALESCE(" + cluster + ",'0') || ':' || " + attr("resource_id")
	if db.Name() == "mysql" {
		host = "CONCAT(" + attr("host_id") + ",':',COALESCE(" + cluster + ",'0'),':'," + attr("resource_id") + ")"
	}
	keys := make([]string, 0, len(d.Hosts))
	for _, h := range d.Hosts {
		if validID(h.ID) && (h.Cluster == "0" || validID(h.Cluster)) && h.UUID != "" {
			keys = append(keys, h.ID+":"+h.Cluster+":"+h.UUID)
		}
	}
	hostSet, hostArg := grantSet(db, keys)
	clusterSet, clusterArg := grantSet(db, d.Clusters)
	return q.Where(attr("project_id")+" = ?", d.ID).
		Where("(discovered = ? OR ("+attr("source")+" = ? AND ((type_id = ? AND "+cluster+" IN "+clusterSet+") OR (type_id IN ? AND ("+host+") IN "+hostSet+"))))",
			false, d.Source, s.typeID("cluster"), clusterArg, []uint{s.typeID("host"), s.typeID("k8s_node"), s.typeID("k8s_pod")}, hostArg)
}

// Above a modest size, one JSON parameter avoids thousands of placeholders
// repeated in nested queries (the SQLite limit is 32766 per statement).
func grantSet(db *gorm.DB, values []string) (string, any) {
	if len(values) < 256 {
		return "?", values
	}
	raw, _ := json.Marshal(values)
	if db.Name() == "mysql" {
		return "(SELECT granted FROM JSON_TABLE(?, '$[*]' COLUMNS (granted VARBINARY(640) PATH '$')) AS allowed_keys)", string(raw)
	}
	return "(SELECT value FROM json_each(?))", string(raw)
}

func (s *Store) visibleRelations(db *gorm.DB) *gorm.DB {
	q := db.Model(&Relation{})
	if d := department(db.Statement.Context); d != nil {
		ids := s.visibleCIs(db).Select("id")
		q = q.Where("scope = ? AND src_ci_id IN (?) AND dst_ci_id IN (?)", d.ID, ids, ids)
	}
	return q
}

func (s *Store) visibleChanges(db *gorm.DB) *gorm.DB {
	q := db.Model(&Change{})
	if d := department(db.Statement.Context); d != nil {
		// Legacy entries and transfers have no trustworthy department stamp.
		// Relationship labels also require the other endpoint to remain visible.
		ids := s.visibleCIs(db).Select("id")
		q = q.Where("scope = ? AND ci_id IN (?) AND (peer_id = 0 OR peer_id IN (?))", d.ID, ids, ids)
	}
	return q
}

// The backend supplies ownership even when a client replaces the attributes
// object. A scoped administrator cannot unbind or transfer a record.
func bindDepartment(ctx context.Context, in *Edit) error {
	d := department(ctx)
	if d == nil {
		return nil
	}
	if !d.Write || !validID(d.ID) || d.Source == "" {
		return ErrForbidden
	}
	if id, ok := in.Attributes["manage_project_id"]; ok && id != d.ID {
		return ErrForbidden
	}
	in.Attributes = maps.Clone(in.Attributes)
	if in.Attributes == nil {
		in.Attributes = Attrs{}
	}
	in.Attributes["manage_project_id"] = d.ID
	return nil
}
