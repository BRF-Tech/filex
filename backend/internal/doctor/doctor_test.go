package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/sqlite"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/version"
)

type testStore struct {
	db.Store
	list     []*model.Storage
	appError string
}

func (s *testStore) ListEnabledStorages(context.Context) ([]*model.Storage, error) {
	return s.list, nil
}

func (s *testStore) ListAppPlugins(context.Context) ([]*model.AppPlugin, error) {
	return []*model.AppPlugin{{ID: 7, LastError: s.appError}}, nil
}

func check(t *testing.T, r Report, key string, level Level) {
	t.Helper()
	for _, c := range r.Checks {
		if c.Code == "doctor."+key {
			require.Equal(t, level, c.Level)
			return
		}
	}
	t.Fatalf("missing %s: %v", key, r.Checks)
}

func TestDoctorInstallation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	drv := db.MustGet("sqlite")
	conn, err := drv.Open(ctx, filepath.Join(dir, "doctor.db"))
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, db.Migrate(ctx, drv, conn))
	cfg := config.Default()
	cfg.Upload.StagingDir = dir
	settings, _ := json.Marshal(map[string]string{"path": dir})
	st := &testStore{Store: drv.NewStore(conn), list: []*model.Storage{{ID: 1, Name: "Team files", Driver: "local", ConfigJSON: settings}, {ID: 2, Driver: "missing", ReadOnly: true}}}
	d := Runner{Config: cfg, Driver: drv, Conn: conn, Store: st}
	before := names(t, dir)
	r := d.Run(ctx, "en", true)
	require.Equal(t, OK, r.Level, "%v", r.Checks)
	check(t, r, "storage_ok", OK)
	check(t, r, "storage_readonly", OK)
	require.Equal(t, "Team files", find(t, r, "storage_ok").Name, "a storage is named for people, its id kept for scripts")
	require.Equal(t, "1", find(t, r, "storage_ok").Subject)
	// A run leaves nothing: not the probe, not a bin it had to make (#237).
	require.Equal(t, before, names(t, dir))
	require.NoDirExists(t, filepath.Join(dir, syspath.Thumbs))
	require.NoDirExists(t, filepath.Join(dir, syspath.Trash))
	// A bin that was there stays, with what is in it and nothing more.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, syspath.Trash), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, syspath.Trash, "kept.bin"), []byte("x"), 0o600))
	r = d.Run(ctx, "en", true)
	check(t, r, "storage_ok", OK)
	entries, err := os.ReadDir(filepath.Join(dir, syspath.Trash))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "kept.bin", entries[0].Name())
	require.NoError(t, os.RemoveAll(filepath.Join(dir, syspath.Trash)))
	t.Setenv("FILEX_SYNC_INTERVAL", "5m")
	d.Config.Sync.DefaultInterval = 5 * time.Minute
	require.NoError(t, st.UpsertSetting(ctx, "sync.default_interval_minutes", "45"))
	r = d.Run(ctx, "en", true)
	require.Equal(t, Warning, r.Level)
	check(t, r, "settings_drift", Warning)
	st.appError = "sensitive-placeholder"
	st.list[0].ConfigJSON = json.RawMessage(`{"path":"sensitive-placeholder"}`)
	r = d.Run(ctx, "en", true)
	require.Equal(t, Error, r.Level)
	check(t, r, "storage_error", Error)
	check(t, r, "app_error", Warning)
	data, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(data), "sensitive-placeholder")
	_, err = conn.Exec("DELETE FROM goose_db_version WHERE version_id=1")
	require.NoError(t, err)
	r = d.Run(ctx, "en", true)
	check(t, r, "migrations_pending", Error)
	require.Equal(t, Error, r.Level)
}

// names lists a directory's entries, the database files aside.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "doctor.db") {
			out = append(out, e.Name())
		}
	}
	return out
}

func find(t *testing.T, r Report, key string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.Code == "doctor."+key {
			return c
		}
	}
	t.Fatalf("missing %s: %v", key, r.Checks)
	return Check{}
}

// brokenDisk is an object store with no bin yet: Stat finds nothing.
type brokenDisk struct {
	storage.Driver
	deleted    string
	failDelete bool
}

func (*brokenDisk) Stat(context.Context, string) (storage.Object, error) {
	return storage.Object{}, storage.ErrNotFound
}

func (*brokenDisk) Capabilities() storage.Capabilities {
	return storage.Capabilities{Read: true, Write: true, Delete: true}
}

func (*brokenDisk) Write(context.Context, string, io.Reader, int64) error { return nil }

func (*brokenDisk) Read(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("read failed")
}

func (d *brokenDisk) Delete(_ context.Context, p string) error {
	d.deleted = p
	if d.failDelete {
		return errors.New("cleanup failed")
	}
	return nil
}

func TestDoctorCleansAfterReadFailure(t *testing.T) {
	d := &brokenDisk{}
	l, k := roundTrip(context.Background(), d, nil)
	require.Equal(t, Error, l)
	require.Equal(t, "storage_error", k)
	require.True(t, syspath.Hidden(d.deleted))
	require.NotEmpty(t, d.deleted)
	d.failDelete = true
	_, k = roundTrip(context.Background(), d, nil)
	require.Equal(t, "storage_cleanup", k)
}

type unwritable struct{ brokenDisk }

func (*unwritable) Write(context.Context, string, io.Reader, int64) error {
	return errors.New("write refused")
}

func TestDoctorUnwritable(t *testing.T) {
	d := &unwritable{}
	level, key := roundTrip(context.Background(), d, nil)
	require.Equal(t, Error, level)
	require.Equal(t, "storage_error", key)
	require.True(t, syspath.Hidden(d.deleted))
}

// dirDisk has real directories and no rmdir: a bin the probe made is taken
// away with Delete, and only while it lists empty.
type dirDisk struct {
	storage.Driver
	files   map[string]bool
	hasBin  bool
	deletes []string
}

func (*dirDisk) Capabilities() storage.Capabilities {
	return storage.Capabilities{Read: true, Write: true, Delete: true}
}

func (d *dirDisk) Stat(_ context.Context, p string) (storage.Object, error) {
	if p == syspath.Trash && d.hasBin {
		return storage.Object{Path: p, Kind: storage.KindDirectory}, nil
	}
	return storage.Object{}, storage.ErrNotFound
}

func (d *dirDisk) List(_ context.Context, p string) ([]storage.Object, error) {
	var out []storage.Object
	for f := range d.files {
		if strings.HasPrefix(f, p+"/") {
			out = append(out, storage.Object{Path: f})
		}
	}
	return out, nil
}

func (d *dirDisk) Write(_ context.Context, p string, r io.Reader, _ int64) error {
	d.hasBin = true
	d.files[p] = true
	return nil
}

func (d *dirDisk) Read(_ context.Context, p string) (io.ReadCloser, error) {
	return nil, errors.New("not kept")
}

func (d *dirDisk) Delete(_ context.Context, p string) error {
	d.deletes = append(d.deletes, p)
	if p == syspath.Trash {
		d.hasBin = false
	}
	delete(d.files, p)
	return nil
}

func TestDoctorRemovesOnlyAnEmptyBinItMade(t *testing.T) {
	d := &dirDisk{files: map[string]bool{}}
	roundTrip(context.Background(), d, nil)
	require.Len(t, d.deletes, 2, "the probe, then the bin it made")
	require.Equal(t, syspath.Trash, d.deletes[1])
	require.False(t, d.hasBin)

	// A bin that was there is not the probe's to take away.
	d = &dirDisk{files: map[string]bool{}, hasBin: true}
	roundTrip(context.Background(), d, nil)
	require.Len(t, d.deletes, 1)
	require.True(t, d.hasBin)

	// A file deleted meanwhile went into the bin the probe made: it stays.
	d = &dirDisk{files: map[string]bool{}}
	d.files[syspath.Trash+"/someone.txt"] = true
	roundTrip(context.Background(), d, nil)
	require.Len(t, d.deletes, 1)
	require.True(t, d.files[syspath.Trash+"/someone.txt"])
}

// slowDisk answers nothing until the run is out of time.
type slowDisk struct{ brokenDisk }

func (*slowDisk) Init(ctx context.Context, _ map[string]any) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestDoctorReportsStoragesTheBudgetLeft(t *testing.T) {
	storage.Register("doctor-slow", func() storage.Driver { return &slowDisk{} })
	defer storage.Unregister("doctor-slow")
	old, built := budget, version.Version
	budget, version.Version = 300*time.Millisecond, "1.0.0"
	defer func() { budget, version.Version = old, built }()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"releases":[{"version":"2.0.0"}]}`)
	}))
	defer server.Close()
	ctx := context.Background()
	dir := t.TempDir()
	drv := db.MustGet("sqlite")
	conn, err := drv.Open(ctx, filepath.Join(dir, "doctor.db"))
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, db.Migrate(ctx, drv, conn))
	cfg := config.Default()
	cfg.Upload.StagingDir = dir
	cfg.Update.Enabled = true
	cfg.Update.Policy = "notify"
	cfg.Update.ManifestURL = server.URL
	st := &testStore{Store: drv.NewStore(conn), list: []*model.Storage{
		{ID: 1, Name: "Slow", Driver: "doctor-slow"},
		{ID: 2, Name: "After", Driver: "doctor-slow"},
		{ID: 3, Name: "Last", Driver: "doctor-slow"},
	}}
	d := Runner{Config: cfg, Driver: drv, Conn: conn, Store: st}
	start := time.Now()
	r := d.Run(ctx, "en", false)
	require.Less(t, time.Since(start), 20*time.Second)
	var skipped []string
	for _, c := range r.Checks {
		if c.Code == "doctor.storage_skipped" {
			require.Equal(t, Warning, c.Level)
			skipped = append(skipped, c.Name)
		}
		require.NotEqual(t, "doctor.storage_error", c.Code, "a storage the budget left is not reported as failed")
	}
	require.Equal(t, []string{"Slow", "After", "Last"}, skipped, "every storage is in the report")
	require.Equal(t, Warning, r.Level)
	// The feed has a clock of its own: the budget the storages used up is not
	// its answer.
	check(t, r, "feed_new", Warning)
	require.NotEmpty(t, find(t, r, "storage_skipped").Message)
}

func TestDoctorFeed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"releases":[{"version":"2.0.0+sensitive-placeholder"}]}`)
	}))
	defer server.Close()
	d := Runner{}
	d.Config.Update.Enabled = true
	d.Config.Update.Policy = "notify"
	d.Config.Update.ManifestURL = server.URL
	r := Report{Level: OK, Version: "1.0.0"}
	d.feed(context.Background(), &r, true)
	check(t, r, "feed_skipped", OK)
	d.feed(context.Background(), &r, false)
	check(t, r, "feed_new", Warning)
	require.Equal(t, "2.0.0", r.Checks[1].Subject)
}
