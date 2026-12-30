// Package dbtest provides minimal DB+model test helpers without depending
// on auth/capability/share — so it is safe to import from the test files
// of those packages without creating an import cycle.
//
// If you need a full HTTP server harness (auth wiring, share service,
// capability probes), use internal/testutil instead.
package dbtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"

	// Register the SQLite driver so MustGet("sqlite") works.
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/sqlite"
)

// dbCounter ensures every NewTestDB call gets a unique DSN. modernc/sqlite
// shares the in-memory cache per `:memory:` connection but each named DSN
// produces a fresh isolated DB even within the same process.
var dbCounter struct {
	sync.Mutex
	n int
}

// NewTestDB opens an in-memory SQLite DB with every migration applied, and returns
// the underlying *sql.DB plus a typed Store. Cleanup is registered via
// t.Cleanup so tests don't have to remember to close.
func NewTestDB(t *testing.T) (*sql.DB, db.Store) {
	t.Helper()

	dbCounter.Lock()
	dbCounter.n++
	id := dbCounter.n
	dbCounter.Unlock()

	dsn := fmt.Sprintf("file:filex_dbtest_%d?mode=memory&cache=shared", id)

	drv := db.MustGet("sqlite")
	conn, err := drv.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("dbtest: open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	if err := LoadMigrated(conn); err != nil {
		t.Fatalf("dbtest: migrate: %v", err)
	}
	return conn, drv.NewStore(conn)
}

// migrated is a database with every migration applied, as SQLite's own bytes.
// It is made once in a test process and copied into each test's database: under
// -race the migrations took about 19 seconds of every test (2026-12-27), and
// what they do is tested in internal/db and by the chain's migrate job.
var migrated = sync.OnceValues(func() ([]byte, error) {
	drv := db.MustGet("sqlite")
	conn, err := drv.Open(context.Background(), "file:filex_test_migrated?mode=memory&cache=shared")
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := db.Migrate(context.Background(), drv, conn); err != nil {
		return nil, err
	}
	var image []byte
	err = rawSQLite(conn, func(c sqliteImage) (err error) {
		image, err = c.Serialize()
		return err
	})
	return image, err
})

// sqliteImage is what the SQLite driver's connection offers for copying a
// whole database.
type sqliteImage interface {
	Serialize() ([]byte, error)
	Deserialize([]byte) error
}

func rawSQLite(pool *sql.DB, do func(sqliteImage) error) error {
	conn, err := pool.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(c any) error {
		image, ok := c.(sqliteImage)
		if !ok {
			return fmt.Errorf("the SQLite driver's %T cannot copy a database", c)
		}
		return do(image)
	})
}

// LoadMigrated makes conn's database a copy of the migrated one. The pool has
// one connection (the SQLite driver's Open), so the copy is all it ever sees.
func LoadMigrated(conn *sql.DB) error {
	image, err := migrated()
	if err != nil {
		return err
	}
	return rawSQLite(conn, func(c sqliteImage) error { return c.Deserialize(image) })
}

// WriteMigrated puts a copy of the migrated database at path, a file that is
// not there yet: for the tests that need SQLite on disk.
func WriteMigrated(path string) error {
	image, err := migrated()
	if err != nil {
		return err
	}
	return os.WriteFile(path, image, 0o600)
}

// HashPassword hashes a test account's password at bcrypt's lowest cost. The
// hash carries its cost, so a sign-in runs the same compare it runs in
// production, only shorter: under -race one compare at the production cost
// takes about a second, and signing in was a quarter of a handlers shard's
// time (2026-12-29). The production cost is authlocal.HashPassword's, held by
// the local driver's own tests.
func HashPassword(plain string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.MinCost)
	return string(h), err
}

func hashPassword(t *testing.T, plain string) string {
	t.Helper()
	h, err := HashPassword(plain)
	if err != nil {
		t.Fatalf("dbtest: hash password: %v", err)
	}
	return h
}

// SeedAdmin creates an admin user with a known password and returns the
// (email, plaintext password) tuple suitable for downstream login helpers.
func SeedAdmin(t *testing.T, store db.Store) (string, string) {
	t.Helper()
	email := "admin@test.local"
	password := "TestAdminPass!1"

	hash := hashPassword(t, password)
	if _, err := store.CreateUser(context.Background(), email, hash, model.RoleAdmin, "en", "UTC"); err != nil {
		t.Fatalf("dbtest: create admin: %v", err)
	}
	return email, password
}

// SeedRegularUser creates a non-admin user with the supplied credentials.
func SeedRegularUser(t *testing.T, store db.Store, email, password string) {
	t.Helper()
	hash := hashPassword(t, password)
	if _, err := store.CreateUser(context.Background(), email, hash, model.RoleUser, "en", "UTC"); err != nil {
		t.Fatalf("dbtest: create user: %v", err)
	}
}

// SeedUserWithRole creates a user with an explicit role and returns the
// generated user ID. Useful when tests need a specific role beyond the two
// helpers above.
func SeedUserWithRole(t *testing.T, store db.Store, email, password, role string) int64 {
	t.Helper()
	hash := hashPassword(t, password)
	user, err := store.CreateUser(context.Background(), email, hash, role, "en", "UTC")
	if err != nil {
		t.Fatalf("dbtest: create user(%s, role=%s): %v", email, role, err)
	}
	return user.ID
}

// TmpFilePath returns a path inside t.TempDir() suitable for file create.
func TmpFilePath(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(t.TempDir(), name)
}

// ReadJSON decodes resp.Body into out. Calls t.Fatal on decode failure.
func ReadJSON(t *testing.T, resp *http.Response, out any) {
	t.Helper()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("dbtest: decode json: %v", err)
	}
}

// SettingFails is store with one setting that cannot be read: GetSetting(key)
// answers err, and everything else is store's own. It is how a test makes a
// decision that reads a setting (e2e.policy, say) undecidable.
func SettingFails(store db.Store, key string, err error) db.Store {
	return &settingFails{Store: store, key: key, err: err}
}

type settingFails struct {
	db.Store
	key string
	err error
}

func (s *settingFails) GetSetting(ctx context.Context, key string) (string, error) {
	if key == s.key {
		return "", s.err
	}
	return s.Store.GetSetting(ctx, key)
}

// ApproveE2E leaves what the requests service leaves when an administrator
// approves userID's request to encrypt as kind (model.E2ERequestFolder or
// E2ERequestFile) at path on storageID: an approved row, good for a day. path
// is where the rule looks for it (e2epolicy.ApprovalPath): the folder itself
// for an encrypted folder, the folder a `.fxe` goes into for a file.
func ApproveE2E(t *testing.T, store db.Store, userID, storageID int64, path, kind string) *model.E2ERequest {
	t.Helper()
	ctx := context.Background()
	expires := time.Now().UTC().Add(24 * time.Hour)
	r, err := store.CreateE2ERequest(ctx, &model.E2ERequest{
		UserID: userID, StorageID: storageID, Path: path, Kind: kind, Reason: "test", ExpiresAt: expires,
	})
	if err != nil {
		t.Fatalf("dbtest: e2e request: %v", err)
	}
	decided := time.Now().UTC()
	r.Status, r.DecidedAt, r.ExpiresAt = model.E2ERequestApproved, &decided, expires
	if ok, err := store.UpdateE2ERequest(ctx, r, model.E2ERequestPending); err != nil || !ok {
		t.Fatalf("dbtest: approve e2e request: %v (updated=%v)", err, ok)
	}
	return r
}

// E2EStatus is request id's status now: approved until a create spends it,
// used after.
func E2EStatus(t *testing.T, store db.Store, id int64) string {
	t.Helper()
	r, err := store.GetE2ERequest(context.Background(), id)
	if err != nil {
		t.Fatalf("dbtest: e2e request %d: %v", id, err)
	}
	return r.Status
}
