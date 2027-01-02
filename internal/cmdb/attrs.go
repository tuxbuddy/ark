package cmdb

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ---- 受控自定义字段 / 关系类型 / 订阅 / outbox ----

// ciaAttrKeyRe 属性 key 规范：小写字母开头，仅小写字母数字下划线。
var ciaAttrKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// CIAttributeDef 受控自定义字段定义（按 CI 类型作用域）。
type CIAttributeDef struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	TypeCode       string    `gorm:"size:32;not null;uniqueIndex:uk_ci_attr_def" json:"type_code"`
	Key            string    `gorm:"size:128;not null;uniqueIndex:uk_ci_attr_def" json:"key"`
	Label          string    `gorm:"size:128" json:"label"`
	ValueType      string    `gorm:"size:16;not null;default:string" json:"value_type"`
	EnumValuesJSON string    `gorm:"type:text" json:"-"`
	EnumValues     []string  `gorm:"-" json:"enum_values,omitempty"`
	Required       bool      `json:"required"`
	Searchable     bool      `json:"searchable"`
	FieldGroup     string    `gorm:"size:64" json:"field_group"`
	CreatedAt      time.Time `json:"created_at"`
}

func (CIAttributeDef) TableName() string { return "ci_attribute_def" }

// CIAttrIndex 可筛选属性的索引表（由 refreshCIAttrIndex 维护）。
type CIAttrIndex struct {
	ID        uint    `gorm:"primaryKey" json:"id"`
	CIID      uint    `gorm:"not null;uniqueIndex:uk_ci_attr_index;index" json:"ci_id"`
	FieldKey  string  `gorm:"size:128;not null;uniqueIndex:uk_ci_attr_index" json:"field_key"`
	ValueText string  `gorm:"size:512;index" json:"value_text"`
	ValueNum  float64 `json:"value_num"`
}

func (CIAttrIndex) TableName() string { return "ci_attr_index" }

// RelationKind 受控关系类型目录。
type RelationKind struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	Code       string    `gorm:"size:32;not null;uniqueIndex" json:"code"`
	Name       string    `gorm:"size:64;not null" json:"name"`
	SrcType    string    `gorm:"size:32" json:"src_type"`
	DstType    string    `gorm:"size:32" json:"dst_type"`
	MaxParents int       `gorm:"not null;default:0" json:"max_parents"`
	Builtin    bool      `json:"builtin"`
	CreatedAt  time.Time `json:"created_at"`
}

func (RelationKind) TableName() string { return "relation_kinds" }

// CISubscription 资产变更订阅。
type CISubscription struct {
	Pending    int64     `gorm:"-" json:"pending"`
	Failed     int64     `gorm:"-" json:"failed"`
	Delivered  int64     `gorm:"-" json:"delivered"`
	ID         uint      `gorm:"primaryKey" json:"id"`
	Name       string    `gorm:"size:128;not null" json:"name"`
	EventTypes string    `gorm:"size:128;not null;default:create,update" json:"event_types"`
	TypeFilter string    `gorm:"size:32" json:"type_filter"`
	URL        string    `gorm:"size:512;not null" json:"url"`
	Secret     string    `gorm:"size:128" json:"-"`
	Enabled    bool      `gorm:"not null;default:true" json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`
}

func (CISubscription) TableName() string { return "ci_subscriptions" }

// CIEventOutbox 资产变更事件 outbox（至少一次投递）。
type CIEventOutbox struct {
	ID             uint       `gorm:"primaryKey" json:"id"`
	SubscriptionID uint       `gorm:"not null;index" json:"subscription_id"`
	EventType      string     `gorm:"size:24;not null" json:"event_type"`
	CIID           uint       `gorm:"not null;index" json:"ci_id"`
	PayloadJSON    string     `gorm:"type:longtext;not null" json:"-"`
	Status         string     `gorm:"size:16;not null;default:pending;index" json:"status"`
	Attempts       int        `gorm:"not null;default:0" json:"attempts"`
	NextAttemptAt  time.Time  `gorm:"index" json:"next_attempt_at"`
	CreatedAt      time.Time  `json:"created_at"`
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
}

func (CIEventOutbox) TableName() string { return "ci_event_outbox" }

func seedKinds(db *gorm.DB) error {
	for _, k := range []RelationKind{
		{Code: "belongs_to", Name: "属于", Builtin: true},
		{Code: "runs_on", Name: "运行于", Builtin: true},
		{Code: "depends_on", Name: "依赖", Builtin: true},
		{Code: "member_of", Name: "成员属于", Builtin: true},
		{Code: "owns", Name: "负责", Builtin: true},
	} {
		if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "code"}}, DoNothing: true}).Create(&k).Error; err != nil {
			return err
		}
	}
	return nil
}

// AttributeDefs 返回全部受控字段定义。
func (s *Store) AttributeDefs(ctx context.Context) ([]CIAttributeDef, error) {
	var rows []CIAttributeDef
	if err := s.db.WithContext(ctx).Order("type_code, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].EnumValuesJSON != "" {
			_ = json.Unmarshal([]byte(rows[i].EnumValuesJSON), &rows[i].EnumValues)
		}
	}
	return rows, nil
}

// CreateAttributeDef 新增/更新受控字段并重建索引。
func (s *Store) CreateAttributeDef(ctx context.Context, in CIAttributeDef) (CIAttributeDef, error) {
	if department(ctx) != nil {
		return in, ErrForbidden
	}
	if err := s.refreshTypes(s.db.WithContext(ctx)); err != nil {
		return in, err
	}
	in.TypeCode = strings.TrimSpace(in.TypeCode)
	in.Key = strings.TrimSpace(in.Key)
	if _, ok := s.typeByCode(in.TypeCode); !ok {
		return in, Bad("未知资产类型")
	}
	if !ciaAttrKeyRe.MatchString(in.Key) {
		return in, Bad("属性 key 必须匹配 [a-z][a-z0-9_]{0,63}")
	}
	switch in.ValueType {
	case "", "string", "number", "enum", "tags", "date", "ref":
	default:
		return in, Bad("value_type 仅支持 string/number/enum/tags/date/ref")
	}
	if in.ValueType == "enum" && len(in.EnumValues) == 0 {
		return in, Bad("enum 类型需要 enum_values")
	}
	if len(in.EnumValues) > 128 || utf8.RuneCountInString(in.Label) > 128 || utf8.RuneCountInString(in.FieldGroup) > 64 {
		return in, Bad("字段标签、分组或选项过长")
	}
	if in.ValueType == "" {
		in.ValueType = "string"
	}
	if in.ValueType != "enum" {
		in.EnumValues = nil
	}
	for i, v := range in.EnumValues {
		v = strings.TrimSpace(v)
		if v == "" || utf8.RuneCountInString(v) > 96 || slices.Contains(in.EnumValues[:i], v) {
			return in, Bad("枚举值须非空、唯一且不超过 96 个字符")
		}
		in.EnumValues[i] = v
	}
	if reservedKey(in.Key) {
		return in, Bad("key 与内置字段冲突")
	}
	if in.Label == "" {
		in.Label = in.Key
	}
	enumJSON, _ := json.Marshal(in.EnumValues)
	in.EnumValuesJSON = string(enumJSON)
	in.ID = 0
	in.CreatedAt = time.Now().UTC()
	err := s.write(ctx, func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "type_code"}, {Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"label", "value_type", "enum_values_json", "required", "searchable", "field_group"}),
		}).Create(&in).Error; err != nil {
			return err
		}
		if err := s.reindex(tx); err != nil {
			return err
		}
		in.ID = 0 // Never use a driver-specific last-insert ID on an upsert.
		return tx.Where(map[string]any{"type_code": in.TypeCode, "key": in.Key}).First(&in).Error
	})
	return in, err
}

// RelationKinds 返回关系类型目录。
func (s *Store) RelationKinds(ctx context.Context) ([]RelationKind, error) {
	var rows []RelationKind
	err := s.db.WithContext(ctx).Order("id").Find(&rows).Error
	return rows, err
}

// CreateRelationKind 新增关系类型。
func (s *Store) CreateRelationKind(ctx context.Context, in RelationKind) (RelationKind, error) {
	if department(ctx) != nil {
		return in, ErrForbidden
	}
	if err := s.refreshTypes(s.db.WithContext(ctx)); err != nil {
		return in, err
	}
	if in.MaxParents < 0 || utf8.RuneCountInString(in.Name) > 64 {
		return in, Bad("关系上限不能为负，名称最多 64 个字符")
	}
	in.Code = strings.TrimSpace(in.Code)
	if !ciaAttrKeyRe.MatchString(in.Code) || len(in.Code) > 32 || in.Code == "contains" {
		return in, Bad("关系编码应为 1 到 32 位小写字母、数字或下划线，以字母开头并避开 contains")
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = in.Code
	}
	for _, t := range []string{in.SrcType, in.DstType} {
		if t != "" {
			if _, ok := s.typeByCode(t); !ok {
				return in, Bad("未知资产类型: " + t)
			}
		}
	}
	in.Builtin = false
	in.ID = 0
	in.CreatedAt = time.Now().UTC()
	if err := s.write(ctx, func(tx *gorm.DB) error { return tx.Create(&in).Error }); err != nil {
		return in, err
	}
	return in, nil
}

// Subscriptions 返回全部订阅。
func (s *Store) Subscriptions(ctx context.Context) ([]CISubscription, error) {
	if department(ctx) != nil {
		return nil, ErrForbidden
	}
	var rows []CISubscription
	db := s.db.WithContext(ctx)
	if err := db.Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var stats []struct {
		SubscriptionID uint
		Status         string
		N              int64
	}
	if len(rows) > 0 {
		if err := db.Model(&CIEventOutbox{}).Select("subscription_id,status,count(*) AS n").Group("subscription_id,status").Scan(&stats).Error; err != nil {
			return nil, err
		}
	}
	byID := map[uint]*CISubscription{}
	for i := range rows {
		byID[rows[i].ID] = &rows[i]
	}
	for _, v := range stats {
		r := byID[v.SubscriptionID]
		if r == nil {
			continue
		}
		switch v.Status {
		case "delivered":
			r.Delivered += v.N
		case "failed":
			r.Failed += v.N
		default:
			r.Pending += v.N
		}
	}
	return rows, nil
}

// CreateSubscription 新增订阅，投递前再次核对目标地址。
func (s *Store) CreateSubscription(ctx context.Context, in CISubscription) (CISubscription, error) {
	if department(ctx) != nil {
		return in, ErrForbidden
	}
	if err := s.refreshTypes(s.db.WithContext(ctx)); err != nil {
		return in, err
	}
	if in.TypeFilter != "" && s.typeID(in.TypeFilter) == 0 {
		return in, Bad("未知资产类型")
	}
	if len(in.Secret) > 128 || strings.ContainsAny(in.Secret, "\r\n") || len(in.URL) > 512 || len(in.EventTypes) > 128 || utf8.RuneCountInString(in.Name) > 128 {
		return in, Bad("订阅字段无效或过长")
	}
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	if in.Name == "" || in.URL == "" {
		return in, Bad("name 和 url 必填")
	}
	if _, err := s.webhookTarget(in.URL); err != nil {
		return in, err
	}
	if strings.TrimSpace(in.EventTypes) == "" {
		in.EventTypes = "create,update"
	}
	for _, ev := range strings.Split(in.EventTypes, ",") {
		switch strings.TrimSpace(ev) {
		case "create", "update", "relation_add", "relation_remove":
		default:
			return in, Bad("未知事件类型: " + ev)
		}
	}
	in.Enabled = true
	in.ID = 0
	in.CreatedAt = time.Now().UTC()
	if err := s.db.WithContext(ctx).Create(&in).Error; err != nil {
		return in, err
	}
	return in, nil
}

// DeleteSubscription 删除订阅。
func (s *Store) DeleteSubscription(ctx context.Context, id uint) error {
	if department(ctx) != nil {
		return ErrForbidden
	}
	res := s.db.WithContext(ctx).Delete(&CISubscription{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrMissing
	}
	return nil
}

// Rebuild the index in the same transaction as the schema change.
func (s *Store) reindex(tx *gorm.DB) error {
	var defs []CIAttributeDef
	if err := tx.Where("searchable = ?", true).Find(&defs).Error; err != nil {
		return err
	}
	if err := tx.Where("1 = 1").Delete(&CIAttrIndex{}).Error; err != nil {
		return err
	}
	if len(defs) == 0 {
		return nil
	}
	var cis []CI
	return tx.FindInBatches(&cis, 200, func(batch *gorm.DB, _ int) error {
		for i := range cis {
			cis[i].Type = s.codeByID(cis[i].TypeID)
		}
		rows := indexRowsFor(defs, cis)
		for _, row := range rows {
			if utf8.RuneCountInString(row.ValueText) > 512 {
				return Bad("现有字段值超过索引长度限制")
			}
		}
		if len(rows) == 0 {
			return nil
		}
		return batch.CreateInBatches(&rows, 200).Error
	}).Error
}

func indexRowsFor(defs []CIAttributeDef, cis []CI) []CIAttrIndex {
	byType := map[string][]CIAttributeDef{}
	for _, d := range defs {
		byType[d.TypeCode] = append(byType[d.TypeCode], d)
	}
	rows := make([]CIAttrIndex, 0)
	for i := range cis {
		c := &cis[i]
		for _, d := range byType[c.Type] {
			v, ok := c.Attributes[d.Key]
			if !ok || emptyField(v) || !d.Searchable {
				continue
			}
			row := CIAttrIndex{CIID: c.ID, FieldKey: d.Key}
			if d.ValueType == "number" {
				if f, ok := v.(float64); ok {
					row.ValueNum = f
				}
			}
			row.ValueText = scalarText(v)
			rows = append(rows, row)
		}
	}
	return rows
}

func scalarText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return fmt.Sprintf("%t", x)
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

// refreshCIAttrIndex 在 CI 创建/更新时刷新该 CI 的索引行（事务内调用）。
func refreshCIAttrIndex(tx *gorm.DB, c *CI) error {
	var defs []CIAttributeDef
	if err := tx.Where("type_code = ? AND searchable = ?", c.Type, true).Find(&defs).Error; err != nil {
		return err
	}
	if err := tx.Where("ci_id = ?", c.ID).Delete(&CIAttrIndex{}).Error; err != nil {
		return err
	}
	if len(defs) == 0 {
		return nil
	}
	rows := indexRowsFor(defs, []CI{*c})
	if len(rows) == 0 {
		return nil
	}
	return tx.Create(&rows).Error
}

// ---- 订阅事件 outbox ----

func eventListed(mask, event string) bool {
	for _, ev := range strings.Split(mask, ",") {
		if strings.TrimSpace(ev) == event {
			return true
		}
	}
	return false
}

func enqueueCIEvent(tx *gorm.DB, event string, c *CI) error {
	var subs []CISubscription
	if err := tx.Where("enabled = ?", true).Find(&subs).Error; err != nil {
		return err
	}
	if len(subs) == 0 {
		return nil
	}
	payload, _ := json.Marshal(map[string]any{
		"event": event, "ci_id": c.ID, "ci_type": c.Type, "name": c.Name,
		"status": c.Status, "time": time.Now().UTC(),
	})
	now := time.Now().UTC()
	rows := make([]CIEventOutbox, 0, len(subs))
	for _, sub := range subs {
		if !eventListed(sub.EventTypes, event) {
			continue
		}
		if sub.TypeFilter != "" && sub.TypeFilter != c.Type {
			continue
		}
		rows = append(rows, CIEventOutbox{SubscriptionID: sub.ID, EventType: event, CIID: c.ID,
			PayloadJSON: string(payload), Status: "pending", NextAttemptAt: now, CreatedAt: now})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.Create(&rows).Error
}

// enqueueRelationEvent 关系变更事件：同时带上两端 CI 信息。
func enqueueRelationEvent(tx *gorm.DB, event string, r Relation) error {
	var subs []CISubscription
	if err := tx.Where("enabled = ?", true).Find(&subs).Error; err != nil {
		return err
	}
	if len(subs) == 0 {
		return nil
	}
	payload, _ := json.Marshal(map[string]any{
		"event": event, "relation_id": r.ID, "kind": r.Kind,
		"src": r.Src, "dst": r.Dst, "time": time.Now().UTC(),
	})
	now := time.Now().UTC()
	rows := make([]CIEventOutbox, 0, len(subs))
	for _, sub := range subs {
		if !eventListed(sub.EventTypes, event) {
			continue
		}
		if sub.TypeFilter != "" && sub.TypeFilter != r.Src.Type && sub.TypeFilter != r.Dst.Type {
			continue
		}
		rows = append(rows, CIEventOutbox{SubscriptionID: sub.ID, EventType: event, CIID: r.Src.ID,
			PayloadJSON: string(payload), Status: "pending", NextAttemptAt: now, CreatedAt: now})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.Create(&rows).Error
}

// ---- 数据质量视图 ----

// Quality 资产数据质量摘要。
type Quality struct {
	Orphans         int64            `json:"isolated_cis"`
	Stale           int64            `json:"stale_discovered"`
	NodeIdentities  map[string]int64 `json:"node_identities"`
	RequiredTotal   int64            `json:"required_total"`
	TotalCIs        int64            `json:"total_cis"`
	ByType          map[string]int64 `json:"by_type"`
	UnassignedHosts int64            `json:"unassigned_hosts"`
	UnownedApps     int64            `json:"unowned_apps"`
	MissingRequired map[string]int64 `json:"missing_required"`
}

// QualityView 计算当前数据质量视图。
func (s *Store) QualityView(ctx context.Context) (*Quality, error) {
	return s.QualitySince(ctx, 10*time.Minute)
}
func (s *Store) QualitySince(ctx context.Context, maxAge time.Duration) (*Quality, error) {
	cutoff := collectionCutoff(maxAge)
	var cis []CI
	if err := s.refreshTypes(s.db.WithContext(ctx)); err != nil {
		return nil, err
	}
	if err := s.visibleCIs(s.db.WithContext(ctx)).Find(&cis).Error; err != nil {
		return nil, err
	}
	for i := range cis {
		cis[i].Type = s.codeByID(cis[i].TypeID)
	}
	out := &Quality{
		ByType: map[string]int64{}, MissingRequired: map[string]int64{},
		NodeIdentities: map[string]int64{nodeUID: 0, nodeHostRef: 0, nodeUnknown: 0},
	}
	var edges []Relation
	if err := s.visibleRelations(s.db.WithContext(ctx)).Select("src_ci_id,dst_ci_id,kind").Find(&edges).Error; err != nil {
		return nil, err
	}
	hasOut, linked := map[uint]bool{}, map[uint]bool{}
	for _, r := range edges {
		linked[r.SrcID], linked[r.DstID] = true, true
		if r.Kind == "belongs_to" {
			hasOut[r.SrcID] = true
		}
	}
	defs, err := s.AttributeDefs(ctx)
	if err != nil {
		return nil, err
	}
	reqByType := map[string][]string{}
	for _, d := range defs {
		if d.Required {
			reqByType[d.TypeCode] = append(reqByType[d.TypeCode], d.Key)
		}
	}
	for i := range cis {
		c := &cis[i]
		out.TotalCIs++
		if !linked[c.ID] {
			out.Orphans++
		}
		if c.freshnessAt(cutoff) == freshnessStale {
			out.Stale++
		}
		out.RequiredTotal += int64(len(reqByType[c.Type]))
		out.ByType[c.Type]++
		if id := c.nodeIdentity(); id != "" {
			out.NodeIdentities[id]++
		}
		if c.Type == "host" && c.Status == "active" && !hasOut[c.ID] {
			out.UnassignedHosts++
		}
		if c.Type == "app" && !hasOut[c.ID] {
			out.UnownedApps++
		}
		for _, key := range reqByType[c.Type] {
			if v, ok := c.Attributes[key]; !ok || emptyField(v) {
				out.MissingRequired[c.Type+"."+key]++
			}
		}
	}
	return out, nil
}
