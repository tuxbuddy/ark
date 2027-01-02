package cmdb

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
)

// One inventory per Ark database. Never infer a source from a URL or a display name.
type Inventory struct {
	Kubernetes   []KubernetesItem
	Source       string
	Projects     map[uint64]string
	Environments map[uint64]Environment
	Approved     map[string]string
	clusters     map[uint64]CI
	bindings     map[uint64]HostBinding
}
type Environment struct {
	ID        uint64 `json:"id"`
	ProjectID uint64 `json:"project_id"`
	Name      string `json:"name"`
}
type Snapshot struct {
	ID     uint   `gorm:"primaryKey"`
	Source string `gorm:"size:100"`
	At     time.Time
}
type HostBinding struct {
	Agent   uint64 `gorm:"primaryKey;autoIncrement:false"`
	CIID    uint   `gorm:"uniqueIndex"`
	UUID    string `gorm:"size:128;uniqueIndex"`
	Project uint64
	Cluster uint64
	Since   time.Time
	Seen    time.Time
}

func validID(s string) bool {
	v, e := strconv.ParseUint(s, 10, 64)
	return e == nil && v > 0 && fmt.Sprint(v) == s
}
func sharedProject(a, b CI) string {
	p, _ := a.Attributes["manage_project_id"].(string)
	if validID(p) && b.Attributes["manage_project_id"] == p {
		return p
	}
	return ""
}
func (s *Store) prepare(tx *gorm.DB, inv *Inventory, hosts []Host, actor string, now time.Time) error {
	var prev Snapshot
	err := tx.First(&prev, 1).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if inv.Source == "" || len(inv.Source) > 100 || (prev.ID != 0 && prev.Source != inv.Source) {
		return errors.New("inconsistent Manage source")
	}
	var bindings []HostBinding
	if err = tx.Find(&bindings).Error; err != nil {
		return err
	}
	inv.bindings = map[uint64]HostBinding{}
	claimed := map[string]uint64{}
	for _, b := range bindings {
		inv.bindings[b.Agent] = b
		claimed[b.UUID] = b.Agent
	}
	var old []CI
	if err = tx.Where("type_id = ? AND discovered = ?", s.typeID("host"), true).Find(&old).Error; err != nil {
		return err
	}
	legacy := map[string]CI{}
	for _, c := range old {
		if c.ExternalKey != nil {
			legacy[*c.ExternalKey] = c
		}
	}
	for _, h := range hosts {
		if h.ID == 0 || strings.TrimSpace(h.UUID) == "" || len(h.UUID) > 128 || h.UUID != strings.TrimSpace(h.UUID) {
			return errors.New("missing resource identity")
		}
		if agent, ok := claimed[h.UUID]; ok && agent != h.ID {
			return errors.New("manage UUID conflict")
		}
		claimed[h.UUID] = h.ID
		if h.ProjectID != 0 && inv.Projects[h.ProjectID] == "" {
			return errors.New("unknown Manage project")
		}
		if env, ok := inv.Environments[h.ClusterID]; h.ClusterID != 0 && (!ok || env.ProjectID != h.ProjectID) {
			return errors.New("invalid Manage environment reference")
		}
		c, exists := legacy[h.key()]
		if b, ok := inv.bindings[h.ID]; ok {
			if b.UUID != h.UUID || c.ID != b.CIID {
				return errors.New("manage identity changed; reconcile binding before sync")
			}
		} else if exists {
			if inv.Approved[fmt.Sprint(h.ID)] != h.UUID || c.Attributes["hostname"] != h.Hostname || c.IP != h.IP || c.Attributes["manage_project_id"] != h.attributes()["manage_project_id"] {
				return errors.New("existing host needs reviewed id to uuid binding")
			}
		} else if _, ok := legacy[(Host{Hostname: h.Hostname, IP: h.IP}).key()]; ok {
			return errors.New("review fallback host before binding")
		}
	}
	inv.clusters = map[uint64]CI{}
	for id, env := range inv.Environments {
		if id == 0 || env.ID != id || inv.Projects[env.ProjectID] == "" || strings.TrimSpace(env.Name) == "" || utf8.RuneCountInString(env.Name) > 128 {
			return errors.New("invalid environment")
		}
		key := fmt.Sprintf("environment:%s:%d:%d", inv.Source, env.ProjectID, id)
		var before CI
		err = tx.Where("external_key = ?", key).First(&before).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		c := before
		c.Type = "cluster"
		c.TypeID = s.typeID("cluster")
		c.Discovered = true
		c.ExternalKey = &key
		c.Name = env.Name
		var n int64
		if err = tx.Model(&CI{}).Where("type_id=? AND name=? AND id<>?", c.TypeID, c.Name, c.ID).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			c.Name = fmt.Sprintf("%s [Manage %d/%d]", env.Name, env.ProjectID, id)
		}
		c.Attributes = Attrs{"manage_source": inv.Source, "manage_project_id": fmt.Sprint(env.ProjectID), "manage_project_name": inv.Projects[env.ProjectID], "manage_cluster_id": fmt.Sprint(id), "manage_cluster_name": env.Name}
		if note, ok := before.Attributes["note"]; ok && before.Attributes["manage_project_id"] == c.Attributes["manage_project_id"] && before.Attributes["manage_source"] == c.Attributes["manage_source"] {
			c.Attributes["note"] = note
		}
		preserveCustom(before.Attributes, c.Attributes)
		c.LastSeen = &now
		if c.ID == 0 {
			c.Status = "active"
			c.FirstSeen = &now
			err = insert(tx, &c, "sync", actor)
		} else {
			_, err = save(tx, before, &c, "sync", actor)
		}
		if err != nil {
			return err
		}
		inv.clusters[id] = c
	}
	return nil
}

func (s *Store) bindHost(tx *gorm.DB, inv *Inventory, h Host, actor string, now time.Time, batch uint) error {
	var c CI
	if err := tx.Where("external_key = ?", h.key()).First(&c).Error; err != nil {
		return err
	}
	b := inv.bindings[h.ID]
	if b.Agent == 0 || b.Project != h.ProjectID {
		b.Since = now
		// A previous manual link must be re-confirmed, even after moving back.
		if err := tx.Model(&Relation{}).Where("(src_ci_id=? OR dst_ci_id=?) AND managed=?", c.ID, c.ID, false).Update("scope", "").Error; err != nil {
			return err
		}
	}
	b.Agent, b.UUID, b.CIID, b.Project, b.Cluster, b.Seen = h.ID, h.UUID, c.ID, h.ProjectID, h.ClusterID, now
	inv.bindings[h.ID] = b
	if err := tx.Save(&b).Error; err != nil {
		return err
	}
	target := inv.clusters[h.ClusterID]
	c.Type = "host"
	return s.bindManaged(tx, c, target, "belongs_to", fmt.Sprint(h.ProjectID), actor, batch)
}

func (s *Store) bindManaged(tx *gorm.DB, c, target CI, kind, scope, actor string, batch uint) error {
	var edges []Relation
	if err := tx.Where("src_ci_id = ? AND kind = ?", c.ID, kind).Find(&edges).Error; err != nil {
		return err
	}
	exists := false
	for _, r := range edges {
		if r.DstID == target.ID {
			exists = true
			continue
		}
		if !r.Managed {
			continue
		}
		dst, err := s.get(tx, r.DstID)
		if err != nil {
			return err
		}
		r.Src, r.Dst = s.ref(c), s.ref(dst)
		if err = tx.Create(&BatchRelation{BatchID: batch, SrcID: r.SrcID, DstID: r.DstID, Kind: r.Kind, Scope: r.Scope, PrevBatch: r.BatchID}).Error; err != nil {
			return err
		}
		if err = tx.Delete(&r).Error; err != nil {
			return err
		}
		if err = auditRelation(tx, actor, r, false); err != nil {
			return err
		}
	}
	if exists || target.ID == 0 {
		return nil
	}
	if kind == "belongs_to" {
		if err := checkCycle(tx, c.ID, target.ID); err != nil {
			return err
		}
	}
	edge := Relation{SrcID: c.ID, DstID: target.ID, Src: s.ref(c), Dst: s.ref(target), Kind: kind, Managed: true, Scope: scope, BatchID: batch}
	if err := tx.Create(&edge).Error; err != nil {
		return err
	}
	if err := tx.Create(&BatchRelation{BatchID: batch, SrcID: edge.SrcID, DstID: edge.DstID, Kind: edge.Kind, Scope: edge.Scope, Added: true}).Error; err != nil {
		return err
	}
	return auditRelation(tx, actor, edge, true)
}
