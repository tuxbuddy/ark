package cmdb

import (
	"context"
	"fmt"
	"gorm.io/gorm"
	"os"
	"strings"
	"testing"
)

func TestDepartmentVisibilityAndWrites(t *testing.T) {
	s, db := testStore(t)
	checkDepartment(t, s, db)
}

func TestDepartmentMySQL(t *testing.T) {
	dsn := os.Getenv("ARK_TEST_DEPARTMENT_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires an empty, isolated MySQL database")
	}
	db, err := Open("mysql", dsn)
	must(t, err)
	pool, _ := db.DB()
	defer pool.Close()
	if db.Migrator().HasTable(&CI{}) {
		t.Fatal("requires a new database")
	}
	s, err := New(db)
	must(t, err)
	checkDepartment(t, s, db)
}

func checkDepartment(t *testing.T, s *Store, db *gorm.DB) {
	ctx := t.Context()
	inv := &Inventory{Source: "lab", Projects: map[uint64]string{1: "one", 2: "other"}, Environments: map[uint64]Environment{
		10: {10, 1, "first"}, 20: {20, 2, "hidden-env"}}}
	hosts := []Host{{ID: 11, UUID: "eleven", ProjectID: 1, ClusterID: 10, Hostname: "local"}, {ID: 22, UUID: "twenty-two", ProjectID: 2, ClusterID: 20, Hostname: "hidden-host"}}
	sync := func() { t.Helper(); _, err := s.ImportInventory(ctx, hosts, "sync", inv); must(t, err) }
	sync()
	dept := Department{ID: "1", Source: "lab", Hosts: []HostGrant{{"11", "eleven", "10"}}, Clusters: []string{"10"}}
	member := WithDepartment(ctx, dept)
	dept.Write = true
	admin := WithDepartment(ctx, dept)
	create := func(scope context.Context, name, project string) (CI, error) {
		attrs := Attrs{"description": "test"}
		if project != "" {
			attrs["manage_project_id"] = project
		}
		return s.Create(scope, "tester", Create{Type: "app", Edit: Edit{Name: &name, Attributes: attrs}})
	}
	foreign, err := create(ctx, "hidden-app", "2")
	must(t, err)
	unassigned, err := create(ctx, "hidden-orphan", "")
	must(t, err)
	_, err = create(member, "denied", "1")
	expect(t, err, "forbidden")
	_, err = create(admin, "denied", "2")
	expect(t, err, "forbidden")
	app, err := create(admin, "ours", "")
	must(t, err)
	if app.Attributes["manage_project_id"] != "1" {
		t.Fatal("owner not supplied")
	}
	_, err = s.Update(member, "tester", app.ID, Edit{})
	expect(t, err, "forbidden")
	_, err = s.Update(admin, "tester", app.ID, Edit{Attributes: Attrs{"manage_project_id": "2"}})
	expect(t, err, "forbidden")
	app, err = s.Update(admin, "tester", app.ID, Edit{Attributes: Attrs{"description": "updated"}})
	must(t, err)
	if app.Attributes["manage_project_id"] != "1" {
		t.Fatal("owner lost on edit")
	}
	list, err := s.List(member, Filter{}, 1, 50)
	must(t, err)
	if list.Total != 3 || len(list.List) != 3 {
		t.Fatalf("list %#v", list)
	}
	var host CI
	for _, c := range list.List {
		if c.Type == "host" {
			host = c
		}
		if strings.Contains(c.Name, "hidden") {
			t.Fatal(c.Name)
		}
	}
	if host.ID == 0 || len(host.Parents) != 1 {
		t.Fatal(host)
	}
	types, err := s.Types(member)
	must(t, err)
	if types[0].Count != 1 || types[1].Count != 1 || types[2].Count != 1 || types[3].Count != 0 {
		t.Fatal(types)
	}
	for _, c := range []CI{foreign, unassigned} {
		_, err = s.Detail(member, c.ID)
		expect(t, err, "not_found")
		_, err = s.Update(admin, "tester", c.ID, Edit{})
		expect(t, err, "not_found")
		_, err = s.Link(admin, "tester", c.ID, app.ID)
		expect(t, err, "not_found")
		_, err = s.Link(admin, "tester", app.ID, c.ID)
		expect(t, err, "not_found")
	}
	legacy, err := s.Link(ctx, "tester", app.ID, foreign.ID)
	must(t, err)
	// Even an erroneously stamped edge must not disclose its far endpoint.
	must(t, db.Model(&legacy).Update("scope", "1").Error)
	must(t, db.Create(&Change{CIID: app.ID, CIName: app.Name, Old: "hidden history"}).Error)
	expect(t, s.Unlink(admin, "tester", app.ID, legacy.ID), "not_found")
	edge, err := s.Link(admin, "tester", host.ID, app.ID)
	must(t, err)
	expect(t, s.Unlink(member, "tester", host.ID, edge.ID), "forbidden")
	d, err := s.Detail(member, app.ID)
	must(t, err)
	if len(d.Relations) != 1 || d.Relations[0].SrcID != host.ID || len(d.Parents) != 0 {
		t.Fatal(d.Relations)
	}
	page, err := s.Changes(member, 1, 100)
	must(t, err)
	if page.Total == 0 {
		t.Fatal("missing scoped changes")
	}
	for _, c := range append(page.List, d.Changes...) {
		if strings.Contains(c.Old+c.New+c.CIName, "hidden") {
			t.Fatal(c)
		}
	}
	hits, err := s.List(member, Filter{Q: "hidden"}, 1, 10)
	must(t, err)
	if hits.Total != 0 {
		t.Fatal("search leak")
	}
	must(t, s.Unlink(admin, "tester", host.ID, edge.ID))
	_, err = s.RevertBatch(admin, "tester", 1)
	expect(t, err, "forbidden")
	_, err = s.Batches(member, 1, 10)
	expect(t, err, "forbidden")
	_, err = s.Import(admin, hosts, "tester")
	expect(t, err, "forbidden")
	// Even before the next sync, losing the live identity removes the host
	// from counts, details, lists, graph edges and related history.
	for _, grants := range [][]HostGrant{nil, {{"11", "wrong", "10"}}, {{"11", "eleven", "20"}}, {{"33", "eleven", "10"}}} {
		dept.Hosts = grants
		stale := WithDepartment(ctx, dept)
		_, err = s.Detail(stale, host.ID)
		expect(t, err, "not_found")
		a, err := s.List(stale, Filter{}, 1, 10)
		must(t, err)
		if a.Total != 2 {
			t.Fatal(a)
		}
		p, err := s.Changes(stale, 1, 50)
		must(t, err)
		for _, v := range p.List {
			if v.CIID == host.ID || v.PeerID == host.ID {
				t.Fatal(v)
			}
		}
	}
	dept.Hosts = []HostGrant{{"11", "eleven", "10"}}
	// Keep the placeholder count bounded for large departments, including
	// nested relation and unassigned queries.
	for i := 100; i < 12100; i++ {
		dept.Hosts = append(dept.Hosts, HostGrant{fmt.Sprint(i), "extra", "10"})
	}
	dept.Clusters = nil
	pool, err := s.List(WithDepartment(ctx, dept), Filter{Unassigned: true}, 1, 10)
	must(t, err)
	if pool.Total != 1 || len(pool.List[0].Parents) != 0 {
		t.Fatal(pool)
	}
	_, err = s.Update(admin, "tester", host.ID, Edit{Attributes: Attrs{"note": "private original team"}})
	must(t, err)
	hosts[0].ProjectID, hosts[0].ClusterID = 2, 20
	sync()
	other := WithDepartment(ctx, Department{ID: "2", Source: "lab", Hosts: []HostGrant{{"11", "eleven", "20"}}, Clusters: []string{"20"}})
	moved, err := s.Detail(other, host.ID)
	must(t, err)
	if moved.Attributes["note"] != nil || len(moved.Relations) != 1 {
		t.Fatal(moved)
	}
	for _, event := range moved.Changes {
		if strings.Contains(event.Old+event.New, "private") || event.Field == "attributes.manage_project_id" {
			t.Fatal(event)
		}
	}
	_, err = s.Detail(member, host.ID)
	expect(t, err, "not_found")
}
