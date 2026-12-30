package e2eview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// ones is where a folder's random bytes come from when two key files are to be
// of one folder key: a password that was changed, and nothing else.
type ones struct{}

func (ones) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = 1
	}
	return len(b), nil
}

// keyFile makes one, without its id when it is to be as a filex from before
// them writes it.
func (r *rig) keyFile(pw string, rnd io.Reader, id bool) (*e2edecrypt.Keys, []byte) {
	r.t.Helper()
	made, err := e2edecrypt.CreateFolder(pw, e2edecrypt.CreateOptions{Rand: rnd})
	require.NoError(r.t, err)
	if id {
		return made.Keys, made.Marker
	}
	var m map[string]json.RawMessage
	require.NoError(r.t, json.Unmarshal(made.Marker, &m))
	delete(m, "key_id")
	b, err := json.Marshal(m)
	require.NoError(r.t, err)
	return made.Keys, b
}

func (r *rig) opens(k *e2edecrypt.Keys, stored []byte) string {
	r.t.Helper()
	var out bytes.Buffer
	require.NoError(r.t, e2edecrypt.DecryptFileStream(&out, bytes.NewReader(stored), k.FMK, nil))
	return out.String()
}

// A password that was changed elsewhere, and not the key: whoever has the
// folder open goes on, with nothing to type.
func TestKeyChange_OnlyThePassword(t *testing.T) {
	for name, id := range map[string]bool{"with ids": true, "without": false} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			keys, first := r.keyFile("the first password", ones{}, id)
			_, second := r.keyFile("the second password", ones{}, id)
			require.NotEqual(t, first, second)
			r.put("A/"+e2edecrypt.MarkerName, first)
			r.unlockWith("A", "the first password")
			_, err := r.save("docs://A/a.txt", "one", "none")
			require.NoError(t, err)
			r.put("A/"+e2edecrypt.MarkerName, second)
			_, err = r.save("docs://A/b.txt", "two", "none")
			require.NoError(t, err)
			require.Equal(t, "two", r.opens(keys, r.onDisk("A/b.txt")))
			require.Equal(t, second, r.view.Sealed("docs://A").KeyFile(), "what is kept here is kept with the key file of today")
			require.Equal(t, map[string]State{"docs://A": Unlocked}, r.view.States())
		})
	}
}

func (r *rig) unlockWith(name, pw string) {
	r.t.Helper()
	_, err := r.view.Unlock(context.Background(), "docs://"+name, Secret{Password: pw})
	require.NoError(r.t, err)
}

// A new folder key: nothing more is written under the old one, and the new
// password opens the folder where it is.
func TestKeyChange_AnotherKey(t *testing.T) {
	r := newRig(t)
	_, first := r.keyFile("the first password", nil, true)
	keys, second := r.keyFile("the second password", nil, true)
	r.put("A/"+e2edecrypt.MarkerName, first)
	r.unlockWith("A", "the first password")
	_, err := r.save("docs://A/a.txt", "one", "none")
	require.NoError(t, err)
	held := r.view.Sealed("docs://A")

	r.put("A/"+e2edecrypt.MarkerName, second)
	r.sent.Reset()
	_, err = r.save("docs://A/b.txt", "two", "none")
	var changed *KeyChangedError
	require.ErrorAs(t, err, &changed)
	require.Equal(t, "docs://A", changed.Root)
	require.ErrorIs(t, err, fs.ErrPermission)
	require.NoFileExists(t, r.disk("A/b.txt"))
	require.Equal(t, KeyChanged, r.view.States()["docs://A"])
	require.ErrorAs(t, r.view.MayWrite(context.Background(), "docs://A/c.txt"), &changed, "and a program is told before it writes")

	// What this computer keeps meanwhile opens with the password of then.
	dir := t.TempDir()
	require.NoError(t, held.Keep(dir, "b.txt", strings.NewReader("two"), 3))

	_, err = r.view.Unlock(context.Background(), "docs://A", Secret{Password: "the first password"})
	require.ErrorIs(t, err, e2edecrypt.ErrWrongPassword)
	r.unlockWith("A", "the second password")
	_, err = held.UploadContent(context.Background(), strings.NewReader("two"), 3, cliclient.RemotePath{Adapter: "docs", Rel: "A"}, "b.txt", "none")
	require.NoError(t, err)
	require.Equal(t, "two", r.opens(keys, r.onDisk("A/b.txt")))
	require.NoError(t, held.Keep(t.TempDir(), "b.txt", strings.NewReader("two"), 3), "a caller from before goes on with the folder of now")
}

// The change lands between the question and the upload: the server refuses, by
// both of its doors, and a server or a key file without ids is found out after.
func TestKeyChange_WhileTheFileIsOnItsWay(t *testing.T) {
	for name, c := range map[string]struct {
		id   bool
		size int
	}{"small": {true, 100}, "in parts": {true, 40 << 20}, "without ids": {false, 100}} {
		t.Run(name, func(t *testing.T) {
			if c.size > 1<<20 && testing.Short() {
				t.Skip("large")
			}
			r := newRig(t)
			_, first := r.keyFile("the first password", nil, c.id)
			_, second := r.keyFile("the second password", nil, c.id)
			r.put("A/"+e2edecrypt.MarkerName, first)
			v := New(uploading{r.srv, func(string) { r.put("A/"+e2edecrypt.MarkerName, second) }}, Config{TempDir: r.tmp})
			defer v.Close()
			r = r.with(v)
			r.unlockWith("A", "the first password")
			_, err := r.save("docs://A/a.bin", strings.Repeat("x", c.size), "none")
			var changed *KeyChangedError
			require.ErrorAs(t, err, &changed)
			if c.id {
				require.NoFileExists(t, r.disk("A/a.bin"), "the server took it")
			}
		})
	}
}

// Another computer has re-keyed the folder and its files: a read says that the
// password is another one, not that the file is damaged.
func TestKeyChange_SaysSoWhenAFileIsRead(t *testing.T) {
	r := newRig(t)
	_, first := r.keyFile("the first password", nil, true)
	keys, second := r.keyFile("the second password", nil, true)
	r.put("A/"+e2edecrypt.MarkerName, first)
	r.unlockWith("A", "the first password")
	r.put("A/"+e2edecrypt.MarkerName, second)
	r.put("A/a.txt", r.seal(keys, []byte("one")))
	_, err := r.view.Version(context.Background(), "docs://A/a.txt")
	var changed *KeyChangedError
	require.ErrorAs(t, err, &changed)
	r.unlockWith("A", "the second password")
	require.Equal(t, "one", string(r.read("docs://A/a.txt", 100)))
}

// The key file cannot be asked about, or is not one: nobody knows, so nothing
// is written.
func TestKeyChange_NotKnownIsNotWritten(t *testing.T) {
	r := newRig(t)
	_, first := r.keyFile("the first password", nil, true)
	r.put("A/"+e2edecrypt.MarkerName, first)
	r.unlockWith("A", "the first password")
	r.put("A/"+e2edecrypt.MarkerName, first[:len(first)/2])
	_, err := r.save("docs://A/a.txt", "one", "none")
	require.ErrorIs(t, err, ErrUnknown)
	require.NoFileExists(t, r.disk("A/a.txt"))
	r.put("A/"+e2edecrypt.MarkerName, first)
	_, err = r.save("docs://A/a.txt", "one", "none")
	require.NoError(t, err)
}

func TestMayWrite(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.lockedFolder("L", "a password for it")
	r.put("plain/p.txt", []byte("p"))
	var locked *LockedError
	require.ErrorAs(t, r.view.MayWrite(ctx, "docs://L/a.txt"), &locked)
	require.ErrorIs(t, r.view.MayWrite(ctx, "docs://plain/.filex-e2e.json"), ErrKeyFile)
	require.NoError(t, r.view.MayWrite(ctx, "docs://plain/a.txt"))

	// Whether a folder is encrypted is not known while the server is away: one
	// that never was is written in as before, one nobody has seen is not.
	r.srv.Server = away{r.srv.Server}
	require.NoError(t, r.view.MayWrite(ctx, "docs://plain/a.txt"))
	r.view.mu.Lock()
	for d, s := range r.view.dirs {
		r.view.dirs[d] = dirState{s.root, time.Now().Add(-time.Hour)}
	}
	r.view.mu.Unlock()
	require.NoError(t, r.view.MayWrite(ctx, "docs://plain/a.txt"))
	require.Error(t, r.view.MayWrite(ctx, "docs://never/a.txt"))
}

type away struct{ Server }

func (away) List(context.Context, string) (*cliclient.ListResult, error) {
	return nil, errors.New("the network is down")
}

// The stream names folders as the server has them.
func TestWatch_InTheNamesProgramsSee(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.namesFolder("A")
	r.unlock(r.view, "A")
	for _, d := range []string{"docs://A/reports", "docs://A/reports/2026"} {
		_, err := r.view.Mkdir(ctx, d)
		require.NoError(t, err)
		_, err = r.view.List(ctx, d)
		require.NoError(t, err)
	}
	_, err := r.view.List(ctx, "docs://A")
	require.NoError(t, err)
	_, err = r.view.List(ctx, "docs://A/reports")
	require.NoError(t, err)

	var heard []cliclient.TreeChange
	s := r.view.Watch(func(c cliclient.TreeChange) { heard = append(heard, c) }, nil)
	stored := func(p string) string { return r.view.path(ctx, p) }
	rel := func(p string) string { return strings.TrimPrefix(stored(p), "docs://") }

	s.OnChange(cliclient.TreeChange{Root: "docs://", Dirs: []string{rel("docs://A/reports/2026"), "elsewhere"}, Name: "x"})
	require.Equal(t, []string{"A/reports/2026", "elsewhere"}, heard[0].Dirs)
	require.Empty(t, heard[0].Name, "a stored name tells nobody anything")
	s.OnChange(cliclient.TreeChange{Root: "docs://", Dirs: []string{rel("docs://A/reports") + "/a-folder-nobody-saw"}})
	require.Equal(t, []string{"A/reports"}, heard[1].Dirs)

	// A mount of a folder in there is subscribed to by its place on the server.
	at := s.Where(ctx, "docs://A/reports")
	require.Equal(t, stored("docs://A/reports"), at)
	require.NotContains(t, at, "reports")
	s.OnChange(cliclient.TreeChange{Root: at, Dirs: []string{"", strings.TrimPrefix(stored("docs://A/reports/2026"), at+"/")}})
	require.Equal(t, "docs://A/reports", heard[2].Root)
	require.Equal(t, []string{"", "2026"}, heard[2].Dirs)
	require.Empty(t, r.asked("sending nothing"))
}
