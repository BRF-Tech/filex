package local

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/cases"

	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// One file has one path: what the disk finds under another spelling of a name
// is not there for a question, and in the way of a write.
//
// The disk of the test host may tell the two apart, so the driver is told what
// a disk that does not would say, and both files are really there: a verb that
// does not ask reaches the second one.
func TestVerbs_ANameAsTheDiskHoldsIt(t *testing.T) {
	d := newDriver(t)
	ctx := context.Background()
	for _, p := range []string{"Reports/May.txt", "reports/May.txt", "Reports/may.txt"} {
		require.NoError(t, os.MkdirAll(filepath.Join(d.root, filepath.Dir(p)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(d.root, p), []byte("text"), 0o600))
	}
	disk := map[string]string{"reports": "Reports", "may.txt": "May.txt"}
	d.held = func(dir, name string) (string, error) {
		if as, ok := disk[name]; ok {
			return as, nil
		}
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			return "", nil
		}
		return name, nil
	}

	for _, p := range []string{"reports/May.txt", "Reports/may.txt"} {
		_, err := d.Stat(ctx, p)
		assert.ErrorIs(t, err, storage.ErrNotFound, p)
		_, err = d.Read(ctx, p)
		assert.ErrorIs(t, err, storage.ErrNotFound, p)
		_, err = d.ReadRange(ctx, p, 0, 1)
		assert.ErrorIs(t, err, storage.ErrNotFound, p)
		assert.ErrorIs(t, d.SetMtime(ctx, p, time.Now()), storage.ErrNotFound, p)
		assert.ErrorIs(t, d.Delete(ctx, p), storage.ErrNotFound, p)
		assert.ErrorIs(t, d.Move(ctx, p, "x.txt"), storage.ErrNotFound, p)
		assert.ErrorIs(t, d.Copy(ctx, p, "x.txt"), storage.ErrNotFound, p)
		assert.ErrorIs(t, d.Write(ctx, p, strings.NewReader("new"), 3), storage.ErrOtherSpelling, p)
		require.NoError(t, d.Write(ctx, "other.txt", strings.NewReader("o"), 1))
		assert.ErrorIs(t, d.Move(ctx, "other.txt", p), storage.ErrOtherSpelling, p)
		assert.ErrorIs(t, d.Copy(ctx, "other.txt", p), storage.ErrOtherSpelling, p)
	}
	_, err := d.List(ctx, "reports")
	assert.ErrorIs(t, err, storage.ErrNotFound)
	assert.ErrorIs(t, d.Mkdir(ctx, "reports/sub"), storage.ErrOtherSpelling)
	assert.ErrorIs(t, d.Write(ctx, "reports/new.txt", strings.NewReader("n"), 1), storage.ErrOtherSpelling)

	rc, err := d.Read(ctx, "Reports/May.txt")
	require.NoError(t, err)
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	assert.Equal(t, "text", string(got))
	require.NoError(t, d.Write(ctx, "Reports/June.txt", strings.NewReader("j"), 1))

	// A rename that changes only the letters' case is one.
	require.NoError(t, d.Move(ctx, "Reports/May.txt", "Reports/may.txt"))
	assert.ErrorIs(t, d.Move(ctx, "Reports/June.txt", "reports/June.txt"), storage.ErrOtherSpelling, "another folder")
}

func TestStat_ALinkIsNamedAsTheDiskHoldsIt(t *testing.T) {
	d := newDriver(t)
	require.NoError(t, os.WriteFile(filepath.Join(d.root, "a.txt"), nil, 0o600))
	if err := os.Symlink("a.txt", filepath.Join(d.root, "link")); err != nil {
		t.Skip("no symlinks here")
	}
	_, err := d.Stat(context.Background(), "link")
	require.NoError(t, err)
	d.held = func(string, string) (string, error) { return "Link", nil }
	_, err = d.Stat(context.Background(), "link")
	assert.ErrorIs(t, err, storage.ErrNotFound)
}

// Where a backslash separates the disk is Windows', and some names are none.
func TestWindowsNamesNameNothing(t *testing.T) {
	d := newDriver(t)
	d.backslash = true
	ctx := context.Background()
	for _, p := range []string{"a.txt.", "a.txt ", "a./b.txt", "a.txt::$DATA"} {
		_, err := d.Stat(ctx, p)
		assert.ErrorIs(t, err, storage.ErrNotFound, p)
		assert.ErrorIs(t, d.Write(ctx, p, strings.NewReader("x"), 1), leafname.ErrRefused, p)
	}
	entries, err := os.ReadDir(d.root)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// diskNames on a disk that does not tell letter case apart, and on one that
// does.
func TestDiskNames(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Report.txt"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "2025"), nil, 0o600))
	folding := func(p string) (fs.FileInfo, error) {
		entries, err := os.ReadDir(filepath.Dir(p))
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if strings.EqualFold(e.Name(), filepath.Base(p)) {
				return e.Info()
			}
		}
		return nil, fs.ErrNotExist
	}
	exact := func(p string) (fs.FileInfo, error) {
		entries, _ := os.ReadDir(filepath.Dir(p))
		for _, e := range entries {
			if e.Name() == filepath.Base(p) {
				return e.Info()
			}
		}
		return nil, fs.ErrNotExist
	}
	for _, c := range []struct {
		what       string
		lstat      func(string) (fs.FileInfo, error)
		name, want string
	}{
		{"folding", folding, "Report.txt", "Report.txt"},
		{"folding", folding, "report.TXT", "Report.txt"},
		{"folding", folding, "2025", "2025"},
		{"folding", folding, "none", ""},
		{"exact", exact, "Report.txt", "Report.txt"},
		{"exact", exact, "report.TXT", ""},
	} {
		got, err := (&diskNames{lstat: c.lstat}).held(dir, c.name)
		require.NoError(t, err)
		assert.Equal(t, c.want, got, "%s disk, %s", c.what, c.name)
	}

	// The names are kept while the folder has not changed.
	n := &diskNames{lstat: folding}
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(dir, old, old))
	_, err := n.held(dir, "report.txt")
	require.NoError(t, err)
	assert.Len(t, n.dirs, 1)
	require.NoError(t, os.Rename(filepath.Join(dir, "Report.txt"), filepath.Join(dir, "REPORT.txt")))
	got, err := n.held(dir, "Report.txt")
	require.NoError(t, err)
	assert.Equal(t, "REPORT.txt", got)
}

// Every way a disk has of taking two names for one is seen, also where the
// letters alone do not lead from one to the other.
func TestDiskNames_OtherWaysToFold(t *testing.T) {
	ascii := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r - 'A' + 'a'
			}
			return r
		}, s)
	}
	trimmed := func(s string) string { return strings.TrimRight(s, ". ") }
	short := func(s string) string {
		if s == "202501~1" {
			return "20250101-1"
		}
		return s
	}
	full := cases.Fold().String
	for _, c := range []struct {
		what             string
		fold             func(string) string
		held, name, want string
	}{
		{"only ASCII letters", ascii, "Müşteri", "müşteri", "Müşteri"},
		{"only ASCII letters", ascii, "Müşteri", "Müşteri", "Müşteri"},
		{"a dot at the end", trimmed, "2025", "2025.", storage.UnknownName()},
		{"a space at the end", trimmed, "2025", "2025 ", storage.UnknownName()},
		{"short names", short, "20250101-1", "202501~1", storage.UnknownName()},
		{"full folding", full, "Straße", "Strasse", storage.UnknownName()},
		{"full folding", full, "Strasse", "Straße", storage.UnknownName()},
		{"full folding", full, "ss", "ß", storage.UnknownName()},
		{"full folding", full, "ß", "ss", storage.UnknownName()},
		{"full folding", full, "ﬁ", "fi", storage.UnknownName()},
		{"full folding", full, "fi", "ﬁ", storage.UnknownName()},
	} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, c.held), nil, 0o600))
		n := &diskNames{lstat: func(p string) (fs.FileInfo, error) {
			if c.fold(filepath.Base(p)) == c.fold(c.held) {
				return os.Lstat(filepath.Join(dir, c.held))
			}
			return nil, fs.ErrNotExist
		}}
		got, err := n.held(dir, c.name)
		require.NoError(t, err)
		assert.Equal(t, c.want, got, "%s: %q asked, %q held", c.what, c.name, c.held)
	}
}

// Gone is what the disk does not find when it is asked again, and nothing else.
func TestDiskNames_GoneSince(t *testing.T) {
	dir := t.TempDir()
	asked := 0
	n := &diskNames{lstat: func(string) (fs.FileInfo, error) {
		if asked++; asked > 2 {
			return nil, fs.ErrNotExist
		}
		return os.Lstat(dir)
	}}
	got, err := n.held(dir, "a.txt")
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, 3, asked)
}
