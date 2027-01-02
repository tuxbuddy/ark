package cmdb

import (
	"context"
	"fmt"
	"time"
)

// SeedDemo runs only on an isolated, in-memory database.
func (s *Store) SeedDemo(ctx context.Context) error {
	var hosts []Host
	for i := range 24 {
		role := []string{"gateway", "compute", "mysql", "redis", "worker", "storage", "ingress", "monitor"}[i%8]
		hosts = append(hosts, Host{ID: uint64(i + 1), UUID: fmt.Sprintf("demo-host-%02d", i+1), ProjectID: 1, Hostname: fmt.Sprintf("%s-%02d", role, i/8+1), IP: fmt.Sprintf("192.0.2.%d", 11+i),
			OS: []string{"Ubuntu 24.04", "Rocky Linux 9", "Debian 12"}[i%3], Arch: "x86_64", Kernel: []string{"6.8.0-51", "5.14.0-503", "6.1.0-28"}[i%3], CPU: 8 << (i % 3), Memory: 16777216 << (i % 3), AgentVersion: "1.8.2", Heartbeat: time.Now().Unix() - int64(16+i)})
	}
	// Leave one active host with an old observation for the quality drill-down.
	earlier := time.Now().UTC().Add(-time.Hour)
	hosts[0].Heartbeat = earlier.Unix() - 20
	// Demonstrate the difference between a host reference and a node UID.
	inv := &Inventory{Source: "demo", Projects: map[uint64]string{1: "演示部门"}}
	for i, uid := range []string{nodeBridgePrefix + hosts[1].UUID, "demo-node-uid-03"} {
		h := hosts[i+1]
		inv.Kubernetes = append(inv.Kubernetes, KubernetesItem{Kind: "k8s_node", AgentID: h.ID, HostUUID: h.UUID, ProjectID: h.ProjectID, Name: h.Hostname, UID: uid, ReportedAt: time.Now().UTC()})
	}
	if _, err := s.ImportInventory(ctx, hosts, "manage-service", inv); err != nil {
		return err
	}
	if err := s.db.WithContext(ctx).Model(&CI{}).Where("ip = ?", hosts[0].IP).UpdateColumns(map[string]any{"first_seen": earlier, "last_seen": earlier}).Error; err != nil {
		return err
	}
	create := func(typ, name string, attrs Attrs) (uint, error) {
		c, e := s.Create(ctx, "演示用户", Create{Type: typ, Edit: Edit{Name: &name, Attributes: attrs}})
		return c.ID, e
	}
	var owners, clusters []uint
	for i, name := range []string{"林安", "陈晓", "周宁"} {
		id, e := create("owner", name, Attrs{"team": []string{"平台工程组", "数据服务组", "基础架构组"}[i], "contact": fmt.Sprintf("team%d@example.org", i+1)})
		if e != nil {
			return e
		}
		owners = append(owners, id)
	}
	for i, name := range []string{"生产集群", "数据集群", "边缘集群", "测试集群"} {
		id, e := create("cluster", name, Attrs{"description": "演示环境 · " + name})
		if e != nil {
			return e
		}
		clusters = append(clusters, id)
		if _, e = s.Link(ctx, "演示用户", id, owners[i%3]); e != nil {
			return e
		}
	}
	for i, name := range []string{"订单中心", "统一网关", "报表服务", "消息中心", "镜像仓库", "日志检索", "任务调度", "发布平台"} {
		id, e := create("app", name, Attrs{"description": "示例应用"})
		if e != nil {
			return e
		}
		if _, e = s.Link(ctx, "演示用户", id, clusters[i%4]); e != nil {
			return e
		}
	}
	p, e := s.List(ctx, Filter{Type: "host"}, 1, 100)
	if e != nil {
		return e
	}
	for i, c := range p.List {
		if i%7 == 4 {
			continue
		}
		if _, e = s.Link(ctx, "演示用户", c.ID, clusters[[]int{0, 0, 1, 1, 3, 2, 2, 3}[i%8]]); e != nil {
			return e
		}
	}
	retired := "retired"
	_, e = s.Update(ctx, "演示用户", p.List[6].ID, Edit{Status: &retired, Attributes: Attrs{"note": "已完成迁移"}})
	return e
}
