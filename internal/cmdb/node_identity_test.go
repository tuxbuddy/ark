package cmdb

import (
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestNodeIdentities(t *testing.T) {
	s, db := testStore(t)
	checkNodeIdentities(t, s, db)
}

// Check SQL filtering and the Go classifier against each other on both
// supported databases, including malformed historical metadata.
func checkNodeIdentities(t *testing.T, s *Store, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	must(t, s.ensureKubernetesModels(ctx))
	scope := Department{ID: "501", Source: "identity", Hosts: []HostGrant{{"88", "Host-A", "0"}}}
	member := WithDepartment(ctx, scope)
	node := s.typeID("k8s_node")
	now := time.Now().UTC()
	old := now.Add(-time.Hour)
	attrs := func(uid any) Attrs {
		return Attrs{"manage_project_id": "501", "manage_source": "identity", "manage_host_id": "88", "manage_resource_id": "Host-A", "manage_cluster_id": "0", "manage_k8s_uid": uid}
	}
	const bridge = "k8snode-Host-A"
	var rows []CI
	for i, uid := range []any{bridge, "uid-observed", bridge, "k8snode-host-a", "k8snode-", "", nil, 42, "  ", "k8snode-unrelated", "missing"} {
		rows = append(rows, CI{Name: fmt.Sprintf("identity-%02d", i), TypeID: node, Attributes: attrs(uid), Discovered: true, LastSeen: &now, Status: "active"})
	}
	delete(rows[len(rows)-1].Attributes, "manage_k8s_uid")
	rows[2].LastSeen = &old
	rows[2].Status = "retired"
	hidden := attrs(bridge)
	hidden["manage_project_id"] = "502"
	other := attrs(bridge)
	other["manage_host_id"] = "89"
	rows = append(rows,
		CI{Name: "identity-hidden", TypeID: node, Attributes: hidden, Discovered: true, Status: "active"},
		CI{Name: "identity-other", TypeID: node, Attributes: other, Discovered: true, Status: "active"},
		CI{Name: "identity-manual", TypeID: node, Attributes: attrs(bridge), Status: "active"},
		CI{Name: "identity-pod", TypeID: s.typeID("k8s_pod"), Attributes: attrs(bridge), Discovered: true, Status: "active"},
	)
	must(t, db.Create(&rows).Error)
	quality, err := s.QualitySince(member, 0)
	must(t, err)
	if quality.TotalCIs != 13 || len(quality.NodeIdentities) != 3 {
		t.Fatal(quality)
	}
	for kind, expected := range map[string]int64{nodeUID: 1, nodeHostRef: 2, nodeUnknown: 8} {
		filter := Filter{NodeIdentity: kind}
		all, err := s.List(member, filter, 1, 30)
		must(t, err)
		if quality.NodeIdentities[kind] != expected || all.Total != expected || int64(len(all.List)) != expected {
			t.Fatalf("%s: total %d, quality %d, want %d", kind, all.Total, quality.NodeIdentities[kind], expected)
		}
		for i, c := range all.List {
			if c.NodeIdentity != kind || c.Type != "k8s_node" || !c.Discovered {
				t.Fatal(kind, c)
			}
			d, err := s.Detail(member, c.ID)
			must(t, err)
			if d.NodeIdentity != kind {
				t.Fatal("wrong detail", kind, d)
			}
			page, err := s.List(member, filter, i+1, 1)
			must(t, err)
			if page.Total != expected || len(page.List) != 1 || page.List[0].ID != c.ID {
				t.Fatal("wrong page", kind, page)
			}
		}
	}
	filtered, err := s.List(member, Filter{NodeIdentity: nodeHostRef, Type: "k8s_node", Status: "retired", Freshness: "stale", Q: "identity-02"}, 1, 1)
	must(t, err)
	if filtered.Total != 1 || filtered.List[0].ID != rows[2].ID {
		t.Fatal(filtered)
	}
	for _, f := range []Filter{{NodeIdentity: "bogus"}, {NodeIdentity: nodeHostRef, Type: "k8s_pod"}, {NodeIdentity: nodeUID, Unassigned: true}} {
		_, err = s.List(ctx, f, 1, 20)
		expect(t, err, "invalid_request")
	}
	for _, c := range rows[len(rows)-2:] {
		d, err := s.Detail(member, c.ID)
		must(t, err)
		if d.NodeIdentity != "" {
			t.Fatal("unexpected provenance", d)
		}
	}
	scope.Hosts = nil
	revoked := WithDepartment(ctx, scope)
	quality, err = s.QualitySince(revoked, 0)
	must(t, err)
	for kind, count := range quality.NodeIdentities {
		p, err := s.List(revoked, Filter{NodeIdentity: kind}, 1, 10)
		must(t, err)
		if p.Total != 0 || count != 0 {
			t.Fatal("revoked access", kind, count, p)
		}
	}
	_, err = s.Detail(revoked, rows[0].ID)
	expect(t, err, "not_found")
}
