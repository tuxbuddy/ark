package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"time"

	"github.com/oekit/bootstrap"
	oehertz "github.com/oekit/hertz"
	"github.com/oekit/logx"

	"github.com/tuxbuddy/ark/internal/cmdb"
	"github.com/tuxbuddy/ark/internal/config"
	"github.com/tuxbuddy/ark/internal/identity"
	"github.com/tuxbuddy/ark/internal/source"
	"github.com/tuxbuddy/ark/internal/web"
)

func main() {
	demo := flag.Bool("demo", false, "local demo, sample data in memory only")
	configPath := flag.String("config", "", "YAML config file (default: etc/config.yaml or etc/config-${ARK_ENV:-local}.yaml; ARK_* env overrides YAML)")
	schema := flag.String("schema", "auto", "auto, migrate (MySQL, then exit), or prepared (no schema changes)")
	flag.Parse()
	if err := run(*demo, *configPath, *schema); err != nil {
		logx.Error("ark startup failed", "error", err)
		os.Exit(1)
	}
}
func run(demo bool, configPath, schema string) error {
	if schema == "migrate" && !demo && configPath == "" {
		return migrateMySQL()
	}
	if schema != "auto" && (schema != "prepared" || demo) {
		return errors.New("invalid schema mode or incompatible demo/config options")
	}
	openStore, openAuth := cmdb.New, identity.New
	if schema == "prepared" {
		openStore, openAuth = cmdb.Prepared, identity.Prepared
	}

	cfg, err := config.LoadWithOptions(demo, config.LoadOptions{Path: configPath})
	if err != nil {
		return err
	}
	b, err := bootstrap.New(bootstrap.WithServiceName("ark"))
	if err != nil {
		return err
	}
	return b.Run(func(app *bootstrap.App) error {
		if cfg.Driver == "sqlite" && cfg.DSN != ":memory:" {
			if err := os.MkdirAll(filepath.Dir(cfg.DSN), 0700); err != nil {
				return err
			}
		}
		db, err := cmdb.Open(cfg.Driver, cfg.DSN)
		if err != nil {
			return err
		}
		pool, err := db.DB()
		if err != nil {
			return err
		}
		app.AddResource("database", func(context.Context) error { return pool.Close() })
		store, err := openStore(db)
		if err != nil {
			return err
		}
		auth, err := openAuth(app.Context(), db, cfg)
		if err != nil {
			return err
		}
		if cfg.Demo {
			store.AllowDemoWebhooks()
			if err = store.SeedDemo(app.Context()); err != nil {
				return err
			}
		} else {
			app.GoBackground("sessions", auth.Cleanup)
		}
		syncer := source.New(store, cfg.Endpoint, cfg.APIKey)
		if err = syncer.EnableInventory(cfg.ManageSource, cfg.Bindings); err != nil {
			return err
		}
		if cfg.ProjectKeyDir != "" {
			if err = syncer.EnableProjectKeys(cfg.ProjectKeyDir, cfg.SyncProjects); err != nil {
				return err
			}
		}
		if cfg.KubernetesKeyDir != "" {
			if err = syncer.EnableKubernetes(cfg.KubernetesKeyDir); err != nil {
				return err
			}
		}
		h, err := web.New(cfg, store, syncer, auth)
		if err != nil {
			return err
		}
		if syncer.Enabled() {
			app.GoBackground("sync", func(ctx context.Context) { syncer.Loop(ctx, cfg.Interval) })
		}
		app.GoBackground("subscription-outbox", func(ctx context.Context) { store.DispatchLoop(ctx, 5*time.Second) })
		oehertz.RunServer(app, "ark", h, oehertz.WithOnReady(func(ctx context.Context) { app.Ready() }))
		<-app.Context().Done()
		return nil
	})
}
