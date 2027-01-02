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
		if id == 2 {
			node.UID = nodeBridgePrefix + uuid
		}
		pod := node
		pod.Kind, pod.Name, pod.Namespace, pod.UID = "k8s_pod", "workload", "dev", "pod-"+uuid
		inv.Kubernetes = append(inv.Kubernetes, pod, node)
	}
	inv.Kubernetes[0].ReportedAt = now.Add(-time.Hour)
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
	quality, err := s.QualitySince(admin, 0)
	must(t, err)
	if quality.NodeIdentities[nodeUID] != 9 || quality.NodeIdentities[nodeHostRef] != 1 {
		t.Fatal(quality)
	}
	bridges, err := s.List(admin, Filter{NodeIdentity: nodeHostRef}, 1, 1)
	must(t, err)
	if bridges.Total != 1 || bridges.List[0].Attributes["manage_k8s_uid"] != "k8snode-node-2" {
		t.Fatal(bridges)
	}
	bridge, err := s.Detail(admin, bridges.List[0].ID)
	must(t, err)
	var podOnNode, nodeOnHost bool
	for _, edge := range bridge.Relations {
		if edge.Kind != "runs_on" {
			continue
		}
		if edge.Src.Type == "k8s_pod" && edge.Dst.ID == bridge.ID {
			podOnNode = true
		}
		if edge.Dst.Type == "host" && edge.Src.ID == bridge.ID {
			nodeOnHost = true
		}
	}
	if bridge.NodeIdentity != nodeHostRef || !podOnNode || !nodeOnHost || len(bridge.Relations) != 2 {
		t.Fatal(bridge)
	}
	stale, err := s.List(admin, Filter{Freshness: "stale"}, 1, 10)
	must(t, err)
	if stale.Total != 1 || stale.List[0].Type != "k8s_pod" || stale.List[0].Status != "active" {
		t.Fatal("repeated sync must keep the original observation time", stale)
	}
	d, err := s.Detail(admin, stale.List[0].ID)
	must(t, err)
	if d.Freshness != "stale" || len(d.Relations) != 1 || d.Relations[0].Kind != "runs_on" {
		t.Fatal("old observations must keep their relationships", d)
	}
	inv.Kubernetes[0].ReportedAt = now
	_, err = s.ImportInventory(ctx, hosts, "current", inv)
	must(t, err)
	d, err = s.Detail(admin, d.ID)
	must(t, err)
	if d.Freshness != "fresh" || len(d.Relations) != 1 || d.Status != "active" {
		t.Fatal("observation did not recover", d)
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
	d, err = s.Detail(admin, p.List[0].ID)
	must(t, err)
	if len(d.Relations) != 0 {
		t.Fatal("stale edges after revert")
	}
}
