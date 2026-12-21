package cmdb

import "testing"

func TestSyncBatchRevert(t *testing.T) {
	s, db := testStore(t)
	ctx := t.Context()
	h := Host{ID: 5, UUID: "stable", ProjectID: 2, ClusterID: 3, IP: "192.0.2.1", Hostname: "node"}
	hosts := []Host{h}
	inv := &Inventory{Source: "prod", Projects: map[uint64]string{2: "engineering"}, Environments: map[uint64]Environment{3: {3, 2, "prod"}, 4: {4, 2, "preprod"}}, Approved: map[string]string{"5": "stable"}}
	_, err := s.Import(ctx, hosts, "initial")
	must(t, err)
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	batches, err := s.Batches(ctx, 1, 10)
	must(t, err)
	if batches.Total != 1 || batches.List[0].Added != 1 || batches.List[0].Removed != 0 || batches.List[0].RevertedAt != nil {
		t.Fatalf("batches after bind = %+v", batches)
	}
	firstID := batches.List[0].ID
	// Unchanged sync does not create a new batch.
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	batches, err = s.Batches(ctx, 1, 10)
	must(t, err)
	if batches.Total != 1 {
		t.Fatalf("unchanged sync created batch: %+v", batches)
	}
	// A manual relation must survive batch reverts.
	var host CI
	must(t, db.Where("external_key = ?", "manage:5").First(&host).Error)
	appName := "api"
	app, err := s.Create(ctx, "user", Create{Type: "app", Edit: Edit{Name: &appName, Attributes: Attrs{"manage_project_id": "2"}}})
	must(t, err)
	_, err = s.Link(ctx, "user", host.ID, app.ID)
	must(t, err)
	// Moving environment records one added and one removed relation.
	hosts[0].ClusterID = 4
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	batches, err = s.Batches(ctx, 1, 10)
	must(t, err)
	if batches.Total != 2 || batches.List[0].Added != 1 || batches.List[0].Removed != 1 {
		t.Fatalf("batches after move = %+v", batches)
	}
	secondID := batches.List[0].ID
	// Only the newest unreverted batch can be reverted.
	_, err = s.RevertBatch(ctx, "user", firstID)
	expect(t, err, "batch_latest")
	// Reverting the move restores env3, removes env4, keeps the manual relation.
	reverted, err := s.RevertBatch(ctx, "user", secondID)
	must(t, err)
	if reverted.RevertedAt == nil || reverted.RevertedBy != "user" || reverted.Added != 1 || reverted.Removed != 1 {
		t.Fatalf("reverted = %+v", reverted)
	}
	detail, err := s.Detail(ctx, host.ID)
	must(t, err)
	var env3, env4 CI
	must(t, db.Where("external_key = ?", "environment:prod:2:3").First(&env3).Error)
	must(t, db.Where("external_key = ?", "environment:prod:2:4").First(&env4).Error)
	managed := map[uint]Relation{}
	manualFound := false
	for _, r := range detail.Relations {
		if r.Managed {
			managed[r.DstID] = r
		} else if r.DstID == app.ID {
			manualFound = true
		}
	}
	if len(managed) != 1 || managed[env3.ID].ID == 0 || managed[env4.ID].ID != 0 {
		t.Fatalf("managed relations after revert = %+v", detail.Relations)
	}
	if managed[env3.ID].BatchID != firstID {
		t.Fatalf("restored relation batch = %d, want %d", managed[env3.ID].BatchID, firstID)
	}
	if !manualFound {
		t.Fatal("manual relation lost on revert")
	}
	changesBefore, err := s.Changes(ctx, 1, 100)
	must(t, err)
	// Reverting the same batch again is rejected; the earlier batch is now newest.
	_, err = s.RevertBatch(ctx, "user", secondID)
	expect(t, err, "batch_latest")
	_, err = s.RevertBatch(ctx, "user", firstID)
	must(t, err)
	detail, err = s.Detail(ctx, host.ID)
	must(t, err)
	for _, r := range detail.Relations {
		if r.Managed {
			t.Fatalf("managed relation left after revert: %+v", r)
		}
		if r.DstID == app.ID && (r.Managed || r.ID == 0) {
			t.Fatalf("manual relation changed: %+v", r)
		}
	}
	// History grows (revert itself is audited) and is never truncated.
	changesAfter, err := s.Changes(ctx, 1, 100)
	must(t, err)
	if changesAfter.Total <= changesBefore.Total {
		t.Fatalf("revert was not audited: %d -> %d", changesBefore.Total, changesAfter.Total)
	}
	// A fresh sync re-derives the current environment as a new batch.
	_, err = s.ImportInventory(ctx, hosts, "sync", inv)
	must(t, err)
	batches, err = s.Batches(ctx, 1, 10)
	must(t, err)
	if batches.Total != 3 || batches.List[0].Added != 1 || batches.List[0].Removed != 0 {
		t.Fatalf("batches after re-sync = %+v", batches)
	}
}

func TestRevertWithoutBatch(t *testing.T) {
	s, _ := testStore(t)
	_, err := s.RevertBatch(t.Context(), "user", 1)
	expect(t, err, "batch_none")
}
