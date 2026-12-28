package cmdb

import (
	"testing"
	"time"
)

// A batch rollback only reverses discovered edges. It must never roll back
// Manage's project boundary or restore a manual confirmation from a past owner.
func TestTransferRevertAndResync(t *testing.T) {
	s, db := testStore(t)
	ctx := t.Context()
	// Simulate an audit clock east of UTC independently of the CI runner.
	// Host bindings use UTC and the SQLite driver preserves both offsets.
	zone := time.FixedZone("test", 8*3600)
	db.NowFunc = func() time.Time { return time.Now().In(zone) }
	h := Host{ID: 5, UUID: "stable", ProjectID: 2, ClusterID: 3, IP: "192.0.2.5", Hostname: "node"}
	inv := &Inventory{Source: "lab", Projects: map[uint64]string{2: "alpha", 8: "beta"}, Environments: map[uint64]Environment{3: {3, 2, "alpha-env"}, 9: {9, 8, "beta-env"}}}
	sync := func() {
		t.Helper()
		_, err := s.ImportInventory(ctx, []Host{h}, "sync", inv)
		must(t, err)
	}
	sync()
	var host CI
	must(t, db.Where("external_key = ?", "manage:5").First(&host).Error)
	name := "alpha-app"
	app, err := s.Create(ctx, "operator", Create{Type: "app", Edit: Edit{Name: &name, Attributes: Attrs{"manage_project_id": "2"}}})
	must(t, err)
	manual, err := s.Link(ctx, "operator", host.ID, app.ID)
	must(t, err)
	alpha := ContextRequest{Source: "lab", Project: "2", Targets: []Target{{"5", "stable", "3"}}}
	beta := ContextRequest{Source: "lab", Project: "8", Targets: []Target{{"5", "stable", "9"}}}
	read := func(q ContextRequest) AssetContext {
		t.Helper()
		out, err := s.Contexts(ctx, q, time.Hour)
		must(t, err)
		if len(out) != 1 {
			t.Fatalf("result count = %d", len(out))
		}
		return out[0]
	}
	if a := read(alpha); a.State != "linked" || len(a.Applications) != 1 || a.Applications[0].Name != name {
		t.Fatalf("missing initial confirmation: %+v", a)
	}
	if a := read(beta); a.State != "restricted" {
		t.Fatal(a)
	}
	original, err := s.Changes(ctx, 1, 100)
	must(t, err)
	if original.Total == 0 {
		t.Fatal("no initial audit trail")
	}
	h.ProjectID, h.ClusterID = 8, 9
	sync()
	batches := func(total int64) uint {
		t.Helper()
		page, err := s.Batches(ctx, 1, 10)
		must(t, err)
		if page.Total != total || len(page.List) == 0 {
			t.Fatalf("batches: %+v", page)
		}
		return page.List[0].ID
	}
	check := func() {
		t.Helper()
		if a := read(alpha); a.State != "restricted" || a.ProjectName != "" || a.Environment != "" || len(a.Applications)+len(a.HostOwners)+len(a.EnvironmentOwners)+len(a.Recent) != 0 {
			t.Fatalf("old identity still visible: %+v", a)
		}
		a := read(beta)
		if a.State != "linked" || a.ProjectName != "beta" || a.Environment != "beta-env" || len(a.Applications)+len(a.HostOwners)+len(a.EnvironmentOwners) != 0 {
			t.Fatalf("unexpected new context: %+v", a)
		}
		for _, event := range a.Recent {
			if event.Summary == "主机建档" {
				t.Fatal("inherited previous project's history")
			}
		}
		var kept Relation
		must(t, db.First(&kept, manual.ID).Error)
		if kept.Managed || kept.SrcID != host.ID || kept.DstID != app.ID || kept.Scope != "" {
			t.Fatalf("manual relation lost or re-confirmed: %+v", kept)
		}
	}
	move := batches(2)
	check()
	sync()
	if batches(2) != move {
		t.Fatal("identical snapshot created a new batch")
	}
	reverted, err := s.RevertBatch(ctx, "operator", move)
	must(t, err)
	if reverted.Added != 1 || reverted.Removed != 1 || reverted.RevertedAt == nil {
		t.Fatal(reverted)
	}
	check()
	_, err = s.RevertBatch(ctx, "operator", move)
	expect(t, err, "batch_latest")
	sync()
	check()
	fresh := batches(3)
	sync()
	if fresh == move || batches(3) != fresh {
		t.Fatal("unexpected repair batch")
	}
	// Returning to the original department also requires fresh confirmation.
	h.ProjectID, h.ClusterID = 2, 3
	sync()
	if a := read(alpha); a.State != "linked" || len(a.Applications) != 0 || len(a.Recent) != 0 {
		t.Fatalf("resurrected prior confirmation: %+v", a)
	}
	if a := read(beta); a.State != "restricted" {
		t.Fatal(a)
	}
	h.AgentVersion = "updated-after-return"
	sync()
	if a := read(alpha); len(a.Recent) != 1 || a.Recent[0].Summary != "Agent 版本更新" {
		t.Fatalf("missing fresh activity: %+v", a.Recent)
	}
	for _, before := range original.List {
		var kept Change
		must(t, db.First(&kept, before.ID).Error)
		if kept != before {
			t.Fatalf("rewritten change %d", before.ID)
		}
	}
}

func TestMixedContextBatch(t *testing.T) {
	s, _ := testStore(t)
	ctx := t.Context()
	inv := &Inventory{Source: "lab", Projects: map[uint64]string{2: "alpha", 8: "beta"}}
	_, err := s.ImportInventory(ctx, []Host{
		{ID: 5, UUID: "stable", ProjectID: 2, Hostname: "node-a", IP: "192.0.2.5"},
		{ID: 6, UUID: "foreign", ProjectID: 8, Hostname: "node-b", IP: "192.0.2.6"},
	}, "sync", inv)
	must(t, err)
	q := ContextRequest{Source: "lab", Project: "2", Targets: []Target{
		{"5", "stable", "0"}, {"6", "foreign", "0"}, {"7", "late", "0"}, {"5", "changed", "0"},
	}}
	for _, age := range []time.Duration{time.Hour, -time.Hour} {
		rows, err := s.Contexts(ctx, q, age)
		must(t, err)
		if len(rows) != len(q.Targets) {
			t.Fatal(rows)
		}
		for i, state := range []string{"linked", "restricted", "unlinked", "restricted"} {
			if age < 0 {
				state = "stale"
			}
			a := rows[i]
			if a.Target != q.Targets[i] || a.State != state || a.Synced == nil {
				t.Fatalf("row %d: %+v", i, a)
			}
			if len(a.Recent) != 0 {
				t.Fatal("batch contains history")
			}
			if state != "linked" && (a.ProjectName != "" || a.Environment != "" || a.Status != "" || len(a.Applications)+len(a.HostOwners)+len(a.EnvironmentOwners) != 0) {
				t.Fatalf("unexpected summary: %+v", a)
			}
		}
	}
	q.Source = "different"
	if _, err = s.Contexts(ctx, q, time.Hour); err == nil {
		t.Fatal("wrong source accepted")
	}
}
