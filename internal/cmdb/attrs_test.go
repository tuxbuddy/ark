package cmdb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func strptr(s string) *string { return &s }

func TestAttributeDefsIndexAndQuality(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	app, err := s.Create(ctx, "tester", Create{Type: "app", Edit: Edit{Name: strptr("billing"), Attributes: Attrs{"cost_center": "fin"}}})
	must(t, err)
	_, err = s.Create(ctx, "tester", Create{Type: "app", Edit: Edit{Name: strptr("legacy"), Attributes: Attrs{}}})
	must(t, err)
	// 受控字段定义：枚举 + 必填，历史记录可留空待补。
	if _, err := s.CreateAttributeDef(ctx, CIAttributeDef{TypeCode: "app", Key: "cost_center", Label: "成本中心",
		ValueType: "enum", EnumValues: []string{"fin", "ops"}, Required: true, Searchable: true}); err != nil {
		t.Fatalf("create attr def: %v", err)
	}
	if _, err := s.CreateAttributeDef(ctx, CIAttributeDef{TypeCode: "app", Key: "1bad key"}); err == nil {
		t.Fatal("expected invalid key error")
	}
	// 索引已随定义创建重建。
	page, err := s.List(ctx, Filter{Type: "app", AttrKey: "cost_center", AttrValue: "fin"}, 1, 20)
	must(t, err)
	if page.Total != 1 || len(page.List) != 1 || page.List[0].ID != app.ID {
		t.Fatalf("attr filter failed: %+v", page)
	}
	page, err = s.List(ctx, Filter{Type: "app", AttrKey: "cost_center", AttrValue: "ops"}, 1, 20)
	must(t, err)
	if page.Total != 0 {
		t.Fatalf("expected no match for ops, got %d", page.Total)
	}
	// 创建缺少必填属性的应用，质量视图应暴露缺失。
	_, err = s.Create(ctx, "tester", Create{Type: "app", Edit: Edit{Name: strptr("search"), Attributes: Attrs{"cost_center": "ops"}}})
	must(t, err)
	_, err = s.Create(ctx, "tester", Create{Type: "app", Edit: Edit{Name: strptr("missing"), Attributes: Attrs{}}})
	expect(t, err, "invalid_request")
	q, err := s.QualityView(ctx)
	must(t, err)
	if q.TotalCIs != 3 || q.MissingRequired["app.cost_center"] != 1 {
		t.Fatalf("unexpected quality: %+v", q)
	}
	// 关系类型目录包含内置，并支持新增。
	kinds, err := s.RelationKinds(ctx)
	must(t, err)
	if len(kinds) < 4 {
		t.Fatalf("expected builtin relation kinds, got %d", len(kinds))
	}
	if _, err := s.CreateRelationKind(ctx, RelationKind{Code: "runs_on_app", Name: "运行于应用", SrcType: "app", DstType: "cluster"}); err != nil {
		t.Fatalf("create relation kind: %v", err)
	}
}

func TestSubscriptionOutboxDelivery(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	s.AllowDemoWebhooks()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Ark-Event") != "create" || r.Header.Get("X-Ark-Secret") != "s3cret" {
			t.Errorf("bad webhook headers: %v", r.Header)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		if payload["name"] != "watched-app" {
			t.Errorf("unexpected payload: %v", payload)
		}
		hits.Add(1)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	sub, err := s.CreateSubscription(ctx, CISubscription{Name: "watch apps", EventTypes: "create,update",
		TypeFilter: "app", URL: srv.URL, Secret: "s3cret"})
	must(t, err)
	if sub.ID == 0 {
		t.Fatal("subscription not created")
	}
	if _, err := s.Create(ctx, "tester", Create{Type: "app", Edit: Edit{Name: strptr("watched-app"), Attributes: Attrs{}}}); err != nil {
		t.Fatalf("create app: %v", err)
	}
	delivered, err := s.DispatchOnce(ctx)
	must(t, err)
	if delivered != 1 || hits.Load() != 1 {
		t.Fatalf("expected 1 delivery, got delivered=%d hits=%d", delivered, hits.Load())
	}
	var pending int64
	must(t, s.db.Model(&CIEventOutbox{}).Where("status = ?", "pending").Count(&pending).Error)
	if pending != 0 {
		t.Fatalf("expected no pending outbox, got %d", pending)
	}
}

func TestLinkWithCustomRelationKind(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	app, err := s.Create(ctx, "tester", Create{Type: "app", Edit: Edit{Name: strptr("orders-app"), Attributes: Attrs{}}})
	must(t, err)
	cluster, err := s.Create(ctx, "tester", Create{Type: "cluster", Edit: Edit{Name: strptr("prod-cluster"), Attributes: Attrs{}}})
	must(t, err)
	owner, err := s.Create(ctx, "tester", Create{Type: "owner", Edit: Edit{Name: strptr("alice"), Attributes: Attrs{}}})
	must(t, err)
	if _, err := s.CreateRelationKind(ctx, RelationKind{Code: "runs_on_app", Name: "运行于", SrcType: "app", DstType: "cluster"}); err != nil {
		t.Fatalf("create relation kind: %v", err)
	}
	rel, err := s.LinkKind(ctx, "tester", app.ID, cluster.ID, "runs_on_app")
	if err != nil || rel.Kind != "runs_on_app" {
		t.Fatalf("link with custom kind: rel=%+v err=%v", rel, err)
	}
	// 目标类型不符必须拒绝。
	if _, err := s.LinkKind(ctx, "tester", app.ID, owner.ID, "runs_on_app"); err == nil {
		t.Fatal("expected dst type mismatch error")
	}
	// 未注册的关系类型必须拒绝。
	if _, err := s.LinkKind(ctx, "tester", app.ID, cluster.ID, "not_a_kind"); err == nil {
		t.Fatal("expected unknown relation kind error")
	}
	// 默认 Link 仍是 belongs_to。
	def, err := s.Link(ctx, "tester", app.ID, cluster.ID)
	if err != nil || def.Kind != "belongs_to" {
		t.Fatalf("default link: rel=%+v err=%v", def, err)
	}
}

func TestCreateCustomCITypeAndDeleteAttributeDef(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	tp, err := s.CreateCIType(ctx, "service", "服务")
	if err != nil || tp.ID == 0 {
		t.Fatalf("create CI type: tp=%+v err=%v", tp, err)
	}
	if _, err := s.CreateCIType(ctx, "service", "dup"); err == nil {
		t.Fatal("expected duplicate CI type error")
	}
	if _, err := s.CreateCIType(ctx, "Bad Code", "x"); err == nil {
		t.Fatal("expected invalid CI type code error")
	}
	ci, err := s.Create(ctx, "tester", Create{Type: "service", Edit: Edit{Name: strptr("order-api"), Attributes: Attrs{"tier": "core"}}})
	if err != nil {
		t.Fatalf("create ci of custom type: %v", err)
	}
	types, err := s.Types(ctx)
	if err != nil {
		t.Fatalf("types: %v", err)
	}
	found := false
	for _, ty := range types {
		if ty.Code == "service" && ty.Count == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected custom type in Types() with count 1: %+v", types)
	}
	def, err := s.CreateAttributeDef(ctx, CIAttributeDef{TypeCode: "service", Key: "tier", Label: "层级", ValueType: "string", Searchable: true})
	if err != nil || def.ID == 0 {
		t.Fatalf("create attr def: def=%+v err=%v", def, err)
	}
	if page, _ := s.List(ctx, Filter{Type: "service", AttrKey: "tier", AttrValue: "core"}, 1, 20); page.Total != 1 || page.List[0].ID != ci.ID {
		t.Fatalf("attr filter for custom type failed: %+v", page)
	}
	if err := s.DeleteAttributeDef(ctx, def.ID); err != nil {
		t.Fatalf("delete attr def: %v", err)
	}
	if page, _ := s.List(ctx, Filter{Type: "service", AttrKey: "tier", AttrValue: "core"}, 1, 20); page.Total != 0 {
		t.Fatalf("expected attr filter empty after deletion, got %d", page.Total)
	}
}
