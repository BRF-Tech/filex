package e2eview

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// asDrive is mountfs.Sealed, word for word (internal/mountfs/sealed.go): the
// two packages do not import each other, and a change of either fails here.
type asDrive interface {
	UploadContent(ctx context.Context, r io.Reader, size int64, destDir cliclient.RemotePath, name, expect string) ([]byte, error)
	Seal(w io.Writer, r io.Reader, size int64) error
	KeyFile() []byte
}

func TestSealed_WhichFolder(t *testing.T) {
	r := newRig(t)
	r.folder("A", "a good password")
	r.lockedFolder("kapali", "another password")
	r.put("plain/a.txt", []byte("a"))
	_, err := r.view.List(bg, "docs://")
	require.NoError(t, err)
	// As mountfs.Config.Sealed is given it: none is a nil interface there too.
	of := func(remote string) asDrive { return r.view.Sealed(remote) }
	for _, remote := range []string{"docs://A", "docs://A/a.txt", "docs://A/alt/derin/a.txt"} {
		require.NotNil(t, of(remote), remote)
		require.Equal(t, r.onDisk("A/"+e2edecrypt.MarkerName), of(remote).KeyFile())
	}
	for _, remote := range []string{"docs://plain/a.txt", "docs://AB/a.txt", "docs://kapali/a.txt", "docs://", "not a path"} {
		require.True(t, of(remote) == nil, remote)
	}
}

// What stays on this computer when a save cannot go up opens with the key file
// next to it, by password and by recovery key, with `filex decrypt --marker`
// (e2edecrypt.Open is what that command runs). Also of a folder whose password
// change is under way.
func TestSealed_OpensWithFilexDecrypt(t *testing.T) {
	r := newRig(t)
	cases := fixtures(t, browserFolders)
	for _, name := range []string{"v2-0.47.0", "v3-rekey-pending"} {
		c := cases[name]
		require.NoError(t, os.CopyFS(r.disk(name), os.DirFS(filepath.Join(browserFolders, name))))
		_, err := r.view.Unlock(bg, "docs://"+name, Secret{Password: c.Password})
		require.NoError(t, err)
		s := r.view.Sealed("docs://" + name + "/plan.txt")
		dir := t.TempDir()
		file, key := filepath.Join(dir, "plan.txt"), filepath.Join(t.TempDir(), "key.json")
		var one, two bytes.Buffer
		require.NoError(t, s.Seal(&one, strings.NewReader(known), int64(len(known))))
		require.NoError(t, s.Seal(&two, strings.NewReader(known), int64(len(known))))
		require.NotEqual(t, one.Bytes()[:e2edecrypt.HeaderLen], two.Bytes()[:e2edecrypt.HeaderLen], "a file key of its own each time")
		require.NotContains(t, one.String(), known)
		require.ErrorIs(t, s.Seal(io.Discard, strings.NewReader(known), 5), e2edecrypt.ErrSizeMismatch)
		require.NoError(t, os.WriteFile(file, one.Bytes(), 0o600))
		require.NoError(t, os.WriteFile(key, s.KeyFile(), 0o600))
		for i, secret := range []string{c.Password, *c.RecoveryKey} {
			out := filepath.Join(t.TempDir(), "out")
			job, err := e2edecrypt.Open(file, e2edecrypt.OpenOptions{Out: out, MarkerPath: key})
			require.NoError(t, err)
			require.NoError(t, job.Unlock(secret, i == 1))
			_, err = job.Run()
			require.NoError(t, err)
			job.Close()
			got := ""
			require.NoError(t, filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					b, _ := os.ReadFile(p)
					got += string(b)
				}
				return err
			}))
			require.Equal(t, known, got, name)
		}
		// The answer is the caller's own: writing to it changes nothing.
		clear(s.KeyFile())
		require.Equal(t, r.onDisk(name+"/"+e2edecrypt.MarkerName), s.KeyFile())
	}
}

func TestSealed_UploadsEncryptedOrNotAtAll(t *testing.T) {
	r := newRig(t)
	r.folder("A", "a good password")
	r.put("plain/a.txt", []byte("a"))
	s := r.view.Sealed("docs://A/a.txt")
	up := func(dir, name string) ([]byte, error) {
		return s.UploadContent(bg, strings.NewReader(known), int64(len(known)), cliclient.RemotePath{Adapter: "docs", Rel: dir}, name, "none")
	}
	raw, err := up("A", "a.txt")
	require.NoError(t, err)
	require.EqualValues(t, len(known), cliclient.ListedIn(raw, "a.txt").Size)
	require.Equal(t, known, string(r.read("docs://A/a.txt", 9)))
	_, err = up("plain", "b.txt")
	require.ErrorIs(t, err, ErrNotThere)

	// The folder moved while the file was open: it is still that folder's.
	_, err = r.view.MoveIf(bg, "docs://A", "docs://C", "")
	require.NoError(t, err)
	_, err = up("C", "b.txt")
	require.NoError(t, err)
	require.True(t, e2edecrypt.HasMagic(r.onDisk("C/b.txt")))

	// Locked meanwhile: nothing is written anywhere, encrypted or not.
	r.view.Lock("docs://C")
	r.asked("")
	var le *LockedError
	_, err = up("C", "c.txt")
	require.ErrorAs(t, err, &le)
	require.Zero(t, r.asked("POST"))
	var out bytes.Buffer
	require.ErrorAs(t, s.Seal(&out, strings.NewReader(known), int64(len(known))), &le)
	require.Zero(t, out.Len())
	require.NotEmpty(t, s.KeyFile())
	r.mu.Lock()
	defer r.mu.Unlock()
	require.NotContains(t, r.sent.String(), known)
}
