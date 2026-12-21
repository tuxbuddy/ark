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

func TestEnvironmentRename(t *testing.T) {
	s, db := testStore(t)
	ctx := t.Context()
	h := Host{ID: 5, UUID: "stable", ProjectID: 2, ClusterID: 3, IP: "192.0.2.1", Hostname: "node"}
	hosts := []Host{h}
	inv := &Inventory{Source: "prod", Projects: map[uint64]string{2: "engineering"}, Environments: map[uint64]Environment{3: {3, 2, "prod"}}, Approved: map[string]string{"5": "stable"}}
	_, err := s.Import(ctx, hosts, "initial")
	must(t, err)
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	var cluster CI
	must(t, db.Where("external_key = ?", "environment:prod:2:3").First(&cluster).Error)
	_, err = s.Update(ctx, "user", cluster.ID, Edit{Attributes: Attrs{"note": "keep"}})
	must(t, err)
	inv.Environments[3] = Environment{ID: 3, ProjectID: 2, Name: "production"}
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	var renamed CI
	must(t, db.First(&renamed, cluster.ID).Error)
	if renamed.Name != "production" || renamed.Attributes["manage_cluster_name"] != "production" || renamed.Attributes["note"] != "keep" || renamed.ExternalKey == nil || *renamed.ExternalKey != "environment:prod:2:3" {
		t.Fatalf("rename lost identity: %+v", renamed)
	}
	req := ContextRequest{Source: "prod", Project: "2", Targets: []Target{{"5", "stable", "3"}}}
	out, err := s.Contexts(ctx, req, time.Hour)
	must(t, err)
	if out[0].State != "linked" || out[0].Environment != "production" {
		t.Fatalf("context not renamed: %+v", out[0])
	}
	detail, err := s.Detail(ctx, cluster.ID)
	must(t, err)
	audited := false
	for _, c := range detail.Changes {
		if c.Field == "name" && c.Old == "prod" && c.New == "production" && c.Source == "sync" {
			audited = true
		}
	}
	if !audited {
		t.Fatalf("rename not audited: %+v", detail.Changes)
	}
	// 同名手工集群保留，采集的环境改加后缀名；改名回到无冲突名称时恢复。
	other := "staging"
	manual, err := s.Create(ctx, "user", Create{Type: "cluster", Edit: Edit{Name: &other}})
	must(t, err)
	inv.Environments[3] = Environment{ID: 3, ProjectID: 2, Name: "staging"}
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	must(t, db.First(&renamed, cluster.ID).Error)
	if renamed.Name != "staging [Manage 2/3]" {
		t.Fatalf("conflict name = %q", renamed.Name)
	}
	var manualCluster CI
	must(t, db.First(&manualCluster, manual.ID).Error)
	if manualCluster.Name != "staging" {
		t.Fatalf("manual cluster changed: %+v", manualCluster)
	}
	inv.Environments[3] = Environment{ID: 3, ProjectID: 2, Name: "edge"}
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	must(t, db.First(&renamed, cluster.ID).Error)
	if renamed.Name != "edge" || renamed.ID != cluster.ID {
		t.Fatalf("rename after conflict = %+v", renamed)
	}
}

func TestManualAndSyncRelations(t *testing.T) {
	s, db := testStore(t)
	ctx := t.Context()
	h := Host{ID: 5, UUID: "stable", ProjectID: 2, IP: "192.0.2.1", Hostname: "node"}
	hosts := []Host{h}
	inv := &Inventory{Source: "prod", Projects: map[uint64]string{2: "engineering"}, Environments: map[uint64]Environment{3: {3, 2, "prod"}, 4: {4, 2, "preprod"}}, Approved: map[string]string{"5": "stable"}}
	_, err := s.Import(ctx, hosts, "initial")
	must(t, err)
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	var host CI
	must(t, db.Where("external_key = ?", "manage:5").First(&host).Error)
	var env3, env4 CI
	must(t, db.Where("external_key = ?", "environment:prod:2:3").First(&env3).Error)
	must(t, db.Where("external_key = ?", "environment:prod:2:4").First(&env4).Error)
	// 人工归属先建立；同步到同一环境时保留人工关系且不重复生成。
	manual, err := s.Link(ctx, "user", host.ID, env3.ID)
	must(t, err)
	if manual.Managed || manual.Scope != "2" {
		t.Fatalf("manual relation = %+v", manual)
	}
	hosts[0].ClusterID = 3
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	detail, err := s.Detail(ctx, host.ID)
	must(t, err)
	if len(detail.Relations) != 1 || detail.Relations[0].ID != manual.ID || detail.Relations[0].Managed {
		t.Fatalf("manual relation replaced: %+v", detail.Relations)
	}
	// 切换环境只替换同步生成的关系，人工关系保持原样。
	hosts[0].ClusterID = 4
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	detail, err = s.Detail(ctx, host.ID)
	must(t, err)
	var managedID uint
	for _, r := range detail.Relations {
		if r.ID == manual.ID {
			if r.Managed || r.DstID != env3.ID {
				t.Fatalf("manual relation changed: %+v", r)
			}
			continue
		}
		if r.DstID == env4.ID && r.Managed {
			managedID = r.ID
		}
	}
	if len(detail.Relations) != 2 || managedID == 0 {
		t.Fatalf("relations after move = %+v", detail.Relations)
	}
	// 人工关系可解除，同步生成的归属不可在 Ark 手工解除。
	must(t, s.Unlink(ctx, "user", host.ID, manual.ID))
	expect(t, s.Unlink(ctx, "user", host.ID, managedID), "managed_relation")
	out, err := s.Contexts(ctx, ContextRequest{Source: "prod", Project: "2", Targets: []Target{{"5", "stable", "4"}}}, time.Hour)
	must(t, err)
	if out[0].State != "linked" || out[0].Environment != "preprod" {
		t.Fatalf("context = %+v", out[0])
	}
}
