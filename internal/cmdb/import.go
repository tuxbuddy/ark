package cmdb

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oekit/logx"
	"gorm.io/gorm"
)

// Host whitelists fields exposed by the Manage ListAgents response.
type Host struct {
	UUID         string `json:"agent_uuid"`
	scope        *Inventory
	ID           uint64 `json:"id"`
	Hostname     string `json:"hostname"`
	IP           string `json:"ip"`
	OS           string `json:"os_name"`
	Kernel       string `json:"os_kernel"`
	Arch         string `json:"arch"`
	CPU          int    `json:"cpu_count"`
	Memory       uint64 `json:"memory_kb"`
	AgentVersion string `json:"agent_version"`
	Heartbeat    int64  `json:"last_seen_at"`
	ClusterID    uint64 `json:"cluster_id"`
	ProjectID    uint64 `json:"project_id"`
}
type Stats struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Skipped   int `json:"skipped"`
}

func (h Host) key() string {
	if h.ID != 0 {
		return fmt.Sprintf("manage:%d", h.ID)
	}
	return "fallback:" + h.Hostname + "|" + h.IP
}
func (h Host) attributes() Attrs {
	// Use strings for external identifiers so even large uint64s round-trip in JS.
	a := Attrs{
		"hostname": h.Hostname, "ip": h.IP, "os": h.OS, "kernel": h.Kernel,
		"arch": h.Arch, "cpu": h.CPU, "memory": h.Memory,
		"agent_version": h.AgentVersion, "last_heartbeat_at": h.Heartbeat,
	}
	for k, v := range map[string]uint64{"manage_host_id": h.ID, "manage_cluster_id": h.ClusterID, "manage_project_id": h.ProjectID} {
		if v != 0 {
			a[k] = fmt.Sprint(v)
		}
	}
	if h.scope != nil {
		a["manage_source"] = h.scope.Source
		a["manage_resource_id"] = h.UUID
		a["manage_project_name"] = h.scope.Projects[h.ProjectID]
		if env, ok := h.scope.Environments[h.ClusterID]; ok {
			a["manage_cluster_name"] = env.Name
		}
	}
	return a
}

func (s *Store) Import(ctx context.Context, hosts []Host, actor string) (Stats, error) {
	return s.ImportInventory(ctx, hosts, actor, nil)
}
func (s *Store) ImportInventory(ctx context.Context, hosts []Host, actor string, inv *Inventory) (Stats, error) {
	return s.importInventory(ctx, hosts, actor, inv, nil)
}

func (s *Store) importInventory(ctx context.Context, hosts []Host, actor string, inv *Inventory, lease *SyncLease) (Stats, error) {
	var stats Stats
	if department(ctx) != nil {
		return stats, ErrForbidden
	}
	t, _ := s.typeByCode("host")
	if inv != nil && len(inv.Kubernetes) > 0 {
		if err := s.ensureKubernetesModels(ctx); err != nil {
			return stats, err
		}
	}
	if !t.AutoSync {
		return stats, Conflict("sync_disabled", "主机模型未启用同步")
	}
	err := s.write(ctx, func(tx *gorm.DB) error {
		now := time.Now().UTC()
		if inv != nil {
			if err := s.prepare(tx, inv, hosts, actor, now); err != nil {
				return err
			}
		}
		var batch SyncBatch
		if inv != nil {
			batch = SyncBatch{Source: inv.Source, Actor: actor}
			if err := tx.Create(&batch).Error; err != nil {
				return err
			}
		}
		seen := map[string]bool{}
		for _, h := range hosts {
			h.scope = inv
			key := h.key()
			if seen[key] || (h.ID == 0 && (h.Hostname == "" || h.IP == "")) || utf8.RuneCountInString(h.Hostname) > 128 || len(h.IP) > 64 {
				return fmt.Errorf("invalid or duplicate host identity in snapshot")
			}
			seen[key] = true
			before := stats.Skipped
			if err := importOne(tx, t, h, now, actor, &stats); err != nil {
				return err
			}
			if inv != nil && stats.Skipped == before {
				if err := s.bindHost(tx, inv, h, actor, now, batch.ID); err != nil {
					return err
				}
			}
		}
		if inv != nil {
			if err := s.importKubernetes(tx, inv, actor, now, batch.ID); err != nil {
				return err
			}
			// A run that changed no managed relation is not a revertible batch.
			var ops int64
			if err := tx.Model(&BatchRelation{}).Where("batch_id = ?", batch.ID).Count(&ops).Error; err != nil {
				return err
			}
			if ops == 0 {
				if err := tx.Delete(&SyncBatch{}, batch.ID).Error; err != nil {
					return err
				}
			}
			if err := tx.Save(&Snapshot{ID: 1, Source: inv.Source, At: now}).Error; err != nil {
				return err
			}
		}
		if lease != nil {
			return lease.finish(tx, stats, false)
		}
		return nil
	})
	if err != nil {
		return Stats{}, err
	}
	return stats, nil
}

func importOne(tx *gorm.DB, t CIType, h Host, now time.Time, actor string, stats *Stats) error {
	key := h.key()
	name := strings.TrimSpace(h.Hostname)
	if name == "" {
		name = h.IP
	}
	if name == "" {
		name = key
	}
	var old CI
	err := tx.Where("external_key = ? AND type_id = ?", key, t.ID).First(&old).Error
	// Promote an exact fallback match when a stable ID becomes available.
	if errors.Is(err, gorm.ErrRecordNotFound) && h.ID != 0 && h.IP != "" && h.Hostname != "" {
		fallback := Host{Hostname: h.Hostname, IP: h.IP}
		err = tx.Where("external_key = ? AND type_id = ?", fallback.key(), t.ID).First(&old).Error
	}
	// If an upstream ID is temporarily absent, retain the stable identity.
	// A shared hostname alone never identifies a machine.
	if errors.Is(err, gorm.ErrRecordNotFound) && h.ID == 0 {
		var candidates []CI
		if e := tx.Where("type_id = ? AND discovered = ? AND ip = ?", t.ID, true, h.IP).Find(&candidates).Error; e != nil {
			return e
		}
		for _, candidate := range candidates {
			if candidate.Attributes["hostname"] != h.Hostname {
				continue
			}
			if old.ID != 0 {
				return errors.New("ambiguous fallback identity")
			}
			old = candidate
			if id, ok := candidate.Attributes["manage_host_id"].(string); ok {
				v, e := strconv.ParseUint(id, 10, 64)
				if e != nil {
					return e
				}
				h.ID = v
				key = h.key()
			}
		}
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var other CI
	err = tx.Where("type_id = ? AND name = ? AND id <> ?", t.ID, name, old.ID).First(&other).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	skip := func() error {
		logx.Warn("skipping conflicting host", "manage_id", h.ID, "name", name)
		stats.Skipped++
		return nil
	}
	if old.ID != 0 && !old.Discovered {
		return skip()
	}
	if other.ID != 0 {
		if !other.Discovered {
			return skip()
		}
		// Keep the original display name for the first machine sharing a hostname.
		suffix := fmt.Sprint(h.ID)
		if h.ID == 0 {
			suffix = h.IP
		}
		name = fmt.Sprintf("%s [%s]", name, suffix)
		var n int64
		if err = tx.Model(&CI{}).Where("type_id = ? AND name = ? AND id <> ?", t.ID, name, old.ID).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 || utf8.RuneCountInString(name) > 191 {
			return skip()
		}
	}
	if old.ID != 0 && h.scope == nil {
		if _, bound := old.Attributes["manage_source"]; bound {
			return fmt.Errorf("source required for bound hosts")
		}
	}
	c := old
	c.Type = t.Code
	c.Name, c.IP, c.ExternalKey, c.LastSeen = name, h.IP, &key, &now
	c.Attributes = h.attributes()
	if old.ID == 0 {
		c.TypeID, c.Status, c.Discovered, c.FirstSeen = t.ID, "active", true, &now
		stats.Created++
		return insert(tx, &c, "sync", actor)
	}
	// Do not copy a former team's free-form notes to a new department.
	// The transfer remains in the global audit log.
	if note, ok := old.Attributes["note"]; ok && old.Attributes["manage_project_id"] == c.Attributes["manage_project_id"] {
		c.Attributes["note"] = note
	}
	preserveCustom(old.Attributes, c.Attributes)
	changed, err := save(tx, old, &c, "sync", actor)
	if changed {
		stats.Updated++
	} else {
		stats.Unchanged++
	}
	return err
}
