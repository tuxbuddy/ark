package cmdb

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// Ark manages one inventory per database. Keep the scheduler, the running
// attempt and the result in one row shared by all replicas.
type syncControl struct {
	ID         uint `gorm:"primaryKey;autoIncrement:false"`
	Attempt    uint64
	LeaseUntil int64
	NextRun    int64
	Stats      `gorm:"embedded"`
	Failed     bool
	FinishedAt *time.Time
}

func (syncControl) TableName() string { return "sync_control" }

// Use the database clock for both deadlines and comparisons. A clock offset
// between nodes must not allow a second worker to claim an active attempt.
func clockMS(db *gorm.DB) string {
	if db.Dialector.Name() == "mysql" {
		return "CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(3)) * 1000 AS SIGNED)"
	}
	return "CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)"
}

func (s *Store) Ready(ctx context.Context) error {
	var row syncControl
	return s.db.WithContext(ctx).Select("id").First(&row, 1).Error
}

type SyncResult struct {
	Stats           `gorm:"embedded"`
	Running, Failed bool
	FinishedAt      *time.Time
}

func (s *Store) SyncResult(ctx context.Context) (SyncResult, error) {
	var result SyncResult
	err := s.db.WithContext(ctx).Model(&syncControl{}).
		Select("*, lease_until > "+clockMS(s.db)+" AS running").Where("id = ?", 1).Take(&result).Error
	return result, err
}

type SyncLease struct {
	store   *Store
	attempt uint64
	period  time.Duration
}

const SyncTimeout = 2 * time.Minute

// A zero period denotes a manual request. Acquire in a short transaction;
// fetching from Manage must never hold a connection or lock an inventory row.
func (s *Store) ClaimSync(ctx context.Context, period time.Duration) (*SyncLease, error) {
	if department(ctx) != nil {
		return nil, ErrForbidden
	}
	clock := clockMS(s.db)
	var lease *SyncLease
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&syncControl{}).Where("id = ? AND lease_until <= "+clock, 1)
		if period > 0 {
			q = q.Where("next_run <= " + clock)
		}
		r := q.Updates(map[string]any{
			"attempt":     gorm.Expr("attempt + 1"),
			"lease_until": gorm.Expr(clock+" + ?", (SyncTimeout + 15*time.Second).Milliseconds()),
		})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected == 0 {
			return nil
		}
		var row syncControl
		if err := tx.Select("attempt").First(&row, 1).Error; err != nil {
			return err
		}
		lease = &SyncLease{store: s, attempt: row.Attempt, period: period}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return lease, nil
}

// Finish a successful attempt inside the inventory transaction. A worker that
// outlives its lease must roll back even if it fetched a complete snapshot.
func (l *SyncLease) finish(tx *gorm.DB, stats Stats, failed bool) error {
	clock := clockMS(tx)
	values := map[string]any{
		"lease_until": 0, "failed": failed, "finished_at": time.Now().UTC(),
		"created": stats.Created, "updated": stats.Updated, "unchanged": stats.Unchanged, "skipped": stats.Skipped,
	}
	if l.period > 0 {
		values["next_run"] = gorm.Expr(clock+" + ?", l.period.Milliseconds())
	}
	r := tx.Model(&syncControl{}).Where("id = ? AND attempt = ? AND lease_until > "+clock, 1, l.attempt).Updates(values)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return errors.New("sync lease lost")
	}
	return nil
}

func (l *SyncLease) Fail(ctx context.Context) error {
	return l.finish(l.store.db.WithContext(ctx), Stats{}, true)
}

func (l *SyncLease) Import(ctx context.Context, hosts []Host, actor string, inv *Inventory) (Stats, error) {
	return l.store.importInventory(ctx, hosts, actor, inv, l)
}
