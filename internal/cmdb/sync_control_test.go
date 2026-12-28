package cmdb

import (
	"gorm.io/gorm"
	"path/filepath"
	"testing"
	"time"
)

func anotherStore(t *testing.T, driver, dsn string) (*Store, *gorm.DB) {
	t.Helper()
	db, err := Open(driver, dsn)
	must(t, err)
	pool, err := db.DB()
	must(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	s, err := New(db)
	must(t, err)
	return s, db
}

func TestSharedSyncControl(t *testing.T) {
	dsn := "file:" + filepath.Join(t.TempDir(), "inventory.db") + "?_pragma=busy_timeout(5000)"
	a, db := anotherStore(t, "sqlite", dsn)
	b, _ := anotherStore(t, "sqlite", dsn)
	verifySyncControl(t, a, b, db)
}

func verifySyncControl(t *testing.T, a, b *Store, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	must(t, a.Ready(ctx))
	type result struct {
		lease *SyncLease
		err   error
	}
	const attempts = 12
	results := make(chan result, attempts)
	start := make(chan struct{})
	for i := range attempts {
		go func(s *Store) {
			<-start
			l, e := s.ClaimSync(ctx, time.Minute)
			results <- result{l, e}
		}([]*Store{a, b}[i%2])
	}
	close(start)
	var old *SyncLease
	for range attempts {
		r := <-results
		must(t, r.err)
		if r.lease != nil {
			if old != nil {
				t.Fatal("multiple owners")
			}
			old = r.lease
		}
	}
	if old == nil {
		t.Fatal("no owner")
	}
	for _, s := range []*Store{a, b} {
		st, e := s.SyncResult(ctx)
		must(t, e)
		if !st.Running {
			t.Fatal("active sync missing")
		}
		manual, e := s.ClaimSync(ctx, 0)
		must(t, e)
		if manual != nil {
			t.Fatal("parallel manual sync")
		}
	}
	// Simulate a worker disappearing; its in-flight result must not commit
	// after the other worker has taken over.
	must(t, db.Model(&syncControl{}).Where("id = ?", 1).Update("lease_until", 1).Error)
	takeover, e := b.ClaimSync(ctx, time.Minute)
	must(t, e)
	if takeover == nil {
		t.Fatal("no takeover")
	}
	hosts := []Host{{ID: 922337, Hostname: "stale-attempt", IP: "192.0.2.10"}}
	if _, err := old.Import(ctx, hosts, "first", nil); err == nil {
		t.Fatal("stale import succeeded")
	}
	if old.Fail(ctx) == nil {
		t.Fatal("stale owner released another lease")
	}
	var count int64
	must(t, db.Model(&CI{}).Where("name = ?", "stale-attempt").Count(&count).Error)
	if count != 0 {
		t.Fatal("stale inventory visible")
	}
	hosts[0].Hostname = "current-attempt"
	stats, e := takeover.Import(ctx, hosts, "second", nil)
	must(t, e)
	st, e := a.SyncResult(ctx)
	must(t, e)
	if st.Running || st.Failed || st.FinishedAt == nil || st.Stats != stats || stats.Created != 1 {
		t.Fatal("result not shared", st)
	}
	if _, e := takeover.Import(ctx, hosts, "second", nil); e == nil {
		t.Fatal("accepted the same completion twice")
	}
	next, e := a.ClaimSync(ctx, time.Minute)
	must(t, e)
	if next != nil {
		t.Fatal("scheduled twice within interval")
	}
	manual, e := a.ClaimSync(ctx, 0)
	must(t, e)
	if manual == nil {
		t.Fatal("manual request should bypass the schedule")
	}
	must(t, manual.Fail(ctx))
	st, e = b.SyncResult(ctx)
	must(t, e)
	if st.Running || !st.Failed || st.Stats != (Stats{}) {
		t.Fatal("failure missing on peer")
	}
}
