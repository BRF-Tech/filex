package server

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"os"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/doctor"
	"github.com/brf-tech/filex/backend/internal/sealstore"
	"github.com/brf-tech/filex/backend/internal/secretbox"
)

func newDoctorHandler(cfg config.Config, drv db.Driver, conn *sql.DB, store db.Store) http.Handler {
	return handlers.NewDoctor(doctor.Runner{Config: cfg, Driver: drv, Conn: conn, Store: store, Seeders: dbSeeders(), InServer: true})
}

// Doctor opens the configured store without running migrations, startup seeds,
// or the server's background workers. The run keeps to its own time budget
// (doctor.Runner.Run); the update feed after it has a wait of its own.
func Doctor(ctx context.Context, cfg config.Config, lang string, offline bool) doctor.Report {
	key, err := secretbox.New(cfg.SecretKey)
	if err != nil {
		return doctor.Failure(lang, "config_error")
	}
	drv, err := db.Get(cfg.DB.Driver)
	if err != nil {
		return doctor.Failure(lang, "config_error")
	}
	// ⚠ SQLite makes a missing database file at the first query: a doctor
	// pointed at the wrong path would leave an empty database there and call
	// it "cannot read". It says the file is missing instead, and makes none.
	if sqliteMissing(cfg.DB.Driver, cfg.DB.DSN) {
		return doctor.Failure(lang, "database_missing")
	}
	conn, err := drv.Open(ctx, cfg.DB.DSN)
	if err != nil {
		return doctor.Failure(lang, "database_error")
	}
	defer conn.Close()
	runner := doctor.Runner{Config: cfg, Driver: drv, Conn: conn, Store: sealstore.New(drv.NewStore(conn), key), Seeders: dbSeeders()}
	return runner.Run(ctx, lang, offline)
}

// sqliteMissing: the driver is SQLite and its database file is not there. Any
// other answer (another driver, an in-memory database, a file that cannot be
// looked at) is left to opening it.
func sqliteMissing(driver, dsn string) bool {
	if driver != "sqlite" {
		return false
	}
	p := sqlitePathFromDSN(dsn)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return errors.Is(err, fs.ErrNotExist)
}
