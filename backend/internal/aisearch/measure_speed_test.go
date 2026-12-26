package aisearch_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// TestMeasureSearch says how long one question takes and how much memory it
// needs with an index of the size FILEX_MEASURE_AI_FILES names ("20000,50000":
// one size after the other). Five passages a file, 1,024 dimensions, SQLite on
// disk - the engine with one connection. A measurement, not a check: it is
// skipped without the variable (scripts/measure-ai-search-speed.sh).
func TestMeasureSearch(t *testing.T) {
	sizes := os.Getenv("FILEX_MEASURE_AI_FILES")
	if sizes == "" {
		t.Skip("a measurement: FILEX_MEASURE_AI_FILES is not set")
	}
	for _, s := range strings.Split(sizes, ",") {
		files, err := strconv.Atoi(strings.TrimSpace(s))
		require.NoError(t, err)
		t.Run(strconv.Itoa(files), func(t *testing.T) { measureSearch(t, files) })
	}
}

func measureSearch(t *testing.T, files int) {
	const dimensions, passages, near = 1024, 5, 300
	ctx := context.Background()
	drv := db.MustGet("sqlite")
	file := filepath.Join(t.TempDir(), "filex.db")
	conn, err := drv.Open(ctx, file)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.Migrate(ctx, drv, conn))
	store := drv.NewStore(conn)
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/main", Enabled: true})
	require.NoError(t, err)

	// The question's vector: whole numbers up to 127, which rounding to a byte
	// leaves as they are.
	question, stored := make([]float32, dimensions), make([]byte, dimensions)
	for i := range question {
		v := int8((i*37)%255 - 127)
		question[i], stored[i] = float32(v), byte(v)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"index": 0, "embedding": question}}})
	}))
	t.Cleanup(srv.Close)

	settings := aisearch.Defaults()
	settings.SearchEnabled, settings.AllowPrivate = true, true
	settings.Provider, settings.BaseURL, settings.EmbedModel = assistant.KindOpenAI, srv.URL, "m"
	settings.RequestsPerMinute, settings.TimeoutSeconds = aisearch.BoundsPerMinute[1], aisearch.BoundsTimeout[1]
	svc := aisearch.New(&aisearch.Config{Store: store}, store, texts{}, nil)
	require.NoError(t, svc.Config.Save(ctx, settings))
	l := svc.Config.Load(ctx)

	began := time.Now()
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := tx.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
		INSERT INTO nodes (storage_id, name, path, path_hash, type, size, mime)
		SELECT ?, 'f'||i||'.txt', '/d'||(i%500)||'/f'||i||'.txt', lower(hex(randomblob(16))), 'file', 1000, 'text/plain' FROM n`, files, st.ID)
	exec(`INSERT INTO ai_documents (node_id, profile, content_sig, chunks, state, updated_ms)
		SELECT id, ?, 'x', ?, ?, 0 FROM nodes`, l.Profile(), passages, model.AIDocumentReady)
	for c := range passages {
		exec(`INSERT INTO ai_vectors (node_id, chunk, start_at, end_at, vec) SELECT id, ?, 0, 100, randomblob(?) FROM nodes`, c, dimensions)
	}
	exec(`UPDATE ai_vectors SET vec=? WHERE chunk=2 AND node_id IN (SELECT id FROM nodes ORDER BY id DESC LIMIT ?)`, stored, near)
	require.NoError(t, tx.Commit())
	info, err := os.Stat(file)
	require.NoError(t, err)
	t.Logf("%d files, %d passages, database %d MB, filled in %s", files, files*passages, info.Size()>>20, time.Since(began).Round(time.Millisecond))

	runtime.GC()
	heap, rss := memoryNow()
	peakHeap, peakRSS := heap, rss
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				h, r := memoryNow()
				peakHeap, peakRSS = max(peakHeap, h), max(peakRSS, r)
			}
		}
	}()

	gate := aisearch.Gate{Storages: []int64{st.ID}, Sees: func(*model.Node) bool { return true }}
	ask := func(person int64) time.Duration {
		at := time.Now()
		found, more, err := svc.Search(ctx, l, person, "a question", gate, 200)
		if err != nil || len(found) != 200 || !more {
			t.Errorf("found %d, more %v, err %v", len(found), more, err)
		}
		return time.Since(at)
	}
	var alone []time.Duration
	for range 5 {
		alone = append(alone, ask(1))
	}
	first := alone[0]
	slices.Sort(alone)
	t.Logf("one at a time: first %s, median %s, slowest %s", first.Round(time.Millisecond),
		alone[2].Round(time.Millisecond), alone[4].Round(time.Millisecond))

	together := make([]time.Duration, 4)
	var wg sync.WaitGroup
	for i := range together {
		wg.Add(1)
		go func() {
			defer wg.Done()
			together[i] = ask(int64(i + 10))
		}()
	}
	wg.Wait()
	t.Logf("four people at once: slowest %s", slices.Max(together).Round(time.Millisecond))
	close(stop)
	<-stopped
	t.Logf("memory: Go heap %d -> %d MB, process %d -> %d MB", heap>>20, peakHeap>>20, rss>>20, peakRSS>>20)
}

// memoryNow is the Go heap in use and the process's memory (Linux; 0
// elsewhere), in bytes.
func memoryNow() (heap, rss uint64) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	status, _ := os.ReadFile("/proc/self/status")
	for _, line := range strings.Split(string(status), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "VmRSS:" {
			kb, _ := strconv.ParseUint(f[1], 10, 64)
			rss = kb << 10
		}
	}
	return m.HeapAlloc, rss
}
