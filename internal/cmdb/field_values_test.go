package cmdb

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDynamicFields(t *testing.T) {
	s, db := testStore(t)
	peer, err := Prepared(db)
	must(t, err)
	checkDynamicFields(t, s, peer)
}

func checkDynamicFields(t *testing.T, s, peer *Store) {
	ctx := t.Context()
	_, err := s.CreateCIType(ctx, "business", "业务服务")
	must(t, err)
	for _, key := range []string{"description", "manage_project_id", "manage_host_id", "ip", "name", "constructor"} {
		_, err := peer.CreateAttributeDef(ctx, CIAttributeDef{TypeCode: "business", Key: key})
		expect(t, err, "invalid_request")
	}
	var first CIAttributeDef
	for _, kind := range []string{"enum", "number", "tags", "date", "ref", "string"} {
		def, err := peer.CreateAttributeDef(ctx, CIAttributeDef{TypeCode: "business", Key: "field_" + kind, ValueType: kind, EnumValues: []string{"red", "blue"}, Required: true, Searchable: true})
		must(t, err)
		if kind == "enum" {
			first = def
		}
	}
	first.Label = "颜色"
	first.ID = 0
	def, err := s.CreateAttributeDef(ctx, first)
	must(t, err)
	if def.ID == 0 || def.Label != "颜色" {
		t.Fatal(def)
	}
	app, err := s.Create(ctx, "ops", Create{Type: "app", Edit: Edit{Name: strptr("field-app")}})
	must(t, err)
	attrs := Attrs{"field_enum": "red", "field_number": 0, "field_tags": []string{"a", "a", "b"}, "field_date": "2028-02-29", "field_ref": fmt.Sprint(app.ID), "field_string": "  text  "}
	for k, v := range map[string]any{"enum": "green", "number": "5", "tags": []int{2}, "date": "2027-02-29", "ref": 999999999, "string": 5} {
		a := maps.Clone(attrs)
		a["field_"+k] = v
		_, err = peer.Create(ctx, "ops", Create{Type: "business", Edit: Edit{Name: strptr("fail-" + k), Attributes: a}})
		expect(t, err, "invalid_request")
	}
	asset, err := peer.Create(ctx, "ops", Create{Type: "business", Edit: Edit{Name: strptr("business-1"), Attributes: maps.Clone(attrs)}})
	must(t, err)
	for k, v := range map[string]string{"enum": "red", "number": "0", "tags": `["a","b"]`, "date": "2028-02-29", "ref": fmt.Sprint(app.ID), "string": "text"} {
		p, err := s.List(ctx, Filter{Type: "business", AttrKey: "field_" + k, AttrValue: v}, 1, 20)
		must(t, err)
		if p.Total != 1 || p.List[0].ID != asset.ID {
			t.Fatalf("%s index missing: %+v", k, p)
		}
	}
	attrs["field_enum"] = "blue"
	_, err = s.Update(ctx, "ops", asset.ID, Edit{Attributes: attrs})
	must(t, err)
	detail, err := peer.Detail(ctx, asset.ID)
	must(t, err)
	if detail.Attributes["field_enum"] != "blue" || detail.Changes[0].Field != "attributes.field_enum" {
		t.Fatal(detail.Changes)
	}
	def.Searchable = false
	def, err = peer.CreateAttributeDef(ctx, def)
	must(t, err)
	if def.Searchable {
		t.Fatal("still searchable")
	}
	p, err := s.List(ctx, Filter{Type: "business", AttrKey: "field_enum", AttrValue: "blue"}, 1, 20)
	must(t, err)
	if p.Total != 0 {
		t.Fatal("stale search index")
	}
}

func TestCustomFieldsDiscoveryAndScope(t *testing.T) {
	s, _ := testStore(t)
	ctx := t.Context()
	admin := WithDepartment(ctx, Department{ID: "2", Source: "lab", Write: true, Hosts: []HostGrant{{"5", "uuid", "3"}}, Clusters: []string{"3"}})
	inv := &Inventory{Source: "lab", Projects: map[uint64]string{2: "a", 8: "b"}, Environments: map[uint64]Environment{3: {3, 2, "env-a"}, 9: {9, 8, "env-b"}}}
	h := Host{ID: 5, UUID: "uuid", ProjectID: 2, ClusterID: 3, Hostname: "host"}
	sync := func() { _, err := s.ImportInventory(ctx, []Host{h}, "sync", inv); must(t, err) }
	sync()
	def := CIAttributeDef{TypeCode: "host", Key: "cost", Required: true, Searchable: true}
	_, err := s.CreateAttributeDef(admin, def)
	expect(t, err, "forbidden")
	_, err = s.CreateCIType(admin, "anything", "外部")
	expect(t, err, "forbidden")
	_, err = s.Subscriptions(admin)
	expect(t, err, "forbidden")
	_, err = s.CreateAttributeDef(ctx, def)
	must(t, err)
	q, err := s.QualityView(admin)
	must(t, err)
	if q.TotalCIs != 2 || q.MissingRequired["host.cost"] != 1 {
		t.Fatal(q)
	}
	p, err := s.List(admin, Filter{Type: "host"}, 1, 50)
	must(t, err)
	id := p.List[0].ID
	_, err = s.Update(admin, "editor", id, Edit{Attributes: Attrs{"ip": "bad", "cost": "x"}})
	expect(t, err, "discovered_readonly")
	_, err = s.Update(admin, "editor", id, Edit{Attributes: Attrs{"cost": "team-secret", "note": "private"}})
	must(t, err)
	h.Hostname = "renamed"
	sync()
	p, err = s.List(admin, Filter{Type: "host", AttrKey: "cost", AttrValue: "team-secret", Freshness: "fresh"}, 1, 50)
	must(t, err)
	if p.Total != 1 || p.List[0].Name != "renamed" {
		t.Fatal(p)
	}
	h.ProjectID, h.ClusterID = 8, 9
	sync()
	other := WithDepartment(ctx, Department{ID: "8", Source: "lab", Write: true, Hosts: []HostGrant{{"5", "uuid", "9"}}, Clusters: []string{"9"}})
	d, err := s.Detail(other, id)
	must(t, err)
	if d.Attributes["cost"] != nil || d.Attributes["note"] != nil {
		t.Fatal("leaked custom fields on transfer")
	}
	q, err = s.QualityView(admin)
	must(t, err)
	if q.TotalCIs != 1 || q.MissingRequired["host.cost"] != 0 {
		t.Fatal(q)
	}
}

func TestSubscriptionRetryLease(t *testing.T) {
	s, db := testStore(t)
	ctx := t.Context()
	for _, url := range []string{"http://example.com/", "https://127.0.0.1/", "https://169.254.169.254/", "https://user:pw@example.com/", "https://example.com/?token=1"} {
		_, err := s.CreateSubscription(ctx, CISubscription{Name: "denied", URL: url})
		expect(t, err, "invalid_request")
	}
	s.AllowDemoWebhooks()
	var hits atomic.Int64
	ids := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids <- r.Header.Get("Idempotency-Key")
		if hits.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	_, err := s.CreateSubscription(ctx, CISubscription{Name: "retry", URL: srv.URL})
	must(t, err)
	_, err = s.Create(ctx, "ops", Create{Type: "app", Edit: Edit{Name: strptr("new")}})
	must(t, err)
	n, err := s.DispatchOnce(ctx)
	must(t, err)
	if n != 0 || hits.Load() != 1 {
		t.Fatal("retry missing")
	}
	n, err = s.DispatchOnce(ctx)
	must(t, err)
	if n != 0 || hits.Load() != 1 {
		t.Fatal("backoff ignored")
	}
	must(t, db.Model(&CIEventOutbox{}).Where("status=?", "pending").Updates(map[string]any{"status": "sending", "next_attempt_at": time.Now().UTC().Add(-time.Minute)}).Error)
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.DispatchOnce(ctx); results <- err }()
	}
	for range 2 {
		must(t, <-results)
	}
	subs, err := s.Subscriptions(ctx)
	must(t, err)
	if len(subs) != 1 || subs[0].Delivered != 1 || subs[0].Pending != 0 {
		t.Fatal(subs)
	}
	if hits.Load() != 2 {
		t.Fatal("retry count", hits.Load())
	}
	if a, b := <-ids, <-ids; a == "" || a != b {
		t.Fatal("delivery key changed", a, b)
	}
}

func TestQualityDistinguishesLinksFromOwnership(t *testing.T) {
	s, _ := testStore(t)
	ctx := t.Context()
	a, err := s.Create(ctx, "dev", Create{Type: "app", Edit: Edit{Name: strptr("a")}})
	must(t, err)
	b, err := s.Create(ctx, "dev", Create{Type: "app", Edit: Edit{Name: strptr("b")}})
	must(t, err)
	_, err = s.LinkKind(ctx, "dev", a.ID, b.ID, "depends_on")
	must(t, err)
	q, err := s.QualityView(ctx)
	must(t, err)
	if q.UnownedApps != 2 || q.Orphans != 0 {
		t.Fatal(q)
	}
}
