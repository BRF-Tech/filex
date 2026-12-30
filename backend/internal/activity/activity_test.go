package activity_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func newRecorder(t *testing.T) *activity.Recorder {
	t.Helper()
	sqlDB, _ := dbtest.NewTestDB(t)
	return activity.New(sqlDB, "sqlite")
}

func entries(t *testing.T, r *activity.Recorder) []activity.Entry {
	t.Helper()
	r.Flush()
	rows, _, err := r.List(context.Background(), activity.Query{Limit: 500})
	require.NoError(t, err)
	return rows
}

// With no recorder running (a tool, a test that does not ask) Record does
// nothing and does not fail.
func TestRecordWithoutARecorderIsANoOp(t *testing.T) {
	restore := activity.Install(nil)
	defer restore()
	activity.Record(context.Background(), activity.Entry{Action: activity.ActionCreate, Path: "x"})
}

// A writer that falls behind drops rows and counts them - never makes the
// operation wait. The rows it kept are written once it catches up.
func TestAFullQueueDropsAndCounts(t *testing.T) {
	r := newRecorder(t)
	restore := activity.Install(r)
	defer restore()
	start := time.Now()
	for i := 0; i < activity.QueueSize+5; i++ {
		activity.Record(context.Background(), activity.Entry{Action: activity.ActionCreate, Path: "/f" + strconv.Itoa(i)})
	}
	require.Less(t, time.Since(start), 5*time.Second, "Record must not wait for the writer")
	s := r.Stats()
	require.EqualValues(t, 5, s.Dropped)
	require.Equal(t, activity.QueueSize, s.Queued)

	defer activity.SetDefault(r)()
	// Flush gives up after 10 s (the CSV export's "up to now" must not hang
	// on a slow database). 8,192 rows into SQLite under -race take about that
	// long on the build host and longer on a CI runner: 0.72.0's gate failed
	// here after 15.7 s. What this test holds is that every kept row is
	// written, so it waits for the writer itself.
	r.Flush()
	require.Eventually(t, func() bool { return r.Stats().Written == int64(activity.QueueSize) }, 3*time.Minute, 20*time.Millisecond,
		"every row the queue kept is written")
	require.Zero(t, r.Stats().Queued)
	r.Close()
	r.Close() // twice is safe
}

// Close writes what is queued.
func TestCloseWritesTheQueue(t *testing.T) {
	r := newRecorder(t)
	restore := activity.SetDefault(r)
	defer restore()
	for i := 0; i < 250; i++ {
		activity.Record(context.Background(), activity.Entry{Action: activity.ActionDelete, Path: "/g" + strconv.Itoa(i)})
	}
	r.Close()
	rows, total, err := r.List(context.Background(), activity.Query{Limit: 10})
	require.NoError(t, err)
	require.EqualValues(t, 250, total)
	require.Len(t, rows, 10)
}

// The row says what the context knows: the address, the protocol and the
// credential an outer layer put on it, completed by an inner one; the path
// as the panel shows it.
func TestRecordFillsFromTheSource(t *testing.T) {
	r := newRecorder(t)
	defer activity.SetDefault(r)()
	defer r.Close()
	ctx := activity.WithSource(context.Background(), activity.Source{IP: "198.51.100.4", Client: activity.ClientMount})
	ctx = activity.WithSource(ctx, activity.Source{Protocol: activity.ProtocolFTPS, Credential: "token:backup"})
	activity.Record(ctx, activity.Entry{Action: activity.ActionMove, Path: "a/b/", DestPath: "c"})
	rows := entries(t, r)
	require.Len(t, rows, 1)
	e := rows[0]
	require.Equal(t, "198.51.100.4", e.IP)
	require.Equal(t, activity.ProtocolFTPS, e.Protocol)
	require.Equal(t, "token:backup", e.Credential)
	require.Equal(t, activity.ClientMount, e.Client)
	require.Equal(t, "/a/b", e.Path)
	require.Equal(t, "/c", e.DestPath)
	require.Equal(t, activity.ResultOK, e.Result)
	require.False(t, e.At.IsZero())

	// Nobody and nothing: the system's row.
	activity.Record(context.Background(), activity.Entry{Action: activity.ActionDelete, Path: "/x"})
	rows = entries(t, r)
	require.Equal(t, activity.ProtocolSystem, rows[0].Protocol)
}

// Which program it was: what filex's own say about themselves, a browser by its
// name, and nothing for a program that is neither.
func TestClientOf(t *testing.T) {
	for _, c := range []struct{ header, agent, want string }{
		{"mount", "Go-http-client/1.1", activity.ClientMount},
		{" Desktop ", "Mozilla/5.0 (Windows NT 10.0) Electron/44", activity.ClientDesktop},
		{"", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140", activity.ClientBrowser},
		{"<b>", "curl/8.0", ""},
		{"", "", ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(activity.ClientHeader, c.header)
		r.Header.Set("User-Agent", c.agent)
		require.Equal(t, c.want, activity.ClientOf(r), "%+v", c)
	}
}

// An API key is named by its label, and by the identity it acts under only
// when the key has identities of its own: a key without any acts under its
// label, and "token:laptop (laptop)" said it twice.
func TestAKeyIsNamedOnce(t *testing.T) {
	key := &model.APIToken{Label: "laptop"}
	ctx := auth.WithToken(context.Background(), key)
	require.Equal(t, "token:laptop", activity.Capture(auth.WithTokenUser(ctx, key.DefaultUsername())).Credential)
	require.Equal(t, "token:laptop (backup-bot)", activity.Capture(auth.WithTokenUser(ctx, "backup-bot")).Credential)
	require.Equal(t, activity.ProtocolAPI, activity.Capture(ctx).Protocol)
}

// A long value is cut to its column without splitting a character.
func TestLongValuesAreCutOnACharacter(t *testing.T) {
	r := newRecorder(t)
	defer activity.SetDefault(r)()
	defer r.Close()
	long := ""
	for len(long) < 400 {
		long += "ş"
	}
	activity.Record(context.Background(), activity.Entry{Action: activity.ActionCreate, Path: "/p", User: "x" + long, Version: long})
	rows := entries(t, r)
	require.Len(t, rows, 1)
	require.LessOrEqual(t, len(rows[0].User), 320)
	require.LessOrEqual(t, len(rows[0].Version), 64)
	require.True(t, len(rows[0].User) > 300)
	for _, s := range []string{rows[0].User, rows[0].Version} {
		require.Equal(t, s, string([]rune(s)), "a cut character: %q", s)
	}
}

// One download per read from the first byte, whatever the order and number
// of pieces; a read that started further in is no download; a read that
// stopped short is a failed one.
func TestReadIsOneDownload(t *testing.T) {
	r := newRecorder(t)
	defer activity.SetDefault(r)()
	defer r.Close()
	ctx := activity.WithSource(context.Background(), activity.Source{Protocol: activity.ProtocolSFTP})

	full := activity.NewRead(ctx, 1, "/big.bin", 1000)
	var wg sync.WaitGroup
	for off := 900; off >= 0; off -= 100 {
		wg.Add(1)
		go func(off int) {
			defer wg.Done()
			full.Saw(int64(off), 100)
		}(off)
	}
	wg.Wait()
	full.Done()
	full.Done() // once

	resumed := activity.NewRead(ctx, 1, "/big.bin", 1000)
	resumed.Saw(500, 500)
	resumed.Done()

	short := activity.NewRead(ctx, 1, "/short.bin", 1000)
	short.Saw(0, 300)
	short.Done()

	empty := activity.NewRead(ctx, 1, "/empty", 0)
	empty.Saw(0, 0)
	empty.Done()

	part := activity.NewRead(ctx, 1, "/part.bin", 1000).Expect(100)
	part.Saw(0, 100)
	part.Done()

	opened := activity.NewRead(ctx, 1, "/opened-only", 1000)
	opened.Done()

	rows := entries(t, r)
	byPath := map[string]activity.Entry{}
	for _, e := range rows {
		byPath[e.Path] = e
		require.Equal(t, activity.ActionDownload, e.Action)
	}
	require.Len(t, rows, 4, "%v", rows)
	require.Equal(t, activity.ResultOK, byPath["/big.bin"].Result)
	require.Equal(t, activity.ResultError, byPath["/short.bin"].Result)
	require.EqualValues(t, 300, byPath["/short.bin"].Detail["bytes_sent"])
	require.Equal(t, activity.ResultOK, byPath["/empty"].Result)
	require.Equal(t, activity.ResultOK, byPath["/part.bin"].Result)
}

// An HTTP answer read through ReadWriter is a download when it reached the
// end.
func TestReadWriterCountsTheAnswer(t *testing.T) {
	r := newRecorder(t)
	defer activity.SetDefault(r)()
	defer r.Close()
	rd := activity.NewRead(context.Background(), 2, "/doc.pdf", 11)
	rw := httptest.NewRecorder()
	w := activity.ReadWriter(rw, rd, 0)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("hello "))
	_, _ = w.Write([]byte("world"))
	rd.Done()
	rows := entries(t, r)
	require.Len(t, rows, 1)
	require.Equal(t, activity.ResultOK, rows[0].Result)
	require.Equal(t, "hello world", rw.Body.String())
}

// The cost a file operation pays for its row: Record puts it on the queue
// and returns. BenchmarkRecord is the number in docs/METRICS.md.
func BenchmarkRecord(b *testing.B) {
	// A queue nobody drains, replaced before it fills: the cost measured is
	// the caller's, never a drop's.
	defer activity.Install(activity.New(nil, "sqlite"))()
	ctx := activity.WithSource(context.Background(), activity.Source{IP: "192.0.2.1", Protocol: activity.ProtocolWebDAV})
	e := activity.Entry{StorageID: activity.Int64(1), Action: activity.ActionDownload, Path: "/Reports/q1.pdf"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		activity.Record(ctx, e)
		if i%activity.QueueSize == activity.QueueSize-1 {
			b.StopTimer()
			activity.Install(activity.New(nil, "sqlite"))
			b.StartTimer()
		}
	}
}
