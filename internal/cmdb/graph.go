package cmdb

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// Link 建立默认归属关系（belongs_to），保留既有语义。
func (s *Store) Link(ctx context.Context, actor string, src, dst uint) (Relation, error) {
	return s.LinkKind(ctx, actor, src, dst, "belongs_to")
}

// LinkKind 按受控关系类型建立关系（kind 必须在 relation_kinds 中声明）。
// belongs_to 保留环检测；其他类型校验类型约束与 max_parents 上限。
func (s *Store) LinkKind(ctx context.Context, actor string, src, dst uint, kind string) (Relation, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "belongs_to"
	}
	if src == dst {
		return Relation{}, Conflict("relation_cycle", "不能关联自身")
	}
	r := Relation{SrcID: src, DstID: dst, Kind: kind}
	err := s.write(ctx, func(tx *gorm.DB) error {
		var def RelationKind
		if e := tx.Where("code = ?", kind).First(&def).Error; e != nil {
			return Bad("未知关系类型: " + kind)
		}
		a, e := s.get(tx, src)
		if e != nil {
			return e
		}
		b, e := s.get(tx, dst)
		if e != nil {
			return e
		}
		if def.SrcType != "" && def.SrcType != a.Type {
			return Bad("关系类型 " + kind + " 的源类型必须为 " + def.SrcType)
		}
		if def.DstType != "" && def.DstType != b.Type {
			return Bad("关系类型 " + kind + " 的目标类型必须为 " + def.DstType)
		}
		if def.MaxParents > 0 {
			var count int64
			if e := tx.Model(&Relation{}).Where("src_ci_id = ? AND kind = ?", src, kind).Count(&count).Error; e != nil {
				return e
			}
			if int(count) >= def.MaxParents {
				return Conflict("max_parents", "超出该关系类型的最大数量")
			}
		}
		r.Scope = sharedProject(a, b)
		r.Src = s.ref(a)
		r.Dst = s.ref(b)
		if kind == "belongs_to" {
			if e = checkCycle(tx, src, dst); e != nil {
				return e
			}
		}
		if e = tx.Create(&r).Error; e != nil {
			return e
		}
		return auditRelation(tx, actor, r, true)
	})
	return r, err
}

func (s *Store) Unlink(ctx context.Context, actor string, src, id uint) error {
	return s.write(ctx, func(tx *gorm.DB) error {
		var r Relation
		if err := s.visibleRelations(tx).Where("src_ci_id = ?", src).Preload("Source", brief).Preload("Target", brief).First(&r, id).Error; err != nil {
			return err
		}
		if r.Managed {
			return Conflict("managed_relation", "环境归属由 Manage 维护")
		}
		r.Src = s.ref(r.Source)
		r.Dst = s.ref(r.Target)
		if err := tx.Delete(&r).Error; err != nil {
			return err
		}
		return auditRelation(tx, actor, r, false)
	})
}
func auditRelation(tx *gorm.DB, actor string, r Relation, added bool) error {
	entry := func(a, b Ref, field string) Change {
		c := Change{Scope: r.Scope, PeerID: b.ID, CIID: a.ID, CIName: a.Name, Source: "manual", Actor: actor, Field: field}
		if r.Managed {
			c.Source = "sync"
		}
		label := fmt.Sprintf("%s (#%d)", b.Name, b.ID)
		if added {
			c.New = label
		} else {
			c.Old = label
		}
		return c
	}
	srcField := r.Kind
	if srcField == "" {
		srcField = "belongs_to"
	}
	dstField := r.Kind
	if dstField == "" || dstField == "belongs_to" {
		dstField = "contains"
	}
	if err := tx.Create(&[]Change{entry(r.Src, r.Dst, srcField), entry(r.Dst, r.Src, dstField)}).Error; err != nil {
		return err
	}
	event := "relation_remove"
	if added {
		event = "relation_add"
	}
	return enqueueRelationEvent(tx, event, r)
}

func checkCycle(tx *gorm.DB, src, dst uint) error {
	var e error
	var edges []Relation
	// 仅按 belongs_to 做重复与环检测：自定义关系类型（runs_on 等）可与归属并存。
	if e = tx.Where("kind = ?", "belongs_to").Select("src_ci_id", "dst_ci_id").Find(&edges).Error; e != nil {
		return e
	}
	adj := map[uint][]uint{}
	for _, edge := range edges {
		if edge.SrcID == src && edge.DstID == dst {
			return Conflict("duplicate", "归属关系已存在")
		}
		adj[edge.SrcID] = append(adj[edge.SrcID], edge.DstID)
	}
	stack, seen := []uint{dst}, map[uint]bool{}
	for len(stack) > 0 {
		i := len(stack) - 1
		v := stack[i]
		stack = stack[:i]
		if v == src {
			return Conflict("relation_cycle", "这条归属会形成环路")
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		stack = append(stack, adj[v]...)
	}
	return nil
}
