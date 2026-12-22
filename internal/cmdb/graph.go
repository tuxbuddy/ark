package cmdb

import (
	"context"
	"fmt"

	"gorm.io/gorm"
)

func (s *Store) Link(ctx context.Context, actor string, src, dst uint) (Relation, error) {
	r := Relation{SrcID: src, DstID: dst, Kind: "belongs_to"}
	err := s.write(ctx, func(tx *gorm.DB) error {
		a, e := s.get(tx, src)
		if e != nil {
			return e
		}
		b, e := s.get(tx, dst)
		if e != nil {
			return e
		}
		r.Scope = sharedProject(a, b)
		r.Src = s.ref(a)
		r.Dst = s.ref(b)
		if e = checkCycle(tx, src, dst); e != nil {
			return e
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
	return tx.Create(&[]Change{entry(r.Src, r.Dst, "belongs_to"), entry(r.Dst, r.Src, "contains")}).Error
}

func checkCycle(tx *gorm.DB, src, dst uint) error {
	var e error
	var edges []Relation
	if e = tx.Select("src_ci_id", "dst_ci_id").Find(&edges).Error; e != nil {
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
