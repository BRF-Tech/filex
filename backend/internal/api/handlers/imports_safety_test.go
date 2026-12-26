package handlers_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nameturn"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/fakecloud"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

func (f *importFix) cancel(row importRow) {
	f.t.Helper()
	st, raw := doReq(f.t, f.A, "POST", fmt.Sprintf("%s/api/files/ops/%d/cancel", f.URL, row.OpID), nil)
	require.Less(f.t, st, 300, string(raw))
	require.Equal(f.t, "cancelled", f.wait(row.ID).Status)
}

// reading waits until the cloud is asked for p, whose reading a test holds.
func (f *importFix) reading(p string) {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		for _, g := range f.Cloud.Gets() {
			if g == p {
				return true
			}
		}
		return false
	}, 10*time.Second, 5*time.Millisecond)
}

// Whatever rule the person chose, the file they put at a name where a
// cancelled import had begun one is theirs.
func TestImport_AFilePutWhereACancelledRunHadBegunIsKept(t *testing.T) {
	for rule, want := range map[string]map[string]string{
		"skip":      {"a.txt": "theirs", "b.txt": "mine"},
		"keep_both": {"a.txt": "theirs", "b.txt": "mine", "b (2).txt": "theirs"},
	} {
		t.Run(rule, func(t *testing.T) {
			f := newImportFix(t)
			f.Cloud.Put("a.txt", "theirs", importDay)
			f.Cloud.Put("b.txt", "theirs", importDay)
			release := f.Cloud.Hold("b.txt")
			job := f.begin(f.connect(), "", "alpha://d", rule)
			f.reading("b.txt")
			f.cancel(job)
			release()
			assert.Equal(t, map[string]string{"a.txt": "theirs"}, f.here("d"))
			f.write("d/b.txt", "mine")
			f.again(job.ID)
			assert.Equal(t, want, f.here("d"))
		})
	}
}

func TestImport_AFilePutWhereAStoppedServerHadBegunIsKept(t *testing.T) {
	f := newImportFix(t)
	f.Cloud.Put("a.txt", "theirs", importDay)
	f.Cloud.Put("b.txt", "theirs", importDay)
	release := f.Cloud.Hold("b.txt")
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	f.reading("b.txt")
	f.stop()
	release()
	f.write("d/b.txt", "mine")
	// Killed, not stopped: the record goes on saying "being copied".
	rec, err := f.Store.GetImportFile(context.Background(), job.ID, "b.txt")
	require.NoError(t, err)
	rec.State, rec.DstPath = model.ImportFileCopying, "d/b.txt"
	require.NoError(t, f.Store.SaveImportFile(context.Background(), rec))
	f.start()
	require.Equal(t, "ok", f.wait(job.ID).Status)
	assert.Equal(t, map[string]string{"a.txt": "theirs", "b.txt": "mine"}, f.here("d"))
	assert.Equal(t, map[string]string{"b.txt": "taken"}, f.problems(job.ID, "skipped"))
}

// An import the server died under five times in a row has ended for the person
// too, says why, and goes on when they start it again.
func TestImport_OneTheServerDiesUnderIsStartedAgainByItsOwnButton(t *testing.T) {
	f := newImportFix(t)
	f.Cloud.Put("a.txt", "theirs", importDay)
	f.Cloud.Put("b.txt", "theirs", importDay)
	release := f.Cloud.Hold("b.txt")
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	f.reading("b.txt")
	f.stop()
	release()
	_, err := f.SQL.Exec(`UPDATE pending_ops SET status='running', owner='dead.1', crashes=?, started_at=datetime('now','-3 minutes'), lease_until=datetime('now','-1 minutes') WHERE id=?`,
		ops.MaxUncleanStops-1, job.OpID)
	require.NoError(t, err)
	f.start()
	got := f.wait(job.ID)
	require.Equal(t, "failed", got.Status)
	assert.Equal(t, ops.HeldCode, got.ErrorCode)
	assert.Contains(t, got.Message, "5 times in a row")
	require.Equal(t, "ok", f.again(job.ID).Status)
	assert.Equal(t, map[string]string{"a.txt": "theirs", "b.txt": "theirs"}, f.here("d"))
}

// kept collects what the overwrite guard was given to keep. Call it after
// serve: a server that starts sets the guard itself.
func (f *importFix) kept() func() []string {
	var mu sync.Mutex
	var got []string
	writehook.ConfigureOverwriteGuard(func(_ context.Context, _ int64, rel string) error {
		b, err := os.ReadFile(filepath.Join(f.Root, rel))
		mu.Lock()
		defer mu.Unlock()
		got = append(got, string(b))
		return err
	})
	f.t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

func TestImport_AnEditMadeWhileTheFileArrivesIsNotLost(t *testing.T) {
	edit := func(rule string, before string) (*importFix, importRow, func() []string) {
		f := newImportFix(t)
		kept := f.kept()
		f.Cloud.Put("a.txt", "theirs", importDay)
		if before != "" {
			f.write("d/a.txt", before)
		}
		release := f.Cloud.Hold("a.txt")
		job := f.begin(f.connect(), "", "alpha://d", rule)
		f.reading("a.txt")
		f.write("d/a.txt", "edited meanwhile")
		release()
		return f, f.wait(job.ID), kept
	}
	t.Run("replace", func(t *testing.T) {
		f, got, kept := edit("overwrite", "mine")
		require.Equal(t, "ok", got.Status)
		assert.Equal(t, map[string]string{"a.txt": "theirs"}, f.here("d"))
		assert.Contains(t, kept(), "edited meanwhile")
	})
	t.Run("skip, and it was not there before", func(t *testing.T) {
		f, got, _ := edit("skip", "")
		assert.Equal(t, map[string]string{"a.txt": "edited meanwhile"}, f.here("d"))
		assert.Equal(t, int64(1), got.Counts.Skipped)
		assert.Zero(t, got.Counts.Copied)
	})
	t.Run("keep both, and it was not there before", func(t *testing.T) {
		f, _, _ := edit("keep_both", "")
		assert.Equal(t, map[string]string{"a.txt": "edited meanwhile", "a (2).txt": "theirs"}, f.here("d"))
	})
}

// noRename is a storage that will not rename anything to one name.
type noRename struct {
	*local.Driver
	name string
}

func (d *noRename) Move(ctx context.Context, src, dst string) error {
	if path.Base(dst) == d.name {
		return errors.New("rename refused")
	}
	return d.Driver.Move(ctx, src, dst)
}

func TestImport_AFileThatCannotTakeItsNameIsNotThrownAway(t *testing.T) {
	f := newImportFix(t)
	f.stop()
	stubborn := &noRename{name: "a.txt"}
	inner := f.resolver
	f.resolver = func(id int64) (storage.Driver, error) {
		d, err := inner(id)
		if l, ok := d.(*local.Driver); ok && id == f.St.ID {
			stubborn.Driver = l
			return stubborn, nil
		}
		return d, err
	}
	f.start()
	f.Cloud.Put("a.txt", "theirs", importDay)
	f.write("d/a.txt", "mine")
	job := f.begin(f.connect(), "", "alpha://d", "overwrite")
	require.Equal(t, "partial", f.wait(job.ID).Status)
	here := f.here("d")
	require.Len(t, here, 1)
	var name string
	for p, data := range here {
		name = p
		assert.Equal(t, "theirs", data)
	}
	problems := f.ask(f.A, http.StatusOK, "GET", fmt.Sprintf("/%d/problems", job.ID), nil).Problems
	require.Len(t, problems, 1)
	assert.Contains(t, problems[0].Message, name, "the person is told where it is")

	assert.Equal(t, "partial", f.again(job.ID).Status)
	assert.Equal(t, here, f.here("d"), "a second try that fails loses nothing either")
	assert.Equal(t, map[string]string{"a.txt": "aside"}, f.problems(job.ID, "failed"))

	stubborn.name = "" // it works again
	require.Equal(t, "ok", f.again(job.ID).Status)
	assert.Equal(t, map[string]string{"a.txt": "theirs"}, f.here("d"))
}

func TestImport_TheSourcesWordForASizeIsNotEnough(t *testing.T) {
	big := strings.Repeat("x", 3<<20)
	f := newImportFix(t)
	require.NoError(t, f.Store.SetUserQuota(context.Background(), f.User, 2<<20))
	f.Cloud.Put("a-more.bin", big, importDay)
	f.Cloud.Claim("a-more.bin", 10)
	f.Cloud.Put("b-empty.bin", big, importDay)
	f.Cloud.Claim("b-empty.bin", 0)
	f.Cloud.Put("c-less.bin", "short", importDay)
	f.Cloud.Claim("c-less.bin", 500)
	f.Cloud.Put("d-below.bin", "short", importDay)
	f.Cloud.Claim("d-below.bin", -40)
	f.Cloud.Put("e-unsaid.bin", big, importDay)
	f.Cloud.Claim("e-unsaid.bin", -1)
	f.Cloud.Put("f-unsaid.bin", "fits", importDay)
	f.Cloud.Claim("f-unsaid.bin", -1)
	f.Cloud.Put("g.bin", "", importDay)
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	got := f.wait(job.ID)
	assert.Equal(t, "partial", got.Status)
	assert.Equal(t, map[string]string{"a-more.bin": "size", "b-empty.bin": "size", "c-less.bin": "unreadable", "e-unsaid.bin": "quota"},
		f.problems(job.ID, "failed"))
	assert.Equal(t, map[string]string{"d-below.bin": "short", "f-unsaid.bin": "fits", "g.bin": ""}, f.here("d"))
	assert.Equal(t, int64(7), got.Counts.Found)
}

func TestImport_NamesAreAskedWhateverTheRule(t *testing.T) {
	f := newImportFix(t)
	name := `x\..\y.txt`
	f.write("d/"+name, "mine")
	f.Cloud.Put(name, "theirs", importDay)
	f.Cloud.Put("ok.txt", "theirs", importDay)
	job := f.begin(f.connect(), "", "alpha://d", "overwrite")
	f.wait(job.ID)
	assert.Equal(t, map[string]string{name: "name"}, f.problems(job.ID, "failed"))
	here := f.here("d")
	assert.Equal(t, "theirs", here["ok.txt"])
	for p, data := range here {
		assert.True(t, p == "ok.txt" || data == "mine", p)
	}
}

func TestImport_AFolderEncryptedMeanwhileTakesNothingMore(t *testing.T) {
	f := newImportFix(t)
	for _, p := range []string{"1.txt", "2.txt", "3.txt"} {
		f.Cloud.Put(p, "theirs", importDay)
	}
	release := f.Cloud.Hold("2.txt")
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	f.reading("2.txt")
	seedNode(t, f.Store, f.St, "d/.filex-e2e.json", false)
	time.Sleep(4 * time.Second) // longer than an answer is kept
	release()
	f.wait(job.ID)
	assert.Equal(t, map[string]string{"2.txt": "encrypted", "3.txt": "encrypted"}, f.problems(job.ID, "failed"))
	assert.Equal(t, map[string]string{"1.txt": "theirs"}, f.here("d"))
}

// movesUnheard is a storage whose answer to a rename onto name is lost: the
// rename is made, and an error comes back.
type movesUnheard struct {
	*local.Driver
	name    string
	lost    atomic.Int32 // how many answers are lost yet
	mute    bool         // and from then on nothing is said about the part
	deaf    atomic.Bool
	deleted atomic.Int32 // deletes of name
}

func (d *movesUnheard) Move(ctx context.Context, src, dst string) error {
	if path.Base(dst) != d.name || d.lost.Add(-1) < 0 {
		return d.Driver.Move(ctx, src, dst)
	}
	if err := d.Driver.Move(ctx, src, dst); err != nil {
		return err
	}
	d.deaf.Store(d.mute)
	return errors.New("the connection was closed")
}

func (d *movesUnheard) Stat(ctx context.Context, p string) (storage.Object, error) {
	if d.deaf.Load() && strings.HasSuffix(p, ".part") {
		return storage.Object{}, errors.New("the connection was closed")
	}
	return d.Driver.Stat(ctx, p)
}

func (d *movesUnheard) Delete(ctx context.Context, p string) error {
	if path.Base(p) == d.name {
		d.deleted.Add(1)
	}
	return d.Driver.Delete(ctx, p)
}

// serve puts d in front of the first storage of f, from now on.
func (f *importFix) serve(wrap func(*local.Driver) storage.Driver) {
	f.t.Helper()
	f.stop()
	inner := f.resolver
	first, err := inner(f.St.ID)
	require.NoError(f.t, err)
	d := wrap(first.(*local.Driver))
	f.resolver = func(id int64) (storage.Driver, error) {
		if id == f.St.ID {
			return d, nil
		}
		return inner(id)
	}
	f.start()
}

func TestImport_ARenameWhoseAnswerIsLostIsNotDoneTwice(t *testing.T) {
	for _, before := range []string{"", "mine"} {
		t.Run("before: "+before, func(t *testing.T) {
			f := newImportFix(t)
			d := &movesUnheard{name: "a.txt"}
			f.serve(func(l *local.Driver) storage.Driver { d.Driver = l; return d })
			f.Cloud.Put("a.txt", "theirs", importDay)
			if before != "" {
				f.write("d/a.txt", before)
			}
			d.lost.Store(1)
			job := f.begin(f.connect(), "", "alpha://d", "overwrite")
			assert.Equal(t, "ok", f.wait(job.ID).Status)
			assert.Zero(t, d.deleted.Load(), "the file that had just arrived was deleted")
			assert.Equal(t, map[string]string{"a.txt": "theirs"}, f.here("d"))
		})
	}
	t.Run("and the storage says nothing more", func(t *testing.T) {
		f := newImportFix(t)
		d := &movesUnheard{name: "a.txt", mute: true}
		f.serve(func(l *local.Driver) storage.Driver { d.Driver = l; return d })
		f.Cloud.Put("a.txt", "theirs", importDay)
		f.write("d/a.txt", "mine")
		d.lost.Store(1)
		job := f.begin(f.connect(), "", "alpha://d", "overwrite")
		assert.Equal(t, "partial", f.wait(job.ID).Status)
		assert.Zero(t, d.deleted.Load())
		assert.Equal(t, map[string]string{"a.txt": "theirs"}, f.here("d"))
	})
}

// Somebody saves the file while the import is about to replace it: the import
// waits for them, and keeps what they left.
func TestImport_ASaveUnderWayIsWaitedForAndKept(t *testing.T) {
	for _, objects := range []bool{false, true} {
		t.Run(fmt.Sprintf("objects: %v", objects), func(t *testing.T) {
			f := newImportFix(t)
			if objects {
				f.serve(func(l *local.Driver) storage.Driver {
					return stopsAfterObjects{&stopsAfter{Driver: l}}
				})
			}
			kept := f.kept()
			f.Cloud.Put("a.txt", "theirs", importDay)
			f.write("d/a.txt", "mine")
			letGo := f.Cloud.Hold("a.txt")
			job := f.begin(f.connect(), "", "alpha://d", "overwrite")
			f.reading("a.txt")
			done, err := writehook.Overwrite(context.Background(), f.St.ID, "d/a.txt")
			require.NoError(t, err)
			defer done()
			letGo()
			time.Sleep(500 * time.Millisecond)
			assert.Equal(t, "mine", f.here("d")["a.txt"], "the import did not wait for the save")
			f.write("d/a.txt", "saved meanwhile")
			done()
			assert.Equal(t, "ok", f.wait(job.ID).Status)
			assert.Equal(t, map[string]string{"a.txt": "theirs"}, f.here("d"))
			assert.Contains(t, kept(), "saved meanwhile")
		})
	}
}

// inPlace is a storage that writes over a file from its first byte on.
type inPlace struct {
	storage.Driver
	storage.Writer
	storage.Mkdirer
	storage.Deleter
}

func TestImport_AFileWrittenOverInPlaceIsTheImportsUntilItIsDone(t *testing.T) {
	old := writehook.TurnWait
	writehook.TurnWait = 50 * time.Millisecond
	f := newImportFix(t)
	t.Cleanup(func() { f.stop(); writehook.TurnWait = old })
	f.serve(func(l *local.Driver) storage.Driver { return inPlace{l, l, l, l} })
	kept := f.kept()
	f.Cloud.Put("a.txt", "theirs", importDay)
	f.write("d/a.txt", "mine")
	letGo := f.Cloud.Hold("a.txt")
	job := f.begin(f.connect(), "", "alpha://d", "overwrite")
	f.reading("a.txt")
	_, err := writehook.Turn(context.Background(), f.St.ID, "d/a.txt")
	assert.ErrorIs(t, err, writehook.ErrBusy)
	letGo()
	assert.Equal(t, "ok", f.wait(job.ID).Status)
	assert.Equal(t, map[string]string{"a.txt": "theirs"}, f.here("d"))
	assert.Equal(t, []string{"mine"}, kept())
	done, err := writehook.Turn(context.Background(), f.St.ID, "d/a.txt")
	require.NoError(t, err, "the import kept the file's turn")
	done()
}

// readsOn is a storage whose client gives a file up and goes on reading it.
type readsOn struct {
	*local.Driver
	first func()
	wg    sync.WaitGroup
}

func (d *readsOn) Write(ctx context.Context, p string, r io.Reader, size int64) error {
	if size < 1<<20 {
		return d.Driver.Write(ctx, p, r, size)
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.first()
		_, _ = io.Copy(io.Discard, r)
	}()
	return errors.New("no answer in time")
}

// What still reads a file the storage has given up on is told that it is over,
// and changes nothing of the run (under -race).
func TestImport_AFileGivenUpIsReadOnByNobody(t *testing.T) {
	f := newImportFix(t)
	d := &readsOn{first: func() { f.Switches.SetAllowPrivate(true) }}
	f.serve(func(l *local.Driver) storage.Driver { d.Driver = l; return d })
	f.Cloud.Put("1.bin", strings.Repeat("x", 4<<20), importDay)
	f.Cloud.Put("2.txt", "theirs", importDay)
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	got := f.wait(job.ID)
	d.wg.Wait()
	assert.Equal(t, "partial", got.Status)
	assert.Equal(t, map[string]string{"2.txt": "theirs"}, f.here("d"))
	assert.Equal(t, int64(1), got.Counts.Failed)
	assert.Equal(t, int64(1), got.Counts.Copied)
}

// A file takes its name while nobody else is giving that name to something.
func TestImport_TheNameIsOneChangesAtATime(t *testing.T) {
	for rule, want := range map[string]map[string]string{
		"skip":      {"a.txt": "renamed here"},
		"keep_both": {"a.txt": "renamed here", "a (2).txt": "theirs"},
	} {
		t.Run(rule, func(t *testing.T) {
			f := newImportFix(t)
			f.Cloud.Put("a.txt", "theirs", importDay)
			letGo := f.Cloud.Hold("a.txt")
			job := f.begin(f.connect(), "", "alpha://d", rule)
			f.reading("a.txt")
			// A rename onto the name has found it free, and moves its bytes now.
			release := nameturn.Renames.Wait(f.St.ID, "d/a.txt")
			letGo()
			time.Sleep(500 * time.Millisecond)
			assert.NotContains(t, f.here("d"), "a.txt", "the import took a name that was being given away")
			f.write("d/a.txt", "renamed here")
			release()
			require.False(t, f.wait(job.ID).Running)
			assert.Equal(t, want, f.here("d"))
		})
	}
}

// No scan of the storage judges between a file's bytes and its row, on a
// storage that renames and on one that is given the object itself.
func TestImport_AScanWaitsForTheRow(t *testing.T) {
	for _, objects := range []bool{false, true} {
		t.Run(fmt.Sprintf("objects: %v", objects), func(t *testing.T) {
			f := newImportFix(t)
			d := &stopsAfter{name: "a.txt", at: make(chan struct{}), on: make(chan struct{})}
			f.serve(func(l *local.Driver) storage.Driver {
				d.Driver = l
				if objects {
					return stopsAfterObjects{d}
				}
				return d
			})
			defer d.goOn()
			f.Cloud.Put("a.txt", "theirs", importDay)
			job := f.begin(f.connect(), "", "alpha://d", "skip")
			select {
			case <-d.at:
			case <-time.After(10 * time.Second):
				t.Fatal("the file never arrived")
			}
			row := make(chan bool, 1)
			go func() {
				release := rowgate.Judge(f.St.ID)
				defer release()
				n, err := f.Store.GetNodeByPath(context.Background(), f.St.ID, pathkey.Hash(f.St.ID, "/d/a.txt"))
				row <- err == nil && n != nil
			}()
			select {
			case <-row:
				t.Fatal("a scan came between the file and its row")
			case <-time.After(300 * time.Millisecond):
			}
			d.goOn()
			assert.True(t, <-row, "the scan came before the row")
			assert.Equal(t, "ok", f.wait(job.ID).Status)
		})
	}
}

// stopsAfter is a storage that stands still once name is there.
type stopsAfter struct {
	*local.Driver
	name     string
	at, on   chan struct{}
	one, two sync.Once
}

// stopsAfterObjects is it as an object store: a write puts the whole object
// or nothing, so no reader ever finds half of one.
type stopsAfterObjects struct{ *stopsAfter }

func (stopsAfterObjects) WalkTree(context.Context, string, func(storage.Object) error) error {
	return errors.New("nobody walks here")
}

func (d stopsAfterObjects) Write(ctx context.Context, p string, r io.Reader, _ int64) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	return d.stopsAfter.Write(ctx, p, bytes.NewReader(b), int64(len(b)))
}

func (d *stopsAfter) goOn() { d.two.Do(func() { close(d.on) }) }

func (d *stopsAfter) there(p string, err error) error {
	if err == nil && path.Base(p) == d.name {
		d.one.Do(func() { close(d.at) })
		<-d.on
	}
	return err
}

func (d *stopsAfter) Move(ctx context.Context, src, dst string) error {
	return d.there(dst, d.Driver.Move(ctx, src, dst))
}

func (d *stopsAfter) Write(ctx context.Context, p string, r io.Reader, size int64) error {
	return d.there(p, d.Driver.Write(ctx, p, r, size))
}

// keyBlind is a storage that does not say whether a folder has a key file while
// blind is set.
type keyBlind struct {
	*local.Driver
	blind atomic.Bool
}

func (d *keyBlind) Stat(ctx context.Context, p string) (storage.Object, error) {
	if path.Base(p) == ".filex-e2e.json" && d.blind.Load() {
		return storage.Object{}, errors.New("no answer")
	}
	return d.Driver.Stat(ctx, p)
}

func TestImport_AFolderNobodyCanSayIsEncryptedIsNotWrittenTo(t *testing.T) {
	f := newImportFix(t)
	f.stop()
	d := &keyBlind{}
	inner := f.resolver
	first, err := inner(f.St.ID)
	require.NoError(t, err)
	d.Driver = first.(*local.Driver)
	f.resolver = func(id int64) (storage.Driver, error) {
		if id == f.St.ID {
			return d, nil
		}
		return inner(id)
	}
	f.start()
	for _, p := range []string{"1.txt", "2.txt", "3.txt"} {
		f.Cloud.Put(p, "theirs", importDay)
	}
	src := f.connect()

	// Asked before it starts: nothing is made, and it is not called encrypted.
	d.blind.Store(true)
	no := f.ask(f.A, http.StatusServiceUnavailable, "POST", "", map[string]any{"source_id": src, "dest": "alpha://d"})
	assert.Equal(t, "encryption_unknown", no.Error)
	_, err = os.Stat(filepath.Join(f.Root, "d"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.Empty(t, f.ask(f.A, http.StatusOK, "GET", "", nil).Imports)
	d.blind.Store(false)

	// Asked again in the middle of a run: a file that is not written says why,
	// and the next run brings it once the storage answers.
	release := f.Cloud.Hold("2.txt")
	job := f.begin(src, "", "alpha://d", "skip")
	f.reading("2.txt")
	time.Sleep(4 * time.Second) // longer than an answer is kept
	d.blind.Store(true)
	release()
	assert.Equal(t, "partial", f.wait(job.ID).Status)
	assert.Equal(t, map[string]string{"1.txt": "theirs"}, f.here("d"), "with no half of the others")
	said := f.ask(f.A, http.StatusOK, "GET", fmt.Sprintf("/%d/problems?state=failed", job.ID), nil).Problems
	require.Len(t, said, 2)
	for i, p := range []string{"2.txt", "3.txt"} {
		assert.Equal(t, p, said[i].Path)
		assert.Equal(t, "encryption_unknown", said[i].Reason)
		assert.Contains(t, said[i].Message, "could not tell")
	}

	d.blind.Store(false)
	assert.Equal(t, "ok", f.again(job.ID).Status)
	assert.Equal(t, map[string]string{"1.txt": "theirs", "2.txt": "theirs", "3.txt": "theirs"}, f.here("d"))
}

func TestImport_OneTenantDoesNotHoldEverySlot(t *testing.T) {
	f := newImportFix(t)
	ctx := context.Background()
	member, err := f.Store.GetUser(ctx, f.User)
	require.NoError(t, err)
	seedUserIn(t, f.Store, *member.ProviderID, "second@alpha.test")
	second := mtLogin(t, f.srv, "alpha", "second@alpha.test", mtUserPass)
	begin := func(c *http.Client, dest string) importRow {
		src := f.ask(c, http.StatusCreated, "POST", "/sources", map[string]any{"url": f.Cloud.URL, "login": fakecloud.Login, "password": fakecloud.Password}).Source.ID
		return f.ask(c, http.StatusCreated, "POST", "", map[string]any{"source_id": src, "dest": dest}).Import
	}
	f.Cloud.Put("a.txt", "a", importDay)
	release := f.Cloud.Hold("a.txt")
	one := begin(f.A, "alpha://one")
	f.reading("a.txt")
	begin(second, "alpha://two")
	time.Sleep(300 * time.Millisecond) // the second one has asked for its turn
	assert.Empty(t, f.Cloud.Gets(), "two imports of one tenant at once")
	begin(f.B, "bravo://three")
	f.reading("a.txt")
	release()
	assert.Equal(t, "ok", f.wait(one.ID).Status)
	require.Eventually(t, func() bool {
		rows := f.ask(second, http.StatusOK, "GET", "", nil).Imports
		return len(rows) == 1 && rows[0].Status == "ok"
	}, 10*time.Second, 20*time.Millisecond, "the one that waited gets its turn")
}

// A run that takes long gives its place on, and carries on where it was.
func TestImport_ALongRunDoesNotKeepTheOthersWaiting(t *testing.T) {
	old := ops.ImportTurn
	ops.ImportTurn = 300 * time.Millisecond
	t.Cleanup(func() { ops.ImportTurn = old }) // after the server has stopped
	f := newImportFix(t)
	ctx := context.Background()
	member, err := f.Store.GetUser(ctx, f.User)
	require.NoError(t, err)
	seedUserIn(t, f.Store, *member.ProviderID, "second@alpha.test")
	second := mtLogin(t, f.srv, "alpha", "second@alpha.test", mtUserPass)
	f.Cloud.Put("big/1.bin", "large", importDay)
	f.Cloud.Put("big/2.txt", "2", importDay)
	f.Cloud.Put("small/s.txt", "s", importDay)
	release := f.Cloud.Hold("big/1.bin")
	long := f.begin(f.connect(), "big", "alpha://big", "skip")
	f.reading("big/1.bin")

	src := f.ask(second, http.StatusCreated, "POST", "/sources", map[string]any{"url": f.Cloud.URL, "login": fakecloud.Login, "password": fakecloud.Password}).Source.ID
	f.ask(second, http.StatusCreated, "POST", "", map[string]any{"source_id": src, "source_folder": "small", "dest": "alpha://small"})
	require.Eventually(t, func() bool {
		rows := f.ask(second, http.StatusOK, "GET", "", nil).Imports
		return len(rows) == 1 && rows[0].Status == "ok"
	}, 10*time.Second, 20*time.Millisecond, "one long import kept its tenant's place for ever")
	assert.Equal(t, map[string]string{"s.txt": "s"}, f.here("small"))

	f.Cloud.Gets()
	release()
	got := f.wait(long.ID)
	assert.Equal(t, "ok", got.Status)
	assert.Equal(t, int64(2), got.Counts.Copied)
	assert.Equal(t, map[string]string{"1.bin": "large", "2.txt": "2"}, f.here("big"))
	assert.Equal(t, []string{"big/2.txt"}, f.Cloud.Gets(), "it began again")
}

// The administrator's switches hold for a run that is under way.
func TestImport_SwitchedOffWhileItRuns(t *testing.T) {
	for name, c := range map[string]struct {
		off  func(*importFix)
		code string
	}{
		"imports":           {func(f *importFix) { f.Switches.SetEnabled(false) }, "import_disabled"},
		"internal networks": {func(f *importFix) { f.Switches.SetLoopback(false); f.Switches.SetAllowPrivate(true) }, "import_address_private"},
		"plain http":        {func(f *importFix) { f.Switches.SetLoopback(false) }, "import_address_plain_http"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newImportFix(t)
			for _, p := range []string{"1.txt", "2.txt", "3.txt"} {
				f.Cloud.Put(p, "theirs", importDay)
			}
			release := f.Cloud.Hold("2.txt")
			job := f.begin(f.connect(), "", "alpha://d", "skip")
			f.reading("2.txt")
			c.off(f)
			release()
			got := f.wait(job.ID)
			assert.Equal(t, "failed", got.Status)
			assert.Equal(t, c.code, got.ErrorCode)
			assert.Equal(t, map[string]string{"1.txt": "theirs"}, f.here("d"), "with no half of the one under way")
			assert.NotContains(t, f.Cloud.Gets(), "3.txt")

			f.Switches.SetEnabled(true)
			f.Switches.SetLoopback(true)
			assert.Equal(t, "ok", f.again(job.ID).Status)
			assert.Len(t, f.here("d"), 3)
		})
	}
	t.Run("a source the new rules allow goes on", func(t *testing.T) {
		f := newImportFix(t)
		f.Cloud.Put("1.txt", "theirs", importDay)
		f.Cloud.Put("2.txt", "theirs", importDay)
		release := f.Cloud.Hold("1.txt")
		job := f.begin(f.connect(), "", "alpha://d", "skip")
		f.reading("1.txt")
		f.Switches.SetAllowPrivate(true)
		release()
		assert.Equal(t, "ok", f.wait(job.ID).Status)
		assert.Len(t, f.here("d"), 2)
	})
}

// signIn connects through the sign-in flow: an app password of filex's own.
func (f *importFix) signIn() int64 {
	f.t.Helper()
	a := f.ask(f.A, http.StatusCreated, "POST", "/connect", map[string]any{"url": f.Cloud.URL})
	f.Cloud.Allow()
	return f.ask(f.A, http.StatusOK, "POST", "/connect/"+a.SignIn, nil).Source.ID
}

func TestImport_APasswordReplacedDuringARunIsTakenBackAfterIt(t *testing.T) {
	f := newImportFix(t)
	f.Cloud.Put("1.txt", "1", importDay)
	f.Cloud.Put("2.txt", "2", importDay)
	src := f.signIn()
	release := f.Cloud.Hold("1.txt")
	job := f.begin(src, "", "alpha://d", "skip")
	f.reading("1.txt")
	require.Equal(t, src, f.signIn(), "the same connection")
	require.True(t, f.Cloud.Knows(fakecloud.Minted(1)), "a run is still reading with it")
	row, err := f.Store.GetImportSource(context.Background(), src)
	require.NoError(t, err)
	assert.NotContains(t, row.Spent, "minted")
	assert.True(t, strings.HasPrefix(row.Spent, "enc:"), "sealed: %.8s", row.Spent)

	release()
	require.Equal(t, "ok", f.wait(job.ID).Status)
	require.Eventually(t, func() bool { return !f.Cloud.Knows(fakecloud.Minted(1)) }, 5*time.Second, 10*time.Millisecond,
		"the old app password stayed at the server")
	assert.True(t, f.Cloud.Knows(fakecloud.Minted(2)), "the one in use was taken back")
	assert.Equal(t, 1, f.Cloud.Revoked())
	row, err = f.Store.GetImportSource(context.Background(), src)
	require.NoError(t, err)
	assert.Empty(t, row.Spent)
	assert.Equal(t, "ok", f.again(job.ID).Status)

	// With no run under way it goes at once.
	f.signIn()
	assert.False(t, f.Cloud.Knows(fakecloud.Minted(2)))
	assert.True(t, f.Cloud.Knows(fakecloud.Minted(3)))
}

// A connection that is used is not one nobody has used for a month.
func TestImport_AConnectionInUseIsNotSwept(t *testing.T) {
	f := newImportFix(t)
	ctx := context.Background()
	f.Cloud.Put("1.txt", "1", importDay)
	src := f.connect()
	job := f.begin(src, "", "alpha://d", "skip")
	require.Equal(t, "ok", f.wait(job.ID).Status)
	age := func() {
		_, err := f.SQL.ExecContext(ctx, `UPDATE import_sources SET used_at=?`, time.Now().Add(-40*24*time.Hour).Unix())
		require.NoError(t, err)
	}
	swept := func() bool { // the server looks when it starts
		f.stop()
		f.start()
		time.Sleep(300 * time.Millisecond)
		row, err := f.Store.GetImportSource(ctx, src)
		require.NoError(t, err)
		return row.Secret == ""
	}
	age()
	require.Equal(t, "ok", f.again(job.ID).Status)
	assert.False(t, swept(), "it was used a moment ago")

	// A run that does not end well has used it as well, up to its end.
	release := f.Cloud.Hold("2.txt")
	f.Cloud.Put("2.txt", "2", importDay)
	f.ask(f.A, http.StatusOK, "POST", fmt.Sprintf("/%d/run", job.ID), nil)
	f.reading("2.txt")
	age()
	f.cancel(f.ask(f.A, http.StatusOK, "GET", fmt.Sprintf("/%d", job.ID), nil).Import)
	release()
	require.Eventually(t, func() bool {
		row, err := f.Store.GetImportSource(ctx, src)
		return err == nil && time.Since(row.UsedAt) < time.Hour
	}, 5*time.Second, 10*time.Millisecond)
	assert.False(t, swept())

	age()
	assert.True(t, swept(), "and one that nobody used goes")
}

func TestImport_AskingTheOtherServerIsLimited(t *testing.T) {
	f := newImportFix(t)
	src := f.connect()
	refused := func(method, p string, body any) bool {
		for range 200 {
			req, raw := doReq(t, f.A, method, f.URL+"/api/files/imports"+p, body)
			if req == http.StatusTooManyRequests {
				assert.Contains(t, string(raw), "import_rate_limited")
				return true
			}
		}
		return false
	}
	assert.True(t, refused("POST", "/connect", map[string]any{"url": f.Cloud.URL}))
	assert.True(t, refused("GET", fmt.Sprintf("/sources/%d/folders", src), nil))
	assert.Empty(t, f.ask(f.B, http.StatusOK, "GET", "", nil).Imports)
	f.ask(f.B, http.StatusCreated, "POST", "/connect", map[string]any{"url": f.Cloud.URL}) // each person their own
}

func TestImport_AListingHasAnEnd(t *testing.T) {
	f := newImportFix(t)
	long := strings.Repeat("n", 180)
	for i := range 45_000 {
		f.Cloud.Put(fmt.Sprintf("huge/%s-%05d", long, i), "", importDay)
	}
	f.Cloud.Put("ok.txt", "ok", importDay)
	src := f.connect()
	a := f.ask(f.A, http.StatusUnprocessableEntity, "GET", fmt.Sprintf("/sources/%d/folders?in=%s", src, url.QueryEscape("huge")), nil)
	assert.Equal(t, "import_too_many", a.Error)
	job := f.begin(src, "", "alpha://d", "skip")
	assert.Equal(t, "partial", f.wait(job.ID).Status)
	assert.Equal(t, map[string]string{"huge": "too_many"}, f.problems(job.ID, "failed"))
	assert.Equal(t, "ok", f.here("d")["ok.txt"])
}

func TestImport_AnAccountThatIsDeletedLeavesNoPasswordBehind(t *testing.T) {
	f := newImportFix(t)
	a := f.ask(f.A, http.StatusCreated, "POST", "/connect", map[string]any{"url": f.Cloud.URL})
	f.Cloud.Allow()
	require.False(t, f.ask(f.A, http.StatusOK, "POST", "/connect/"+a.SignIn, nil).Pending)
	require.Zero(t, f.Cloud.Revoked())

	admin := mtLogin(t, f.srv, "alpha", "admin@alpha.test", "TenantAdmin!1")
	st, raw := doReq(t, admin, "DELETE", fmt.Sprintf("%s/api/admin/users/%d", f.URL, f.User), nil)
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Eventually(t, func() bool { return f.Cloud.Revoked() == 1 }, 10*time.Second, 10*time.Millisecond)
}
