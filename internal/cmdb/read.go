package cmdb

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"
)

type Filter struct {
	Type, Status, Q string
	Unassigned      bool
	AttrKey         string
	AttrValue       string
	Freshness       string
	NodeIdentity    string
	MaxAge          time.Duration
}
type Page[T any] struct {
	List  []T   `json:"list"`
	Total int64 `json:"total"`
	Page  int   `json:"page"`
	Size  int   `json:"page_size"`
}
type Detail struct {
	CI
	Relations []Relation `json:"relations"`
	Changes   []Change   `json:"changes"`
}

func (s *Store) Types(ctx context.Context) ([]CIType, error) {
	var rows []struct {
		TypeID uint
		N      int64
	}
	err := s.visibleCIs(s.db.WithContext(ctx)).Select("type_id, count(*) AS n").Group("type_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	counts := map[uint]int64{}
	for _, r := range rows {
		counts[r.TypeID] = r.N
	}
	var all []CIType
	if err = s.db.WithContext(ctx).Order("id").Find(&all).Error; err != nil {
		return nil, err
	}
	for i := range all {
		if _, ok := s.typeByCode(all[i].Code); !ok {
			s.registerType(all[i])
		}
		all[i].Count = counts[all[i].ID]
	}
	return all, nil
}
func (s *Store) List(ctx context.Context, f Filter, page, size int) (Page[CI], error) {
	var p Page[CI]
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.refreshTypes(tx); err != nil {
			return err
		}
		var err error
		p, err = s.list(tx, f, page, size)
		return err
	})
	return p, err
}
func (s *Store) list(db *gorm.DB, f Filter, page, size int) (Page[CI], error) {
	p := Page[CI]{Page: page, Size: size}
	cutoff := collectionCutoff(f.MaxAge)
	q, err := filterFreshness(s.visibleCIs(db), f.Freshness, cutoff)
	if err != nil {
		return p, err
	}
	q, err = s.filterNodeIdentity(q, f)
	if err != nil {
		return p, err
	}
	if f.Type != "" {
		t, ok := s.typeByCode(f.Type)
		if !ok {
			return p, Bad("未知资产类型")
		}
		q = q.Where("type_id = ?", t.ID)
	}
	if f.Status != "" {
		if f.Status != "active" && f.Status != "retired" {
			return p, Bad("未知状态")
		}
		q = q.Where("status = ?", f.Status)
	}
	if f.Unassigned {
		q = q.Where("type_id = ? AND status = 'active' AND id NOT IN (?)", s.typeID("host"), s.visibleRelations(db).Where("kind = ?", "belongs_to").Select("src_ci_id"))
	}
	if key := strings.TrimSpace(f.AttrKey); key != "" {
		q = q.Where("EXISTS (SELECT 1 FROM ci_attr_index idx WHERE idx.ci_id = ci.id AND idx.field_key = ? AND idx.value_text = ?)", key, strings.TrimSpace(f.AttrValue))
	}
	if str := strings.TrimSpace(f.Q); str != "" {
		pattern := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(str) + "%"
		q = q.Where("(name LIKE ? ESCAPE '!' OR ip LIKE ? ESCAPE '!')", pattern, pattern)
	}
	if err := q.Count(&p.Total).Error; err != nil {
		return p, err
	}
	if err := q.Order("type_id, id").Limit(size).Offset((page - 1) * size).Find(&p.List).Error; err != nil {
		return p, err
	}
	loc := map[uint]*CI{}
	var ids []uint
	for i := range p.List {
		c := &p.List[i]
		c.Freshness = c.freshnessAt(cutoff)
		c.Type = s.codeByID(c.TypeID)
		c.NodeIdentity = c.nodeIdentity()
		ids = append(ids, c.ID)
		loc[c.ID] = c
	}
	if len(ids) > 0 {
		var edges []Relation
		if err := s.visibleRelations(db).Where("src_ci_id IN ? AND kind = ?", ids, "belongs_to").Preload("Target", brief).Order("id").Find(&edges).Error; err != nil {
			return p, err
		}
		for _, r := range edges {
			c := loc[r.SrcID]
			c.Parents = append(c.Parents, s.ref(r.Target))
		}
	}
	return p, nil
}
func brief(q *gorm.DB) *gorm.DB { return q.Select("id", "type_id", "name") }

func (s *Store) Detail(ctx context.Context, id uint) (Detail, error) {
	return s.DetailSince(ctx, id, 0)
}

// DetailSince uses the same collection window as the inventory and quality view.
func (s *Store) DetailSince(ctx context.Context, id uint, maxAge time.Duration) (d Detail, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.refreshTypes(tx); err != nil {
			return err
		}
		c, e := s.get(tx, id)
		if e != nil {
			return e
		}
		d.CI = c
		d.Freshness = c.freshnessAt(collectionCutoff(maxAge))
		d.NodeIdentity = c.nodeIdentity()
		if e = s.visibleRelations(tx).Where("(src_ci_id = ? OR dst_ci_id = ?)", id, id).Preload("Source", brief).Preload("Target", brief).Order("id").Find(&d.Relations).Error; e != nil {
			return e
		}
		for i := range d.Relations {
			r := &d.Relations[i]
			r.Src = s.ref(r.Source)
			r.Dst = s.ref(r.Target)
			if r.SrcID == id && r.Kind == "belongs_to" {
				d.Parents = append(d.Parents, r.Dst)
			}
		}
		return s.visibleChanges(tx).Where("ci_id = ?", id).Order("id DESC").Limit(100).Find(&d.Changes).Error
	})
	return
}
func (s *Store) Changes(ctx context.Context, page, size int) (Page[Change], error) {
	p := Page[Change]{Page: page, Size: size}
	q := s.visibleChanges(s.db.WithContext(ctx))
	if err := q.Count(&p.Total).Error; err != nil {
		return p, err
	}
	err := q.Order("id DESC").Limit(size).Offset((page - 1) * size).Find(&p.List).Error
	return p, err
}
