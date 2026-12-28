package cmdb

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// The control plane supplies the current grants, independently of the last
// import. Only the test knows which restricted row has a binding mismatch.
func TestScopedOwnershipQuality(t *testing.T) {
	s, db := testStore(t)
	ctx := t.Context()
	inv := &Inventory{Source: "test-inventory", Projects: map[uint64]string{1: "alpha", 2: "beta"},
		Environments: map[uint64]Environment{10: {10, 1, "alpha-one"}, 11: {11, 1, "alpha-two"}, 20: {20, 2, "beta-one"}}}
	host := func(id, p, c uint64) Host {
		return Host{ID: id, UUID: fmt.Sprintf("uuid-%d", id), Hostname: fmt.Sprintf("node-%d", id), ProjectID: p, ClusterID: c}
	}
	hosts := []Host{host(11, 1, 10), host(12, 1, 0), host(13, 1, 10), host(14, 1, 10), host(16, 1, 10), host(21, 2, 20)}
	importAll := func() time.Time {
		t.Helper()
		start := time.Now()
		stats, err := s.ImportInventory(ctx, hosts, "sync", inv)
		must(t, err)
		if stats.Skipped != 0 {
			t.Fatal(stats)
		}
		var snap Snapshot
		must(t, db.First(&snap, 1).Error)
		t.Logf("imported %d rows in %s, snapshot age %s", len(hosts), time.Since(start), time.Since(snap.At))
		return snap.At
	}
	at := importAll()
	alpha := Department{Source: inv.Source, ID: "1", Write: true, Clusters: []string{"10", "11"}, Hosts: []HostGrant{
		{"11", "uuid-11", "10"}, {"12", "uuid-12", "0"}, {"13", "uuid-13", "10"},
		{"14", "uuid-14", "11"}, // moved to another environment since import
		{"15", "uuid-15", "0"},  // new, not yet imported
	}}
	beta := Department{Source: inv.Source, ID: "2", Clusters: []string{"20"}, Hosts: []HostGrant{{"21", "uuid-21", "20"}}}
	scoped := WithDepartment(ctx, alpha)
	name := "alpha-app"
	app, err := s.Create(scoped, "operator", Create{Type: "app", Edit: Edit{Name: &name}})
	must(t, err)
	name = "alpha-team"
	owner, err := s.Create(scoped, "operator", Create{Type: "owner", Edit: Edit{Name: &name}})
	must(t, err)
	_, err = s.Link(scoped, "operator", app.ID, owner.ID)
	must(t, err)
	confirm := func(id string) uint {
		t.Helper()
		var c CI
		must(t, db.Where("external_key = ?", "manage:"+id).First(&c).Error)
		for _, parent := range []uint{app.ID, owner.ID} {
			_, err := s.Link(WithDepartment(ctx, alpha), "operator", c.ID, parent)
			must(t, err)
		}
		return c.ID
	}
	moving := confirm("11")
	check := func(d Department, fresh time.Duration, states []string, wantOrphans []string) []AssetContext {
		t.Helper()
		req := ContextRequest{Source: d.Source, Project: d.ID}
		for _, h := range d.Hosts {
			req.Targets = append(req.Targets, Target{h.ID, h.UUID, h.Cluster})
		}
		rows, err := s.Contexts(ctx, req, fresh)
		must(t, err)
		if len(rows) != len(d.Hosts) || len(rows) != len(states) {
			t.Fatal(rows)
		}
		linked := map[string]bool{}
		for i, row := range rows {
			if row.Target != req.Targets[i] || row.State != states[i] || row.Synced == nil || !row.Synced.Equal(at) {
				t.Fatalf("project %s row %d: %+v", d.ID, i, row)
			}
			if row.State == "linked" {
				linked[row.Agent] = true
			} else if row.ProjectName != "" || row.Status != "" || row.Environment != "" ||
				len(row.Applications)+len(row.HostOwners)+len(row.EnvironmentOwners)+len(row.Recent) != 0 {
				t.Fatalf("non-linked record retained a summary: %+v", row)
			}
		}
		if len(linked) == 0 {
			t.Logf("project %s: %v, no fresh ownership denominator", d.ID, states)
			return rows
		}
		page, err := s.List(WithDepartment(ctx, d), Filter{Type: "host", Status: "active"}, 1, 100)
		must(t, err)
		if int(page.Total) != len(linked) || len(page.List) != len(linked) {
			t.Fatalf("scoped active set: %+v", page)
		}
		var orphans []string
		for _, ci := range page.List {
			id, _ := ci.Attributes["manage_host_id"].(string)
			if !linked[id] {
				t.Fatalf("unexpected host %s", id)
			}
			delete(linked, id)
			if len(ci.Parents) == 0 {
				orphans = append(orphans, id)
			}
		}
		slices.Sort(orphans)
		t.Logf("project %s: %v, unassigned %v (%d/%d)", d.ID, states, orphans, len(orphans), page.Total)
		if !slices.Equal(orphans, wantOrphans) {
			t.Fatalf("unassigned %v, want %v", orphans, wantOrphans)
		}
		// Compare the real unassigned filter to the independently enumerated
		// visible edges. An invisible relation must not change this count.
		filtered, err := s.List(WithDepartment(ctx, d), Filter{Unassigned: true}, 1, 100)
		must(t, err)
		var ids []string
		for _, ci := range filtered.List {
			ids = append(ids, fmt.Sprint(ci.Attributes["manage_host_id"]))
		}
		slices.Sort(ids)
		if int(filtered.Total) != len(orphans) || !slices.Equal(ids, orphans) {
			t.Fatalf("unassigned filter %d %v, visible edges imply %v", filtered.Total, ids, orphans)
		}
		return rows
	}
	before := []string{"linked", "linked", "linked", "restricted", "unlinked"}
	rows := check(alpha, time.Hour, before, []string{"12"})
	if len(rows[0].Applications) != 1 || len(rows[0].Applications[0].Owners) != 1 || len(rows[0].HostOwners) != 1 ||
		rows[1].Environment != "" || rows[2].Environment != "alpha-one" {
		t.Fatal(rows)
	}
	check(beta, time.Hour, []string{"linked"}, nil)
	// A rejected inventory must not advance the freshness clock.
	bad := append([]Host(nil), hosts...)
	bad[1].UUID = bad[0].UUID
	if _, err := s.ImportInventory(ctx, bad, "sync", inv); err == nil {
		t.Fatal("duplicate UUID accepted")
	}
	check(alpha, time.Hour, before, []string{"12"})
	// A separate shortened freshness policy exercises expiration on the
	// same frozen inventory. Other reads keep the one-hour policy.
	const period = 10 * time.Millisecond
	time.Sleep(3 * period)
	check(alpha, 2*period, []string{"stale", "stale", "stale", "stale", "stale"}, nil)
	check(beta, 2*period, []string{"stale"}, nil)
	t.Logf("paused import, snapshot age %s exceeds %s", time.Since(at), 2*period)

	// Authorization moves first. The original grant must disappear even
	// before the next inventory, and the destination cannot see the old data.
	startMove := time.Now()
	alpha.Hosts = alpha.Hosts[1:]
	beta.Hosts = append(beta.Hosts, HostGrant{"11", "uuid-11", "20"})
	for _, d := range []Department{alpha, beta} {
		if _, err := s.Detail(WithDepartment(ctx, d), moving); !errors.Is(err, ErrMissing) {
			t.Fatalf("in transit: %v", err)
		}
	}
	check(beta, time.Hour, []string{"linked", "restricted"}, nil)
	hosts[0] = host(11, 2, 20)
	hosts[3] = host(14, 1, 11)
	hosts = append(hosts, host(15, 1, 0))
	at = importAll()
	t.Logf("live grant change to committed import (including intermediate reads): %s", time.Since(startMove))
	check(alpha, time.Hour, []string{"linked", "linked", "linked", "linked"}, []string{"12", "15"})
	confirm("12")
	confirm("15")
	after := check(alpha, time.Hour, []string{"linked", "linked", "linked", "linked"}, nil)
	if after[2].Environment != "alpha-two" || len(after[0].Applications) != 1 || len(after[3].HostOwners) != 1 {
		t.Fatal(after)
	}
	dst := check(beta, time.Hour, []string{"linked", "linked"}, nil)[1]
	if dst.Environment != "beta-one" || len(dst.Applications)+len(dst.HostOwners)+len(dst.EnvironmentOwners) != 0 {
		t.Fatal(dst)
	}
	if _, err = s.Detail(WithDepartment(ctx, alpha), moving); !errors.Is(err, ErrMissing) {
		t.Fatal("old host still visible", err)
	}
	detail, err := s.Detail(WithDepartment(ctx, beta), moving)
	must(t, err)
	if len(detail.Parents) != 1 || detail.Parents[0].Type != "cluster" || detail.Parents[0].Name != "beta-one" {
		t.Fatal(detail.Parents)
	}
	if _, err = s.Contexts(ctx, ContextRequest{Source: "other", Project: "2", Targets: []Target{{"11", "uuid-11", "20"}}}, time.Hour); !errors.Is(err, ErrMissing) {
		t.Fatal("wrong source", err)
	}
}
