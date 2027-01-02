package cmdb

import (
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestCollectionFreshness(t *testing.T) {
	s, db := testStore(t)
	checkFreshness(t, s, db)
}

// Exercise the same filters against SQLite and a real MySQL test schema.
func checkFreshness(t *testing.T, s *Store, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	late := now.Add(-15 * time.Minute).In(time.FixedZone("East", 8*3600))
	recent := now.Add(-5 * time.Minute).In(time.FixedZone("West", -7*3600))
	attrs := Attrs{"manage_project_id": "401", "manage_source": "age", "manage_host_id": "41", "manage_resource_id": "host-id", "manage_cluster_id": "0"}
	host := s.typeID("host")
	rows := []CI{
		{Name: "age-late", TypeID: host, Attributes: attrs, Discovered: true, LastSeen: &late, Status: "active"},
		{Name: "age-unknown", TypeID: host, Attributes: attrs, Discovered: true, Status: "retired"},
		{Name: "age-recent", TypeID: host, Attributes: attrs, Discovered: true, LastSeen: &recent, Status: "active"},
		{Name: "age-manual", TypeID: s.typeID("app"), Attributes: Attrs{"manage_project_id": "401"}, Status: "active"},
		{Name: "age-hidden", TypeID: host, Attributes: Attrs{"manage_project_id": "402"}, Discovered: true, Status: "active"},
	}
	must(t, db.Create(&rows).Error)
	member := WithDepartment(ctx, Department{ID: "401", Source: "age", Hosts: []HostGrant{{"41", "host-id", "0"}}})
	check := func(f Filter, expected int64) Page[CI] {
		t.Helper()
		p, err := s.List(member, f, 1, 20)
		must(t, err)
		if p.Total != expected || int64(len(p.List)) != expected {
			t.Fatalf("filter %+v: got %d, want %d", f, p.Total, expected)
		}
		for _, c := range p.List {
			if c.ID == rows[4].ID || (f.Freshness != "" && c.Freshness != f.Freshness) {
				t.Fatalf("unexpected result %s (%s) for %+v", c.Name, c.Freshness, f)
			}
			d, err := s.DetailSince(member, c.ID, f.MaxAge)
			must(t, err)
			if d.Freshness != c.Freshness || d.Status != c.Status {
				t.Fatal("inconsistent detail", c, d)
			}
		}
		return p
	}
	check(Filter{}, 4)
	check(Filter{Freshness: "fresh"}, 1)
	check(Filter{Freshness: "manual"}, 1)
	check(Filter{Freshness: "stale", Type: "host", Status: "active", Unassigned: true, Q: "age-la"}, 1)
	check(Filter{Freshness: "stale", Status: "retired"}, 1)
	check(Filter{Freshness: "stale", Q: "age-hidden"}, 0)
	for _, tc := range []struct {
		age  time.Duration
		want int64
	}{{0, 2}, {time.Hour, 1}, {time.Minute, 3}} {
		f := Filter{Freshness: "stale", MaxAge: tc.age}
		full := check(f, tc.want)
		quality, err := s.QualitySince(member, tc.age)
		must(t, err)
		if quality.Stale != full.Total || quality.TotalCIs != 4 {
			t.Fatal("quality and inventory disagree", quality, full)
		}
		for i, want := range full.List {
			p, err := s.List(member, f, i+1, 1)
			must(t, err)
			if p.Total != full.Total || len(p.List) != 1 || p.List[0].ID != want.ID {
				t.Fatal("incorrect page", p)
			}
		}
	}
	_, err := s.DetailSince(member, rows[4].ID, time.Minute)
	expect(t, err, "not_found")
	_, err = s.List(ctx, Filter{Freshness: "bad"}, 1, 10)
	expect(t, err, "invalid_request")
	// The exact cutoff is still recent. Compare the dialect's selection and
	// the in-memory classification using the same instant.
	boundary := late.UTC()
	for _, tc := range []struct {
		cutoff time.Time
		state  string
	}{{boundary, "fresh"}, {boundary.Add(time.Millisecond), "stale"}} {
		q, err := filterFreshness(db.Model(&CI{}).Where("id = ?", rows[0].ID), tc.state, tc.cutoff)
		must(t, err)
		var count int64
		must(t, q.Count(&count).Error)
		if count != 1 || rows[0].freshnessAt(tc.cutoff) != tc.state {
			t.Fatalf("cutoff %s, expected %s", tc.cutoff, tc.state)
		}
	}
}
