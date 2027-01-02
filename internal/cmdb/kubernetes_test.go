package cmdb

import (
	"fmt"
	"testing"
	"time"
)

func TestKubernetesInventory(t *testing.T) {
	s, _ := testStore(t)
	ctx := t.Context()
	inv := &Inventory{Source: "lab", Projects: map[uint64]string{1: "one"}, Environments: map[uint64]Environment{10: {10, 1, "test"}}}
	var hosts []Host
	var grants []HostGrant
	now := time.Now().UTC()
	for id := uint64(1); id <= 10; id++ {
		uuid := fmt.Sprintf("node-%d", id)
		hosts = append(hosts, Host{ID: id, UUID: uuid, ProjectID: 1, ClusterID: 10, Hostname: uuid})
		grants = append(grants, HostGrant{fmt.Sprint(id), uuid, "10"})
		node := KubernetesItem{AgentID: id, HostUUID: uuid, ProjectID: 1, ClusterID: 10, Kind: "k8s_node", Name: uuid, UID: "uid-" + uuid, ReportedAt: now}
		pod := node
		pod.Kind, pod.Name, pod.Namespace, pod.UID = "k8s_pod", "workload", "dev", "pod-"+uuid
		inv.Kubernetes = append(inv.Kubernetes, pod, node)
	}
	_, err := s.ImportInventory(ctx, hosts, "initial", inv)
	must(t, err)
	_, err = s.ImportInventory(ctx, hosts, "repeat", inv)
	must(t, err)
	admin := WithDepartment(ctx, Department{ID: "1", Source: "lab", Write: true, Hosts: grants, Clusters: []string{"10"}})
	for _, kind := range []string{"k8s_pod", "k8s_node"} {
		page, err := s.List(admin, Filter{Type: kind}, 1, 50)
		must(t, err)
		if page.Total != 10 {
			t.Fatal(kind, page.Total)
		}
		d, err := s.Detail(admin, page.List[0].ID)
		must(t, err)
		if len(d.Relations) == 0 || len(d.Parents) != 0 || !d.Discovered {
			t.Fatal(d)
		}
		if kind == "k8s_pod" && (d.Relations[0].Kind != "runs_on" || d.Relations[0].Dst.Type != "k8s_node") {
			t.Fatal(d.Relations)
		}
		_, err = s.Create(ctx, "author", Create{Type: kind, Edit: Edit{Name: strptr("manual")}})
		expect(t, err, "sync_only")
		gone := WithDepartment(ctx, Department{ID: "1", Source: "lab", Write: true, Clusters: []string{"10"}})
		page, err = s.List(gone, Filter{Type: kind}, 1, 50)
		must(t, err)
		if page.Total != 0 {
			t.Fatal("leaked observation after host grant lost")
		}
	}
	inv.Kubernetes[0].HostUUID = "invalid"
	hosts[0].Hostname = "must-rollback"
	if _, err = s.ImportInventory(ctx, hosts, "bad", inv); err == nil {
		t.Fatal("unbound observation accepted")
	}
	p, err := s.List(admin, Filter{Q: "must-rollback"}, 1, 10)
	must(t, err)
	if p.Total != 0 {
		t.Fatal("partial inventory committed")
	}
	batches, err := s.Batches(ctx, 1, 10)
	must(t, err)
	if batches.Total != 1 || batches.List[0].Added != 30 {
		t.Fatal(batches)
	}
	_, err = s.RevertBatch(ctx, "rollback", batches.List[0].ID)
	must(t, err)
	p, err = s.List(admin, Filter{Type: "k8s_pod"}, 1, 10)
	must(t, err)
	d, err := s.Detail(admin, p.List[0].ID)
	must(t, err)
	if len(d.Relations) != 0 {
		t.Fatal("stale edges after revert")
	}
}
