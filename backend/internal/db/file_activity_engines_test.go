package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
)

// The file activity log (00151, internal/activity; GitHub #191) on every
// engine: rows written through the recorder in batches, the tenant each row
// is written for (the acting account's, a public link maker's, or none), the
// account's address filled in when the writer knew only its id, and every
// filter the page and the CSV export take - with the tenant a condition of
// the query, so a tenant's page is full and its total is the tenant's.
func TestFileActivityOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()

			cols, err := db.TableColumns(ctx, drv.Dialect(), sqlDB, "pending_ops")
			require.NoError(t, err, e.name)
			require.True(t, cols["source_json"], "%s: pending_ops.source_json", e.name)

			acme, err := store.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true})
			require.NoError(t, err, e.name)
			globex, err := store.CreateProvider(ctx, &model.Provider{Slug: "globex", Name: "Globex", Enabled: true})
			require.NoError(t, err, e.name)
			mk := func(email string, p *model.Provider) int64 {
				u, err := store.CreateUser(ctx, email, "", model.RoleUser, "en", "UTC")
				require.NoError(t, err, e.name)
				require.NoError(t, store.SetUserProvider(ctx, u.ID, p.ID, ""), e.name)
				return u.ID
			}
			alice := mk("alice@acme.test", acme)
			bob := mk("bob@globex.test", globex)
			carol := mk("carol@acme.test", acme)

			rec := activity.Start(sqlDB, e.driver)
			t.Cleanup(rec.Close)

			as := func(uid int64, s activity.Source) context.Context {
				return activity.WithSource(quotastore.WithActor(ctx, uid), s)
			}
			old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
			activity.Record(as(alice, activity.Source{IP: "192.0.2.10", Protocol: activity.ProtocolWebDAV, Credential: "token:laptop"}), activity.Entry{
				StorageID: activity.Int64(1), Action: activity.ActionCreate, Path: "Reports/q1.pdf", SizeAfter: activity.Int64(10), At: old,
			})
			activity.Record(as(alice, activity.Source{IP: "192.0.2.10", Protocol: activity.ProtocolSFTP}), activity.Entry{
				StorageID: activity.Int64(1), Action: activity.ActionDownload, Path: "/Reports/q1.pdf", SizeAfter: activity.Int64(10),
			})
			activity.Record(as(bob, activity.Source{Protocol: activity.ProtocolS3}), activity.Entry{
				StorageID: activity.Int64(2), Action: activity.ActionModify, Path: "/Plans/x_100%.txt",
				SizeBefore: activity.Int64(5), SizeAfter: activity.Int64(7), Version: "v3",
				Detail: map[string]any{"note": "çğış"},
			})
			activity.Record(as(carol, activity.Source{Protocol: activity.ProtocolWeb, Client: activity.ClientMount}), activity.Entry{
				StorageID: activity.Int64(1), Action: activity.ActionMove, Path: "/a", DestPath: "/b_c/",
			})
			activity.Record(as(carol, activity.Source{Protocol: activity.ProtocolWeb}), activity.Entry{
				StorageID: activity.Int64(1), Action: activity.ActionRename, Path: "/bac", DestPath: "/bad", Result: activity.ResultError,
			})
			// A public link's download: nobody signed in, the link's maker's tenant.
			activity.Record(activity.WithSource(ctx, activity.Source{Protocol: activity.ProtocolShare, Credential: "share:3", TenantOf: alice}), activity.Entry{
				StorageID: activity.Int64(1), Action: activity.ActionDownload, Path: "/Reports/q1.pdf",
			})
			// Nobody at all: the platform operator's row.
			activity.Record(ctx, activity.Entry{StorageID: activity.Int64(3), Action: activity.ActionDelete, Path: "/tmp/x"})
			rec.Flush()
			require.EqualValues(t, 7, rec.Stats().Written, e.name)
			require.Zero(t, rec.Stats().Dropped, e.name)

			list := func(q activity.Query) ([]activity.Entry, int64) {
				t.Helper()
				rows, total, err := rec.List(ctx, q)
				require.NoError(t, err, e.name)
				return rows, total
			}
			paths := func(rows []activity.Entry) []string {
				out := make([]string, 0, len(rows))
				for _, r := range rows {
					out = append(out, r.Action+" "+r.Path)
				}
				return out
			}

			all, total := list(activity.Query{})
			require.EqualValues(t, 7, total, e.name)
			require.Equal(t, []string{
				"delete /tmp/x", "download /Reports/q1.pdf", "rename /bac", "move /a",
				"modify /Plans/x_100%.txt", "download /Reports/q1.pdf", "create /Reports/q1.pdf",
			}, paths(all), "%s: newest first", e.name)
			require.Nil(t, all[0].TenantID, "%s: a row nobody wrote belongs to no tenant", e.name)
			require.NotNil(t, all[1].TenantID, e.name)
			require.Equal(t, acme.ID, *all[1].TenantID, "%s: a link's download is its maker's tenant's", e.name)
			require.Equal(t, "share:3", all[1].Credential, e.name)
			require.Equal(t, "carol@acme.test", all[3].User, "%s: the address is read when only the id was known", e.name)
			require.Equal(t, "/b_c", all[3].DestPath, e.name)
			bobRow := all[4]
			require.Equal(t, globex.ID, *bobRow.TenantID, e.name)
			require.EqualValues(t, 5, *bobRow.SizeBefore, e.name)
			require.EqualValues(t, 7, *bobRow.SizeAfter, e.name)
			require.Equal(t, "v3", bobRow.Version, e.name)
			require.Equal(t, "s3", bobRow.Protocol, e.name)
			require.Equal(t, "çğış", bobRow.Detail["note"], e.name)
			first := all[6]
			require.True(t, first.At.Equal(old), "%s: at %v", e.name, first.At)
			require.Equal(t, "192.0.2.10", first.IP, e.name)
			require.Equal(t, "token:laptop", first.Credential, e.name)
			require.Equal(t, "webdav", first.Protocol, e.name)

			// The tenant is a condition: full pages, the tenant's total.
			mine, total := list(activity.Query{TenantID: &acme.ID, Limit: 2})
			require.EqualValues(t, 5, total, e.name)
			require.Equal(t, []string{"download /Reports/q1.pdf", "rename /bac"}, paths(mine), e.name)
			mine, _ = list(activity.Query{TenantID: &acme.ID, Limit: 2, Offset: 4})
			require.Equal(t, []string{"create /Reports/q1.pdf"}, paths(mine), e.name)
			theirs, total := list(activity.Query{TenantID: &globex.ID})
			require.EqualValues(t, 1, total, e.name)
			require.Equal(t, []string{"modify /Plans/x_100%.txt"}, paths(theirs), e.name)

			// The filters.
			_, total = list(activity.Query{Actions: []string{activity.ActionDownload}})
			require.EqualValues(t, 2, total, e.name)
			_, total = list(activity.Query{Protocols: []string{"webdav", "s3"}})
			require.EqualValues(t, 2, total, e.name)
			got, _ := list(activity.Query{Clients: []string{activity.ClientMount, activity.ClientCLI}})
			require.Equal(t, []string{"move /a"}, paths(got), e.name)
			require.Equal(t, activity.ClientMount, got[0].Client, e.name)
			require.Empty(t, all[0].Client, e.name)
			_, total = list(activity.Query{Result: activity.ResultError})
			require.EqualValues(t, 1, total, e.name)
			_, total = list(activity.Query{UserID: &carol})
			require.EqualValues(t, 2, total, e.name)
			_, total = list(activity.Query{User: "ALICE@"})
			require.EqualValues(t, 2, total, "%s: part of the address, any case", e.name)
			_, total = list(activity.Query{StorageID: activity.Int64(1)})
			require.EqualValues(t, 5, total, e.name)
			got, _ = list(activity.Query{Path: "b_c"})
			require.Equal(t, []string{"move /a"}, paths(got), "%s: _ is a character, not a wildcard; the destination counts", e.name)
			got, _ = list(activity.Query{Path: "_100%"})
			require.Equal(t, []string{"modify /Plans/x_100%.txt"}, paths(got), "%s: %% is a character", e.name)
			since := old.Add(time.Hour)
			_, total = list(activity.Query{From: &since})
			require.EqualValues(t, 6, total, e.name)
			_, total = list(activity.Query{To: &since})
			require.EqualValues(t, 1, total, e.name)

			// The export reads the same filter, row by row.
			var seen []string
			require.NoError(t, rec.Each(ctx, activity.Query{TenantID: &acme.ID}, 0, func(x activity.Entry) error {
				seen = append(seen, x.Action+" "+x.Path)
				return nil
			}), e.name)
			require.Len(t, seen, 5, e.name)
			seen = nil
			require.NoError(t, rec.Each(ctx, activity.Query{}, 3, func(x activity.Entry) error {
				seen = append(seen, x.Action)
				return nil
			}), e.name)
			require.Len(t, seen, 3, "%s: the export's cap", e.name)
		})
	}
}

// Who put the content there that a file has (activity.LastWriter), on every
// engine: a save, a restore, a copy or a rename onto the name - and never a
// rename away from it, a delete, or a row of another storage.
func TestLastWriterOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, _ := openMigrated(t, e)
			ctx := context.Background()
			rec := activity.Start(sqlDB, e.driver)
			t.Cleanup(rec.Close)
			did := func(uid, storage int64, action, from, to string, size int64) {
				entry := activity.Entry{StorageID: activity.Int64(storage), UserID: activity.Int64(uid), Action: action, Path: from, DestPath: to}
				if size >= 0 {
					entry.SizeAfter = activity.Int64(size)
				}
				activity.Record(ctx, entry)
			}
			is := func(want int64, rel string, size int64) {
				t.Helper()
				got, err := activity.LastWriter(ctx, 1, rel, size)
				require.NoError(t, err, e.name)
				require.Equal(t, want, got, "%s: %s", e.name, rel)
			}
			is(0, "a/plan.docx", 5)
			did(11, 1, activity.ActionCreate, "/a/plan.docx", "", 5)
			is(11, "a/plan.docx", 5)
			is(11, "/a/plan.docx", 5)
			is(0, "a/plan.docx", 6) // changed behind filex's back
			did(12, 1, activity.ActionModify, "a/plan.docx", "", 7)
			did(13, 2, activity.ActionModify, "/a/plan.docx", "", 7)
			did(13, 1, activity.ActionRename, "/a/plan.docx", "/a/~WRL.tmp", -1)
			did(13, 1, activity.ActionTrash, "/a/plan.docx", "", -1)
			did(13, 1, activity.ActionDownload, "/a/plan.docx", "", 7)
			did(13, 1, activity.ActionCopy, "/a/plan.docx", "/a/other.docx", 7)
			is(12, "a/plan.docx", 7)
			is(13, "a/other.docx", 7)
			did(14, 1, activity.ActionRename, "/a/~WRD.tmp", "/a/plan.docx", -1)
			is(14, "a/plan.docx", 9)
			did(15, 1, activity.ActionVersionRestore, "/a/plan.docx", "", 5)
			is(15, "a/plan.docx", 5)
		})
	}
}
