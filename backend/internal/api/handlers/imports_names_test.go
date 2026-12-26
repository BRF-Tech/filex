package handlers_test

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// foldsNames is a storage that does not tell letter case apart, on any disk.
// mute: it does not say how it spells a name.
type foldsNames struct {
	*local.Driver
	mute atomic.Bool
}

func (d *foldsNames) held(p string) error {
	return storage.AsHeld(context.Background(), p, func(_ context.Context, dir, name string) (string, error) {
		entries, err := os.ReadDir(filepath.Join(d.Root(), filepath.FromSlash(dir)))
		if err != nil {
			return "", nil
		}
		other := ""
		for _, e := range entries {
			if e.Name() == name {
				return name, nil
			}
			if strings.EqualFold(e.Name(), name) {
				other = e.Name()
			}
		}
		if other != "" && d.mute.Load() {
			other = storage.UnknownName()
		}
		return other, nil
	})
}

func (d *foldsNames) Stat(ctx context.Context, p string) (storage.Object, error) {
	if err := d.held(p); err != nil {
		return storage.Object{}, storage.NotThere(err)
	}
	return d.Driver.Stat(ctx, p)
}

func (d *foldsNames) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	if err := d.held(p); err != nil {
		return nil, storage.NotThere(err)
	}
	return d.Driver.Read(ctx, p)
}

func (d *foldsNames) Write(ctx context.Context, p string, r io.Reader, size int64) error {
	if err := d.held(p); err != nil {
		return err
	}
	return d.Driver.Write(ctx, p, r, size)
}

func (d *foldsNames) Mkdir(ctx context.Context, p string) error {
	if err := d.held(p); err != nil {
		return err
	}
	return d.Driver.Mkdir(ctx, p)
}

func (d *foldsNames) Move(ctx context.Context, src, dst string) error {
	if err := d.held(src); err != nil {
		return storage.NotThere(err)
	}
	if err := d.held(dst); err != nil {
		return err
	}
	return d.Driver.Move(ctx, src, dst)
}

func (d *foldsNames) Delete(ctx context.Context, p string) error {
	if err := d.held(p); err != nil {
		return storage.NotThere(err)
	}
	return d.Driver.Delete(ctx, p)
}

// newFoldingFix is an import fixture whose first storage is such a one.
func newFoldingFix(t *testing.T) (*importFix, *foldsNames) {
	t.Helper()
	f, d := newImportFix(t), &foldsNames{}
	f.serve(func(l *local.Driver) storage.Driver { d.Driver = l; return d })
	return f, d
}

// respell gives what is at rel another spelling of its name, as a person does.
func (f *importFix) respell(rel, name string) {
	f.t.Helper()
	require.NoError(f.t, os.Rename(filepath.Join(f.Root, rel), filepath.Join(f.Root, path.Dir(rel), name)))
}

// A folder or a file whose letter case the person changed is still the one the
// import brought: unchanged when its source is, replaced when that is newer.
func TestImport_WhatThePersonRespelledIsStillTheImports(t *testing.T) {
	f, _ := newFoldingFix(t)
	f.Cloud.Put("Photos/a.txt", "a", importDay)
	f.Cloud.Put("Photos/Sub/b.txt", "b", importDay)
	f.Cloud.Put("c.txt", "c", importDay)
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	require.Equal(t, "ok", f.wait(job.ID).Status)
	f.respell("d/Photos/Sub", "SUB")
	f.respell("d/Photos", "photos")
	f.respell("d/c.txt", "C.txt")
	want := map[string]string{"photos/": "", "photos/a.txt": "a", "photos/SUB/": "", "photos/SUB/b.txt": "b", "C.txt": "c"}
	for range 2 {
		got := f.again(job.ID)
		assert.Equal(t, "ok", got.Status)
		assert.Equal(t, int64(3), got.Counts.Unchanged)
		assert.Zero(t, got.Counts.Failed)
		assert.Equal(t, want, f.here("d"))
	}

	f.respell("d/photos", "PHOTOS")
	f.respell("d/C.txt", "c.TXT")
	f.Cloud.Put("Photos/a.txt", "a, newer", importDay.Add(time.Hour))
	f.Cloud.Put("c.txt", "c, newer", importDay.Add(time.Hour))
	got := f.again(job.ID)
	assert.Equal(t, "ok", got.Status)
	assert.Equal(t, int64(2), got.Counts.Copied)
	assert.Zero(t, got.Counts.Skipped, "its own file was taken for somebody else's")
	assert.Equal(t, map[string]string{"PHOTOS/": "", "PHOTOS/a.txt": "a, newer", "PHOTOS/SUB/": "", "PHOTOS/SUB/b.txt": "b", "c.TXT": "c, newer"}, f.here("d"))
}

// Where the storage does not say how it spells the name, the file there may be
// anybody's.
func TestImport_ANameTheStorageDoesNotSpellIsAnothers(t *testing.T) {
	f, d := newFoldingFix(t)
	f.Cloud.Put("a.txt", "theirs", importDay)
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	require.Equal(t, "ok", f.wait(job.ID).Status)
	f.respell("d/a.txt", "A.txt")
	d.mute.Store(true)
	for range 2 {
		assert.Equal(t, "ok", f.again(job.ID).Status)
		assert.Equal(t, map[string]string{"A.txt": "theirs", "a (2).txt": "theirs"}, f.here("d"))
	}
}

// A run that ended without a word was at a file whose folder the person has
// respelled since: half a file is not taken for the file, what the run had
// written beside it goes, and the record does not go on saying "being copied".
func TestImport_AFileCutOffInAFolderRespelledSince(t *testing.T) {
	f, _ := newFoldingFix(t)
	ctx := context.Background()
	f.Cloud.Put("Photos/a.txt", "theirs", importDay)
	job := f.begin(f.connect(), "", "alpha://d", "keep_both")
	require.Equal(t, "ok", f.wait(job.ID).Status)
	rec, err := f.Store.GetImportFile(ctx, job.ID, "Photos/a.txt")
	require.NoError(t, err)
	rec.State = model.ImportFileCopying
	require.NoError(t, f.Store.SaveImportFile(ctx, rec))
	f.write("d/Photos/a.txt", "the")
	f.write("d/Photos/"+syspath.ImportPart(rec.ID, rec.Run), "th")
	f.respell("d/Photos", "photos")
	for range 2 {
		assert.Equal(t, "ok", f.again(job.ID).Status)
		assert.Equal(t, map[string]string{"photos/": "", "photos/a.txt": "the", "photos/a (2).txt": "theirs"}, f.here("d"))
		rec, err = f.Store.GetImportFile(ctx, job.ID, "Photos/a.txt")
		require.NoError(t, err)
		assert.Equal(t, model.ImportFileDone, rec.State)
		assert.Equal(t, "d/photos/a (2).txt", rec.DstPath)
	}
}

// A file of the person's whose name differs in letter case only is another one:
// no rule replaces it.
func TestImport_AFileUnderAnotherSpellingIsNotReplaced(t *testing.T) {
	beside := map[string]string{"Notes.txt": "mine", "notes (2).txt": "theirs"}
	for rule, want := range map[string]map[string]string{
		"skip": {"Notes.txt": "mine"}, "overwrite": beside, "keep_both": beside,
	} {
		t.Run(rule, func(t *testing.T) {
			f, _ := newFoldingFix(t)
			f.write("d/Notes.txt", "mine")
			f.Cloud.Put("notes.txt", "theirs", importDay)
			job := f.begin(f.connect(), "", "alpha://d", rule)
			require.Equal(t, "ok", f.wait(job.ID).Status)
			assert.Equal(t, want, f.here("d"))
			assert.Equal(t, "ok", f.again(job.ID).Status)
			assert.Equal(t, want, f.here("d"), "and the same again")
			if rule == "skip" {
				assert.Equal(t, map[string]string{"notes.txt": "taken"}, f.problems(job.ID, "skipped"))
			}
		})
	}
}

// Two files of the source whose names are one here both arrive, also when what
// is there is to be left alone.
func TestImport_TwoFilesWhoseNamesAreOneHereBothArrive(t *testing.T) {
	for _, rule := range []string{"skip", "overwrite", "keep_both"} {
		t.Run(rule, func(t *testing.T) {
			f, _ := newFoldingFix(t)
			f.Cloud.Put("Notes.txt", "one", importDay)
			f.Cloud.Put("notes.txt", "two", importDay)
			job := f.begin(f.connect(), "", "alpha://d", rule)
			require.Equal(t, "ok", f.wait(job.ID).Status)
			for range 2 {
				var got []string
				for _, body := range f.here("d") {
					got = append(got, body)
				}
				slices.Sort(got)
				assert.Equal(t, []string{"one", "two"}, got)
				again := f.again(job.ID)
				assert.Equal(t, "ok", again.Status)
				assert.Equal(t, int64(2), again.Counts.Unchanged)
			}
		})
	}
}

// A folder goes into the one that is there, whatever the case of its name. A
// file that has the name keeps it.
func TestImport_AFolderWhoseNameIsThereUnderAnotherSpelling(t *testing.T) {
	for _, rule := range []string{"skip", "overwrite", "keep_both"} {
		t.Run("a folder, "+rule, func(t *testing.T) {
			f, _ := newFoldingFix(t)
			f.write("d/photos/mine.txt", "mine")
			f.Cloud.Put("Photos/a.txt", "theirs", importDay)
			job := f.begin(f.connect(), "", "alpha://d", rule)
			require.Equal(t, "ok", f.wait(job.ID).Status)
			want := map[string]string{"photos/": "", "photos/mine.txt": "mine", "photos/a.txt": "theirs"}
			assert.Equal(t, want, f.here("d"))
			assert.Equal(t, "ok", f.again(job.ID).Status)
			assert.Equal(t, want, f.here("d"), "and the same again")
		})
	}
	for rule, want := range map[string]map[string]string{
		"skip":      {"photos": "mine"},
		"overwrite": {"photos": "mine"},
		"keep_both": {"photos": "mine", "Photos (2)/": "", "Photos (2)/a.txt": "theirs"},
	} {
		t.Run("a file, "+rule, func(t *testing.T) {
			f, _ := newFoldingFix(t)
			f.write("d/photos", "mine")
			f.Cloud.Put("Photos/a.txt", "theirs", importDay)
			job := f.begin(f.connect(), "", "alpha://d", rule)
			f.wait(job.ID)
			assert.Equal(t, want, f.here("d"))
			got := f.again(job.ID)
			assert.Equal(t, want, f.here("d"), "and the same again")
			if rule == "keep_both" {
				assert.Equal(t, "ok", got.Status)
			} else {
				assert.Equal(t, "partial", got.Status)
				assert.Equal(t, "taken", f.problems(job.ID, "failed")["Photos"])
			}
		})
	}
}
