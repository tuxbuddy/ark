package main

import (
	"errors"
	"os"

	"github.com/tuxbuddy/ark/internal/cmdb"
	"github.com/tuxbuddy/ark/internal/identity"
)

// Run once before a rolling deployment, with a separate database credential.
// This path does not load any application secrets or start the sync loop.
func migrateMySQL() error {
	if os.Getenv("ARK_DB_DRIVER") != "mysql" || os.Getenv("ARK_DB_DSN") == "" {
		return errors.New("migration requires ARK_DB_DRIVER=mysql and ARK_DB_DSN")
	}
	db, err := cmdb.Open("mysql", os.Getenv("ARK_DB_DSN"))
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	if err = cmdb.Migrate(db); err != nil {
		return err
	}
	return identity.Migrate(db)
}
