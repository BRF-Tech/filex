package e2eview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

var bg = context.Background()

func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i>>8 + i>>16)
	}
	return b
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func is404(t *testing.T, err error) {
	t.Helper()
	var ae *cliclient.APIError
	require.ErrorAs(t, err, &ae)
	require.Equal(t, 404, ae.Status)
}

type fixture struct {
	Password    string            `json:"password"`
	RecoveryKey *string           `json:"recovery_key"`
	Tree        map[string]string `json:"tree"`
}

func fixtures(t *testing.T, root string) map[string]fixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "secrets.json"))
	require.NoError(t, err)
	var s struct {
		Cases map[string]fixture `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(b, &s))
	return s.Cases
}

var browserFolders = filepath.Join("..", "e2edecrypt", "testdata", "folders")

// tree is a folder as programs see it: names, and digests of what was read.
func (r *rig) tree(dir string, step int64) map[string]string {
	r.t.Helper()
	out := map[string]string{}
	var walk func(at, rel string)
	walk = func(at, rel string) {
		list, err := r.view.ListStats(bg, at)
		require.NoError(r.t, err)
		for _, st := range list {
			if p := at + "/" + st.Name; st.IsDir {
				out[rel+st.Name+"/"] = "dir"
				walk(p, rel+st.Name+"/")
			} else {
				got := r.read(p, step)
				out[rel+st.Name] = sum(got)
				if step < 1<<20 { // read once already: by its header now
					again, err := r.view.StatPath(bg, p)
					require.NoError(r.t, err)
					require.EqualValues(r.t, len(got), again.Size, p)
				}
			}
		}
	}
	walk(dir, "")
	return out
}

// What the browser wrote (the committed folders of web's own fixture writer) is
// read through a real server, whole and in pieces.
func TestReadsTheFoldersTheBrowserWrote(t *testing.T) {
	r := newRig(t)
	cases := fixtures(t, browserFolders)
	for _, name := range []string{"v1-0.30.1", "v2-0.47.0", "v2-password-changed", "v2-stream", "v3-rekey-pending", "v3-names", "v3-pending"} {
		c := cases[name]
		delete(c.Tree, "stray.txt") // readable, so it is listed and not opened
		require.NotEmpty(t, c.Tree, name)
		require.NoError(t, os.CopyFS(r.disk(name), os.DirFS(filepath.Join(browserFolders, name))))
		if _, err := os.Stat(r.disk(name + "/stray.txt")); err == nil {
			require.NoError(t, os.Remove(r.disk(name+"/stray.txt")))
		}
		secrets := []Secret{{Password: c.Password}}
		if c.RecoveryKey != nil {
			secrets = append(secrets, Secret{RecoveryKey: *c.RecoveryKey})
		}
		for _, s := range secrets {
			root, err := r.view.Unlock(bg, "docs://"+name, s)
			require.NoError(t, err, name)
			for _, step := range []int64{777, 1 << 30} {
				require.Equal(t, c.Tree, r.tree(root, step), "%s in steps of %d", name, step)
			}
			r.view.Lock(root)
		}
	}
}

func TestOpen_WhatItWillNot(t *testing.T) {
	r := newRig(t)
	cases := fixtures(t, browserFolders)
	for _, name := range []string{"v3-names", "v2-0.47.0"} {
		require.NoError(t, os.CopyFS(r.disk(name), os.DirFS(filepath.Join(browserFolders, name))))
	}
	require.NoError(t, os.CopyFS(r.disk("vault"), os.DirFS(filepath.Join("..", "e2edecrypt", "testdata", "vault", "v3-vault"))))
	r.put("plain/a.txt", []byte("a"))
	for _, c := range []struct {
		at   string
		s    Secret
		want error
	}{
		{"vault", Secret{Password: "whatever-it-is"}, ErrVault},
		{"v2-0.47.0", Secret{Password: "not the password"}, e2edecrypt.ErrWrongPassword},
		{"v2-0.47.0", Secret{RecoveryKey: *cases["v3-names"].RecoveryKey}, e2edecrypt.ErrWrongRecoveryKey},
		{"plain", Secret{Password: "whatever-it-is"}, ErrNotEncryptedFolder},
	} {
		_, err := r.view.Unlock(bg, "docs://"+c.at, c.s)
		require.ErrorIs(t, err, c.want, c.at)
	}
	require.Empty(t, r.view.Unlocked())
	// From a folder inside it, too: a drive may start there.
	root, err := r.view.Unlock(bg, "docs://v2-0.47.0/photos", Secret{Password: cases["v2-0.47.0"].Password})
	require.NoError(t, err)
	require.Equal(t, "docs://v2-0.47.0", root)
}

const known = "Bu cumle sunucuya duz metin olarak gitmemeli"

// A save is encrypted before it leaves, replaces the version it names and no
// other, and what programs are told of it is the content's length.
func TestSave(t *testing.T) {
	r := newRig(t)
	r.folder("Muhasebe", "a good password")
	raw, err := r.save("docs://Muhasebe/plan.txt", known, "none")
	require.NoError(t, err)
	e := cliclient.ListedIn(raw, "plan.txt")
	require.NotNil(t, e, "the answer lists the file")
	require.EqualValues(t, len(known), e.Size)
	require.EqualValues(t, e2edecrypt.EncryptedFileSize(int64(len(known))), e.Stored)

	ver := r.version("docs://Muhasebe/plan.txt")
	require.EqualValues(t, len(known), ver.Size)
	require.Equal(t, e.Version().Expect(), ver.Expect())
	st, err := r.view.StatPath(bg, "docs://Muhasebe/plan.txt")
	require.NoError(t, err)
	require.EqualValues(t, len(known), st.Size)
	require.Equal(t, ver.Expect(), st.Version().Expect())
	require.Equal(t, "docs://Muhasebe", st.E2ERoot)
	require.Equal(t, known, string(r.read("docs://Muhasebe/plan.txt", 10)))

	_, err = r.save("docs://Muhasebe/plan.txt", "again", "none")
	require.ErrorIs(t, err, cliclient.ErrPreconditionFailed)
	_, err = r.save("docs://Muhasebe/plan.txt", known+" 2", ver.Expect())
	require.NoError(t, err, "the version it was opened as")
	_, err = r.save("docs://Muhasebe/plan.txt", "over somebody's", ver.Expect())
	require.ErrorIs(t, err, cliclient.ErrPreconditionFailed, "it is another one by now")
	require.Equal(t, known+" 2", string(r.read("docs://Muhasebe/plan.txt", 1<<20)))

	// Empty, and from a reader.
	_, err = r.save("docs://Muhasebe/bos.txt", "", "none")
	require.NoError(t, err)
	require.Zero(t, r.version("docs://Muhasebe/bos.txt").Size)
	dir := cliclient.RemotePath{Adapter: "docs", Rel: "Muhasebe"}
	_, err = r.view.UploadContent(bg, strings.NewReader(known), int64(len(known)), dir, "akis.txt", "none")
	require.NoError(t, err)
	require.Equal(t, known, string(r.read("docs://Muhasebe/akis.txt", 1<<20)))
	_, err = r.view.UploadContent(bg, strings.NewReader(known), 5, dir, "kisa.txt", "none")
	require.ErrorIs(t, err, e2edecrypt.ErrSizeMismatch)

	for _, name := range []string{"plan.txt", "bos.txt", "akis.txt"} {
		require.True(t, e2edecrypt.HasMagic(r.onDisk("Muhasebe/"+name)), name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	require.NotContains(t, r.sent.String(), known)
	left, err := os.ReadDir(r.tmp)
	require.NoError(t, err)
	require.Empty(t, left, "nothing is left on this computer")
}

// During the upload what lies in the temporary folder is encrypted.
func TestSave_NothingInTheClearOnDisk(t *testing.T) {
	r := newRig(t)
	r.folder("gizli", "a good password")
	looked := 0
	r.srv.Server = uploading{r.srv.Server, func(p string) {
		require.Equal(t, r.tmp, filepath.Dir(p))
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		require.True(t, e2edecrypt.HasMagic(b))
		require.NotContains(t, string(b), known)
		looked++
	}}
	_, err := r.save("docs://gizli/a.txt", known, "")
	require.NoError(t, err)
	require.Equal(t, 1, looked)
}

type uploading struct {
	Server
	look func(localPath string)
}

func (u uploading) UploadTo(ctx context.Context, p string, dir cliclient.RemotePath, name, expect string) ([]byte, error) {
	u.look(p)
	return u.Server.UploadTo(ctx, p, dir, name, expect)
}

// Damaged, cut, not encrypted, and of another folder: told apart, and none of
// it is handed over.
func TestFilesThatCannotBeOpened(t *testing.T) {
	r := newRig(t)
	k := r.folder("f", "a good password")
	other, err := e2edecrypt.CreateFolder("another password", e2edecrypt.CreateOptions{})
	require.NoError(t, err)
	whole := r.seal(k, pattern(5000))
	flipped := bytes.Clone(whole)
	flipped[3000] ^= 1
	emptied := bytes.Clone(whole[:e2edecrypt.HeaderLen+16])
	// 9.000 bytes in chunks of 1 KiB, as the browser's fixture has them.
	stream := func(change func(b []byte) []byte) []byte {
		h, dek, prefix, err := e2edecrypt.StreamFileHeader(k.FMK, 10, nil)
		require.NoError(t, err)
		b := bytes.NewBuffer(h)
		_, err = e2edecrypt.EncryptStream(b, bytes.NewReader(pattern(9000)), dek, prefix, 10, 9000)
		require.NoError(t, err)
		return change(b.Bytes())
	}
	const chunk = 1024 + 16
	for name, c := range map[string]struct {
		file       []byte
		want       error
		not        error
		atReading  bool // else already when it is opened
		windowOnly bool
	}{
		"flipped.bin":      {file: flipped, want: e2edecrypt.ErrContent, not: e2edecrypt.ErrTruncated, atReading: true},
		"cut.bin":          {file: whole[:4000], want: e2edecrypt.ErrContent, atReading: true},
		"cut-to-empty.bin": {file: emptied, want: e2edecrypt.ErrContent},
		"cut-header.bin":   {file: whole[:50], want: e2edecrypt.ErrTruncated},
		"plain.txt":        {file: []byte(strings.Repeat("readable ", 50)), want: e2edecrypt.ErrNotEncrypted, not: e2edecrypt.ErrContent},
		"tiny.txt":         {file: []byte("hi"), want: e2edecrypt.ErrNotEncrypted, not: e2edecrypt.ErrContent},
		"nothing.txt":      {file: nil, want: e2edecrypt.ErrNotEncrypted, not: e2edecrypt.ErrContent},
		"foreign.bin":      {file: r.seal(other.Keys, pattern(500)), want: e2edecrypt.ErrFileKey},
		"s-cut-chunk.bin":  {file: stream(func(b []byte) []byte { return b[:e2edecrypt.HeaderLen+3*chunk] }), want: e2edecrypt.ErrTruncated},
		"s-cut-tag.bin":    {file: stream(func(b []byte) []byte { return b[:e2edecrypt.HeaderLen+3*chunk+5] }), want: e2edecrypt.ErrTruncated},
		"s-cut-mid.bin":    {file: stream(func(b []byte) []byte { return b[:e2edecrypt.HeaderLen+3*chunk+500] }), want: e2edecrypt.ErrContent},
		"s-flipped.bin": {file: stream(func(b []byte) []byte { b[e2edecrypt.HeaderLen+chunk+9] ^= 1; return b }),
			want: e2edecrypt.ErrContent, not: e2edecrypt.ErrTruncated, atReading: true, windowOnly: true},
		"s-swapped.bin": {file: stream(func(b []byte) []byte {
			body := b[e2edecrypt.HeaderLen:]
			one := bytes.Clone(body[:chunk])
			copy(body, body[chunk:2*chunk])
			copy(body[chunk:], one)
			return b
		}), want: e2edecrypt.ErrContent, atReading: true, windowOnly: true},
	} {
		r.put("f/"+name, c.file)
		remote := "docs://f/" + name
		ver, err := r.view.Version(bg, remote)
		if c.atReading {
			require.NoError(t, err, name)
			for _, at := range [][2]int64{{0, ver.Size}, {1500, 100}} {
				var b []byte
				b, err = r.view.ReadRangeOf(bg, remote, at[0], at[1], ver)
				require.Error(t, err, "%s %v", name, at)
				require.Nil(t, b, name)
			}
			if c.windowOnly { // the chunks that are sound are read
				b, err := r.view.ReadRangeOf(bg, remote, 5000, 2000, ver)
				require.NoError(t, err, name)
				require.Equal(t, pattern(9000)[5000:7000], b)
			}
		}
		var fe *FileError
		require.ErrorAs(t, err, &fe, name)
		require.Equal(t, remote, fe.Remote)
		require.ErrorIs(t, err, c.want, name)
		if c.not != nil {
			require.NotErrorIs(t, err, c.not, name)
		}
	}
	// A listing shows them all, and a file as long as no encrypted one can be
	// with its own length.
	list, err := r.view.ListStats(bg, "docs://f")
	require.NoError(t, err)
	require.Len(t, list, 13)
	for _, st := range list {
		require.GreaterOrEqual(t, st.Size, int64(0))
		if st.Name == "tiny.txt" {
			require.EqualValues(t, 2, st.Size)
		}
	}
}

// Not sure is not "no": while the server cannot tell whether a folder is
// encrypted nothing is written into it, in an unlocked folder or outside.
func TestUnknown_NothingIsWritten(t *testing.T) {
	r := newRig(t)
	r.folder("f", "a good password")
	r.put("plain/a.txt", []byte("a"))
	r.srv.list = func(res *cliclient.ListResult) {
		res.E2ERoot, res.E2EUnknown = "", true
	}
	r.view.dirs = map[string]dirState{}
	r.asked("")
	for _, dir := range []string{"docs://f", "docs://plain"} {
		_, err := r.save(dir+"/x.txt", known, "")
		require.ErrorIs(t, err, ErrUnknown, dir)
		require.ErrorIs(t, err, fs.ErrPermission, dir)
		_, err = r.view.Mkdir(bg, dir+"/sub")
		require.ErrorIs(t, err, ErrUnknown, dir)
		_, err = r.view.Copy(bg, "docs://plain/a.txt", dir+"/b.txt")
		require.ErrorIs(t, err, ErrUnknown, dir)
	}
	require.Zero(t, r.asked("POST"))
	// It is asked again each time, and written as soon as the server can say.
	r.srv.list = nil
	_, err := r.save("docs://f/x.txt", known, "")
	require.NoError(t, err)
	require.True(t, e2edecrypt.HasMagic(r.onDisk("f/x.txt")))
	_, err = r.save("docs://plain/x.txt", "outside", "")
	require.NoError(t, err)
	require.Equal(t, "outside", string(r.onDisk("plain/x.txt")))
}

// The folder was decrypted, or moved away and another put in its place.
func TestNotAnEncryptedFolderAnyMore(t *testing.T) {
	r := newRig(t)
	r.folder("f", "a good password")
	_, err := r.save("docs://f/a.txt", known, "")
	require.NoError(t, err)
	r.srv.list = func(res *cliclient.ListResult) { res.E2ERoot = "" }
	r.view.dirs = map[string]dirState{}
	_, err = r.save("docs://f/b.txt", known, "")
	require.ErrorIs(t, err, ErrNotThere)
}

func TestLockedFolder(t *testing.T) {
	r := newRig(t)
	k := r.lockedFolder("kapali", "a good password")
	r.put("kapali/alt/a.txt", r.seal(k, []byte(known)))
	r.put("plain/a.txt", []byte("a"))
	var le *LockedError
	// Never listed yet, so it is asked first.
	_, err := r.view.Version(bg, "docs://kapali/alt/a.txt")
	require.ErrorAs(t, err, &le)
	require.Equal(t, "docs://kapali", le.Root)
	require.ErrorIs(t, err, fs.ErrPermission)
	list, err := r.view.ListStats(bg, "docs://kapali")
	require.NoError(t, err)
	require.Len(t, list, 1, "listed, without the key file")
	for what, do := range map[string]func() error{
		"read": func() error {
			_, err := r.view.ReadRangeOf(bg, "docs://kapali/alt/a.txt", 0, 10, cliclient.FileVersion{Size: 100})
			return err
		},
		"write":  func() error { _, err := r.save("docs://kapali/alt/b.txt", known, ""); return err },
		"mkdir":  func() error { _, err := r.view.Mkdir(bg, "docs://kapali/yeni"); return err },
		"remove": func() error { _, err := r.view.Remove(bg, "docs://kapali/alt/a.txt"); return err },
		"move": func() error {
			_, err := r.view.MoveIf(bg, "docs://kapali/alt/a.txt", "docs://kapali/a.txt", "")
			return err
		},
		"into": func() error { _, err := r.view.Copy(bg, "docs://plain/a.txt", "docs://kapali/a.txt"); return err },
	} {
		require.ErrorAs(t, do(), &le, what)
	}

	// Unlocked, locked again: what it knew is gone with the keys.
	root, err := r.view.Unlock(bg, "docs://kapali/alt", Secret{Password: "a good password"})
	require.NoError(t, err)
	require.Equal(t, known, string(r.read("docs://kapali/alt/a.txt", 5)))
	ver := r.version("docs://kapali/alt/a.txt")
	r.view.Lock(root)
	_, err = r.view.ReadRangeOf(bg, "docs://kapali/alt/a.txt", 0, 5, ver)
	require.ErrorAs(t, err, &le)
	require.Empty(t, r.view.heads)
	require.Empty(t, r.view.whole.m)

	// As the server holds it, for who asked for that.
	raw := New(r.srv, Config{TempDir: r.tmp, EncryptedRaw: true})
	ver, err = raw.Version(bg, "docs://kapali/"+e2edecrypt.MarkerName)
	require.NoError(t, err, "without its key file a copy opens nowhere")
	require.EqualValues(t, len(r.onDisk("kapali/"+e2edecrypt.MarkerName)), ver.Size)
	ver, err = raw.Version(bg, "docs://kapali/alt/a.txt")
	require.NoError(t, err)
	b, err := raw.ReadRangeOf(bg, "docs://kapali/alt/a.txt", 0, 8, ver)
	require.NoError(t, err)
	require.Equal(t, "filexe2e", string(b))
}

func TestKeyFile(t *testing.T) {
	r := newRig(t)
	r.folder("f", "a good password")
	r.put("plain/a.txt", []byte("a"))
	_, err := r.save("docs://f/a.txt", known, "")
	require.NoError(t, err)
	before := r.onDisk("f/" + e2edecrypt.MarkerName)
	list, err := r.view.ListStats(bg, "docs://f")
	require.NoError(t, err)
	require.Len(t, list, 1)
	_, err = r.view.StatPath(bg, "docs://f/"+e2edecrypt.MarkerName)
	is404(t, err)
	_, err = r.view.Version(bg, "docs://f/"+e2edecrypt.MarkerName)
	is404(t, err)
	for _, dir := range []string{"docs://f/", "docs://plain/"} {
		for _, name := range []string{e2edecrypt.MarkerName, ".Filex-E2E.json"} {
			at := dir + name
			_, err = r.save(at, "{}", "")
			require.ErrorIs(t, err, ErrKeyFile)
			_, err = r.view.Mkdir(bg, at)
			require.ErrorIs(t, err, ErrKeyFile)
			_, err = r.view.Remove(bg, at)
			require.ErrorIs(t, err, ErrKeyFile)
			_, err = r.view.MoveIf(bg, at, dir+"x", "")
			require.ErrorIs(t, err, ErrKeyFile)
			_, err = r.view.MoveIf(bg, dir+"a.txt", at, "")
			require.ErrorIs(t, err, ErrKeyFile)
			_, err = r.view.Copy(bg, dir+"a.txt", at)
			require.ErrorIs(t, err, ErrKeyFile)
		}
	}
	require.Equal(t, before, r.onDisk("f/"+e2edecrypt.MarkerName))
}

func TestMoveAndCopy(t *testing.T) {
	r := newRig(t)
	r.folder("A", "a good password")
	r.folder("B", "another password")
	r.put("plain/p.txt", []byte("plain"))
	for _, p := range []string{"docs://A/a.txt", "docs://B/b.txt"} {
		_, err := r.save(p, known, "")
		require.NoError(t, err)
	}
	r.asked("")
	for _, c := range []struct {
		src, dst string
		want     error
	}{
		{"docs://plain/p.txt", "docs://A/p.txt", ErrInto},
		{"docs://plain/p.txt", "docs://A", ErrInto}, // the folder itself: it goes in
		{"docs://A/a.txt", "docs://plain/a.txt", ErrOut},
		{"docs://A/a.txt", "docs://B/a.txt", ErrAcross},
		{"docs://B", "docs://A/B", ErrNested},
	} {
		_, err := r.view.MoveIf(bg, c.src, c.dst, "")
		require.ErrorIs(t, err, c.want, "%s -> %s", c.src, c.dst)
		require.ErrorIs(t, err, fs.ErrPermission)
		_, err = r.view.Copy(bg, c.src, c.dst)
		require.ErrorIs(t, err, c.want, "%s -> %s", c.src, c.dst)
	}
	require.Zero(t, r.asked("POST"), "nothing was asked of the server")

	// Within one folder: a rename of the version meant, a move, a copy.
	ver := r.version("docs://A/a.txt")
	tr, err := r.view.MoveIf(bg, "docs://A/a.txt", "docs://A/b.txt", ver.Expect())
	require.NoError(t, err)
	require.NotNil(t, tr.Version)
	require.Equal(t, ver.Size, tr.Version.Size)
	require.Equal(t, ver.Stored, tr.Version.Stored)
	_, err = r.view.MoveIf(bg, "docs://A/b.txt", "docs://A/c.txt", "1:1")
	require.ErrorIs(t, err, cliclient.ErrPreconditionFailed)
	_, err = r.view.Mkdir(bg, "docs://A/alt")
	require.NoError(t, err)
	_, err = r.view.MoveIf(bg, "docs://A/b.txt", "docs://A/alt/b.txt", "")
	require.NoError(t, err)
	_, err = r.view.Copy(bg, "docs://A/alt/b.txt", "docs://A/kopya.txt")
	require.NoError(t, err)
	require.Equal(t, known, string(r.read("docs://A/alt/b.txt", 7)))
	require.Equal(t, known, string(r.read("docs://A/kopya.txt", 7)))

	// The folder itself moves with its key, and stays open; so does one that
	// is in a folder that moves.
	_, err = r.view.MoveIf(bg, "docs://A", "docs://C", "")
	require.NoError(t, err)
	require.Equal(t, known, string(r.read("docs://C/kopya.txt", 7)))
	_, err = r.save("docs://C/yeni.txt", known, "none")
	require.NoError(t, err)
	_, err = r.view.MoveIf(bg, "docs://C", "docs://plain/C", "")
	require.NoError(t, err)
	_, err = r.view.MoveIf(bg, "docs://plain", "docs://duz", "")
	require.NoError(t, err)
	require.Equal(t, known, string(r.read("docs://duz/C/yeni.txt", 7)))
	require.ElementsMatch(t, []string{"docs://B", "docs://duz/C"}, r.view.Unlocked())

	// Deleted: its keys are forgotten.
	_, err = r.view.Remove(bg, "docs://duz/C/yeni.txt")
	require.NoError(t, err)
	_, err = r.view.Version(bg, "docs://duz/C/yeni.txt")
	is404(t, err)
	_, err = r.view.Remove(bg, "docs://duz")
	require.NoError(t, err)
	require.Equal(t, []string{"docs://B"}, r.view.Unlocked())
}

// A 0x01 file is one message: it comes whole before its first byte is handed
// over, once, and what is kept of it on this computer is encrypted.
func TestReadInPieces_OneMessage(t *testing.T) {
	r := newRig(t)
	k := r.folder("f", "a good password")
	plain := bytes.Repeat([]byte(known+"\n"), 3<<20/len(known))
	r.put("f/buyuk.txt", r.seal(k, plain))
	ver := r.version("docs://f/buyuk.txt")
	r.asked("")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			off := int64(i) * 150_001
			b, err := r.view.ReadRangeOf(bg, "docs://f/buyuk.txt", off, 100_000, ver)
			if err != nil || !bytes.Equal(b, plain[off:off+100_000]) {
				t.Errorf("at %d: %v", off, err)
			}
		})
	}
	wg.Wait()
	require.Equal(t, 1, r.asked("GET download"), "fetched once")
	require.Len(t, r.view.whole.m, 1)
	for _, e := range r.view.whole.m {
		fi, err := e.file.Stat()
		require.NoError(t, err)
		kept := make([]byte, fi.Size())
		_, err = e.file.ReadAt(kept, 0)
		require.NoError(t, err)
		require.Greater(t, len(kept), len(plain))
		require.NotContains(t, string(kept), known)
	}

	// Over the limit the one read longest ago goes.
	r.view.whole.limit = int64(len(plain)) + 10
	r.put("f/ikinci.txt", r.seal(k, plain))
	require.Equal(t, plain, r.read("docs://f/ikinci.txt", 1<<20))
	require.Len(t, r.view.whole.m, 1)
	require.Equal(t, plain, r.read("docs://f/buyuk.txt", 1<<20), "and is fetched again")
	r.view.Close()
	require.Empty(t, r.view.whole.m)
	left, err := os.ReadDir(r.tmp)
	require.NoError(t, err)
	require.Empty(t, left)
}

// Over 200 MB a file is written in chunks, and only the chunks asked for are
// read.
func TestLargeFile(t *testing.T) {
	if testing.Short() {
		t.Skip("201 MB")
	}
	r := newRig(t)
	r.folder("f", "a good password")
	size := int64(e2edecrypt.MaxOneShot + 1<<20 + 17)
	src := func() *lines { return &lines{left: size} }
	dir := cliclient.RemotePath{Adapter: "docs", Rel: "f"}
	_, err := r.view.UploadContent(bg, src(), size, dir, "film.mp4", "none")
	require.NoError(t, err)
	st, err := r.view.StatPath(bg, "docs://f/film.mp4")
	require.NoError(t, err)
	require.Equal(t, size, st.Size)
	ver := r.version("docs://f/film.mp4")
	require.Equal(t, size, ver.Size)
	require.Equal(t, e2edecrypt.EncryptedFileSize(size), ver.Stored)
	r.asked("")
	off := int64(150<<20 - 5)
	b, err := r.view.ReadRangeOf(bg, "docs://f/film.mp4", off, 4<<20, ver)
	require.NoError(t, err)
	for i, c := range b {
		if want := byte(((off + int64(i)) * 31) >> 3); c != want {
			t.Fatalf("byte %d is %d, not %d", off+int64(i), c, want)
		}
	}
	first, last := int64(149), int64(153)
	require.Equal(t, 1, r.asked(rangeOf(e2edecrypt.HeaderLen+first*(1<<20+16), e2edecrypt.HeaderLen+(last+1)*(1<<20+16)-1)))
	f, err := os.Open(r.disk("f/film.mp4"))
	require.NoError(t, err)
	defer f.Close()
	head := make([]byte, 9)
	_, err = f.Read(head)
	require.NoError(t, err)
	require.Equal(t, "filexe2e\x02", string(head), "the browser's format for this length")
}

func rangeOf(from, to int64) string {
	b, _ := json.Marshal([]int64{from, to})
	return "bytes=" + strings.ReplaceAll(strings.Trim(string(b), "[]"), ",", "-")
}

type lines struct{ at, left int64 }

func (l *lines) Read(b []byte) (int, error) {
	n := int(min(int64(len(b)), l.left))
	if n == 0 {
		return 0, io.EOF
	}
	for i := range n {
		b[i] = byte((l.at * 31) >> 3)
		l.at++
	}
	l.left -= int64(n)
	return n, nil
}

// Somebody saves while the file is open here.
func TestChangedMeanwhile(t *testing.T) {
	r := newRig(t)
	k := r.folder("f", "a good password")
	at := "docs://f/a.bin"
	one, two, three := pattern(5000), bytes.Repeat([]byte("2"), 6000), bytes.Repeat([]byte("3"), 6000)
	r.put("f/a.bin", r.seal(k, one))
	ver := r.version(at)
	r.put("f/a.bin", r.seal(k, two))
	_, err := r.view.ReadRangeOf(bg, at, 0, 10, ver)
	var changed *cliclient.VersionChangedError
	require.ErrorAs(t, err, &changed)
	require.Equal(t, at, changed.Remote)
	require.EqualValues(t, len(two), changed.Now.Size, "the content's length, not the file's")
	b, err := r.view.ReadRangeOf(bg, at, 5990, 10, changed.Now)
	require.NoError(t, err)
	require.Equal(t, two[5990:], b)

	// The same length and the same date: the version's name is the same, and
	// only the header tells. Old bytes are never handed out as the new file's,
	// and it is not taken for damage.
	fi, err := os.Stat(r.disk("f/a.bin"))
	require.NoError(t, err)
	r.put("f/a.bin", r.seal(k, three))
	require.NoError(t, os.Chtimes(r.disk("f/a.bin"), fi.ModTime(), fi.ModTime()))
	require.Equal(t, three, r.read(at, 1000), "opened anew")
	r.put("f/a.bin", r.seal(k, two))
	require.NoError(t, os.Chtimes(r.disk("f/a.bin"), fi.ModTime(), fi.ModTime()))
	r.view.whole.drop(nil)
	_, err = r.view.ReadRangeOf(bg, at, 0, 10, changed.Now)
	require.ErrorAs(t, err, &changed, "open since before")
	require.EqualValues(t, len(two), changed.Now.Size)
	b, err = r.view.ReadRangeOf(bg, at, 0, 10, changed.Now)
	require.NoError(t, err)
	require.Equal(t, two[:10], b)
}

// Outside an encrypted folder the view changes nothing.
func TestPlainFolder(t *testing.T) {
	r := newRig(t)
	r.folder("f", "a good password")
	_, err := r.save("docs://duz/a.txt", known, "none")
	require.NoError(t, err, "in a folder that is not there yet, as without it")
	require.Equal(t, known, string(r.onDisk("duz/a.txt")))
	ver := r.version("docs://duz/a.txt")
	theirs, err := r.srv.Version(bg, "docs://duz/a.txt")
	require.NoError(t, err)
	theirs.Asked, ver.Asked = time.Time{}, time.Time{}
	require.Equal(t, theirs, ver)
	require.Equal(t, known, string(r.read("docs://duz/a.txt", 9)))
	dir := cliclient.RemotePath{Adapter: "docs", Rel: "duz"}
	_, err = r.view.UploadContent(bg, strings.NewReader(known), int64(len(known)), dir, "b.txt", "none")
	require.NoError(t, err)
	require.Equal(t, known, string(r.onDisk("duz/b.txt")))
	mine, err := r.view.ListStats(bg, "docs://duz")
	require.NoError(t, err)
	server, err := r.srv.ListStats(bg, "docs://duz")
	require.NoError(t, err)
	require.Equal(t, server, mine)
	root, err := r.view.List(bg, "")
	require.NoError(t, err)
	require.Contains(t, root.Storages, "docs")
	_, err = r.view.StatPath(bg, "docs://duz/yok.txt")
	is404(t, err)
}

func TestLocksGoToTheFile(t *testing.T) {
	r := newRig(t)
	r.folder("f", "a good password")
	_, err := r.save("docs://f/a.docx", known, "")
	require.NoError(t, err)
	l, err := r.view.TakeFileLock(bg, "docs://f/a.docx", "pc", "device")
	require.NoError(t, err)
	who, err := r.view.FileLockOn(bg, "docs://f/a.docx")
	require.NoError(t, err)
	require.NotNil(t, who)
	require.NoError(t, r.view.ReleaseFileLocks(bg, []string{l.Token}))
	_, err = r.view.Space(bg, "docs://f")
	require.NoError(t, err)
}

// ─────────────────── what this layer writes, for the browser ───────────────

var viewFolders = filepath.Join("testdata", "folders-view")

// testdata/folders-view is folders this layer saved into, through a real
// server, frozen for the browser's code: web/tests/lib/e2eViewFixtureFolders.test.ts
// opens them. One was made by Go; the other two by the BROWSER, with files of
// both sides in them afterwards. The names in two of them are encrypted.
//
//	FILEX_WRITE_E2E_FIXTURES=1 go test -run TestViewFixtures_Write ./internal/e2eview/
func TestViewFixtures_Write(t *testing.T) {
	out := os.Getenv("FILEX_E2E_VIEW_OUT") // elsewhere, to try a fresh set
	if out == "" {
		out = viewFolders
		if os.Getenv("FILEX_WRITE_E2E_FIXTURES") == "" {
			t.Skip("set FILEX_WRITE_E2E_FIXTURES=1 to write testdata/folders-view anew")
		}
	}
	require.NoError(t, os.RemoveAll(filepath.Join(out, "folders")))
	r := newRig(t)
	cases := map[string]fixture{}
	browser := fixtures(t, browserFolders)
	saves := map[string][]byte{
		"Bütçe 2027.xlsx":             pattern(70_000),
		"boş.txt":                     {},
		"yeni klasör/İzmir ödeme.txt": []byte("Bunu sürücü yazdı, tarayıcı okur\n"),
	}
	for _, name := range []string{"view-new", "v2-0.47.0", "v3-rekey-pending", "view-names", "v3-names"} {
		c := fixture{Tree: map[string]string{"yeni klasör/": "dir"}}
		if old, ok := browser[name]; ok {
			require.NoError(t, os.CopyFS(r.disk(name), os.DirFS(filepath.Join(browserFolders, name))))
			c.Password, c.RecoveryKey = old.Password, old.RecoveryKey
			delete(old.Tree, "stray.txt")
			_ = os.Remove(r.disk(name + "/stray.txt"))
			for p, sha := range old.Tree {
				c.Tree[p] = sha
			}
		} else {
			made, err := e2edecrypt.CreateFolder("fixture-view-password", e2edecrypt.CreateOptions{EncryptNames: name == "view-names"})
			require.NoError(t, err)
			r.put(name+"/"+e2edecrypt.MarkerName, made.Marker)
			c.Password, c.RecoveryKey = "fixture-view-password", &made.RecoveryKey
		}
		root, err := r.view.Unlock(bg, "docs://"+name, Secret{Password: c.Password})
		require.NoError(t, err)
		_, err = r.view.Mkdir(bg, root+"/yeni klasör")
		require.NoError(t, err)
		for p, b := range saves {
			expect := "none"
			if c.Tree[p] != "" {
				expect = r.version(root + "/" + p).Expect()
			}
			_, err := r.save(root+"/"+p, string(b), expect)
			require.NoError(t, err)
			c.Tree[p] = sum(b)
		}
		// Over a file that is there: the browser's own, where there is one.
		over := map[string]string{"v2-0.47.0": "report.txt", "v3-rekey-pending": "pending.txt", "view-new": "boş.txt", "view-names": "boş.txt", "v3-names": ".gizli"}[name]
		_, err = r.save(root+"/"+over, "ikinci kayıt\n", r.version(root+"/"+over).Expect())
		require.NoError(t, err)
		c.Tree[over] = sum([]byte("ikinci kayıt\n"))
		if strings.HasSuffix(name, "-names") {
			moveAround(r, root, c.Tree)
		}
		cases[name] = c
		require.NoError(t, os.CopyFS(filepath.Join(out, "folders", name), os.DirFS(r.disk(name))))
	}
	b, err := json.MarshalIndent(map[string]any{
		"comment": "Test fixtures only. Written by backend/internal/e2eview/view_test.go (FILEX_WRITE_E2E_FIXTURES=1). Passwords and recovery keys here open nothing but these folders.",
		"cases":   cases,
	}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(out, "secrets.json"), append(b, '\n'), 0o644))
}

// moveAround leaves a long name, a long folder and items that came from another
// folder, by way of the view, and says so in tree.
func moveAround(r *rig, root string, tree map[string]string) {
	long, longDir := strings.Repeat("uzun ad ", 20)+".txt", strings.TrimSpace(strings.Repeat("Uzun klasör ", 14))
	do := func(_ any, err error) { require.NoError(r.t, err) }
	do(r.save(root+"/geçici.txt", "uzun adlı\n", "none"))
	do(r.view.MoveIf(bg, root+"/geçici.txt", root+"/yeni klasör/"+long, ""))
	do(r.view.Mkdir(bg, root+"/yeni klasör/ara"))
	do(r.save(root+"/yeni klasör/ara/iç.txt", "taşınan klasörde\n", "none"))
	do(r.view.MoveIf(bg, root+"/yeni klasör/ara", root+"/"+longDir, ""))
	do(r.view.Copy(bg, root+"/yeni klasör/İzmir ödeme.txt", root+"/kopya ş.txt"))
	tree["yeni klasör/"+long] = sum([]byte("uzun adlı\n"))
	tree[longDir+"/"] = "dir"
	tree[longDir+"/iç.txt"] = sum([]byte("taşınan klasörde\n"))
	tree["kopya ş.txt"] = tree["yeni klasör/İzmir ödeme.txt"]
}

func TestViewFixtures_OpenWithThisBuild(t *testing.T) {
	r := newRig(t)
	cases := fixtures(t, viewFolders)
	require.Len(t, cases, 5)
	for name, c := range cases {
		require.NoError(t, os.CopyFS(r.disk(name), os.DirFS(filepath.Join(viewFolders, "folders", name))))
		root, err := r.view.Unlock(bg, "docs://"+name, Secret{RecoveryKey: *c.RecoveryKey})
		require.NoError(t, err)
		require.Equal(t, c.Tree, r.tree(root, 999), name)
	}
}

func TestRefusalsAreDenied(t *testing.T) {
	for _, err := range []error{ErrUnknown, ErrNotThere, ErrKeyFile, ErrInto, ErrOut, ErrAcross, ErrNested, &LockedError{Root: "docs://f"}} {
		require.ErrorIs(t, err, fs.ErrPermission)
		require.False(t, errors.Is(err, fs.ErrNotExist))
	}
}
