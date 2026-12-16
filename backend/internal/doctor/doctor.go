// Package doctor runs the same operator checks from the CLI and the server.
// Never put a driver error, configuration value, URL or app log into a report.
package doctor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/diskfree"
	"github.com/brf-tech/filex/backend/internal/instancesettings"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/update"
	"github.com/brf-tech/filex/backend/internal/version"
)

type Level string

const (
	OK      Level = "ok"
	Warning Level = "warning"
	Error   Level = "error"
)

type Check struct {
	Code    string `json:"code"`
	Level   Level  `json:"level"`
	Subject string `json:"subject,omitempty"`
	// Name is what people call the subject: a storage's name, where Subject
	// keeps its id for scripts.
	Name    string `json:"name,omitempty"`
	Message string `json:"message"`
}

type Report struct {
	Level   Level   `json:"level"`
	Version string  `json:"version"`
	Checks  []Check `json:"checks"`
	lang    string
}

func (r *Report) add(level Level, key, subject string) {
	if level == Error || r.Level == OK {
		r.Level = level
	}
	code := "doctor." + key
	r.Checks = append(r.Checks, Check{Code: code, Level: level, Subject: subject, Message: srvtext.Text(r.lang, "server."+code, nil)})
}

// addStorage reports on one storage: its id as the subject, its name for
// people.
func (r *Report) addStorage(level Level, key string, st *model.Storage) {
	r.add(level, key, strconv.FormatInt(st.ID, 10))
	r.Checks[len(r.Checks)-1].Name = st.Name
}

func Failure(lang, key string) Report {
	r := Report{Version: version.Version, lang: lang}
	r.add(Error, key, "")
	return r
}

type Runner struct {
	Config   config.Config // before instance settings have overwritten seeds
	Driver   db.Driver
	Conn     *sql.DB
	Store    db.Store
	Seeders  []dbsetting.Seeder
	InServer bool
}

// budget is how long a run may spend on the installation's checks. A storage
// still unchecked when it runs out is reported as skipped (a warning), never
// left out of the report. A variable for the tests only.
var budget = 2 * time.Minute

// feedWait bounds the update feed's request on a clock of its own: a run whose
// storages used up the budget still asks the feed.
const feedWait = 20 * time.Second

func (d Runner) Run(ctx context.Context, lang string, offline bool) Report {
	r := Report{Level: OK, Version: version.Version, lang: lang}
	d.checks(ctx, &r)
	feed, cancel := context.WithTimeout(ctx, feedWait)
	defer cancel()
	d.feed(feed, &r, offline)
	return r
}

func (d Runner) checks(ctx context.Context, r *Report) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	free, err := diskfree.Free(d.Config.Upload.StagingDir)
	switch {
	case err != nil || free == 0:
		r.add(Error, "staging_error", "")
	case free < 100<<20:
		r.add(Warning, "staging_low", strconv.FormatUint(free, 10))
	default:
		r.add(OK, "staging_ok", strconv.FormatUint(free, 10))
	}
	// An older schema may not even have the app or storage columns we read.
	n, err := pending(ctx, d.Driver, d.Conn)
	switch {
	case err != nil:
		r.add(Error, "database_error", "")
	case n > 0:
		r.add(Error, "migrations_pending", strconv.Itoa(n))
	default:
		r.add(OK, "migrations_ok", "")
		settings := &settingReader{Getter: d.Store}
		drifts := append(dbsetting.DriftOf(ctx, settings, d.Seeders...), instancesettings.Drifts(ctx, settings, &d.Config)...)
		if settings.failed {
			r.add(Error, "database_error", "")
		} else if len(drifts) == 0 {
			r.add(OK, "settings_ok", "")
		}
		for _, drift := range drifts {
			r.add(Warning, "settings_drift", drift.Key)
		}
		d.apps(ctx, r)
		list, err := d.Store.ListEnabledStorages(ctx)
		if err != nil {
			r.add(Error, "database_error", "")
		}
		for i, st := range list {
			if ctx.Err() != nil {
				for _, rest := range list[i:] {
					r.addStorage(Warning, "storage_skipped", rest)
				}
				break
			}
			level, key := probe(ctx, st, d.InServer)
			if key == "storage_error" && ctx.Err() != nil {
				// Cut short by the budget, not refused by the storage.
				level, key = Warning, "storage_skipped"
			}
			r.addStorage(level, key, st)
		}
	}
}

// Startup drift checks tolerate unreadable rows; a diagnostic must distinguish
// an absent seed from a failed lookup before reporting the settings as healthy.
type settingReader struct {
	dbsetting.Getter
	failed bool
}

func (s *settingReader) GetSetting(ctx context.Context, key string) (string, error) {
	v, err := s.Getter.GetSetting(ctx, key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.failed = true
	}
	return v, err
}

// Read the goose ledger, including gaps, without switching goose's process-wide
// dialect/FS or creating the version table on an uninitialised database.
func pending(ctx context.Context, drv db.Driver, conn *sql.DB) (int, error) {
	rows, err := conn.QueryContext(ctx, "SELECT version_id, is_applied FROM goose_db_version ORDER BY id")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	applied := map[int64]bool{}
	for rows.Next() {
		var id int64
		var yes bool
		if err := rows.Scan(&id, &yes); err != nil {
			return 0, err
		}
		applied[id] = yes
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	files, err := fs.Glob(drv.MigrationsFS(), "*.sql")
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range files {
		id, err := goose.NumericComponent(name)
		if err != nil {
			return 0, err
		}
		if !applied[id] {
			n++
		}
	}
	return n, nil
}

func (d Runner) apps(ctx context.Context, r *Report) {
	apps, err := d.Store.ListAppPlugins(ctx)
	plugins, perr := d.Store.ListPlugins(ctx)
	if err != nil || perr != nil {
		r.add(Error, "database_error", "")
		return
	}
	before := len(r.Checks)
	for _, app := range apps {
		if app.LastError != "" {
			r.add(Warning, "app_error", fmt.Sprintf("app:%d", app.ID))
		}
	}
	for _, p := range plugins {
		if p.LastError != "" {
			r.add(Warning, "app_error", fmt.Sprintf("plugin:%d", p.ID))
		}
	}
	if before == len(r.Checks) {
		r.add(OK, "apps_ok", "")
	}
}

func (d Runner) feed(ctx context.Context, r *Report, offline bool) {
	cfg := d.Config.Update
	if offline || !cfg.Enabled || update.ParsePolicy(cfg.Policy) == update.PolicyOff {
		r.add(OK, "feed_skipped", "")
		return
	}
	cur, err := update.ParseVersion(r.Version)
	if err != nil || cur.Pre == "dev" {
		r.add(OK, "feed_dev", "")
		return
	}
	// Use the updater's parser/order without touching its notification state.
	man, err := update.Fetch(ctx, nil, cfg.ManifestURL, r.Version)
	rel, ok := man.Latest()
	if err != nil || !ok {
		r.add(Warning, "feed_error", "")
		return
	}
	latest, _ := update.ParseVersion(rel.Version)
	// The feed may carry arbitrary build metadata. Only emit numeric components.
	target := fmt.Sprintf("%d.%d.%d", latest.Major, latest.Minor, latest.Patch)
	if cur.Newer(latest) {
		r.add(Warning, "feed_new", target)
	} else {
		r.add(OK, "feed_ok", target)
	}
}
