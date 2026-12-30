package e2eview

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/localname"
)

// namesFolder is a new folder docs://name with encrypted names, unlocked.
func (r *rig) namesFolder(name string) *e2edecrypt.Keys {
	r.t.Helper()
	made, err := e2edecrypt.CreateFolder("a good password", e2edecrypt.CreateOptions{EncryptNames: true})
	require.NoError(r.t, err)
	r.put(name+"/"+e2edecrypt.MarkerName, made.Marker)
	r.unlock(r.view, name)
	return made.Keys
}

func (r *rig) unlock(v *View, name string) {
	r.t.Helper()
	_, err := v.Unlock(bg, "docs://"+name, Secret{Password: "a good password"})
	require.NoError(r.t, err)
}

// another is a second computer, with goos on it, that has the folder open.
func (r *rig) another(goos, name string) *View {
	v := New(r.srv.Server, Config{TempDir: r.tmp, GOOS: goos})
	r.t.Cleanup(v.Close)
	r.unlock(v, name)
	return v
}

func (r *rig) with(v *View) *rig {
	return &rig{t: r.t, root: r.root, srv: r.srv, view: v, tmp: r.tmp}
}

func namesIn(t *testing.T, v *View, dir string) []string {
	t.Helper()
	list, err := v.ListStats(bg, dir)
	require.NoError(t, err)
	out := []string{}
	for _, st := range list {
		out = append(out, st.Name)
	}
	slices.Sort(out)
	return out
}

func (r *rig) stored(name string) []string {
	r.t.Helper()
	list, err := os.ReadDir(r.disk(name))
	require.NoError(r.t, err)
	var out []string
	for _, e := range list {
		if e.Name() != e2edecrypt.MarkerName {
			out = append(out, e.Name())
		}
	}
	return out
}

// The names the reference implementation made (name-vectors.json) are the ones
// this layer asks the server for, and the ones it shows.
func TestNames_TheVectorsThroughAServer(t *testing.T) {
	r := newRig(t)
	b, err := os.ReadFile(filepath.Join("..", "e2edecrypt", "testdata", "name-vectors.json"))
	require.NoError(t, err)
	var v struct {
		KeyHex  string `json:"key_hex"`
		RootID  string `json:"root_id"`
		Long    int
		Vectors []struct {
			Name, Encoded, Stored, Sidecar string
			ParentID                       string `json:"parent_id"`
			DirID                          string `json:"dir_id"`
			Dir                            bool
		}
	}
	require.NoError(t, json.Unmarshal(b, &v))
	raw, err := hex.DecodeString(v.KeyHex)
	require.NoError(t, err)
	id, err := base64.RawURLEncoding.DecodeString(v.RootID)
	require.NoError(t, err)
	key, err := e2edecrypt.NewNameKey(raw, v.Long, id)
	require.NoError(t, err)

	type folder struct{ at, shown string }
	where := map[string]folder{v.RootID: {"vec", "docs://vec"}}
	for _, x := range v.Vectors {
		in := where[x.ParentID]
		if x.Dir {
			require.NoError(t, os.MkdirAll(r.disk(in.at+"/"+x.Stored), 0o755))
			where[x.DirID] = folder{in.at + "/" + x.Stored, in.shown + "/" + x.Name}
		} else {
			r.put(in.at+"/"+x.Stored, []byte("x"))
		}
		if x.Sidecar != "" {
			r.put(in.at+"/"+x.Sidecar, []byte(x.Encoded))
		}
	}
	root, err := cliclient.ParseRemotePath("docs://vec")
	require.NoError(t, err)
	n := newSealedNames(r.srv, key, "linux", r.tmp)
	seen := 0
	for id, f := range where {
		dir, err := cliclient.ParseRemotePath(f.shown)
		require.NoError(t, err)
		res, err := r.srv.List(bg, "docs://"+f.at)
		require.NoError(t, err)
		files, err := n.shown(bg, root, dir, res.Files, true)
		require.NoError(t, err)
		var want, got []string
		for _, x := range v.Vectors {
			if x.ParentID == id {
				want = append(want, x.Name)
				at, err := newSealedNames(r.srv, key, "linux", r.tmp).stored(bg, root, dir.Join(x.Name))
				require.NoError(t, err)
				require.Equal(t, "docs://"+f.at+"/"+x.Stored, at.String())
				require.Equal(t, x.Dir, x.DirID != "")
			}
		}
		for _, e := range files {
			got = append(got, e.Basename)
			require.Equal(t, dir.Join(e.Basename).String(), e.Path)
		}
		require.ElementsMatch(t, want, got)
		seen += len(got)
	}
	require.Equal(t, len(v.Vectors), seen)
	// A name that is not there yet is spelled like the reference spells it.
	for _, x := range v.Vectors {
		if !x.Dir && x.ParentID == v.RootID {
			empty := newSealedNames(emptyServer{r.srv}, key, "darwin", r.tmp)
			at, err := empty.stored(bg, root, root.Join(norm.NFD.String(x.Name)))
			require.NoError(t, err)
			require.Equal(t, x.Stored, at.Base())
		}
	}
}

type emptyServer struct{ Server }

func (emptyServer) List(context.Context, string) (*cliclient.ListResult, error) {
	return &cliclient.ListResult{}, nil
}

// Everything a program does, and the server hears of no name.
func TestNames_TheServerSeesNone(t *testing.T) {
	r := newRig(t)
	r.namesFolder("K")
	do := func(_ any, err error) { t.Helper(); require.NoError(t, err) }
	long := strings.Repeat("Bilinenad", 20) + ".txt" // 184 bytes
	do(r.view.Mkdir(bg, "docs://K/Bilinenad klasör"))
	do(r.view.Mkdir(bg, "docs://K/Bilinenad klasör/Bilinenad alt"))
	do(r.save("docs://K/Bilinenad klasör/Bilinenad alt/Bilinenad.docx", known, "none"))
	do(r.save("docs://K/Bilinenad klasör/.~lock.Bilinenad.odt#", known, "none"))
	do(r.save("docs://K/Bilinenad klasör/._Bilinenad.docx", known, "none"))
	do(r.save("docs://K/.DS_Store", known, "none"))
	do(r.save("docs://K/"+long, known, "none"))
	do(r.view.MoveIf(bg, "docs://K/Bilinenad klasör/Bilinenad alt", "docs://K/Bilinenad taşındı", ""))
	do(r.view.MoveIf(bg, "docs://K/Bilinenad taşındı/Bilinenad.docx", "docs://K/Bilinenad taşındı/Bilinenad 2.docx", ""))
	do(r.view.Copy(bg, "docs://K/"+long, "docs://K/Bilinenad klasör"))
	do(r.view.Remove(bg, "docs://K/Bilinenad klasör/._Bilinenad.docx"))
	_, err := r.view.TakeFileLock(bg, "docs://K/Bilinenad taşındı/Bilinenad 2.docx", "pc", "device")
	require.NoError(t, err)

	require.ElementsMatch(t, []string{".DS_Store", long, "Bilinenad klasör", "Bilinenad taşındı"}, namesIn(t, r.view, "docs://K"))
	require.Equal(t, []string{".~lock.Bilinenad.odt#", long}, namesIn(t, r.view, "docs://K/Bilinenad klasör"))
	require.Equal(t, known, string(r.read("docs://K/Bilinenad taşındı/Bilinenad 2.docx", 7)))
	require.Equal(t, known, string(r.read("docs://K/Bilinenad klasör/"+long, 7)))
	// Another computer, with nothing remembered.
	fresh := r.with(r.another("linux", "K"))
	require.Contains(t, namesIn(t, fresh.view, "docs://K"), long)
	require.Equal(t, known, string(fresh.read("docs://K/Bilinenad taşındı/Bilinenad 2.docx", 7)))

	r.mu.Lock()
	sent := r.sent.String()
	r.mu.Unlock()
	for _, word := range []string{"Bilinenad", "klas", "DS_Store", "lock.", known} {
		require.NotContains(t, sent, word)
	}
	require.NoError(t, filepath.WalkDir(r.root, func(p string, _ fs.DirEntry, err error) error {
		require.NotContains(t, p, "Bilinenad")
		return err
	}))
	left, err := os.ReadDir(r.tmp)
	require.NoError(t, err)
	require.Empty(t, left)
}

// Two computers save one new name at the same moment: the server is asked for
// the same file twice, refuses the second, and that one is kept beside it.
func TestNames_OneNameFromTwoComputers(t *testing.T) {
	r := newRig(t)
	r.namesFolder("K")
	one, two := r, r.with(r.another("windows", "K"))
	require.Empty(t, namesIn(t, one.view, "docs://K"))
	require.Empty(t, namesIn(t, two.view, "docs://K")) // neither sees the other's coming
	name := "docs://K/Şöğüt.docx"
	var errs [2]error
	var wg sync.WaitGroup
	wg.Go(func() { _, errs[0] = one.save(name, "bir", "none") })
	wg.Go(func() { _, errs[1] = two.save(norm.NFD.String(name), "iki", "none") })
	wg.Wait()
	lost := 0
	if errs[0] != nil {
		require.ErrorIs(t, errs[0], cliclient.ErrPreconditionFailed)
		lost++
	}
	if errs[1] != nil {
		require.ErrorIs(t, errs[1], cliclient.ErrPreconditionFailed)
		lost++
	}
	require.Equal(t, 1, lost)
	require.Len(t, r.stored("K"), 1)
	beside := localname.Conflict("Şöğüt.docx", time.Now(), 1) // as mountfs calls it
	_, err := two.save("docs://K/"+beside, "iki", "none")
	require.NoError(t, err)
	require.Len(t, namesIn(t, r.another("linux", "K"), "docs://K"), 2)
}

// Two computers make one folder at the same moment. Each has an id of its own,
// so the server would keep both: the second to look puts its own away.
func TestNames_OneFolderFromTwoComputers(t *testing.T) {
	r := newRig(t)
	r.namesFolder("K")
	other := r.another("linux", "K")
	server := r.srv.Server
	names := []string{"bir", "iki", "üç", "dört", "beş"} // whose stored name sorts first is chance
	for i, name := range names {
		dir := "docs://K/" + name
		made := false
		r.srv.Server = mkdirs{server, func() {
			if !made { // the other one is faster, after this one looked
				made = true
				require.NoError(t, second(other.Mkdir(bg, dir)))
				require.NoError(t, second(r.with(other).save(dir+"/a.txt", known, "none")))
			}
		}}
		require.NoError(t, second(r.view.Mkdir(bg, dir)))
		require.True(t, made)
		require.Len(t, r.stored("K"), i+1)
		require.Equal(t, known, string(r.read(dir+"/a.txt", 100)))
	}
	require.ElementsMatch(t, names, namesIn(t, r.view, "docs://K"))
	// Made again where it is: as in any folder, and still one.
	require.NoError(t, second(r.view.Mkdir(bg, "docs://K/bir")))
	require.Len(t, r.stored("K"), len(names))
}

// And when both look after both were made, one of them stays, not none.
func TestNames_OneFolderAtTheSameMoment(t *testing.T) {
	r := newRig(t)
	r.namesFolder("K")
	other := r.another("linux", "K")
	for _, name := range []string{"bir", "iki", "üç"} {
		var made sync.WaitGroup
		made.Add(2)
		var wg sync.WaitGroup
		var errs [2]error
		for i, v := range []*View{r.view, other} {
			v.srv = r.srv.Server
			f := v.folders["docs://K"].names.(*sealedNames)
			f.srv = afterMkdir{r.srv.Server, sync.OnceFunc(func() { made.Done(); made.Wait() })}
			wg.Go(func() { _, errs[i] = v.Mkdir(bg, "docs://K/"+name) })
		}
		wg.Wait()
		require.NoError(t, errors.Join(errs[:]...))
	}
	require.Len(t, r.stored("K"), 3)
	require.Equal(t, []string{"bir", "iki", "üç"}, namesIn(t, r.another("linux", "K"), "docs://K"))
}

type afterMkdir struct {
	Server
	after func()
}

func (m afterMkdir) Mkdir(ctx context.Context, remote string) ([]byte, error) {
	raw, err := m.Server.Mkdir(ctx, remote)
	m.after()
	return raw, err
}

type mkdirs struct {
	Server
	before func()
}

func (m mkdirs) Mkdir(ctx context.Context, remote string) ([]byte, error) {
	m.before()
	return m.Server.Mkdir(ctx, remote)
}

// A move to a long name that stopped half-way: before the item moved there is a
// sidecar too many, and it is done again; without the sidecar the item is found
// by whoever knows its name, and gets it back when it is saved.
func TestNames_LongMoveStoppedHalfWay(t *testing.T) {
	r := newRig(t)
	r.namesFolder("K")
	long := strings.Repeat("uzun", 50) + ".txt"
	_, err := r.save("docs://K/a.txt", known, "none")
	require.NoError(t, err)
	stop := errors.New("the line is cut")
	good := r.srv.Server
	r.srv.Server = noMoves{good, stop}
	_, err = r.view.MoveIf(bg, "docs://K/a.txt", "docs://K/"+long, "")
	require.ErrorIs(t, err, stop)
	require.Len(t, r.stored("K"), 2, "the file and a sidecar")
	require.Equal(t, []string{"a.txt"}, namesIn(t, r.view, "docs://K"))
	r.srv.Server = good
	_, err = r.view.MoveIf(bg, "docs://K/a.txt", "docs://K/"+long, "")
	require.NoError(t, err)
	require.Equal(t, []string{long}, namesIn(t, r.view, "docs://K"))
	require.Len(t, r.stored("K"), 2)

	side := ""
	for _, name := range r.stored("K") {
		if strings.HasSuffix(name, e2edecrypt.SidecarSuffix) {
			side = name
		}
	}
	require.NotEmpty(t, side)
	content := r.onDisk("K/" + side)
	for _, broken := range [][]byte{nil, []byte("not the name it is the hash of")} {
		require.NoError(t, os.Remove(r.disk("K/"+side)))
		if broken != nil {
			r.put("K/"+side, broken)
		}
		fresh := r.with(r.another("linux", "K"))
		list := namesIn(t, fresh.view, "docs://K")
		require.Len(t, list, 1)
		require.Equal(t, strings.TrimSuffix(side, ".name"), list[0], "nobody can say its name")
		ver := fresh.version("docs://K/" + long)
		require.Equal(t, known, string(fresh.read("docs://K/"+long, 9)))
		_, err = fresh.save("docs://K/"+long, known, ver.Expect())
		require.NoError(t, err)
		require.Equal(t, content, r.onDisk("K/"+side))
		require.Equal(t, []string{long}, namesIn(t, fresh.view, "docs://K"))
	}
}

type noMoves struct {
	Server
	err error
}

func (n noMoves) MoveIf(context.Context, string, string, string) (*cliclient.Transfer, error) {
	return nil, n.err
}

func TestNames_MoveSealsForTheNewFolder(t *testing.T) {
	r := newRig(t)
	k := r.namesFolder("K")
	do := func(_ any, err error) { t.Helper(); require.NoError(t, err) }
	do(r.view.Mkdir(bg, "docs://K/a"))
	do(r.view.Mkdir(bg, "docs://K/a/iç"))
	do(r.view.Mkdir(bg, "docs://K/b"))
	do(r.save("docs://K/a/iç/x.txt", known, "none"))
	do(r.save("docs://K/a/y.txt", "y", "none"))
	do(r.save("docs://K/b/y.txt", "taken", "none"))

	at := func(p string) cliclient.RemotePath {
		rp, err := cliclient.ParseRemotePath(p)
		require.NoError(t, err)
		root, _ := cliclient.ParseRemotePath("docs://K")
		out, err := r.view.folders["docs://K"].names.stored(bg, root, rp)
		require.NoError(t, err)
		return out
	}
	was := at("docs://K/a/iç")
	inside := at("docs://K/a/iç/x.txt").Base()
	tr, err := r.view.MoveIf(bg, "docs://K/a/iç", "docs://K/b", "") // into it
	require.NoError(t, err)
	require.True(t, tr.Into)
	require.Equal(t, "docs://K/b/iç", tr.To.String())
	now := at("docs://K/b/iç")
	require.NotEqual(t, was.Base(), now.Base())
	require.Equal(t, e2edecrypt.DirIDOf(was.Base()), e2edecrypt.DirIDOf(now.Base()), "a folder keeps its id")
	require.Equal(t, inside, at("docs://K/b/iç/x.txt").Base(), "so nothing in it is renamed")
	plain, state := k.Names.DecryptStoredName(now.Base(), e2edecrypt.DirIDOf(at("docs://K/b").Base()), nil)
	require.Equal(t, e2edecrypt.NameDecrypted, state)
	require.Equal(t, "iç", plain)

	// What is taken is refused, also when the server would see two names.
	do(r.view.Mkdir(bg, "docs://K/b/klasör"))
	for _, c := range [][2]string{{"a/y.txt", "b"}, {"b/iç", "b/y.txt"}, {"b/klasör", "a/y.txt"}} {
		_, err = r.view.MoveIf(bg, "docs://K/"+c[0], "docs://K/"+c[1], "")
		require.ErrorIs(t, err, cliclient.ErrTargetExists, "%v", c)
		_, err = r.view.Copy(bg, "docs://K/"+c[0], "docs://K/"+c[1])
		require.ErrorIs(t, err, cliclient.ErrTargetExists, "%v", c)
	}
	_, err = r.save("docs://K/b/klasör", known, "none")
	require.ErrorIs(t, err, cliclient.ErrTargetExists, "a folder has this name")
	_, err = r.view.Mkdir(bg, "docs://K/b/y.txt")
	require.ErrorIs(t, err, cliclient.ErrTargetExists, "a file has")

	// A document saved by the way of another file comes back to its own name.
	doc := at("docs://K/a/y.txt")
	ver := r.version("docs://K/a/y.txt")
	tr, err = r.view.MoveIf(bg, "docs://K/a/y.txt", "docs://K/a/~yedek.tmp", ver.Expect())
	require.NoError(t, err)
	require.NotNil(t, tr.Version)
	do(r.save("docs://K/a/yeni.tmp", "y2", "none"))
	do(r.view.MoveIf(bg, "docs://K/a/yeni.tmp", "docs://K/a/y.txt", ""))
	require.Equal(t, doc, at("docs://K/a/y.txt"))

	// The encrypted folder itself moves, and what was known goes with it.
	do(r.view.MoveIf(bg, "docs://K", "docs://Yeni", ""))
	require.Equal(t, known, string(r.read("docs://Yeni/b/iç/x.txt", 9)))
	do(r.save("docs://Yeni/b/iç/z.txt", known, "none"))
}

// Another computer renamed a folder: a path through its old name is not there,
// one through the new name is, without waiting for what is remembered to age.
func TestNames_RenamedElsewhere(t *testing.T) {
	r := newRig(t)
	r.namesFolder("K")
	other := r.with(r.another("linux", "K"))
	for _, step := range []error{
		second(r.view.Mkdir(bg, "docs://K/eski")),
		second(r.save("docs://K/eski/a.txt", known, "none")),
	} {
		require.NoError(t, step)
	}
	require.Equal(t, known, string(other.read("docs://K/eski/a.txt", 9)))
	require.NoError(t, second(r.view.MoveIf(bg, "docs://K/eski", "docs://K/yeni", "")))
	_, err := other.view.Version(bg, "docs://K/eski/a.txt")
	is404(t, err)
	_, err = other.view.List(bg, "docs://K/eski")
	is404(t, err)
	require.Equal(t, known, string(other.read("docs://K/yeni/a.txt", 9)))
	_, err = other.save("docs://K/eski/b.txt", known, "none")
	is404(t, err)
	// Another folder has the name by now: the listing is of that one, at once.
	require.Len(t, namesIn(t, other.view, "docs://K/yeni"), 1)
	require.NoError(t, second(r.view.Remove(bg, "docs://K/yeni")))
	require.NoError(t, second(r.view.Mkdir(bg, "docs://K/yeni")))
	require.Empty(t, namesIn(t, other.view, "docs://K/yeni"))
}

func second[T any](_ T, err error) error { return err }

// Names the three systems see differently.
func TestNames_OnThreeSystems(t *testing.T) {
	r := newRig(t)
	r.namesFolder("K")
	linux := r.with(r.another("linux", "K"))
	real := []string{"Plan.docx", "plan.docx", "a:b?.txt", "a_b_.txt", "aux.txt", "son.", "Şöğüt.docx"}
	for _, name := range real {
		require.NoError(t, second(linux.save("docs://K/"+name, "içi "+name, "none")))
	}
	slices.Sort(real)
	require.Equal(t, real, namesIn(t, linux.view, "docs://K"), "Linux holds them all")

	win := r.with(r.another("windows", "K"))
	list := namesIn(t, win.view, "docs://K")
	require.Len(t, list, len(real))
	seen := map[string]bool{}
	for _, name := range list {
		require.Empty(t, localname.Problem(name, "windows"), name)
		require.False(t, seen[strings.ToLower(name)], name)
		seen[strings.ToLower(name)] = true
	}
	require.Contains(t, list, "a_b_.txt", "who can have its own name has it")
	require.Contains(t, list, "a_b_ (2).txt")
	require.Contains(t, list, "_aux.txt")
	require.Contains(t, list, "son_")
	mac := r.with(r.another("darwin", "K"))
	require.Contains(t, namesIn(t, mac.view, "docs://K"), "a:b?.txt")
	require.Len(t, namesIn(t, mac.view, "docs://K"), len(real))

	require.Equal(t, "içi a:b?.txt", string(win.read("docs://K/a_b_ (2).txt", 99)))
	require.Equal(t, "içi a_b_.txt", string(win.read("docs://K/A_B_.TXT", 99)))
	st, err := win.view.StatPath(bg, "docs://K/A_B_.TXT")
	require.NoError(t, err)
	require.Equal(t, "a_b_.txt", st.Name)
	_, err = linux.view.Version(bg, "docs://K/A_B_.TXT")
	is404(t, err)

	// macOS asks for a name taken apart; it is one file, there and elsewhere.
	apart := norm.NFD.String("docs://K/Şöğüt.docx")
	require.NotEqual(t, "docs://K/Şöğüt.docx", apart)
	ver := mac.version(apart)
	require.NoError(t, second(mac.save(apart, "Mac", ver.Expect())))
	st, err = mac.view.StatPath(bg, apart)
	require.NoError(t, err)
	require.EqualValues(t, 3, st.Size)
	require.Equal(t, "Mac", string(win.read("docs://K/Şöğüt.docx", 99)))
	require.Len(t, r.stored("K"), len(real))

	// A note says the real name, and is read as what it is called here.
	for real, here := range map[string]string{"a:b?.txt": "a_b_ (2).txt", "a_b_.txt": "a_b_.txt"} {
		root, inner, ok := win.view.Inside(bg, "docs://K/"+here)
		require.True(t, ok)
		require.Equal(t, []string{"docs://K", real}, []string{root, inner})
		at, ok := win.view.Outside(bg, "docs://K", real)
		require.True(t, ok)
		require.Equal(t, "docs://K/"+here, at)
	}
	for _, bad := range []string{"", ".", "..", "/a", "a/../b", "a//b"} {
		_, ok := win.view.Outside(bg, "docs://K", bad)
		require.False(t, ok, bad)
	}

	// A save on Windows goes to the file it was opened from, whatever it is
	// called there, and a move to another folder takes its own name along.
	require.NoError(t, second(win.save("docs://K/a_b_ (2).txt", "Windows", win.version("docs://K/a_b_ (2).txt").Expect())))
	require.Equal(t, "Windows", string(linux.read("docs://K/a:b?.txt", 99)))
	require.NoError(t, second(win.view.Mkdir(bg, "docs://K/Alt")))
	require.NoError(t, second(win.view.MoveIf(bg, "docs://K/a_b_ (2).txt", "docs://K/Alt/a_b_ (2).txt", "")))
	require.Equal(t, []string{"a:b?.txt"}, namesIn(t, linux.view, "docs://K/Alt"))
	require.Equal(t, []string{"a_b_.txt"}, namesIn(t, win.view, "docs://K/Alt"))
	// Another capital is a rename where the two are one name.
	require.NoError(t, second(win.view.MoveIf(bg, "docs://K/Alt", "docs://K/ALT", "")))
	require.Contains(t, namesIn(t, linux.view, "docs://K"), "ALT")

	// One keeps the name it has here when its twin comes or goes.
	twin := func(content string) string {
		for _, name := range namesIn(t, win.view, "docs://K") {
			if strings.HasPrefix(strings.ToLower(name), "plan") && string(win.read("docs://K/"+name, 99)) == content {
				return name
			}
		}
		return ""
	}
	other, stays := "Plan.docx", "plan.docx"
	if !strings.Contains(twin("içi "+stays), "(2)") { // which is first is chance
		other, stays = stays, other
	}
	before := twin("içi " + stays)
	require.Contains(t, before, "(2)")
	require.NoError(t, second(linux.view.Remove(bg, "docs://K/"+other)))
	require.Equal(t, before, twin("içi "+stays))
}

// Who can have its own name has it, whatever order they are listed in; and a
// name taken apart is the same one on Linux too.
func TestNames_OwnNameFirst(t *testing.T) {
	made, err := e2edecrypt.CreateFolder("a good password", e2edecrypt.CreateOptions{EncryptNames: true})
	require.NoError(t, err)
	key := made.Keys.Names
	at, err := cliclient.ParseRemotePath("docs://K")
	require.NoError(t, err)
	var files []cliclient.ListEntry
	want := map[string]string{}
	for i := range 12 {
		c := string(rune('a' + i))
		for _, name := range []string{c + ":ş.txt", c + "_ş.txt"} {
			enc, err := key.EncryptName(name, key.RootID, nil)
			require.NoError(t, err)
			files = append(files, cliclient.ListEntry{Basename: enc.Stored, Type: "file"})
			want[enc.Stored] = c + "_ş.txt"
			if strings.Contains(name, ":") {
				want[enc.Stored] = c + "_ş (2).txt"
			}
		}
	}
	d, err := newSealedNames(nil, key, "windows", "").read(bg, spot{at, key.RootID}, files, true)
	require.NoError(t, err)
	got := map[string]string{}
	for _, r := range d.rows {
		got[r.stored] = r.shown
	}
	require.Equal(t, want, got)
	linux := newSealedNames(nil, key, "linux", "")
	require.True(t, linux.same("ş", norm.NFD.String("ş")))
	require.False(t, linux.same("ş", "Ş"))
}

// A long folder without its sidecar opens for whoever knows its name.
func TestNames_LongFolderWithoutItsSidecar(t *testing.T) {
	r := newRig(t)
	r.namesFolder("K")
	long := strings.TrimSpace(strings.Repeat("uzun klasör ", 12))
	require.NoError(t, second(r.view.Mkdir(bg, "docs://K/"+long)))
	require.NoError(t, second(r.save("docs://K/"+long+"/a.txt", known, "none")))
	for _, name := range r.stored("K") {
		if strings.HasSuffix(name, e2edecrypt.SidecarSuffix) {
			require.NoError(t, os.Remove(r.disk("K/"+name)))
		}
	}
	require.Len(t, r.stored("K"), 1)
	fresh := r.with(r.another("linux", "K"))
	require.Equal(t, known, string(fresh.read("docs://K/"+long+"/a.txt", 99)))
	require.NoError(t, second(fresh.view.MoveIf(bg, "docs://K/"+long, "docs://K/kısa", "")))
	require.Equal(t, []string{"kısa"}, namesIn(t, r.another("linux", "K"), "docs://K"))
}

func TestNames_WhatCannotBeAName(t *testing.T) {
	r := newRig(t)
	k := r.namesFolder("K")
	var ae *cliclient.APIError
	_, err := r.save("docs://K/"+strings.Repeat("ş", 128), known, "")
	require.ErrorAs(t, err, &ae)
	require.Equal(t, "name_too_long", ae.Code)
	_, err = r.view.Mkdir(bg, "docs://K/a\tb")
	require.ErrorAs(t, err, &ae)
	require.Equal(t, 400, ae.Status)
	// The key file's name, sealed by somebody who has the key, is not one: it
	// can be opened, under another name.
	enc, err := k.Names.EncryptName(e2edecrypt.MarkerName, k.Names.RootID, nil)
	require.NoError(t, err)
	r.put("K/"+enc.Stored, r.seal(k, []byte(known)))
	list := namesIn(t, r.view, "docs://K")
	require.Len(t, list, 1)
	require.False(t, isKeyFile(list[0]))
	require.Equal(t, known, string(r.read("docs://K/"+list[0], 99)))
	// Folder-shaped, and not of this folder: listed as it is stored.
	alien := strings.Repeat("A", 40) + "." + strings.Repeat("A", 22)
	require.NoError(t, os.Mkdir(r.disk("K/"+alien), 0o755))
	require.Contains(t, namesIn(t, r.another("linux", "K"), "docs://K"), alien)
	// The network is not an answer: no name changes because it is slow.
	long := strings.Repeat("uzun", 50)
	require.NoError(t, second(r.save("docs://K/"+long, known, "none")))
	v := New(&between{Server: noReads{r.srv.Server}}, Config{TempDir: r.tmp})
	t.Cleanup(v.Close)
	r.unlock(v, "K")
	_, err = v.List(bg, "docs://K")
	require.ErrorIs(t, err, errSlow)
}

var errSlow = errors.New("timeout")

type noReads struct{ Server }

func (n noReads) ReadRangeOf(ctx context.Context, remote string, off, length int64, of cliclient.FileVersion) ([]byte, error) {
	if strings.HasSuffix(remote, e2edecrypt.SidecarSuffix) {
		return nil, errSlow
	}
	return n.Server.ReadRangeOf(ctx, remote, off, length, of)
}
