package db_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	filexsync "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// What is given back to an account when a row goes for good: exactly what the
// row held, once, whoever else is deleting it at the same time.

type releaseFix struct {
	t     *testing.T
	raw   db.Store
	store *quotastore.Store
	st    *model.Storage
	drv   storage.Driver
	root  string
	users []int64
}

func onReleaseEngines(t *testing.T, fn func(f *releaseFix)) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			conn, drv := openMigrated(t, e)
			raw := drv.NewStore(conn)
			f := &releaseFix{t: t, raw: raw, store: quotastore.New(history.New(raw)), root: t.TempDir()}
			disk := &local.Driver{}
			require.NoError(t, disk.Init(context.Background(), map[string]any{"root": f.root}))
			f.drv = disk
			cfg, err := json.Marshal(map[string]any{"root": f.root})
			require.NoError(t, err)
			f.st, err = raw.CreateStorage(context.Background(), &model.Storage{
				Name: "main", Driver: "local", MountPath: "/main", ConfigJSON: cfg, SyncMode: model.SyncModeOnDemand, Enabled: true,
			})
			require.NoError(t, err)
			for i := range 3 {
				u, err := raw.CreateUser(context.Background(), fmt.Sprintf("u%d@example.com", i), "hash", model.RoleUser, "en", "UTC")
				require.NoError(t, err)
				f.users = append(f.users, u.ID)
			}
			fn(f)
		})
	}
}

func (f *releaseFix) row(user int64, parent *model.Node, p string, kind model.NodeType, size int64) *model.Node {
	n := &model.Node{StorageID: f.st.ID, Name: filepath.Base(p), Path: p, PathHash: pathkey.Hash(f.st.ID, p), StorageKey: p, Type: kind, Size: size}
	if parent != nil {
		n.ParentID = &parent.ID
	}
	n, err := f.store.CreateNode(quotastore.WithOwner(context.Background(), user), n)
	require.NoError(f.t, err)
	return n
}

func (f *releaseFix) usage() []int64 {
	var out []int64
	for _, u := range f.users {
		used, _, err := f.raw.GetUserUsage(context.Background(), u)
		require.NoError(f.t, err)
		out = append(out, used)
	}
	return out
}

func TestHardDelete_GivesBackWhatTheRowHeld(t *testing.T) {
	onReleaseEngines(t, func(f *releaseFix) {
		ctx := context.Background()
		a, b, c := f.users[0], f.users[1], f.users[2]
		dir := f.row(a, nil, "/d", model.NodeTypeDirectory, 0)
		sub := f.row(a, dir, "/d/sub", model.NodeTypeDirectory, 0)
		f.row(a, dir, "/d/1", model.NodeTypeFile, 10)
		f.row(b, sub, "/d/sub/2", model.NodeTypeFile, 200)
		one := f.row(c, nil, "/one", model.NodeTypeFile, 3000)
		kept := f.row(c, nil, "/kept", model.NodeTypeFile, 40000)
		require.Equal(f.t, []int64{10, 200, 43000}, f.usage())

		// Rolled back: the row is there, and so are its bytes.
		stop := errors.New("stop")
		require.ErrorIs(f.t, f.store.WithTx(ctx, func(ctx context.Context) error {
			if err := f.store.HardDeleteNode(ctx, one.ID); err != nil {
				return err
			}
			return stop
		}), stop)
		assert.Equal(f.t, []int64{10, 200, 43000}, f.usage())

		// The size it has when it goes, not the one somebody read before.
		require.NoError(f.t, f.store.UpdateNodeMeta(ctx, one.ID, 5000, "", "e", time.Now()))
		require.NoError(f.t, f.store.HardDeleteNode(ctx, one.ID))
		require.NoError(f.t, f.store.HardDeleteNode(ctx, one.ID))
		assert.Equal(f.t, []int64{10, 200, 40000}, f.usage())

		// A folder's row takes the rows below it along: theirs too.
		require.NoError(f.t, f.store.HardDeleteNode(ctx, dir.ID))
		assert.Equal(f.t, []int64{0, 0, 40000}, f.usage())
		_, err := f.raw.GetNode(ctx, kept.ID)
		require.NoError(f.t, err)
	})
}

// Transactions of many rows of several accounts, and purges of the same rows
// one by one, each in an order of its own.
func TestHardDelete_ManyAtOnceOnTheSameRows(t *testing.T) {
	onReleaseEngines(t, func(f *releaseFix) {
		ctx := context.Background()
		for round := range 6 {
			var rows []*model.Node
			for i := range 60 {
				rows = append(rows, f.row(f.users[i%3], nil, fmt.Sprintf("/r%d-%d", round, i), model.NodeTypeFile, int64(1000+i)))
			}
			var kept []int64
			for i, u := range f.users {
				f.row(u, nil, fmt.Sprintf("/kept%d-%d", round, i), model.NodeTypeFile, 7)
				kept = append(kept, int64(7*(round+1)))
			}
			var wg sync.WaitGroup
			for from := range 2 { // two scans, that meet different accounts first
				wg.Go(func() {
					for i := from * 30; i < 60+from*30; i += 20 {
						assert.NoError(f.t, f.store.WithTx(ctx, func(ctx context.Context) error {
							for k := range 20 {
								if err := f.store.HardDeleteNode(ctx, rows[(i+k)%60].ID); err != nil {
									return err
								}
							}
							return nil
						}))
					}
				})
			}
			for range 4 {
				order := rand.Perm(60)
				wg.Go(func() {
					for _, i := range order {
						assert.NoError(f.t, f.store.HardDeleteNode(ctx, rows[i].ID))
					}
				})
			}
			within(f.t, 2*time.Minute, wg.Wait)
			require.Equal(f.t, kept, f.usage(), "round %d", round)
		}
	})
}

// The real scan drops the rows of folders that are gone from the disk while
// the trash is emptied and its entries are purged one by one.
func TestTrashAndScanOnTheSameRows_TheUsageIsExact(t *testing.T) {
	onReleaseEngines(t, func(f *releaseFix) {
		ctx := context.Background()
		for i := range 80 {
			require.NoError(f.t, os.WriteFile(filepath.Join(f.root, fmt.Sprintf("stays%d.txt", i)), []byte("x"), 0o600))
		}
		w := filexsync.New(f.store)
		require.NoError(f.t, w.AddStorage(ctx, f.st))
		f.t.Cleanup(w.Stop)
		require.NoError(f.t, w.Trigger(ctx, f.st.ID))
		bin := trash.New(f.store, func(int64) (storage.Driver, error) { return f.drv, nil }, f.store.Quota())

		byScan, byTrash := 0, 0
		for round := range 5 {
			var gone []*model.Node
			var folders []*model.Node
			for d := range 6 {
				dir := f.row(f.users[0], nil, fmt.Sprintf("/gone%d-%d", round, d), model.NodeTypeDirectory, 0)
				folders = append(folders, dir)
				for i := range 12 {
					n := f.row(f.users[i%3], dir, fmt.Sprintf("%s/f%d", dir.Path, i), model.NodeTypeFile, int64(1000+i))
					require.NoError(f.t, f.store.SoftDeleteNode(ctx, n.ID))
					gone = append(gone, n)
				}
			}
			time.Sleep(1100 * time.Millisecond) // seen_at is kept in seconds
			var mu sync.Mutex
			var wg sync.WaitGroup
			wg.Go(func() { assert.NoError(f.t, w.Trigger(ctx, f.st.ID)) })
			wg.Go(func() {
				_, err := bin.EmptyOlderThan(ctx, 0, f.st.ID)
				assert.NoError(f.t, err)
			})
			for range 2 {
				order := rand.Perm(len(gone))
				wg.Go(func() {
					for _, i := range order {
						err := bin.PurgeOne(ctx, gone[i].ID)
						mu.Lock()
						if err == nil {
							byTrash++
						} else if errors.Is(err, sql.ErrNoRows) {
							byScan++ // by the scan or by another purge
						} else {
							assert.NoError(f.t, err)
						}
						mu.Unlock()
					}
				})
			}
			within(f.t, 2*time.Minute, wg.Wait)
			require.NoError(f.t, w.Trigger(ctx, f.st.ID))
			for _, n := range append(gone, folders...) {
				_, err := f.raw.GetNode(ctx, n.ID)
				require.ErrorIs(f.t, err, sql.ErrNoRows, n.Path)
			}
			left := f.usage()
			for i, u := range f.users {
				is, err := f.raw.RecomputeUserUsage(ctx, u)
				require.NoError(f.t, err)
				assert.Equal(f.t, is, left[i], "round %d, account %d", round, i)
				f.row(u, nil, fmt.Sprintf("/more%d-%d", round, i), model.NodeTypeFile, 500_000)
				require.NoError(f.t, os.WriteFile(filepath.Join(f.root, fmt.Sprintf("more%d-%d", round, i)), make([]byte, 500_000), 0o600))
			}
		}
		f.t.Logf("purged one by one %d, found gone already %d", byTrash, byScan)
		assert.NotZero(f.t, byScan, "they never met")
	})
}

// failingDelete deletes the storage and then fails, as a server that dies
// before the commit does: nothing of it stays.
type failingDelete struct{ db.Store }

func (s failingDelete) DeleteStorage(ctx context.Context, id int64) error {
	if err := s.Store.DeleteStorage(ctx, id); err != nil {
		return err
	}
	return errors.New("cut short")
}

func TestDeleteStorage_GivesBackWhatEverybodyHadOnIt(t *testing.T) {
	onReleaseEngines(t, func(f *releaseFix) {
		ctx := context.Background()
		a, b, c := f.users[0], f.users[1], f.users[2]
		// Two tenants that share the storage: a and b in one, c in the other.
		var tenants []int64
		for _, slug := range []string{"acme", "globex"} {
			p, err := f.raw.CreateProvider(ctx, &model.Provider{Slug: slug, Name: slug, AuthType: "local", Enabled: true})
			require.NoError(f.t, err)
			tenants = append(tenants, p.ID)
			require.NoError(f.t, f.raw.LinkProviderStorage(ctx, p.ID, f.st.ID))
		}
		require.NoError(f.t, f.raw.SetUserProvider(ctx, a, tenants[0], ""))
		require.NoError(f.t, f.raw.SetUserProvider(ctx, b, tenants[0], ""))
		require.NoError(f.t, f.raw.SetUserProvider(ctx, c, tenants[1], ""))

		main := f.st
		other, err := f.raw.CreateStorage(ctx, &model.Storage{Name: "other", Driver: "local", MountPath: "/other", Enabled: true})
		require.NoError(f.t, err)
		require.NoError(f.t, f.raw.LinkProviderStorage(ctx, tenants[0], other.ID))

		// One folder, files of all three in it, one in the trash, one nobody's.
		dir := f.row(a, nil, "/team", model.NodeTypeDirectory, 0)
		f.row(a, dir, "/team/a", model.NodeTypeFile, 10)
		f.row(b, dir, "/team/b", model.NodeTypeFile, 200)
		gone := f.row(b, dir, "/team/gone", model.NodeTypeFile, 3000)
		require.NoError(f.t, f.store.SoftDeleteNode(ctx, gone.ID))
		f.row(c, dir, "/team/c", model.NodeTypeFile, 40000)
		f.row(0, dir, "/team/found", model.NodeTypeFile, 999)
		f.st = other
		f.row(a, nil, "/keeps", model.NodeTypeFile, 7)
		require.Equal(f.t, []int64{17, 3200, 40000}, f.usage())

		require.Error(f.t, quotastore.New(failingDelete{f.raw}).DeleteStorage(ctx, main.ID))
		_, err = f.raw.GetStorage(ctx, main.ID)
		require.NoError(f.t, err, "the storage is still there")
		assert.Equal(f.t, []int64{17, 3200, 40000}, f.usage(), "and so is what it holds")

		require.NoError(f.t, f.store.DeleteStorage(ctx, main.ID))
		assert.Equal(f.t, []int64{7, 0, 0}, f.usage())
		for user, want := range map[int64]int64{a: 7, c: 0} {
			used, _, _, err := f.raw.TenantUsage(ctx, user, 0, true)
			require.NoError(f.t, err)
			assert.Equal(f.t, want, used, "the tenant of account %d", user)
		}
		require.NoError(f.t, f.store.DeleteStorage(ctx, main.ID), "again: nothing is there")
		assert.Equal(f.t, []int64{7, 0, 0}, f.usage())
	})
}

// Two storages deleted at once while files of the same accounts are purged
// from both.
func TestDeleteStorage_WhileItsFilesArePurged(t *testing.T) {
	onReleaseEngines(t, func(f *releaseFix) {
		ctx := context.Background()
		keep := f.st
		for round := range 5 {
			var storages []*model.Storage
			var rows []*model.Node
			for s := range 2 {
				st, err := f.raw.CreateStorage(ctx, &model.Storage{Name: fmt.Sprintf("s%d-%d", round, s), Driver: "local", MountPath: fmt.Sprintf("/s%d-%d", round, s), Enabled: true})
				require.NoError(f.t, err)
				storages = append(storages, st)
				f.st = st
				dir := f.row(f.users[0], nil, "/d", model.NodeTypeDirectory, 0)
				for i := range 45 {
					rows = append(rows, f.row(f.users[(i+s)%3], dir, fmt.Sprintf("/d/%d", i), model.NodeTypeFile, int64(1000+i)))
				}
			}
			f.st = keep
			var kept []int64
			for i, u := range f.users {
				f.row(u, nil, fmt.Sprintf("/kept%d-%d", round, i), model.NodeTypeFile, 7)
				kept = append(kept, int64(7*(round+1)))
			}
			var wg sync.WaitGroup
			for range 3 {
				order := rand.Perm(len(rows))
				wg.Go(func() {
					for _, i := range order {
						assert.NoError(f.t, f.store.HardDeleteNode(ctx, rows[i].ID))
					}
				})
			}
			for _, st := range storages {
				wg.Go(func() {
					time.Sleep(time.Duration(rand.Intn(40)) * time.Millisecond)
					assert.NoError(f.t, f.store.DeleteStorage(ctx, st.ID))
				})
			}
			within(f.t, 2*time.Minute, wg.Wait)
			require.Equal(f.t, kept, f.usage(), "round %d", round)
		}
	})
}
