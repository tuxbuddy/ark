package cmdb

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// SyncBatch groups the managed-relation mutations applied by one sync run.
// Manual relations are never recorded here; batches revert newest first.
type SyncBatch struct {
	ID         uint       `json:"id"`
	Source     string     `gorm:"size:100;not null" json:"source"`
	Actor      string     `gorm:"size:512" json:"actor"`
	CreatedAt  time.Time  `json:"created_at"`
	RevertedAt *time.Time `json:"reverted_at"`
	RevertedBy string     `gorm:"size:512" json:"reverted_by,omitempty"`
	Added      int64      `gorm:"-" json:"added"`
	Removed    int64      `gorm:"-" json:"removed"`
}

func (SyncBatch) TableName() string { return "sync_batch" }

// BatchRelation is one managed-relation mutation inside a batch. Added rows
// are deleted on revert; Removed rows are restored with their original batch.
type BatchRelation struct {
	ID        uint   `gorm:"primaryKey" json:"-"`
	BatchID   uint   `gorm:"index;not null" json:"-"`
	SrcID     uint   `gorm:"not null" json:"-"`
	DstID     uint   `gorm:"not null" json:"-"`
	Kind      string `gorm:"size:32;not null" json:"-"`
	Scope     string `gorm:"size:32" json:"-"`
	Added     bool   `gorm:"not null" json:"-"`
	PrevBatch uint   `json:"-"`
}

func (BatchRelation) TableName() string { return "sync_batch_relation" }

// Batches lists sync batches newest first with added/removed relation counts.
func (s *Store) Batches(ctx context.Context, page, size int) (Page[SyncBatch], error) {
	p := Page[SyncBatch]{Page: page, Size: size}
	if department(ctx) != nil {
		return p, ErrForbidden
	}
	db := s.db.WithContext(ctx)
	if err := db.Model(&SyncBatch{}).Count(&p.Total).Error; err != nil {
		return p, err
	}
	if err := db.Order("id DESC").Limit(size).Offset((page - 1) * size).Find(&p.List).Error; err != nil {
		return p, err
	}
	if len(p.List) == 0 {
		return p, nil
	}
	ids := make([]uint, len(p.List))
	index := map[uint]int{}
	for i := range p.List {
		ids[i] = p.List[i].ID
		index[p.List[i].ID] = i
	}
	var rows []struct {
		BatchID uint
		Added   bool
		N       int64
	}
	if err := db.Model(&BatchRelation{}).Select("batch_id, added, count(*) AS n").
		Where("batch_id IN ?", ids).Group("batch_id, added").Scan(&rows).Error; err != nil {
		return p, err
	}
	for _, r := range rows {
		if r.Added {
			p.List[index[r.BatchID]].Added = r.N
		} else {
			p.List[index[r.BatchID]].Removed = r.N
		}
	}
	return p, nil
}

// RevertBatch withdraws one sync batch, newest first: managed relations the
// batch added are removed and managed relations it replaced are restored.
// Manual relations and the change log are kept intact.
func (s *Store) RevertBatch(ctx context.Context, actor string, id uint) (SyncBatch, error) {
	var out SyncBatch
	if department(ctx) != nil {
		return out, ErrForbidden
	}
	err := s.write(ctx, func(tx *gorm.DB) error {
		var latest SyncBatch
		err := tx.Where("reverted_at IS NULL").Order("id DESC").First(&latest).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Conflict("batch_none", "没有可撤回的同步批次")
		}
		if err != nil {
			return err
		}
		if latest.ID != id {
			return Conflict("batch_latest", "只能按时间倒序撤回最近的未撤回批次")
		}
		var ops []BatchRelation
		if err := tx.Where("batch_id = ?", id).Order("id").Find(&ops).Error; err != nil {
			return err
		}
		var added, removed int64
		for _, op := range ops {
			src, e := s.get(tx, op.SrcID)
			if e != nil {
				return e
			}
			dst, e := s.get(tx, op.DstID)
			if e != nil {
				return e
			}
			if op.Added {
				var r Relation
				err := tx.Where("src_ci_id = ? AND dst_ci_id = ? AND kind = ?", op.SrcID, op.DstID, op.Kind).First(&r).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return Conflict("batch_changed", "批次对应的关系已变化，无法按批撤回")
				}
				if err != nil {
					return err
				}
				if !r.Managed || r.BatchID != id {
					return Conflict("batch_changed", "批次对应的关系已变化，无法按批撤回")
				}
				r.Src, r.Dst = s.ref(src), s.ref(dst)
				if err = tx.Delete(&r).Error; err != nil {
					return err
				}
				if err = auditRelation(tx, actor, r, false); err != nil {
					return err
				}
				added++
				continue
			}
			var n int64
			if err := tx.Model(&Relation{}).Where("src_ci_id = ? AND dst_ci_id = ? AND kind = ?", op.SrcID, op.DstID, op.Kind).Count(&n).Error; err != nil {
				return err
			}
			if n != 0 {
				return Conflict("batch_changed", "批次对应的关系已变化，无法按批撤回")
			}
			if op.Kind == "belongs_to" {
				if err := checkCycle(tx, op.SrcID, op.DstID); err != nil {
					return err
				}
			}
			edge := Relation{SrcID: op.SrcID, DstID: op.DstID, Kind: op.Kind, Managed: true, Scope: op.Scope, BatchID: op.PrevBatch, Src: s.ref(src), Dst: s.ref(dst)}
			if err := tx.Create(&edge).Error; err != nil {
				return err
			}
			if err := auditRelation(tx, actor, edge, true); err != nil {
				return err
			}
			removed++
		}
		now := time.Now().UTC()
		if err := tx.Model(&latest).Updates(map[string]any{"reverted_at": &now, "reverted_by": actor}).Error; err != nil {
			return err
		}
		latest.RevertedAt, latest.RevertedBy = &now, actor
		latest.Added, latest.Removed = added, removed
		out = latest
		return nil
	})
	if err != nil {
		return SyncBatch{}, err
	}
	return out, nil
}
