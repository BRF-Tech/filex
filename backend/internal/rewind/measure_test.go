package rewind_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// TestRewind_Measure is how long a preview takes and what it costs in memory,
// on a storage of FILEX_TEST_REWIND_FILES files with a journal line for each,
// of which every twentieth was overwritten since the moment. Not run otherwise.
func TestRewind_Measure(t *testing.T) {
	files, _ := strconv.Atoi(os.Getenv("FILEX_TEST_REWIND_FILES"))
	if files < 1000 {
		t.Skip("FILEX_TEST_REWIND_FILES is not set")
	}
	changed := files / 20
	onEngines(t, func(t *testing.T, conn *sql.DB, raw db.Store, dialect string) {
		w := newWorld(t, conn, raw, dialect)
		ctx := context.Background()
		c, err := conn.Conn(ctx)
		require.NoError(t, err)
		run := func(q string, args ...any) {
			t.Helper()
			_, err := c.ExecContext(ctx, fmt.Sprintf(q, args...))
			require.NoError(t, err)
		}
		if dialect == "mysql" {
			run(`SET SESSION cte_max_recursion_depth=100000000`)
		}
		const upTo = `WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM s WHERE i<%d) `
		now := time.Now().UnixMilli()
		at := now - 3600_000
		run(`INSERT INTO nodes (id, storage_id, name, path, path_hash, type) `+upTo+
			`SELECT 1000+i, %d, CONCAT('d',i), CONCAT('/d',i), CONCAT('d',i), 'dir' FROM s`, 1000, w.st.ID)
		run(`INSERT INTO nodes (id, storage_id, parent_id, name, path, path_hash, type, size, etag) `+upTo+
			`SELECT 100000+i, %d, 1001+(i %% 1000), CONCAT('f',i,'.txt'), CONCAT('/d',1+(i %% 1000),'/f',i,'.txt'), CONCAT('f',i), 'file', 100, CONCAT('new',i) FROM s`, files, w.st.ID)
		line := `INSERT INTO file_changes (at_ms, storage_id, node_id, kind, node_type, path, size, etag, actor_id) ` + upTo +
			`SELECT %d+(i / 100), %d, 100000+i, '%s', 'file', CONCAT('/d',1+(i %% 1000),'/f',i,'.txt'), %d, CONCAT('old',i), 1+(i %% 100) FROM s`
		run(line, files, at-86400_000, w.st.ID, "create", 90)
		run(line, changed, at+60_000, w.st.ID, "content", 90)
		run(`INSERT INTO node_versions (node_id, version_n, storage_key, size, etag, created_at) `+upTo+
			`SELECT 100000+i, 1, CONCAT('.versions/',i), 90, CONCAT('old',i), '%s' FROM s`, changed, time.UnixMilli(at+59_000).UTC().Format("2006-01-02 15:04:05.000"))
		// A preview looks for the bytes of each version it offers.
		require.NoError(t, os.MkdirAll(filepath.Join(w.root, ".versions"), 0o755))
		for i := 1; i <= changed; i++ {
			require.NoError(t, os.WriteFile(filepath.Join(w.root, ".versions", strconv.Itoa(i)), make([]byte, 90), 0o600))
		}
		if dialect == "postgres" {
			run(`ANALYZE`)
		}
		require.NoError(t, c.Close()) // SQLite has this one only

		for name, who := range map[string][]int64{"everybody": nil, "one of 100 accounts": {8}} {
			runtime.GC()
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			base, peak := m.HeapAlloc, uint64(0)
			quit, over := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(over)
				for {
					var m runtime.MemStats
					runtime.ReadMemStats(&m)
					peak = max(peak, m.HeapAlloc)
					select {
					case <-quit:
						return
					case <-time.After(20 * time.Millisecond):
					}
				}
			}()
			x := &model.Rewind{StorageID: w.st.ID, CreatedBy: w.admin, AtMs: at, AccountIDs: who, NewFiles: model.RewindToTrash}
			from := time.Now()
			require.NoError(t, w.svc.Preview(w.as(admin), x))
			for {
				got, err := w.store.GetRewind(ctx, x.ID)
				require.NoError(t, err)
				if got.State != model.RewindPreparing {
					require.Equal(t, model.RewindReady, got.State, got.Error)
					break
				}
				require.Less(t, time.Since(from), 20*time.Minute)
				time.Sleep(20 * time.Millisecond)
			}
			took := time.Since(from)
			close(quit)
			<-over
			sum, err := w.svc.Sum(ctx, x.ID)
			require.NoError(t, err)
			want := int64(changed)
			if who != nil {
				want /= 100
			}
			some, err := w.store.ListRewindItems(ctx, x.ID, model.RewindItemQuery{Limit: 1})
			require.NoError(t, err)
			require.NotEmpty(t, some)
			require.Equal(t, want, sum.Counts[model.RewindItemRestore], "%v, such as %+v", sum.Counts, some[0])
			t.Logf("%s, %s: preview of %d files, %d found, in %s; memory %.1f MB above %.1f MB", dialect, name, files, want,
				took.Round(time.Millisecond), float64(peak-min(base, peak))/1e6, float64(base)/1e6)
			for what, ask := range map[string]func() error{
				"summary": func() error { _, err := w.svc.Sum(ctx, x.ID); return err },
				"page": func() error {
					_, err := w.store.ListRewindItems(ctx, x.ID, model.RewindItemQuery{Limit: 100})
					return err
				},
				"timeline": func() error { _, err := w.store.ListRewindHours(ctx, w.st.ID, "/", now-14*86400_000, now); return err },
				"accounts": func() error { _, err := w.store.ListRewindAccounts(ctx, w.st.ID, "/", at, 500); return err },
			} {
				from := time.Now()
				require.NoError(t, ask())
				t.Logf("%s, %s: %s in %s", dialect, name, what, time.Since(from).Round(time.Millisecond))
			}
		}
	})
}

// TestRewind_MeasureRun is how fast a run puts FILEX_TEST_REWIND_RUN small files
// back. Not run otherwise.
func TestRewind_MeasureRun(t *testing.T) {
	files, _ := strconv.Atoi(os.Getenv("FILEX_TEST_REWIND_RUN"))
	if files < 1 {
		t.Skip("FILEX_TEST_REWIND_RUN is not set")
	}
	onEngines(t, func(t *testing.T, conn *sql.DB, raw db.Store, dialect string) {
		w := newWorld(t, conn, raw, dialect)
		for i := range files {
			w.write(5, fmt.Sprintf("/d%d/f%d", i%20, i), "what it held")
		}
		at := moment()
		for i := range files {
			w.write(5, fmt.Sprintf("/d%d/f%d", i%20, i), "broken")
		}
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		from := time.Now()
		w.start(x)
		w.until(x.ID, model.RewindDone)
		took := time.Since(from)
		t.Logf("%s: %d files back in %s, %.0f a second", dialect, files, took.Round(time.Millisecond), float64(files)/took.Seconds())
	})
}
