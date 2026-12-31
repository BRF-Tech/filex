package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// SQLite compares times as text, and CURRENT_TIMESTAMP is UTC. A server west
// of UTC ended sign-ins hours early, one east of it kept them alive hours too
// long, and the trash's cutoff was off by the same hours. The zones are bound
// here, so the test says the same on every machine's clock.
//
// Break: drop `_timezone=UTC` in Open - the western session is gone at once and
// the eastern one outlives its hour.
func TestTimes_AreTheSameInstantInEveryServerZone(t *testing.T) {
	ctx := context.Background()
	for name, zone := range map[string]*time.Location{
		"west": time.FixedZone("EST", -5*3600),
		"utc":  time.UTC,
		"east": time.FixedZone("+03", 3*3600),
	} {
		t.Run(name, func(t *testing.T) {
			_, store := testutil.NewTestDB(t)
			u, err := store.CreateUser(ctx, "s@example.com", "hash", "user", "en", "UTC")
			require.NoError(t, err)
			now := time.Now().In(zone)

			live, err := store.CreateSession(ctx, u.ID, "live", now.Add(time.Hour), "", "")
			require.NoError(t, err)
			got, err := store.GetSessionByToken(ctx, "live")
			require.NoError(t, err, "an hour left")
			assert.True(t, got.ExpiresAt.Equal(live.ExpiresAt), "read back as the instant that was written")

			_, err = store.CreateSession(ctx, u.ID, "over", now.Add(-time.Hour), "", "")
			require.NoError(t, err)
			_, err = store.GetSessionByToken(ctx, "over")
			assert.Error(t, err, "an hour past its end")

			st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/",
				ConfigJSON: []byte("{}"), SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true})
			require.NoError(t, err)
			n, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: "a.txt", Path: "/a.txt",
				PathHash: pathkey.Hash(st.ID, "/a.txt"), Type: model.NodeTypeFile, Size: 1})
			require.NoError(t, err)
			require.NoError(t, store.SoftDeleteNode(ctx, n.ID))
			before, err := store.CountTrashedExpired(ctx, now.Add(-time.Hour))
			require.NoError(t, err)
			assert.Empty(t, before, "deleted after the cutoff")
			after, err := store.CountTrashedExpired(ctx, now.Add(time.Hour))
			require.NoError(t, err)
			assert.Equal(t, 1, after[st.ID].Count, "deleted before the cutoff")
		})
	}
}

// The zone is added to a DSN that brings its own parameters, and a DSN that
// names a zone keeps it.
//
// Break: put the _timezone line inside the _pragma condition - "own pragmas"
// is written with -0500.
func TestOpen_WritesUTCWhateverTheDSNCarries(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 30, 21, 0, 0, 0, time.FixedZone("EST", -5*3600))
	for name, c := range map[string]struct{ params, want string }{
		"no parameters": {"", "2026-12-31 02:00:00 +0000 UTC"},
		"own pragmas":   {"?_pragma=busy_timeout(5000)", "2026-12-31 02:00:00 +0000 UTC"},
		"own zone":      {"?_timezone=Etc/GMT-3", "2026-12-31 05:00:00 +0300 +03"},
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := db.MustGet("sqlite").Open(ctx, filepath.Join(t.TempDir(), "t.sqlite")+c.params)
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			var stored string
			require.NoError(t, conn.QueryRowContext(ctx, `SELECT CAST(? AS TEXT)`, at).Scan(&stored))
			assert.Equal(t, c.want, stored)
		})
	}
}
