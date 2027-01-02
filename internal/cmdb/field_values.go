package cmdb

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
)

// Only schema-defined attributes may be added to a discovered asset. Never
// let a custom field shadow discovery, tenant identity or a built-in editor.
func reservedKey(key string) bool {
	if strings.HasPrefix(key, "manage_") {
		return true
	}
	switch key {
	case "id", "type", "name", "status", "attributes", "hostname", "ip", "os", "kernel", "arch", "cpu", "memory", "agent_version", "last_heartbeat_at", "note", "contact", "description", "team", "constructor", "prototype":
		return true
	}
	return false
}

func emptyField(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []string:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}

// Old records may predate a required field. They appear in the quality report
// until the next manual form submission, without blocking background sync.
func (s *Store) validateFields(tx *gorm.DB, c *CI, input Attrs) error {
	var defs []CIAttributeDef
	if err := tx.Where("type_code = ?", c.Type).Find(&defs).Error; err != nil {
		return err
	}
	if c.Discovered {
		allowed := map[string]bool{"note": true}
		for _, d := range defs {
			allowed[d.Key] = true
		}
		for k := range input {
			if !allowed[k] {
				return Conflict("discovered_readonly", "不能覆盖采集属性")
			}
		}
	}
	for _, d := range defs {
		v := c.Attributes[d.Key]
		if emptyField(v) {
			if d.Required {
				return Bad(d.Label + " 为必填字段")
			}
			delete(c.Attributes, d.Key)
			continue
		}
		invalid := Bad(d.Label + " 格式不正确")
		switch d.ValueType {
		case "string":
			x, ok := v.(string)
			if !ok {
				return invalid
			}
			c.Attributes[d.Key] = strings.TrimSpace(x)
		case "date":
			x, ok := v.(string)
			if !ok {
				return invalid
			}
			if _, err := time.Parse(time.DateOnly, x); err != nil {
				return invalid
			}
		case "enum":
			var opts []string
			x, ok := v.(string)
			if !ok || json.Unmarshal([]byte(d.EnumValuesJSON), &opts) != nil || !slices.Contains(opts, x) {
				return Bad(d.Label + " 不是可选值")
			}
		case "number":
			var f float64
			switch v.(type) {
			case float64, float32, int, int64, uint, uint64, json.Number:
			default:
				return invalid
			}
			f, err := strconv.ParseFloat(scalarText(v), 64)
			if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
				return invalid
			}
			c.Attributes[d.Key] = f
		case "tags":
			raw, _ := json.Marshal(v)
			var values []string
			if json.Unmarshal(raw, &values) != nil || len(values) > 64 {
				return invalid
			}
			clean := []string{}
			for _, tag := range values {
				tag = strings.TrimSpace(tag)
				if tag == "" || utf8.RuneCountInString(tag) > 64 {
					return invalid
				}
				if !slices.Contains(clean, tag) {
					clean = append(clean, tag)
				}
			}
			c.Attributes[d.Key] = clean
		case "ref":
			id, err := strconv.ParseUint(scalarText(v), 10, 53)
			if err != nil || id == 0 || id == uint64(c.ID) {
				return invalid
			}
			var n int64
			if err := s.visibleCIs(tx).Where("id = ?", id).Count(&n).Error; err != nil {
				return err
			}
			if n != 1 {
				return Bad(d.Label + " 引用的资产不可见或不存在")
			}
			c.Attributes[d.Key] = strconv.FormatUint(id, 10)
		default:
			return invalid
		}
		if utf8.RuneCountInString(scalarText(c.Attributes[d.Key])) > 512 {
			return Bad(d.Label + " 不能超过 512 个字符")
		}
	}
	return nil
}

func preserveCustom(old, next Attrs) {
	if old["manage_project_id"] != next["manage_project_id"] || old["manage_source"] != next["manage_source"] {
		return
	}
	for k, v := range old {
		if !reservedKey(k) {
			next[k] = v
		}
	}
}

// Types can be added through another replica. Fetch from the same transaction
// used to read the assets, including when the SQLite pool has one connection.
func (s *Store) refreshTypes(db *gorm.DB) error {
	var rows []CIType
	if err := db.Find(&rows).Error; err != nil {
		return err
	}
	for _, t := range rows {
		s.registerType(t)
	}
	return nil
}
