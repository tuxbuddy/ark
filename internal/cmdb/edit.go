package cmdb

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
)

type Edit struct {
	Name       *string `json:"name"`
	Status     *string `json:"status"`
	Attributes Attrs   `json:"attributes"`
}
type Create struct {
	Type string `json:"type"`
	Edit
}

func apply(c *CI, in Edit) error {
	if c.Discovered {
		if in.Name != nil {
			return Conflict("discovered_readonly", "采集资产名称由 Manage 维护")
		}
		if note, ok := in.Attributes["note"]; ok {
			if _, valid := note.(string); !valid {
				return Bad("备注须为文本")
			}
		}
		c.Attributes = maps.Clone(c.Attributes)
		if c.Attributes == nil {
			c.Attributes = Attrs{}
		}
		maps.Copy(c.Attributes, in.Attributes)
	} else {
		if in.Name != nil {
			c.Name = strings.TrimSpace(*in.Name)
		}
		if in.Attributes != nil {
			c.Attributes = in.Attributes
		}
	}
	if in.Status != nil {
		c.Status = *in.Status
	}
	if c.Status != "active" && c.Status != "retired" {
		return Bad("状态无效")
	}
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 191 {
		return Bad("名称应为 1 到 191 个字符")
	}
	if !c.Discovered && c.Attributes["manage_project_id"] != nil {
		project, ok := c.Attributes["manage_project_id"].(string)
		if !ok || (project != "" && !validID(project)) {
			return Bad("请填写有效的 Manage 部门编号")
		}
	}
	for k := range c.Attributes {
		if len(k) > 128 || strings.TrimSpace(k) == "" {
			return Bad("属性名无效")
		}
	}
	return nil
}

func (s *Store) Create(ctx context.Context, actor string, in Create) (CI, error) {
	if err := bindDepartment(ctx, &in.Edit); err != nil {
		return CI{}, err
	}
	if err := s.refreshTypes(s.db.WithContext(ctx)); err != nil {
		return CI{}, err
	}
	t, ok := s.typeByCode(in.Type)
	if !ok {
		return CI{}, Bad("未知资产类型")
	}
	if t.AutoSync && t.Code != "host" {
		return CI{}, Conflict("sync_only", "该模型由 Manage 同步创建")
	}
	if t.Code == "host" {
		return CI{}, Conflict("host_not_manual", "主机由 Manage 同步创建")
	}
	c := CI{Type: t.Code, TypeID: t.ID, Attributes: Attrs{}, Status: "active"}
	if err := apply(&c, in.Edit); err != nil {
		return CI{}, err
	}
	err := s.write(ctx, func(tx *gorm.DB) error {
		if err := s.validateFields(tx, &c, in.Attributes); err != nil {
			return err
		}
		return insert(tx, &c, "manual", actor)
	})
	return c, err
}

func (s *Store) Update(ctx context.Context, actor string, id uint, in Edit) (c CI, err error) {
	err = s.write(ctx, func(tx *gorm.DB) error {
		old, e := s.get(tx, id)
		if e != nil {
			return e
		}
		c = old
		if !old.Discovered && in.Attributes != nil {
			if e = bindDepartment(ctx, &in); e != nil {
				return e
			}
		}
		if e = apply(&c, in); e != nil {
			return e
		}
		if in.Attributes != nil {
			if e = s.validateFields(tx, &c, in.Attributes); e != nil {
				return e
			}
		}
		if !c.Discovered && old.Attributes["manage_project_id"] != c.Attributes["manage_project_id"] {
			// Ownership changes must never publish existing links to a different department.
			if e = tx.Model(&Relation{}).Where("src_ci_id = ? OR dst_ci_id = ?", c.ID, c.ID).Update("scope", "").Error; e != nil {
				return e
			}
		}
		_, e = save(tx, old, &c, "manual", actor)
		return e
	})
	return
}

func insert(tx *gorm.DB, c *CI, source, actor string) error {
	if err := tx.Create(c).Error; err != nil {
		return err
	}
	if err := tx.Create(&Change{Scope: sharedProject(*c, *c), CIID: c.ID, CIName: c.Name, Field: "created", New: c.Name, Source: source, Actor: actor}).Error; err != nil {
		return err
	}
	if err := refreshCIAttrIndex(tx, c); err != nil {
		return err
	}
	return enqueueCIEvent(tx, "create", c)
}
func value(a Attrs, k string) string {
	v, ok := a[k]
	if !ok {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Attribute values are JSON literals. Absence and the empty string differ.
func save(tx *gorm.DB, old CI, c *CI, source, actor string) (bool, error) {
	var changes []Change
	add := func(field, before, after string) {
		if before == after {
			return
		}
		changes = append(changes, Change{Scope: sharedProject(old, *c), CIID: c.ID, CIName: c.Name, Field: field, Old: before, New: after, Source: source, Actor: actor})
	}
	add("name", old.Name, c.Name)
	add("status", old.Status, c.Status)
	keys := maps.Clone(old.Attributes)
	maps.Copy(keys, c.Attributes)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if source == "sync" && k == "last_heartbeat_at" {
			continue
		}
		add("attributes."+k, value(old.Attributes, k), value(c.Attributes, k))
	}
	if len(changes) == 0 {
		if source == "sync" {
			// Keep updated_at meaningful even when a heartbeat refreshes.
			if err := tx.Model(c).Select("LastSeen", "Attributes", "ExternalKey").UpdateColumns(c).Error; err != nil {
				return false, err
			}
			return false, nil
		}
		return false, nil
	}
	if err := tx.Save(c).Error; err != nil {
		return false, err
	}
	if err := tx.Create(&changes).Error; err != nil {
		return false, err
	}
	if err := refreshCIAttrIndex(tx, c); err != nil {
		return false, err
	}
	return true, enqueueCIEvent(tx, "update", c)
}
