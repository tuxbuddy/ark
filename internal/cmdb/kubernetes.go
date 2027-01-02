package cmdb

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// KubernetesItem contains a small allowlist of metadata from an existing agent.
// Ark has no Kubernetes client, service account or kubeconfig.
type KubernetesItem struct {
	Kind       string    `json:"kind"`
	UID        string    `json:"uid"`
	Name       string    `json:"name"`
	Namespace  string    `json:"namespace,omitempty"`
	AgentID    uint64    `json:"agent_id"`
	HostUUID   string    `json:"host_uuid"`
	ClusterID  uint64    `json:"cluster_id"`
	ProjectID  uint64    `json:"project_id"`
	ReportedAt time.Time `json:"reported_at"`
}

func (s *Store) ensureKubernetesModels(ctx context.Context) error {
	for _, t := range []CIType{{Code: "k8s_node", Name: "Kubernetes 节点", AutoSync: true}, {Code: "k8s_pod", Name: "Kubernetes Pod", AutoSync: true}} {
		if existing, ok := s.typeByCode(t.Code); ok && existing.AutoSync {
			continue
		}
		db := s.db.WithContext(ctx)
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&t).Error; err != nil {
			return err
		}
		var row CIType
		if err := db.Where("code=?", t.Code).First(&row).Error; err != nil {
			return err
		}
		if !row.AutoSync {
			return errors.New("Kubernetes type conflicts with an existing manual model")
		}
		s.registerType(row)
	}
	return nil
}

func (s *Store) importKubernetes(tx *gorm.DB, inv *Inventory, actor string, now time.Time, batch uint) error {
	if len(inv.Kubernetes) == 0 {
		return nil
	}
	nodes := make(map[uint64]CI)
	seen := map[string]bool{}
	for _, kind := range []string{"k8s_node", "k8s_pod"} {
		for _, item := range inv.Kubernetes {
			if item.Kind != kind {
				continue
			}
			b := inv.bindings[item.AgentID]
			if b.CIID == 0 || b.Project != item.ProjectID || b.UUID != item.HostUUID || b.Cluster != item.ClusterID || !b.Seen.Equal(now) || item.ReportedAt.IsZero() || item.ReportedAt.After(now.Add(time.Minute)) ||
				strings.TrimSpace(item.Name) == "" || len(item.Name) > 253 || strings.TrimSpace(item.UID) == "" || len(item.UID) > 128 || len(item.Namespace) > 253 ||
				(kind == "k8s_pod" && item.Namespace == "") {
				return errors.New("unbound or malformed Kubernetes observation")
			}
			// Scope identities to the observed host and project. A reassignment must
			// never copy a former owner's metadata into the receiving department.
			identity := fmt.Sprintf("%d/%d/%d/%s/%s", b.Project, b.Cluster, b.Agent, kind, item.UID)
			key := fmt.Sprintf("k8s:%x", sha256.Sum256([]byte(identity)))
			if seen[key] || kind == "k8s_node" && nodes[b.Agent].ID != 0 {
				return errors.New("duplicate Kubernetes observation")
			}
			seen[key] = true
			target := nodes[b.Agent]
			if target.ID == 0 {
				var err error
				target, err = s.get(tx, b.CIID)
				if err != nil {
					return err
				}
			}
			var old CI
			err := tx.Where("external_key=?", key).First(&old).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if old.ID != 0 && (!old.Discovered || old.TypeID != s.typeID(kind)) {
				return errors.New("Kubernetes identity conflict")
			}
			c := old
			c.Type, c.TypeID, c.Discovered, c.ExternalKey = kind, s.typeID(kind), true, &key
			name := item.Name
			if item.Namespace != "" {
				name = item.Namespace + "/" + name
			}
			if utf8.RuneCountInString(name) > 168 {
				name = string([]rune(name)[:168])
			}
			c.Name = fmt.Sprintf("%s [%s]", name, key[4:16])
			c.Attributes = Attrs{"manage_host_id": fmt.Sprint(b.Agent), "manage_source": inv.Source, "manage_resource_id": b.UUID, "manage_project_id": fmt.Sprint(b.Project), "manage_cluster_id": fmt.Sprint(b.Cluster), "manage_k8s_uid": item.UID, "manage_k8s_name": item.Name, "manage_k8s_namespace": item.Namespace}
			c.LastSeen = &item.ReportedAt
			if c.ID == 0 {
				c.FirstSeen = &now
				c.Status = "active"
				if err = insert(tx, &c, "sync", actor); err != nil {
					return err
				}
			} else {
				preserveCustom(old.Attributes, c.Attributes)
				if note, ok := old.Attributes["note"]; ok {
					c.Attributes["note"] = note
				}
				if _, err = save(tx, old, &c, "sync", actor); err != nil {
					return err
				}
			}
			if err = s.bindManaged(tx, c, target, "runs_on", fmt.Sprint(b.Project), actor, batch); err != nil {
				return err
			}
			if kind == "k8s_node" {
				nodes[b.Agent] = c
			}
		}
	}
	if len(seen) != len(inv.Kubernetes) {
		return errors.New("unknown Kubernetes asset kind")
	}
	return nil
}
