package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// put writes dir/name, age old.
func put(t *testing.T, dir, name string, age time.Duration) string {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, []byte(name), 0o755))
	at := time.Now().Add(-age)
	require.NoError(t, os.Chtimes(p, at, at))
	return p
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestPruneBackups_KeepsTheNewest(t *testing.T) {
	for _, base := range []string{"filex", "filex.exe"} {
		for keep, want := range map[int][]string{
			-1: {"0.70.0", "0.71.0", "0.72.0", "0.73.0"},
			0:  {"0.70.0", "0.71.0", "0.72.0", "0.73.0"}, // not set: all of them
			1:  {"0.73.0"},
			2:  {"0.70.0", "0.73.0"}, // 0.70.0 was put aside after 0.72.0: a downgrade
			3:  {"0.70.0", "0.72.0", "0.73.0"},
			9:  {"0.70.0", "0.71.0", "0.72.0", "0.73.0"},
		} {
			dir := t.TempDir()
			exe := put(t, dir, base, 0)
			put(t, dir, base+".bak-0.71.0", 72*time.Hour)
			put(t, dir, base+".bak-0.72.0", 48*time.Hour)
			put(t, dir, base+".bak-0.70.0", 24*time.Hour)
			made := put(t, dir, base+".bak-0.73.0", 0)

			_, err := pruneBackups(exe, made, keep)
			require.NoError(t, err)

			expect := []string{base}
			for _, v := range want {
				expect = append(expect, base+".bak-"+v)
			}
			assert.ElementsMatch(t, expect, names(t, dir), "%s keep %d", base, keep)
		}
	}
}

// The copy this update made stays, however old its date says it is.
func TestPruneBackups_TheCopyJustMadeAlwaysStays(t *testing.T) {
	dir := t.TempDir()
	exe := put(t, dir, "filex", 0)
	made := put(t, dir, "filex.bak-0.73.0", 1000*time.Hour)
	put(t, dir, "filex.bak-0.74.0", 0)

	_, err := pruneBackups(exe, made, 1)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"filex", "filex.bak-0.73.0"}, names(t, dir))
}

func TestPruneBackups_TouchesNothingElse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tools [x]")
	require.NoError(t, os.Mkdir(dir, 0o755))
	exe := put(t, dir, "filex", 0)
	made := put(t, dir, "filex.bak-0.73.0", 0)
	gone := put(t, dir, "filex.bak-v0.72.0", time.Hour)
	others := []string{
		"filex.old-0.72.0",               // Windows: the next update's to delete
		"filex.bak-0.72.0-before-update", // somebody's own
		"filex.bak-0.72.0-rc.1",
		"filex.bak-0.72.0.sig",
		"filex.bak-0.72",
		"filex.bak-latest",
		"filex.bak-",
		"filex.bak",
		"filex-watch.bak-0.72.0",
		"my-filex.bak-0.72.0",
		"instance.sqlite.pre-0.72.0-20261201T000000Z",
	}
	for _, n := range others {
		put(t, dir, n, 1000*time.Hour)
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "filex.bak-0.60.0"), 0o755))
	others = append(others, "filex.bak-0.60.0")
	if err := os.Symlink(exe, filepath.Join(dir, "filex.bak-0.61.0")); err == nil {
		others = append(others, "filex.bak-0.61.0")
	}

	removed, err := pruneBackups(exe, made, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{gone}, removed)
	assert.ElementsMatch(t, append(others, "filex", "filex.bak-0.73.0"), names(t, dir))
}

// A second update before the restart: the copy under the running version's
// name is that version, and what is in place was never started.
func TestKeepBinary_APendingRestartKeepsTheVersionThatRuns(t *testing.T) {
	dir := t.TempDir()
	exe := put(t, dir, "filex", 0)
	made := filepath.Join(dir, "filex.bak-0.73.0")

	require.True(t, keepBinary(exe, made, true), "nothing under that name: a copy is made")
	require.NoError(t, os.WriteFile(exe, []byte("never started"), 0o755))
	require.True(t, keepBinary(exe, made, true))
	got, err := os.ReadFile(made)
	require.NoError(t, err)
	assert.Equal(t, "filex", string(got))

	require.True(t, keepBinary(exe, made, false))
	got, err = os.ReadFile(made)
	require.NoError(t, err)
	assert.Equal(t, "never started", string(got))
}

// ── through Apply ──────────────────────────────────────────────────────────

// installed is a filex 0.73.0 with three older copies beside it, that updates
// to a program answering --version with says.
func installed(t *testing.T, says string, keep int) (*Service, Release, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the staged program is a shell script")
	}
	t.Setenv("INVOCATION_ID", "") // never restart a unit of the machine
	dir := t.TempDir()
	exe := put(t, dir, "filex", 0)
	put(t, dir, "filex.bak-0.70.0", 72*time.Hour)
	put(t, dir, "filex.bak-0.71.0", 48*time.Hour)
	put(t, dir, "filex.bak-0.72.0", 24*time.Hour)
	before := executable
	executable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { executable = before })

	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	program := []byte("#!/bin/sh\necho '" + says + "'\n")
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "filex", Mode: 0o755, Size: int64(len(program)), Typeflag: tar.TypeReg}))
	_, err := tw.Write(program)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive.Bytes()) }))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(archive.Bytes())

	s := New(Config{Enabled: true, Policy: PolicyManual, CurrentVersion: "0.73.0", KeepBackups: keep, Install: Install{Mode: ModeBinary}})
	return s, Release{Version: "v0.74.0", Assets: []Asset{{
		OS: runtime.GOOS, Arch: runtime.GOARCH, URL: srv.URL + "/filex.tar.gz", SHA256: hex.EncodeToString(sum[:]),
	}}}, dir
}

func TestApply_DeletesOlderCopiesOnlyAfterItSucceeded(t *testing.T) {
	all := []string{"filex", "filex.bak-0.70.0", "filex.bak-0.71.0", "filex.bak-0.72.0"}

	t.Run("succeeded", func(t *testing.T) {
		s, target, dir := installed(t, "filex 0.74.0", 2)
		require.NoError(t, s.Apply(context.Background(), target))
		assert.ElementsMatch(t, []string{"filex", "filex.bak-0.72.0", "filex.bak-0.73.0"}, names(t, dir))
		got, err := os.ReadFile(filepath.Join(dir, "filex.bak-0.73.0"))
		require.NoError(t, err)
		assert.Equal(t, "filex", string(got), "the copy is the version that was replaced")
	})
	t.Run("not set", func(t *testing.T) {
		s, target, dir := installed(t, "filex 0.74.0", 0)
		require.NoError(t, s.Apply(context.Background(), target))
		assert.ElementsMatch(t, append(all, "filex.bak-0.73.0"), names(t, dir))
	})
	t.Run("the new binary does not work", func(t *testing.T) {
		s, target, dir := installed(t, "something else", 1)
		require.Error(t, s.Apply(context.Background(), target))
		assert.ElementsMatch(t, all, names(t, dir))
	})
	t.Run("the step before it failed", func(t *testing.T) {
		s, target, dir := installed(t, "filex 0.74.0", 1)
		s.SetPreApply(func(context.Context, Release) error { return errors.New("no backup") })
		require.Error(t, s.Apply(context.Background(), target))
		assert.ElementsMatch(t, all, names(t, dir))
	})
	t.Run("no copy could be made", func(t *testing.T) {
		s, target, dir := installed(t, "filex 0.74.0", 1)
		// A folder where the copy would go.
		require.NoError(t, os.Mkdir(filepath.Join(dir, "filex.bak-0.73.0"), 0o755))
		require.NoError(t, s.Apply(context.Background(), target))
		assert.ElementsMatch(t, append(all, "filex.bak-0.73.0"), names(t, dir), "the older ones are all there is to go back to")
	})
}
