package cmdb

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
)

// CreateCIType 新增受控 CI 类型（模型设计器入口）：code 规则与受控字段 key 相同，
// 长度上限 32（ci_type.code 列宽）；name 缺省用 code。类型立即注册进内存表，
// 无需重启即可创建该类型的 CI / 字段定义 / 关系类型。
func (s *Store) CreateCIType(ctx context.Context, code, name string) (CIType, error) {
	if department(ctx) != nil {
		return CIType{}, ErrForbidden
	}
	code = strings.TrimSpace(code)
	name = strings.TrimSpace(name)
	if !ciaAttrKeyRe.MatchString(code) || len(code) > 32 || code == "k8s_node" || code == "k8s_pod" || code == "constructor" || code == "prototype" {
		return CIType{}, Bad("模型 code 必须匹配 [a-z][a-z0-9_]{0,31}")
	}
	if name == "" {
		name = code
	}
	if len([]rune(name)) > 64 {
		return CIType{}, Bad("模型名称最长 64 个字符")
	}
	if _, ok := s.typeByCode(code); ok {
		return CIType{}, Conflict("duplicate", "模型已存在")
	}
	t := CIType{Code: code, Name: name}
	if err := s.db.WithContext(ctx).Create(&t).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return CIType{}, Conflict("duplicate", "模型已存在")
		}
		return CIType{}, err
	}
	s.registerType(t)
	return t, nil
}

// DeleteAttributeDef 删除受控字段定义，并重建属性索引（幂等）。
func (s *Store) DeleteAttributeDef(ctx context.Context, id uint) error {
	if department(ctx) != nil {
		return ErrForbidden
	}
	return s.write(ctx, func(tx *gorm.DB) error {
		res := tx.Delete(&CIAttributeDef{}, id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrMissing
		}
		return s.reindex(tx)
	})
}
