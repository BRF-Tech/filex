package versioning_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

const day = 24 * time.Hour

// history is versions taken at the given moments, the way the store lists
// them: newest first, the id rising with the time.
func history(at ...time.Time) []*model.NodeVersion {
	out := make([]*model.NodeVersion, len(at))
	for i, a := range at { // at is oldest first
		out[len(at)-1-i] = &model.NodeVersion{ID: int64(i + 1), VersionN: i + 1, CreatedAt: a}
	}
	return out
}

func idsOf(vs []*model.NodeVersion) map[int64]bool {
	m := map[int64]bool{}
	for _, v := range vs {
		m[v.ID] = true
	}
	return m
}

// The attack of GitHub #213: a program rewrites one file a thousand times
// within the hour. The version from before it stays.
func TestBeyond_AThousandWritesDoNotPushTheGoodVersionOut(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 30, 0, 0, time.UTC)
	hour := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	var at []time.Time
	for i := 0; i < 1000; i++ {
		at = append(at, hour.Add(time.Duration(i)*3*time.Second))
	}
	gone := idsOf(versioning.Beyond(history(at...), 20, 30*day, now))
	assert.False(t, gone[1], "the content from before the hour was let go")
	assert.Len(t, gone, 979, "20 newest and the first of the hour stay")

	// The next pass finds the same first: nothing else goes.
	assert.Len(t, versioning.Beyond(history(at...), 20, 0, now), 980, "with the period off it is the newest 20")
}

func TestBeyond_HoursThenDaysThenNothing(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var at []time.Time
	// Every quarter of an hour for 40 days.
	for a := now.Add(-40 * day); a.Before(now); a = a.Add(15 * time.Minute) {
		at = append(at, a)
	}
	all := history(at...)
	gone := idsOf(versioning.Beyond(all, 0, 30*day, now))
	hours, days := 0, 0
	for _, v := range all {
		if gone[v.ID] {
			continue
		}
		age := now.Sub(v.CreatedAt)
		require.Less(t, age, 30*day, "kept beyond the period: %s", v.CreatedAt)
		require.Zero(t, v.CreatedAt.Minute(), "kept something else than the first of an hour: %s", v.CreatedAt)
		if age < 48*time.Hour {
			hours++
		} else {
			require.Zero(t, v.CreatedAt.Hour(), "kept something else than the first of a day: %s", v.CreatedAt)
			days++
		}
	}
	assert.Equal(t, 47, hours) // 48 h ago exactly is outside
	assert.Equal(t, 28, days)  // 18 December back to 21 November

	// Passes one after another, a day apart, keep what one pass would.
	left := all
	for p := 0; p < 3; p++ {
		drop := idsOf(versioning.Beyond(left, 0, 30*day, now.Add(time.Duration(p)*time.Hour)))
		var next []*model.NodeVersion
		for _, v := range left {
			if !drop[v.ID] {
				next = append(next, v)
			}
		}
		left = next
	}
	for _, v := range left {
		assert.Zero(t, v.CreatedAt.Minute())
	}
	assert.GreaterOrEqual(t, len(left), 70)
}

func TestBeyond_KeepNIsUntouched(t *testing.T) {
	now := time.Now()
	vs := history(now.Add(-300*day), now.Add(-200*day), now.Add(-100*day))
	assert.Empty(t, versioning.Beyond(vs, 3, 30*day, now))
	assert.Empty(t, versioning.Beyond(vs, 5, 30*day, now))
	assert.Len(t, versioning.Beyond(vs, 1, 30*day, now), 2)
}

// ── on a storage ───────────────────────────────────────────────────────────

type protectRig struct {
	conn  *sql.DB
	store db.Store
	svc   *versioning.Service
	drv   *local.Driver
	st    *model.Storage
	root  string
}

func newProtectRig(t *testing.T) *protectRig {
	t.Helper()
	ctx := context.Background()
	conn, store := testutil.NewTestDB(t)
	r := &protectRig{conn: conn, store: store, drv: &local.Driver{}, root: t.TempDir()}
	require.NoError(t, r.drv.Init(ctx, map[string]any{"root": r.root}))
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/data", Enabled: true})
	require.NoError(t, err)
	r.st = st
	r.svc = versioning.New(store, func(int64) (storage.Driver, error) { return r.drv, nil })
	require.NoError(t, recovery.Begin(ctx, store))
	return r
}

func (r *protectRig) file(t *testing.T, rel, body string) *model.Node {
	t.Helper()
	abs := filepath.Join(r.root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte(body), 0o644))
	n, err := r.store.CreateNode(context.Background(), &model.Node{
		StorageID: r.st.ID, Name: filepath.Base(rel), Path: "/" + rel, PathHash: pathkey.Hash(r.st.ID, "/"+rel),
		Type: model.NodeTypeFile, Size: int64(len(body)),
	})
	require.NoError(t, err)
	return n
}

func (r *protectRig) version(t *testing.T, n *model.Node, body string) *model.NodeVersion {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.root, filepath.FromSlash(n.Path)), []byte(body), 0o644))
	_, err := r.svc.Snapshot(context.Background(), n.ID)
	require.NoError(t, err)
	vs, err := r.store.ListNodeVersions(context.Background(), n.ID)
	require.NoError(t, err)
	return vs[0]
}

func (r *protectRig) there(key string) bool {
	_, err := os.Stat(filepath.Join(r.root, filepath.FromSlash(key)))
	return err == nil
}

func TestSnapshot_KeepsTheFirstOfTheHourBeyondKeepN(t *testing.T) {
	ctx := context.Background()
	r := newProtectRig(t)
	require.NoError(t, r.store.UpsertSetting(ctx, versioning.SettingKeyKeepN, "3"))
	n := r.file(t, "a.txt", "0")
	first := r.version(t, n, "good")
	for i := 0; i < 12; i++ {
		r.version(t, n, "bad "+strconv.Itoa(i))
	}
	vs, err := r.store.ListNodeVersions(ctx, n.ID)
	require.NoError(t, err)
	// 4, or 5 when the hour turned while the test ran.
	assert.GreaterOrEqual(t, len(vs), 4)
	assert.LessOrEqual(t, len(vs), 5)
	assert.Equal(t, first.ID, vs[len(vs)-1].ID, "the content from before went")
	assert.True(t, r.there(first.StorageKey))

	// Off: the newest keep_n, as ever.
	require.NoError(t, recovery.Set(ctx, r.store, 0))
	r.version(t, n, "last")
	vs, err = r.store.ListNodeVersions(ctx, n.ID)
	require.NoError(t, err)
	assert.Len(t, vs, 3)
	assert.False(t, r.there(first.StorageKey))
}

// Issue #666 and its end: kept, out of the way, and gone when the period is.
func TestLetGo_KeepsUntilThePeriodIsOver(t *testing.T) {
	ctx := context.Background()
	r := newProtectRig(t)
	n := r.file(t, "docs/a.txt", "0")
	v := r.version(t, n, "good")

	require.Empty(t, versioning.LetGo(ctx, r.store, n), "keys to delete were answered")
	require.NoError(t, r.store.HardDeleteNode(ctx, n.ID))
	require.True(t, r.there(v.StorageKey))
	has, err := r.store.HasKeptVersions(ctx, r.st.ID)
	require.NoError(t, err)
	require.True(t, has)

	gone, err := r.svc.ExpireKept(ctx)
	require.NoError(t, err)
	assert.Zero(t, gone)
	assert.True(t, r.there(v.StorageKey), "expired before the period was over")

	_, err = r.conn.Exec(`UPDATE kept_versions SET dropped_at=?`, time.Now().Add(-31*day).Unix())
	require.NoError(t, err)
	gone, err = r.svc.ExpireKept(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, gone)
	assert.False(t, r.there(v.StorageKey), "its content stayed on the storage")
	assert.False(t, r.there(filepath.ToSlash(filepath.Dir(v.StorageKey))), "its empty folder stayed")
}

func TestLetGo_OffAnswersTheKeysAsBefore(t *testing.T) {
	ctx := context.Background()
	r := newProtectRig(t)
	require.NoError(t, recovery.Set(ctx, r.store, 0))
	n := r.file(t, "a.txt", "0")
	v := r.version(t, n, "x")
	assert.Equal(t, []string{v.StorageKey}, versioning.LetGo(ctx, r.store, n))
}

func TestDropKeptUnder_TakesTheFolderAndNothingBesideIt(t *testing.T) {
	ctx := context.Background()
	r := newProtectRig(t)
	keys := map[string]string{}
	for _, rel := range []string{"Müşteri/a.txt", "Müşteri/alt/b.txt", "Müşteri 2/c.txt"} {
		n := r.file(t, rel, "0")
		keys[rel] = r.version(t, n, "x").StorageKey
		versioning.LetGo(ctx, r.store, n)
		require.NoError(t, r.store.HardDeleteNode(ctx, n.ID))
	}
	gone, err := r.svc.DropKeptUnder(ctx, r.st.ID, "Müşteri")
	require.NoError(t, err)
	assert.Equal(t, 2, gone)
	assert.False(t, r.there(keys["Müşteri/a.txt"]))
	assert.False(t, r.there(keys["Müşteri/alt/b.txt"]))
	assert.True(t, r.there(keys["Müşteri 2/c.txt"]))
}

// The daily job with keep_n unset lets go of what only the period held, and
// leaves a history that is older than the period alone.
func TestRetention_WithoutKeepNTouchesOnlyWhatThePeriodTook(t *testing.T) {
	ctx := context.Background()
	r := newProtectRig(t)
	n := r.file(t, "a.txt", "0")
	add := func(count int, at time.Time) {
		vs, err := r.store.ListNodeVersions(ctx, n.ID)
		require.NoError(t, err)
		for i := 1; i <= count; i++ {
			v, err := r.store.CreateNodeVersion(ctx, &model.NodeVersion{NodeID: n.ID, VersionN: len(vs) + i,
				StorageKey: ".versions/" + strconv.FormatInt(n.ID, 10) + "/" + strconv.Itoa(len(vs)+i)})
			require.NoError(t, err)
			_, err = r.conn.Exec(`UPDATE node_versions SET created_at=? WHERE id=?`, at.UTC().Format("2006-01-02 15:04:05"), v.ID)
			require.NoError(t, err)
		}
	}
	now := time.Now()
	add(30, now.Add(-300*day)) // from a time keep_n was larger
	require.NoError(t, r.store.UpsertSetting(ctx, recovery.SettingKeySince, strconv.FormatInt(now.Add(-60*day).UnixMilli(), 10)))
	add(5, now.Add(-50*day))
	add(20, now.Add(-day))

	res, err := r.svc.RunRetentionOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 5, res.Deleted)
	vs, err := r.store.ListNodeVersions(ctx, n.ID)
	require.NoError(t, err)
	assert.Len(t, vs, 50)

	require.NoError(t, recovery.Set(ctx, r.store, 0))
	res, err = r.svc.RunRetentionOnce(ctx)
	require.NoError(t, err)
	assert.Zero(t, res.Deleted, "off and unset: the job is off, as before")
}
