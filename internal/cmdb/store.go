// Package cmdb owns the inventory, attribution graph and audit trail.
package cmdb

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/oekit/gormx"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type Problem struct {
	Status        int
	Code, Message string
}

func (p *Problem) Error() string         { return p.Message }
func Bad(message string) *Problem        { return &Problem{400, "invalid_request", message} }
func Conflict(code, msg string) *Problem { return &Problem{409, code, msg} }

var ErrMissing = &Problem{404, "not_found", "资产或关系不存在"}

type CIType struct {
	ID       uint   `json:"id"`
	Code     string `gorm:"size:32;not null;uniqueIndex" json:"code"`
	Name     string `gorm:"size:64;not null" json:"name"`
	AutoSync bool   `json:"auto_sync"`
	Count    int64  `gorm:"-" json:"count"`
}

func (CIType) TableName() string { return "ci_type" }

type Attrs map[string]any
type CI struct {
	ID           uint       `json:"id"`
	TypeID       uint       `gorm:"not null;uniqueIndex:ux_type_name" json:"-"`
	Model        CIType     `gorm:"foreignKey:TypeID" json:"-"`
	Type         string     `gorm:"-" json:"type"`
	Name         string     `gorm:"size:191;not null;uniqueIndex:ux_type_name" json:"name"`
	Attributes   Attrs      `gorm:"serializer:json;type:json;not null" json:"attributes"`
	IP           string     `gorm:"size:64;index" json:"-"`
	ExternalKey  *string    `gorm:"size:255;uniqueIndex" json:"-"`
	Status       string     `gorm:"size:16;not null;index" json:"status"`
	Discovered   bool       `json:"discovered"`
	FirstSeen    *time.Time `json:"first_seen"`
	LastSeen     *time.Time `json:"last_seen"`
	Freshness    string     `gorm:"-" json:"freshness,omitempty"`
	NodeIdentity string     `gorm:"-" json:"node_identity,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	Parents      []Ref      `gorm:"-" json:"parents,omitempty"`
}

func (CI) TableName() string { return "ci" }

type Ref struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}
type Relation struct {
	ID        uint      `json:"id"`
	SrcID     uint      `gorm:"column:src_ci_id;not null;uniqueIndex:ux_link" json:"src_ci_id"`
	DstID     uint      `gorm:"column:dst_ci_id;not null;uniqueIndex:ux_link;index" json:"dst_ci_id"`
	Kind      string    `gorm:"size:32;uniqueIndex:ux_link;not null" json:"kind"`
	Managed   bool      `gorm:"default:false" json:"managed,omitempty"`
	BatchID   uint      `gorm:"index" json:"-"`
	Scope     string    `gorm:"size:32" json:"-"`
	Source    CI        `gorm:"foreignKey:SrcID" json:"-"`
	Target    CI        `gorm:"foreignKey:DstID" json:"-"`
	Src       Ref       `gorm:"-" json:"src"`
	Dst       Ref       `gorm:"-" json:"dst"`
	CreatedAt time.Time `json:"created_at"`
}

func (Relation) TableName() string { return "ci_relation" }

type Change struct {
	Scope     string    `gorm:"size:32;index" json:"-"`
	PeerID    uint      `gorm:"not null;default:0" json:"-"`
	ID        uint      `json:"id"`
	CIID      uint      `gorm:"column:ci_id;not null;index:idx_ci_time" json:"ci_id"`
	CIName    string    `gorm:"size:191" json:"ci_name"`
	Field     string    `gorm:"size:160" json:"field"`
	Old       string    `gorm:"type:longtext" json:"old_value"`
	New       string    `gorm:"type:longtext" json:"new_value"`
	Source    string    `gorm:"size:16" json:"source"`
	Actor     string    `gorm:"size:512" json:"actor"`
	CreatedAt time.Time `gorm:"index:idx_ci_time" json:"created_at"`
}

func (Change) TableName() string { return "ci_change_log" }

type Store struct {
	db                   *gorm.DB
	allowLoopbackWebhook bool
	typeMu               sync.RWMutex
	types                map[string]CIType
	codes                map[uint]string
}

// typeByCode / codeByID 带读锁访问类型注册表（支持运行时新增受控 CI 类型）。
func (s *Store) typeByCode(code string) (CIType, bool) {
	s.typeMu.RLock()
	defer s.typeMu.RUnlock()
	t, ok := s.types[code]
	return t, ok
}

func (s *Store) codeByID(id uint) string {
	s.typeMu.RLock()
	defer s.typeMu.RUnlock()
	return s.codes[id]
}

func (s *Store) typeID(code string) uint {
	t, _ := s.typeByCode(code)
	return t.ID
}

func (s *Store) registerType(t CIType) {
	s.typeMu.Lock()
	defer s.typeMu.Unlock()
	s.types[t.Code] = t
	s.codes[t.ID] = t.Code
}

func Open(driver, dsn string) (*gorm.DB, error) {
	var dialect gorm.Dialector
	pool := gormx.WithConnectionPool(12, 4, 15*time.Minute)
	switch driver {
	case "mysql":
		dialect = mysql.Open(dsn)
	case "sqlite":
		dialect = sqlite.Open(dsn)
		pool = gormx.WithConnectionPool(1, 1, 0)
	default:
		return nil, fmt.Errorf("unsupported database driver %q", driver)
	}
	db, err := gormx.Open(dialect, pool, gormx.WithLogger(logger.Discard), gormx.WithGormOptions(&gorm.Config{TranslateError: true}))
	if err == nil && driver == "sqlite" {
		err = db.Exec("PRAGMA foreign_keys = ON").Error
	}
	return db, err
}

func models() []any {
	return []any{&CIType{}, &CI{}, &Relation{}, &Change{}, &HostBinding{}, &Snapshot{}, &SyncBatch{}, &BatchRelation{}, &syncControl{}, &CIAttributeDef{}, &CIAttrIndex{}, &RelationKind{}, &CISubscription{}, &CIEventOutbox{}}
}

func Migrate(db *gorm.DB) error {
	if err := db.AutoMigrate(models()...); err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&syncControl{ID: 1}).Error; err != nil {
		return err
	}
	if err := seedKinds(db); err != nil {
		return err
	}
	for _, t := range seedTypes() {
		if err := db.Where("code = ?", t.Code).FirstOrCreate(&t).Error; err != nil {
			return err
		}
	}
	return nil
}

func seedTypes() []CIType {
	return []CIType{{Code: "host", Name: "主机", AutoSync: true}, {Code: "cluster", Name: "集群"}, {Code: "app", Name: "应用"}, {Code: "owner", Name: "负责人"}}
}

func New(db *gorm.DB) (*Store, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	return Prepared(db)
}

// Prepared checks all mapped columns before serving. It must not issue DDL,
// initialize a missing database or overwrite the last synchronization result.
func Prepared(db *gorm.DB) (*Store, error) {
	for _, model := range models() {
		if err := db.Session(&gorm.Session{QueryFields: true}).Limit(0).Find(model).Error; err != nil {
			return nil, err
		}
	}
	s := &Store{db: db, types: map[string]CIType{}, codes: map[uint]string{}}
	if err := s.Ready(db.Statement.Context); err != nil {
		return nil, err
	}
	for _, t := range seedTypes() {
		if err := db.Where("code = ?", t.Code).First(&t).Error; err != nil {
			return nil, err
		}
		s.registerType(t)
	}
	// 载入已持久化的自定义 CI 类型（模型设计器创建）。
	var extra []CIType
	if err := db.Order("id").Find(&extra).Error; err != nil {
		return nil, err
	}
	for _, t := range extra {
		s.registerType(t)
	}
	return s, nil
}

// SQLite uses one connection. Lock the same category row on MySQL before any
// reads so concurrent check-and-write transactions see a consistent graph.
func (s *Store) write(ctx context.Context, f func(*gorm.DB) error) error {
	if d := department(ctx); d != nil && (!d.Write || !validID(d.ID) || d.Source == "") {
		return ErrForbidden
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Name() == "mysql" {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&CIType{}, s.typeID("host")).Error; err != nil {
				return err
			}
		}
		if err := s.refreshTypes(tx); err != nil {
			return err
		}
		return f(tx)
	})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return ErrMissing
	case errors.Is(err, gorm.ErrDuplicatedKey):
		return Conflict("duplicate", "同类型资产名称或关系已存在")
	}
	return err
}

func (s *Store) get(db *gorm.DB, id uint) (CI, error) {
	var c CI
	err := s.visibleCIs(db).First(&c, id).Error
	c.Type = s.codeByID(c.TypeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrMissing
	}
	return c, err
}
func (s *Store) ref(c CI) Ref { return Ref{c.ID, c.Name, s.codeByID(c.TypeID)} }
