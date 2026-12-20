package cmdb

import (
	"testing"
	"time"
)

func TestManagedInventory(t *testing.T) {
	s, db := testStore(t)
	ctx := t.Context()
	h := Host{ID: 5, UUID: "stable", ProjectID: 2, ClusterID: 3, IP: "192.0.2.1", Hostname: "node"}
	hosts := []Host{h}
	inv := &Inventory{Source: "prod", Projects: map[uint64]string{2: "engineering", 8: "other"}, Environments: map[uint64]Environment{3: {3, 2, "prod"}, 4: {4, 2, "preprod"}, 9: {9, 8, "other"}}}
	_, err := s.Import(ctx, hosts, "initial")
	must(t, err)
	var old CI
	must(t, db.First(&old).Error)
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	if err == nil {
		t.Fatal("legacy binding without review")
	}
	inv.Approved = map[string]string{"5": "stable"}
	sync := func() { t.Helper(); _, e := s.ImportInventory(ctx, hosts, "sync", inv); must(t, e) }
	sync()
	req := ContextRequest{Source: "prod", Project: "2", Targets: []Target{{"5", "stable", "3"}}}
	read := func() AssetContext { t.Helper(); out, e := s.Contexts(ctx, req, time.Hour); must(t, e); return out[0] }
	a := read()
	if a.State != "linked" || a.Environment != "prod" || a.ProjectName != "engineering" || len(a.Recent) == 0 {
		t.Fatalf("invalid context %+v", a)
	}
	original, err := s.Detail(ctx, old.ID)
	must(t, err)
	if len(original.Relations) != 1 || !original.Relations[0].Managed {
		t.Fatal(original.Relations)
	}
	expect(t, s.Unlink(ctx, "person", old.ID, original.Relations[0].ID), "managed_relation")
	count := func() int64 { var n int64; must(t, db.Model(&Change{}).Count(&n).Error); return n }
	n := count()
	sync()
	if count() != n {
		t.Fatal("sync churn")
	}
	create := func(typ, name, project string) CI {
		t.Helper()
		c, e := s.Create(ctx, "person", Create{Type: typ, Edit: Edit{Name: &name, Attributes: Attrs{"manage_project_id": project, "contact": "private"}}})
		must(t, e)
		return c
	}
	app := create("app", "api", "2")
	owner := create("owner", "team", "2")
	other := create("owner", "private", "8")
	for _, pair := range [][2]uint{{old.ID, app.ID}, {old.ID, other.ID}, {app.ID, owner.ID}, {original.Relations[0].DstID, owner.ID}} {
		_, e := s.Link(ctx, "a", pair[0], pair[1])
		must(t, e)
	}
	a = read()
	if len(a.HostOwners) != 0 || len(a.Applications) != 1 || len(a.Applications[0].Owners) != 1 || len(a.EnvironmentOwners) != 1 {
		t.Fatal(a)
	}
	hosts[0].ClusterID = 4
	sync()
	if read().State != "restricted" {
		t.Fatal("old environment still visible")
	}
	req.Targets[0].Cluster = "4"
	a = read()
	if a.Environment != "preprod" || len(a.Applications) != 1 || len(a.EnvironmentOwners) != 0 {
		t.Fatal(a)
	}
	hosts[0].ProjectID = 8
	hosts[0].ClusterID = 9
	sync()
	if read().State != "restricted" {
		t.Fatal("foreign project accepted")
	}
	req.Project = "8"
	req.Targets[0].Cluster = "9"
	a = read()
	if len(a.Applications) > 0 || len(a.HostOwners) > 0 {
		t.Fatal("previous links disclosed", a)
	}
	hosts[0].UUID = "new-uuid"
	if _, err = s.ImportInventory(ctx, hosts, "sync", inv); err == nil {
		t.Fatal("identity reuse")
	}
	if read().State != "linked" {
		t.Fatal("failed sync mutated snapshot")
	}
	stale, err := s.Contexts(ctx, req, -time.Hour)
	must(t, err)
	if stale[0].State != "stale" || stale[0].Environment != "" {
		t.Fatal(stale)
	}
	hosts = nil
	sync()
	if read().State != "unlinked" {
		t.Fatal("missing machine not flagged")
	}
	if _, err = s.Detail(ctx, old.ID); err != nil {
		t.Fatal("missing host removed")
	}
}
