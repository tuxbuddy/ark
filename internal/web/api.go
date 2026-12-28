package web

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/oekit/logx"

	"github.com/tuxbuddy/ark/docs"
	"github.com/tuxbuddy/ark/internal/cmdb"
	"github.com/tuxbuddy/ark/internal/config"
	"github.com/tuxbuddy/ark/internal/identity"
	"github.com/tuxbuddy/ark/internal/source"
)

//go:embed static/*
var assets embed.FS

func New(cfg config.Config, store *cmdb.Store, syncer *source.Sync, auth *identity.Auth) (*server.Hertz, error) {
	h := server.Default(server.WithHostPorts(cfg.Addr), server.WithMaxRequestBodySize(256<<10))
	h.Use(func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "no-store")
		c.Header("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "no-referrer")
		c.Next(ctx)
	})
	for path, mime := range map[string]string{"index.html": "text/html", "app.js": "text/javascript", "style.css": "text/css", "mark.svg": "image/svg+xml", "art.svg": "image/svg+xml"} {
		b, e := assets.ReadFile("static/" + path)
		if e != nil {
			return nil, e
		}
		url := "/" + path
		if path == "index.html" {
			url = "/"
		}
		h.GET(url, func(_ context.Context, c *app.RequestContext) { c.Data(200, mime+"; charset=utf-8", b) })
	}
	h.GET("/healthz", func(_ context.Context, c *app.RequestContext) { c.String(200, "ok") })
	h.GET("/readyz", func(ctx context.Context, c *app.RequestContext) {
		check, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if store.Ready(check) != nil {
			c.String(503, "not ready")
			return
		}
		c.String(200, "ok")
	})
	h.GET("/api/v1/openapi.json", func(_ context.Context, c *app.RequestContext) { c.Data(200, "application/json", docs.OpenAPI) })
	if cfg.ContextToken != "" && !cfg.Demo {
		allowed := map[string]bool{}
		for _, p := range strings.Split(cfg.ContextProjects, ",") {
			allowed[strings.TrimSpace(p)] = true
		}
		h.POST("/internal/v1/asset-context/batch", func(ctx context.Context, c *app.RequestContext) {
			if subtle.ConstantTimeCompare(c.GetHeader("Authorization"), []byte("Bearer "+cfg.ContextToken)) != 1 {
				c.AbortWithStatus(401)
				return
			}
			var req cmdb.ContextRequest
			if err := body(c, &req); err != nil {
				result(c, nil, err)
				return
			}
			if req.Source != cfg.ManageSource || !allowed[req.Project] {
				c.AbortWithStatus(403)
				return
			}
			data, err := store.Contexts(ctx, req, 2*cfg.Interval)
			result(c, data, err)
		})
	}
	auth.Routes(h)
	h.GET("/api/v1/auth/me", auth.Require, auth.Access("me"), func(_ context.Context, c *app.RequestContext) {
		data := map[string]any{"user": c.GetString("actor"), "demo": cfg.Demo}
		if directory, ok := c.Get("directory"); ok {
			data["access"] = directory
		}
		if !cfg.Demo && cfg.ManageConsoleOrigin != "" {
			data["manage_console_origin"] = cfg.ManageConsoleOrigin
		}
		result(c, data, nil)
	})
	var routes []struct{ Method, Path, OperationID string }
	if e := json.Unmarshal(docs.Routes, &routes); e != nil {
		return nil, e
	}
	api := api{store, syncer}
	handlers := map[string]operation{
		"types": api.types, "list": api.list, "detail": api.detail, "create": api.create, "update": api.update, "link": api.link, "unlink": api.unlink, "changes": api.changes, "syncNow": api.run, "syncStatus": api.status,
		"batches": api.batches, "revertBatch": api.revertBatch,
	}
	for _, r := range routes {
		fn, ok := handlers[r.OperationID]
		if !ok {
			return nil, fmt.Errorf("unknown operation %s", r.OperationID)
		}
		delete(handlers, r.OperationID)
		h.Handle(r.Method, r.Path, auth.Require, auth.Access(r.OperationID), func(ctx context.Context, c *app.RequestContext) {
			var id uint
			if raw := c.Param("id"); raw != "" {
				v, e := strconv.ParseUint(raw, 10, 63)
				if e != nil || v == 0 {
					result(c, nil, cmdb.Bad("无效资产编号"))
					return
				}
				id = uint(v)
			}
			data, err := fn(ctx, c, id)
			result(c, data, err)
		})
	}
	if len(handlers) != 0 {
		return nil, errors.New("missing routes, regenerate contract")
	}
	return h, nil
}
func result(c *app.RequestContext, data any, err error) {
	if err == nil {
		c.JSON(200, map[string]any{"code": 0, "message": "ok", "data": data})
		return
	}
	var p *cmdb.Problem
	if !errors.As(err, &p) {
		logx.Error("request failed", "error", err)
		p = &cmdb.Problem{Status: 500, Code: "internal_error", Message: "服务暂时不可用"}
	}
	c.JSON(p.Status, map[string]any{"code": p.Code, "message": p.Message})
}
func body(c *app.RequestContext, v any) error {
	raw := bytes.TrimSpace(c.Request.Body())
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) == 0 || raw[0] != '{' || d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return cmdb.Bad("请检查提交的字段和数据格式")
	}
	return nil
}
func page(c *app.RequestContext) (int, int, error) {
	p, e1 := strconv.Atoi(c.DefaultQuery("page", "1"))
	n, e2 := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if e1 != nil || e2 != nil || p < 1 || p > 1000000 || n < 1 || n > 100 {
		return 0, 0, cmdb.Bad("页码或每页条数无效")
	}
	return p, n, nil
}

type api struct {
	store  *cmdb.Store
	syncer *source.Sync
}
type operation func(context.Context, *app.RequestContext, uint) (any, error)

func (a api) types(ctx context.Context, _ *app.RequestContext, _ uint) (any, error) {
	return a.store.Types(ctx)
}
func (a api) list(ctx context.Context, c *app.RequestContext, _ uint) (any, error) {
	p, n, e := page(c)
	if e != nil {
		return nil, e
	}
	unassigned, e := strconv.ParseBool(c.DefaultQuery("unassigned", "false"))
	if e != nil {
		return nil, cmdb.Bad("无效的未归属筛选")
	}
	return a.store.List(ctx, cmdb.Filter{Type: c.Query("type"), Status: c.Query("status"), Q: c.Query("q"), Unassigned: unassigned}, p, n)
}
func (a api) detail(ctx context.Context, _ *app.RequestContext, id uint) (any, error) {
	return a.store.Detail(ctx, id)
}
func (a api) create(ctx context.Context, c *app.RequestContext, _ uint) (any, error) {
	var in cmdb.Create
	if e := body(c, &in); e != nil {
		return nil, e
	}
	return a.store.Create(ctx, c.GetString("actor"), in)
}
func (a api) update(ctx context.Context, c *app.RequestContext, id uint) (any, error) {
	var in cmdb.Edit
	if e := body(c, &in); e != nil {
		return nil, e
	}
	return a.store.Update(ctx, c.GetString("actor"), id, in)
}
func (a api) link(ctx context.Context, c *app.RequestContext, id uint) (any, error) {
	var req struct {
		Dst  uint   `json:"dst_ci_id"`
		Kind string `json:"kind"`
	}
	if e := body(c, &req); e != nil {
		return nil, e
	}
	if req.Dst == 0 || (req.Kind != "" && req.Kind != "belongs_to") {
		return nil, cmdb.Bad("请指定有效归属目标")
	}
	return a.store.Link(ctx, c.GetString("actor"), id, req.Dst)
}
func (a api) unlink(ctx context.Context, c *app.RequestContext, id uint) (any, error) {
	rel, e := strconv.ParseUint(c.Param("rel_id"), 10, 63)
	if e != nil || rel == 0 {
		return nil, cmdb.Bad("无效关系编号")
	}
	return nil, a.store.Unlink(ctx, c.GetString("actor"), id, uint(rel))
}
func (a api) changes(ctx context.Context, c *app.RequestContext, _ uint) (any, error) {
	p, n, e := page(c)
	if e != nil {
		return nil, e
	}
	return a.store.Changes(ctx, p, n)
}
func (a api) run(ctx context.Context, c *app.RequestContext, _ uint) (any, error) {
	return a.syncer.Run(ctx, c.GetString("actor"))
}
func (a api) status(ctx context.Context, _ *app.RequestContext, _ uint) (any, error) {
	return a.syncer.Status(ctx)
}
func (a api) batches(ctx context.Context, c *app.RequestContext, _ uint) (any, error) {
	p, n, e := page(c)
	if e != nil {
		return nil, e
	}
	return a.store.Batches(ctx, p, n)
}
func (a api) revertBatch(ctx context.Context, c *app.RequestContext, id uint) (any, error) {
	return a.store.RevertBatch(ctx, c.GetString("actor"), id)
}
