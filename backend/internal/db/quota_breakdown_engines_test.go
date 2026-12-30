package db_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

type breakdownFix struct {
	db.Store
	t   *testing.T
	ctx context.Context
}

func (f breakdownFix) storage(name string, tenants ...int64) int64 {
	st, err := f.CreateStorage(f.ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name, Enabled: true})
	require.NoError(f.t, err)
	for _, id := range tenants {
		require.NoError(f.t, f.LinkProviderStorage(f.ctx, id, st.ID))
	}
	return st.ID
}

func (f breakdownFix) account(email string, tenant int64) int64 {
	u, err := f.CreateUser(f.ctx, email, "x", model.RoleUser, "en", "UTC")
	require.NoError(f.t, err)
	require.NoError(f.t, f.SetUserProvider(f.ctx, u.ID, tenant, ""))
	return u.ID
}

func (f breakdownFix) file(storage, owner int64, name string, size int64) int64 {
	n := &model.Node{StorageID: storage, Name: name, Path: "/" + name, PathHash: pathkey.Hash(storage, "/"+name),
		StorageKey: "/" + name, Type: model.NodeTypeFile, Size: size}
	if owner > 0 {
		n.OwnerID = &owner
	}
	made, err := f.CreateNode(f.ctx, n)
	require.NoError(f.t, err)
	if owner > 0 {
		require.NoError(f.t, f.IncrementUserUsage(f.ctx, owner, size))
	}
	return made.ID
}

func (f breakdownFix) upload(id string, storage, owner, size int64, state string) {
	require.NoError(f.t, f.CreateStagedUpload(f.ctx, &model.StagedUpload{ID: id, StorageID: storage, StorageKey: "dir/" + id,
		UserID: owner, TotalSize: size, ChunkSize: 4096, ReceivedBytes: size / 2, State: state, ExpiresAt: time.Now().Add(time.Hour)}))
}

// The parts must add up to exactly what a write is held to, on every engine:
// sizes past 2^31, a file in the trash, a published upload (counted as the
// file, once), a shared storage, a file nobody owns and versions of all of them.
func TestQuotaBreakdownOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			pool, driver := openMigrated(t, e)
			f := breakdownFix{Store: driver.NewStore(pool), t: t, ctx: t.Context()}
			ctx := f.ctx
			acme, err := f.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true, QuotaBytes: 1 << 40})
			require.NoError(t, err)
			globex, err := f.CreateProvider(ctx, &model.Provider{Slug: "globex", Name: "Globex", Enabled: true})
			require.NoError(t, err)
			alice, bob := f.account("alice@acme.test", acme.ID), f.account("bob@globex.test", globex.ID)
			own, theirs := f.storage("acme-files", acme.ID), f.storage("globex-files", globex.ID)
			both := f.storage("common", acme.ID, globex.ID)

			b, err := f.QuotaBreakdown(ctx, acme.ID)
			require.NoError(t, err)
			require.Equal(t, &model.QuotaBreakdown{}, b, "a tenant with nothing is zeros, not NULLs")

			live := f.file(own, alice, "live.bin", 5_000_000_000)
			trashed := f.file(own, alice, "trashed.bin", 300)
			require.NoError(t, f.SoftDeleteNode(ctx, trashed))
			f.file(both, alice, "common.bin", 70)
			f.file(own, 0, "found-by-sync.bin", 9_000)
			bobs := f.file(theirs, bob, "bob.bin", 11)

			f.upload("up-open", own, alice, 3_000_000_000, model.StagedUploadStaging)
			f.upload("up-storing", own, alice, 40, model.StagedUploadCommitting)
			f.upload("up-failed", own, alice, 1_000, model.StagedUploadFailed)
			f.upload("up-shared", both, alice, 5_000, model.StagedUploadStaging)
			f.upload("up-bob", theirs, bob, 13, model.StagedUploadStaging)
			published := f.file(own, alice, "published.bin", 600)
			f.upload("up-published", own, alice, 600, model.StagedUploadStaging)
			here, err := f.PublishStagedUpload(ctx, "up-published", published)
			require.NoError(t, err)
			require.True(t, here)

			for node, size := range map[int64]int64{live: 4_000_000_000, trashed: 20, bobs: 7} {
				_, err := f.CreateNodeVersion(ctx, &model.NodeVersion{NodeID: node, VersionN: 1, StorageKey: "v", Size: size})
				require.NoError(t, err)
			}

			b, err = f.QuotaBreakdown(ctx, acme.ID)
			require.NoError(t, err)
			require.Equal(t, &model.QuotaBreakdown{
				UsedBytes: 5_000_000_900, LiveBytes: 5_000_000_600, TrashBytes: 300,
				PendingBytes: 3_000_000_040, SharedStorageBytes: 70,
			}, b)
			for tenant, user := range map[int64]int64{acme.ID: alice, globex.ID: bob} {
				b, err := f.QuotaBreakdown(ctx, tenant)
				require.NoError(t, err)
				used, pending, _, err := f.TenantUsage(ctx, user, 0, true)
				require.NoError(t, err)
				require.Equal(t, used, b.UsedBytes, "the figure a write is held to")
				require.Equal(t, pending, b.PendingBytes, "the figure a write is held to")
				require.Equal(t, b.UsedBytes, b.LiveBytes+b.TrashBytes+b.UnmatchedBytes)
			}

			server, err := f.QuotaBreakdown(ctx, 0)
			require.NoError(t, err)
			var used, pending int64
			for _, u := range []int64{alice, bob} {
				n, _, err := f.GetUserUsage(ctx, u)
				require.NoError(t, err)
				p, err := f.SumOpenStagedUploadBytes(ctx, u)
				require.NoError(t, err)
				used, pending = used+n, pending+p
			}
			require.Equal(t, used, server.UsedBytes, "the accounts' own figures together")
			require.Equal(t, pending, server.PendingBytes)
			require.Equal(t, int64(9_000), server.UnownedBytes)
			require.Equal(t, server.UsedBytes, server.LiveBytes+server.TrashBytes)

			// A counter that drifted is said, and the parts still add up.
			require.NoError(t, f.IncrementUserUsage(ctx, bob, 1_000))
			b, err = f.QuotaBreakdown(ctx, globex.ID)
			require.NoError(t, err)
			require.Equal(t, int64(1_000), b.UnmatchedBytes)
			require.Equal(t, int64(1_011), b.UsedBytes)

			versions := func(tenant int64, want model.VersionUsage) {
				t.Helper()
				got, err := f.VersionUsage(ctx, tenant)
				require.NoError(t, err)
				require.Equal(t, &want, got)
			}
			versions(acme.ID, model.VersionUsage{Bytes: 4_000_000_020, Count: 2})
			versions(0, model.VersionUsage{Bytes: 4_000_000_027, Count: 3})

			// A file that goes from the storage itself leaves its versions to be
			// kept: still the same space, still its owner's tenant's, in no quota.
			for path, st := range map[string]int64{"gone.bin": own, "gone-common.bin": both} {
				id := f.file(st, alice, path, 0)
				_, err = f.CreateNodeVersion(ctx, &model.NodeVersion{NodeID: id, VersionN: 1, StorageKey: "v", Size: 3_000_000_000})
				require.NoError(t, err)
				n, err := f.GetNode(ctx, id)
				require.NoError(t, err)
				before, err := f.VersionUsage(ctx, 0)
				require.NoError(t, err)
				kept, err := f.KeepNodeVersions(ctx, n, time.Now().Unix())
				require.NoError(t, err)
				require.Equal(t, 1, kept)
				require.NoError(t, f.HardDeleteNode(ctx, id))
				after, err := f.VersionUsage(ctx, 0)
				require.NoError(t, err)
				require.Equal(t, []int64{before.Bytes, before.Count}, []int64{after.Bytes, after.Count})
			}
			versions(acme.ID, model.VersionUsage{Bytes: 7_000_000_020, Count: 3, GoneBytes: 3_000_000_000, GoneCount: 1})
			versions(0, model.VersionUsage{Bytes: 10_000_000_027, Count: 5, GoneBytes: 6_000_000_000, GoneCount: 2})
			b, err = f.QuotaBreakdown(ctx, acme.ID)
			require.NoError(t, err)
			require.Equal(t, int64(5_000_000_900), b.UsedBytes)

			list, total, err := f.ListOpenUploads(ctx, model.OpenUploadFilter{ProviderID: acme.ID, Sort: "total_bytes", Desc: true})
			require.NoError(t, err)
			require.EqualValues(t, 5, total)
			var reserved int64
			got := map[string]*model.OpenUpload{}
			for _, u := range list {
				got[u.ID] = u
				reserved += u.ReservedBytes
			}
			require.Len(t, got, 5)
			require.Equal(t, "up-open", list[0].ID)
			require.Equal(t, int64(3_000_000_040), reserved, "the rows' reservations are the pending figure")
			require.True(t, got["up-open"].Cancellable)
			require.Equal(t, "/dir/up-open", got["up-open"].Path)
			require.Equal(t, "acme-files", got["up-open"].StorageName)
			require.Equal(t, "alice@acme.test", got["up-open"].OwnerName)
			require.False(t, got["up-open"].LastActivityAt.IsZero())
			for _, id := range []string{"up-storing", "up-failed", "up-published"} {
				require.False(t, got[id].Cancellable, id)
			}
			page, total, err := f.ListOpenUploads(ctx, model.OpenUploadFilter{Limit: 2, Offset: 4})
			require.NoError(t, err)
			require.EqualValues(t, 6, total, "every account's")
			require.Len(t, page, 2)

			for id, want := range map[string]bool{"up-open": true, "up-storing": false, "up-failed": false, "up-published": false, "none": false} {
				gone, err := f.CancelStagedUpload(ctx, id)
				require.NoError(t, err)
				require.Equal(t, want, gone, id)
			}
			here, err = f.PublishStagedUpload(ctx, "up-open", live)
			require.NoError(t, err)
			require.False(t, here, "a cancelled upload becomes no file")
			b, err = f.QuotaBreakdown(ctx, acme.ID)
			require.NoError(t, err)
			require.Equal(t, int64(40), b.PendingBytes, "its reservation went with it")
		})
	}
}

// headStart staggers the two sides of a race: even rounds hold one side back
// by up to 24 ms, odd rounds the other (the negative rounds are its view), so
// that both orders and the moments between them are met on any machine.
func headStart(round int) time.Duration {
	if round < 0 {
		round = -round + 1
	}
	if round%2 != 0 {
		return 0
	}
	return time.Duration(round) * 400 * time.Microsecond
}

// The commit's transaction and the cancel, at once and with no lock between
// them, as two instances on one database are: one wins, never both.
func TestCancelAndPublishOneWinsOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			pool, driver := openMigrated(t, e)
			f := breakdownFix{Store: driver.NewStore(pool), t: t, ctx: t.Context()}
			tenant, err := f.CreateProvider(f.ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true})
			require.NoError(t, err)
			alice, st := f.account("alice@acme.test", tenant.ID), f.storage("files", tenant.ID)
			errCancelled := errors.New("cancelled")
			cancelled, published := 0, 0
			for i := 0; i < 60; i++ {
				id := fmt.Sprintf("race-%d", i)
				f.upload(id, st, alice, 10, model.StagedUploadStaging)
				hash := pathkey.Hash(st, "/"+id)
				var gone bool
				var cancelErr, publishErr error
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					time.Sleep(headStart(i))
					gone, cancelErr = f.CancelStagedUpload(f.ctx, id)
				}()
				go func() {
					defer wg.Done()
					time.Sleep(headStart(-i))
					publishErr = f.WithTx(f.ctx, func(ctx context.Context) error {
						n, err := f.CreateNode(ctx, &model.Node{StorageID: st, Name: id, Path: "/" + id, PathHash: hash,
							StorageKey: "/" + id, Type: model.NodeTypeFile, Size: 10, OwnerID: &alice})
						if err != nil {
							return err
						}
						here, err := f.PublishStagedUpload(ctx, id, n.ID)
						if err == nil && !here {
							return errCancelled
						}
						return err
					})
				}()
				wg.Wait()
				require.NoError(t, cancelErr)
				if publishErr != nil {
					require.ErrorIs(t, publishErr, errCancelled)
				}
				node, _ := f.GetNodeByPath(f.ctx, st, hash)
				require.Equal(t, gone, publishErr != nil, "round %d: exactly one of the two wins", i)
				require.Equal(t, gone, node == nil, "round %d: a cancelled upload is no file, a published one is", i)
				if gone {
					cancelled++
				} else {
					published++
				}
			}
			t.Logf("%s: %d cancelled, %d published", e.name, cancelled, published)
			require.NotZero(t, cancelled, "the race only ever went one way")
			require.NotZero(t, published, "the race only ever went one way")
		})
	}
}

// Not a pass/fail test: how long the page's two sums take on a large
// catalogue. FILEX_BENCH_QUOTA is the number of files (each third one with
// three versions).
func TestQuotaBreakdownCost(t *testing.T) {
	var files int64
	if _, err := fmt.Sscan(os.Getenv("FILEX_BENCH_QUOTA"), &files); err != nil || files <= 0 {
		t.Skip("set FILEX_BENCH_QUOTA to a number of files")
	}
	series := map[string]string{
		"sqlite":   `WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM s WHERE i<%d) `,
		"postgres": `WITH s AS (SELECT generate_series(1,%d)::bigint AS i) `,
		"mysql":    `WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM s WHERE i<%d) `,
	}
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			pool, driver := openMigrated(t, e)
			pool.SetMaxOpenConns(1)
			f := breakdownFix{Store: driver.NewStore(pool), t: t, ctx: t.Context()}
			acme, err := f.CreateProvider(f.ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true})
			require.NoError(t, err)
			alice, st := f.account("alice@acme.test", acme.ID), f.storage("files", acme.ID)
			hash, trash := `'h'||i`, `CASE WHEN i%10=0 THEN CURRENT_TIMESTAMP END`
			if e.name == "mysql" {
				hash = `CONCAT('h',i)`
				_, err := pool.ExecContext(f.ctx, `SET SESSION cte_max_recursion_depth=100000000`)
				require.NoError(t, err)
			}
			with := fmt.Sprintf(series[e.name], files)
			insert := func(into, from string) {
				q := with + into + from
				if e.name == "mysql" {
					q = into + with + from
				}
				_, err := pool.ExecContext(f.ctx, q)
				require.NoError(t, err)
			}
			insert(`INSERT INTO nodes(storage_id,name,path,path_hash,storage_key,type,size,owner_id,deleted_at) `,
				fmt.Sprintf(`SELECT %d,%s,%s,%s,%s,'file',1000,CASE WHEN i%%4=0 THEN NULL ELSE %d END,%s FROM s`, st, hash, hash, hash, hash, alice, trash))
			for v := 1; v <= 3; v++ {
				_, err := pool.ExecContext(f.ctx, fmt.Sprintf(
					`INSERT INTO node_versions(node_id,version_n,storage_key,size) SELECT id,%d,'v',500 FROM nodes WHERE id%%3=0`, v))
				require.NoError(t, err)
			}
			for _, tenant := range []int64{acme.ID, 0} {
				for run := 0; run < 2; run++ {
					start := time.Now()
					_, err := f.QuotaBreakdown(f.ctx, tenant)
					require.NoError(t, err)
					parts := time.Since(start)
					start = time.Now()
					v, err := f.VersionUsage(f.ctx, tenant)
					require.NoError(t, err)
					t.Logf("%s tenant=%d run=%d files=%d: breakdown %s, versions (%d) %s", e.name, tenant, run, files, parts, v.Count, time.Since(start))
				}
			}
		})
	}
}
