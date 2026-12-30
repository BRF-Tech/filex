package unsaved

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// file makes an entry of d with the bytes b.
func file(t *testing.T, d *Dir, remote, b string) (*Item, string) {
	t.Helper()
	id, f, err := d.New()
	require.NoError(t, err)
	it, err := d.Record(Entry{ID: id, Server: "https://files.test", Remote: remote, Since: time.Now()}, nil, nil, false)
	require.NoError(t, err)
	_, err = f.WriteString(b)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	return it, id
}

func remotes(root string) (out []string) {
	for _, e := range Left(root) {
		out = append(out, e.Remote)
	}
	return out
}

func TestLeft(t *testing.T) {
	for _, place := range []string{"", t.TempDir()} {
		root := filepath.Join(t.TempDir(), "unsaved [1]")
		d, err := Open(root, place)
		require.NoError(t, err)
		whole, _ := file(t, d, "docs://whole.txt", "all of it")
		require.NoError(t, whole.Ready(9, nil))
		_, _ = file(t, d, "docs://half.txt", "ha")
		again, _ := file(t, d, "docs://again.txt", "twice")
		require.NoError(t, again.Ready(5, nil))
		require.NoError(t, again.Writing())
		_, none := file(t, d, "docs://none.txt", "")
		saved, _ := file(t, d, "docs://saved.txt", "saved")
		saved.Drop()
		_, orphan, err := d.New() // the bytes of a file nobody had written to yet
		require.NoError(t, err)
		require.NoError(t, orphan.Close())
		kept, _ := file(t, d, "docs://kept.txt", "kept")
		at := filepath.Join(root, "2026-12-20 15.04.05 kept.txt")
		require.NoError(t, os.WriteFile(at, []byte("kept"), 0o600))
		require.NoError(t, kept.Keep(at, 4, "no route"))

		require.Equal(t, []string{"docs://kept.txt"}, remotes(root), "the rest is the running mount's")
		require.FileExists(t, filepath.Join(d.place, none), "somebody who looks deletes nothing of it")
		require.FileExists(t, filepath.Join(d.at, none+recordExt))
		_, _, err = Hold(root, whole.e.ID)
		require.ErrorIs(t, err, ErrNone)

		d.Close()
		require.Equal(t, []string{"docs://whole.txt", "docs://half.txt", "docs://again.txt", "docs://kept.txt"}, remotes(root))
		require.NoFileExists(t, orphan.Name())
		for _, e := range Left(root) {
			require.Equal(t, e.Remote == "docs://whole.txt" || e.Remote == "docs://kept.txt", e.Whole, e.Remote)
			require.Equal(t, "https://files.test", e.Server)
		}

		e, release, err := Hold(root, whole.e.ID[:6])
		require.NoError(t, err)
		_, _, err = Hold(root, whole.e.ID)
		require.ErrorIs(t, err, ErrBusy)
		e.Drop()
		release()
		_, _, err = Hold(root, whole.e.ID)
		require.ErrorIs(t, err, ErrNone)
		require.Len(t, Left(root), 3)

		require.NoError(t, os.Remove(at)) // by hand
		for _, e := range Left(root) {
			_, release, err := Hold(root, e.ID)
			require.NoError(t, err)
			e.Drop()
			release()
		}
		require.Empty(t, Left(root))
		require.NoDirExists(t, filepath.Join(root, uploading), "nothing is left lying about")
		if place != "" {
			rest, err := os.ReadDir(place)
			require.NoError(t, err)
			require.Empty(t, rest)
		}
	}
}

// Nothing beside a record that cannot be read is cleared away.
func TestLeft_ADamagedRecord(t *testing.T) {
	root := t.TempDir()
	d, err := Open(root, "")
	require.NoError(t, err)
	_, id := file(t, d, "docs://a.txt", "bytes")
	at := filepath.Join(d.at, id)
	d.Close()
	require.NoError(t, os.WriteFile(at+recordExt, []byte("{"), 0o600))
	require.Empty(t, Left(root))
	require.FileExists(t, at)
}

// What an encrypted folder keeps secret is given to its key and is nowhere in
// the record.
func TestRecord_Secret(t *testing.T) {
	root := t.TempDir()
	d, err := Open(root, "")
	require.NoError(t, err)
	id, f, err := d.New()
	require.NoError(t, err)
	require.NoError(t, f.Close())
	var sealed []string
	locked := false
	seal := func(dir, name string, b []byte) error {
		if locked {
			return errors.New("locked")
		}
		sealed = append(sealed, string(b))
		return os.WriteFile(filepath.Join(dir, name), []byte("sealed"), 0o600)
	}
	it, err := d.Record(Entry{ID: id, Remote: "docs://a/plan.txt", Folder: "docs://a"}, []byte("key"), seal, true)
	require.NoError(t, err)
	require.NoError(t, it.Move("docs://a/final.txt"))
	require.Len(t, sealed, 2)
	require.Contains(t, sealed[1], "final.txt")
	require.NoError(t, it.Ready(3, []byte("12345678")))
	require.NoError(t, os.WriteFile(filepath.Join(d.at, id), []byte("xyz"), 0o600))
	locked = true
	require.NoError(t, it.Keep(filepath.Join(d.at, id), 3, "why"), "a folder that is locked by now stops no record")
	d.Close()
	list := Left(root)
	require.Len(t, list, 1)
	require.Empty(t, list[0].Remote)
	require.True(t, list[0].Encrypted())
	b, err := os.ReadFile(list[0].at(recordExt))
	require.NoError(t, err)
	require.NotContains(t, string(b), "final")
	require.FileExists(t, filepath.Join(list[0].SecretDir(), secretFile))
}

// Many who look while mounts start, write and end: nothing of a running mount
// may go, whatever it has written so far.
func TestLeft_WhileMountsStart(t *testing.T) {
	root := t.TempDir()
	stop := make(chan struct{})
	var looking sync.WaitGroup
	for range 4 {
		looking.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					Left(root)
				}
			}
		})
	}
	for range 200 {
		d, err := Open(root, "")
		require.NoError(t, err)
		it, id := file(t, d, "docs://new.txt", "")
		time.Sleep(time.Millisecond)
		for _, name := range []string{id, id + recordExt, heldName} {
			require.FileExists(t, filepath.Join(d.at, name))
		}
		require.NoError(t, it.Ready(0, nil))
		it.Drop()
		require.NoError(t, os.Remove(filepath.Join(d.place, id)))
		d.Close()
	}
	close(stop)
	looking.Wait()
}

func TestLeft_AnEmptyFileIsAFile(t *testing.T) {
	root := t.TempDir()
	d, err := Open(root, "")
	require.NoError(t, err)
	it, _ := file(t, d, "docs://empty.txt", "")
	require.NoError(t, it.Ready(0, nil))
	require.Empty(t, Left(root))
	d.Close()
	for range 2 {
		left := Left(root)
		require.Len(t, left, 1)
		require.True(t, left[0].Whole)
	}
}

// lookAt has n goroutines look at root until stop is closed.
func lookAt(root string, n int, stop <-chan struct{}) (wait func()) {
	var looking sync.WaitGroup
	for range n {
		looking.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					Left(root)
				}
			}
		})
	}
	return looking.Wait
}

const lookerRoot = "FILEX_TEST_LOOKS_AT"

// The looker of TestLeft_WhileOthersLook, in a process of its own. It ends with
// its input.
func TestLookerProcess(t *testing.T) {
	root := os.Getenv(lookerRoot)
	if root == "" {
		t.Skip("of TestLeft_WhileOthersLook")
	}
	stop := make(chan struct{})
	wait := lookAt(root, 4, stop)
	fmt.Println("looking")
	_, _ = io.Copy(io.Discard, os.Stdin)
	close(stop)
	wait()
}

// Many look at once when a drive comes back: the app, a second drive, `filex
// mount status`. None of them may be taken for the mount, or the file looks
// saved for a moment and "Upload" finds nothing to upload.
func TestLeft_WhileOthersLook(t *testing.T) {
	for _, processes := range []int{0, 4} {
		t.Run(fmt.Sprintf("%d processes", processes), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "unsaved")
			ended, err := Open(root, "")
			require.NoError(t, err)
			var ids []string
			for _, n := range []string{"1", "2", "3", "4"} {
				it, id := file(t, ended, "docs://"+n+".bin", "all of it")
				require.NoError(t, it.Ready(9, nil))
				ids = append(ids, id)
			}
			ended.Close()
			runs, err := Open(root, "")
			require.NoError(t, err)
			defer runs.Close()
			mine, _ := file(t, runs, "docs://mine.bin", "on its way")
			require.NoError(t, mine.Ready(10, nil))

			for range processes {
				other := exec.Command(os.Args[0], "-test.run=^TestLookerProcess$")
				other.Env = append(os.Environ(), lookerRoot+"="+root)
				in, err := other.StdinPipe()
				require.NoError(t, err)
				out, err := other.StdoutPipe()
				require.NoError(t, err)
				require.NoError(t, other.Start())
				defer func() {
					_ = in.Close()
					_ = other.Wait()
				}()
				said, err := bufio.NewReader(out).ReadString('\n')
				require.NoError(t, err)
				require.Contains(t, said, "looking")
				go func() { _, _ = io.Copy(io.Discard, out) }()
			}
			stop := make(chan struct{})
			wait := lookAt(root, 16-4*processes+1, stop)
			defer wait()
			defer close(stop)

			want := []string{"docs://1.bin", "docs://2.bin", "docs://3.bin", "docs://4.bin"}
			wrong, refused, starts := 0, 0, 0
			for i := range 200 {
				if !slices.Equal(remotes(root), want) {
					wrong++
				}
				if _, release, err := Hold(root, ids[i%len(ids)]); err != nil {
					refused++
				} else {
					release()
				}
				if d, err := Open(root, ""); err != nil {
					starts++
				} else {
					d.Close()
				}
			}
			require.Zero(t, wrong, "times out of 200 that the list was another one")
			require.Zero(t, refused, "times out of 200 that a file could not be decided about")
			require.Zero(t, starts, "times out of 200 that a mount could not start")
		})
	}
}
