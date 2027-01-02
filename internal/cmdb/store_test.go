package cmdb

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"gorm.io/gorm"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func expect(t *testing.T, err error, code string) {
	t.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}
func testStore(t *testing.T) (*Store, *gorm.DB) {
	db, err := Open("sqlite", ":memory:")
	must(t, err)
	pool, _ := db.DB()
	t.Cleanup(func() { pool.Close() })
	s, err := New(db)
	must(t, err)
	return s, db
}
func TestInventory(t *testing.T) { s, db := testStore(t); checkInventory(t, s, db) }
func TestMySQL(t *testing.T) {
	dsn := os.Getenv("ARK_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("needs a fresh test database")
	}
	db, err := Open("mysql", dsn)
	must(t, err)
	pool, _ := db.DB()
	defer pool.Close()
	if db.Migrator().HasTable(&CI{}) {
		t.Fatal("requires an empty test database")
	}
	s, err := New(db)
	must(t, err)
	checkInventory(t, s, db)
	peer, _ := anotherStore(t, "mysql", dsn)
	verifySyncControl(t, s, peer, db)
	checkDynamicFields(t, s, peer)
	checkFreshness(t, s, db)
	checkNodeIdentities(t, s, db)
}
func checkInventory(t *testing.T, s *Store, db *gorm.DB) {
	ctx := t.Context()
	makeCI := func(typ, name string) CI {
		c, err := s.Create(ctx, "user", Create{Type: typ, Edit: Edit{Name: &name}})
		must(t, err)
		return c
	}
	cluster := makeCI("cluster", "c_1")
	app := makeCI("app", "api")
	owner := makeCI("owner", "平台组")
	_, err := s.Create(ctx, "user", Create{Type: "host"})
	expect(t, err, "host_not_manual")
	_, err = s.Create(ctx, "user", Create{Type: "cluster", Edit: Edit{Name: &cluster.Name}})
	expect(t, err, "duplicate")
	_, err = s.Link(ctx, "user", app.ID, cluster.ID)
	must(t, err)
	edge, err := s.Link(ctx, "user", cluster.ID, owner.ID)
	must(t, err)
	_, err = s.Link(ctx, "user", cluster.ID, owner.ID)
	expect(t, err, "duplicate")
	_, err = s.Link(ctx, "user", owner.ID, app.ID)
	expect(t, err, "relation_cycle")
	_, err = s.Link(ctx, "user", owner.ID, owner.ID)
	expect(t, err, "relation_cycle")
	d, err := s.Detail(ctx, cluster.ID)
	must(t, err)
	if len(d.Relations) != 2 || len(d.Changes) != 3 || d.Parents[0].Name != owner.Name {
		t.Fatalf("%+v", d)
	}
	expect(t, s.Unlink(ctx, "user", app.ID, edge.ID), "not_found")
	must(t, s.Unlink(ctx, "user", cluster.ID, edge.ID))
	d, err = s.Detail(ctx, owner.ID)
	must(t, err)
	if len(d.Relations) != 0 || d.Changes[0].Field != "contains" || d.Changes[0].Old == "" {
		t.Fatal(d)
	}
	manual := CI{Name: "managed-elsewhere", TypeID: s.types["host"].ID, Attributes: Attrs{"note": "preserve"}, Status: "active"}
	must(t, db.Create(&manual).Error)
	hosts := []Host{{ID: 10, Hostname: "db-1", IP: "10.1.2.3", CPU: 8, Heartbeat: 100}, {ID: 11, Hostname: manual.Name}}
	stats, err := s.Import(ctx, hosts, "robot")
	must(t, err)
	if stats.Created != 1 || stats.Skipped != 1 {
		t.Fatal(stats)
	}
	list, err := s.List(ctx, Filter{Q: "10.1", Unassigned: true}, 1, 5)
	must(t, err)
	if list.Total != 1 {
		t.Fatal(list)
	}
	host := list.List[0]
	_, err = s.Update(ctx, "user", host.ID, Edit{Name: &host.Name})
	expect(t, err, "discovered_readonly")
	_, err = s.Update(ctx, "user", host.ID, Edit{Attributes: Attrs{"cpu": 42}})
	expect(t, err, "discovered_readonly")
	retired := "retired"
	_, err = s.Update(ctx, "user", host.ID, Edit{Status: &retired, Attributes: Attrs{"note": "keep"}})
	must(t, err)
	_, err = s.Link(ctx, "user", host.ID, cluster.ID)
	must(t, err)
	hosts[0].Heartbeat++
	stats, err = s.Import(ctx, hosts, "robot")
	must(t, err)
	if stats.Unchanged != 1 || stats.Skipped != 1 {
		t.Fatal(stats)
	}
	d, err = s.Detail(ctx, host.ID)
	must(t, err)
	if len(d.Changes) != 4 || d.Attributes["last_heartbeat_at"] != float64(101) {
		t.Fatal(d)
	}
	hosts[0].Hostname = "db-2"
	hosts[0].CPU = 16
	stats, err = s.Import(ctx, hosts, "robot")
	must(t, err)
	d, err = s.Detail(ctx, host.ID)
	must(t, err)
	if stats.Updated != 1 || d.Status != "retired" || d.Attributes["note"] != "keep" || d.Name != "db-2" || len(d.Changes) != 7 || len(d.Relations) != 1 {
		t.Fatal(d)
	}
	d, err = s.Detail(ctx, manual.ID)
	must(t, err)
	if d.Discovered || len(d.Changes) != 0 || d.Attributes["note"] != "preserve" {
		t.Fatal(d)
	}
	list, err = s.List(ctx, Filter{Q: "%"}, 1, 10)
	must(t, err)
	if list.Total != 0 {
		t.Fatal("wildcard matched records")
	}
	_, err = s.Import(ctx, []Host{{ID: 18, Hostname: "rollback"}, {ID: 18, Hostname: "other"}}, "robot")
	if err == nil {
		t.Fatal("duplicate snapshot accepted")
	}
	list, err = s.List(ctx, Filter{Q: "rollback"}, 1, 1)
	must(t, err)
	if list.Total != 0 {
		t.Fatal("partial commit")
	}
	_, err = New(db)
	must(t, err)
}
func TestConcurrentCycle(t *testing.T) {
	s, _ := testStore(t)
	ctx := t.Context()
	var ids []uint
	for i := 0; i < 3; i++ {
		name := fmt.Sprint(i)
		c, e := s.Create(ctx, "u", Create{Type: "app", Edit: Edit{Name: &name}})
		must(t, e)
		ids = append(ids, c.ID)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := range 3 {
		wg.Go(func() { _, e := s.Link(ctx, "u", ids[i], ids[(i+1)%3]); errs <- e })
	}
	wg.Wait()
	close(errs)
	n := 0
	for e := range errs {
		if e != nil {
			expect(t, e, "relation_cycle")
			n++
		}
	}
	if n != 1 {
		t.Fatal(n)
	}
}
func TestIdentity(t *testing.T) {
	s, _ := testStore(t)
	ctx := t.Context()
	h := Host{Hostname: "web", IP: "192.0.2.1"}
	_, err := s.Import(ctx, []Host{h}, "sync")
	must(t, err)
	h.ID = 9
	stats, err := s.Import(ctx, []Host{h, {ID: 10, Hostname: "web", IP: "192.0.2.2"}}, "sync")
	must(t, err)
	if stats.Created != 1 || stats.Updated != 1 {
		t.Fatal(stats)
	}
	stats, err = s.Import(ctx, []Host{h, {ID: 10, Hostname: "web", IP: "192.0.2.2"}}, "sync")
	must(t, err)
	if stats.Unchanged != 2 {
		t.Fatal(stats)
	}
	h.ID = 0
	stats, err = s.Import(ctx, []Host{h}, "sync")
	must(t, err)
	if stats.Unchanged != 1 {
		t.Fatal(stats)
	}
}
