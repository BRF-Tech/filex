package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/filesync"
)

// ── a pair's first sync is not held to --window (task #481, GitHub #163) ──
//
// With "Evenings & nights" chosen in the desktop app, a folder added at noon
// stayed empty on the computer until 19:00: the window held its first sync
// like any other round, and the person was left asking where the files were.
// Now a pair that has never finished a pass (no baseline) gets its first pass
// at once, outside the window too, and that pass is not cut when the window
// closes; the window applies from the pair's second pass on.

// syncedBefore gives a pair a baseline: a folder that has finished a pass.
func syncedBefore(t *testing.T, st *filesync.Store, id string) {
	t.Helper()
	require.NoError(t, st.SaveBaseline(id, filesync.Baseline{}))
}

// listingServer answers every request with an empty folder and records the
// remote each listing (`action=index`) asked for.
func listingServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var listed []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("action") == "index" {
			mu.Lock()
			listed = append(listed, r.URL.Query().Get("path"))
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"adapter":"docs","files":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), listed...)
	}
}

// listedAny reports whether any listing asked for a remote containing name.
func listedAny(listed []string, name string) bool {
	for _, p := range listed {
		if strings.Contains(p, name) {
			return true
		}
	}
	return false
}

func TestSyncRun_OutsideTheWindowANewPairStillGetsItsFirstSync(t *testing.T) {
	dir, st := syncEnv(t)
	srv, listed := listingServer(t)
	old, err := st.AddPair(filesync.Pair{Local: filepath.Join(dir, "old"), Remote: "docs://old"})
	require.NoError(t, err)
	syncedBefore(t, st, old.ID)
	fresh, err := st.AddPair(filesync.Pair{Local: filepath.Join(dir, "fresh"), Remote: "docs://fresh"})
	require.NoError(t, err)
	outsideWindow(t)

	err, out, _ := runSync(t, context.Background(), "run", "--url", srv.URL, "--token", "t", "--window", "22:00-07:00")
	require.NoError(t, err)
	require.True(t, listedAny(listed(), "fresh"), "the new pair's first sync ran outside the window: %v", listed())
	require.False(t, listedAny(listed(), "old"), "a pair synced before waits for the window: %v", listed())
	require.True(t, st.HasBaseline(fresh.ID), "the first pass finished")
	require.DirExists(t, filepath.Join(dir, "fresh"))
	require.Contains(t, out, "sync: outside the sync window 22:00-07:00; folders synced before wait for it")
}

// Only new pairs: every one of them ran, so nothing waits and the window is
// not mentioned.
func TestSyncRun_OutsideTheWindowOnlyNewPairsSaysNothingOfTheWindow(t *testing.T) {
	dir, st := syncEnv(t)
	srv, listed := listingServer(t)
	_, err := st.AddPair(filesync.Pair{Local: filepath.Join(dir, "fresh"), Remote: "docs://fresh"})
	require.NoError(t, err)
	outsideWindow(t)

	err, out, _ := runSync(t, context.Background(), "run", "--url", srv.URL, "--token", "t", "--window", "22:00-07:00")
	require.NoError(t, err)
	require.True(t, listedAny(listed(), "fresh"))
	require.NotContains(t, out, "sync window")
}

// The watcher: a new pair's first pass runs while the window is closed, the
// pair synced before is left alone, a pair ADDED while the window is closed
// is read from pairs.json and gets its first pass too, and "waiting for the
// sync window" is said again after each first pass (its progress told the
// desktop app a pass was running).
func TestLiveClosedWindowRunsOnlyFirstPasses(t *testing.T) {
	newPair := filesync.Pair{ID: "p-new", Local: "/tmp/new", Remote: "docs://new"}
	oldPair := filesync.Pair{ID: "p-old", Local: "/tmp/old", Remote: "docs://old"}
	addedPair := filesync.Pair{ID: "p-added", Local: "/tmp/added", Remote: "docs://added"}
	r := newLoopRig(t, []filesync.Pair{oldPair, newPair}, 40*time.Millisecond)
	settled := map[string]bool{oldPair.ID: true}
	inner := r.loop.runPass
	r.loop.runPass = func(ctx context.Context, p filesync.Pair, dirs []string) (filesync.Result, error) {
		res, err := inner(ctx, p, dirs)
		r.set(func() { settled[p.ID] = true })
		return res, err
	}
	r.loop.firstOwed = func(p filesync.Pair) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return !settled[p.ID]
	}
	win, err := parseSyncWindow("22:00-07:00")
	require.NoError(t, err)
	r.loop.window = win
	r.loop.clock = func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.Local) }
	r.start()

	p := r.next(2 * time.Second)
	require.Equal(t, newPair.ID, p.pair)
	require.Nil(t, p.dirs, "a full pass")
	r.none(250 * time.Millisecond)

	r.set(func() { r.pairs = append(r.pairs, addedPair) })
	r.loop.notePairsFile()
	p = r.next(2 * time.Second)
	require.Equal(t, addedPair.ID, p.pair)
	require.Nil(t, p.dirs)
	r.none(250 * time.Millisecond)

	waitUntil(t, 2*time.Second, "said again after the second first pass", func() bool {
		return strings.Count(r.out.String(), "sync: waiting for the sync window 22:00-07:00") == 2
	})
}

// A first pass is not cut when the window closes: cut, it would leave a
// baseline behind and the rest of the first sync would wait for the next
// window after all. Any other pass ends with the window.
func TestLivePassCtxLeavesAFirstPassUncut(t *testing.T) {
	win, err := parseSyncWindow("19:00-08:00")
	require.NoError(t, err)
	evening := time.Date(2026, 12, 12, 20, 0, 0, 0, time.Local)
	l := &liveLoop{
		window:    win,
		clock:     func() time.Time { return evening },
		firstOwed: func(p filesync.Pair) bool { return p.ID == "p-new" },
	}
	ctx, cancel := l.passCtx(context.Background(), filesync.Pair{ID: "p-new"})
	defer cancel()
	_, has := ctx.Deadline()
	require.False(t, has, "a first pass runs to its end")

	ctx, cancel2 := l.passCtx(context.Background(), filesync.Pair{ID: "p-old"})
	defer cancel2()
	dl, has := ctx.Deadline()
	require.True(t, has)
	want := time.Date(2026, 12, 13, 8, 0, 0, 0, time.Local)
	require.True(t, dl.Equal(want), "the window's end: got %s, want %s", dl, want)
}

// A first pass that fails outside the window (the server unreachable) is
// tried again an interval later, not on every lap of the loop.
func TestLiveFailedFirstPassWaitsAnIntervalOutsideTheWindow(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.Local)
	runs := 0
	l := &liveLoop{
		interval:  30 * time.Second,
		now:       func() time.Time { return now },
		firstOwed: func(filesync.Pair) bool { return true }, // every pass fails: never a baseline
		runPass: func(context.Context, filesync.Pair, []string) (filesync.Result, error) {
			runs++
			return filesync.Result{}, errors.New("dial tcp: connection refused")
		},
		out: io.Discard,
	}
	l.init()
	l.pairs = []filesync.Pair{{ID: "p-new", Remote: "docs://new"}}

	require.True(t, l.firstPasses(context.Background()))
	require.False(t, l.firstPasses(context.Background()), "not again on the next lap")
	now = now.Add(31 * time.Second)
	require.True(t, l.firstPasses(context.Background()))
	require.Equal(t, 2, runs)
}

// Without firstOwed (nil) nothing runs outside the window: the loop's rule
// is the caller's to switch on.
func TestLiveFirstPassesNeedsFirstOwed(t *testing.T) {
	l := &liveLoop{out: io.Discard, runPass: func(context.Context, filesync.Pair, []string) (filesync.Result, error) {
		t.Fatal("no pass without firstOwed")
		return filesync.Result{}, nil
	}}
	l.init()
	l.pairs = []filesync.Pair{{ID: "p-new"}}
	require.False(t, l.firstPasses(context.Background()))
}

// A Files On-Demand pair has no first sync to run (firstPassOwed).
func TestFirstPassOwedSkipsOnDemandAndSyncedPairs(t *testing.T) {
	_, st := syncEnv(t)
	owed := firstPassOwed(st)
	require.True(t, owed(filesync.Pair{ID: "pair-1"}))
	require.False(t, owed(filesync.Pair{ID: "pair-1", OnDemand: true}))
	syncedBefore(t, st, "pair-1")
	require.False(t, owed(filesync.Pair{ID: "pair-1"}))
}
