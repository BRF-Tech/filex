package mountsmb

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
	"github.com/brf-tech/filex/backend/internal/mountvia"
	"github.com/brf-tech/filex/backend/internal/osmount"
	"github.com/brf-tech/filex/backend/internal/smbserve/smbtest"
)

// disk is a drive with the client of the tests.
type disk struct{ smbtest.Disk }

func (d disk) Open(name string, edit bool) (mounttest.File, error) {
	return asFile(d.Disk.Open(name, edit))
}
func (d disk) Create(name string) (mounttest.File, error) { return asFile(d.Disk.Create(name)) }

func asFile(f *smbtest.File, err error) (mounttest.File, error) {
	if err != nil {
		return nil, err
	}
	return f, nil
}

func addr(s *served) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(s.srv.Port())) }

func start(t *testing.T, fs *mountfs.FS, label string) *served {
	t.Helper()
	s, err := serve(fs, label)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stop)
	return s
}

func diskOf(t *testing.T, s *served) disk {
	return disk{smbtest.Disk{T: t, Addr: addr(s), Share: s.share.Name(), Username: s.username, Password: s.password}}
}

// The drive does what every drive of filex does.
func TestScenarios(t *testing.T) {
	mounttest.Run(t, mounttest.Face{
		Attach: func(t *testing.T, r *mounttest.Rig, change func(*mountfs.Config)) mounttest.Disk {
			return diskOf(t, start(t, r.FS(change), "docs"))
		},
		CloseSays: true,
	}, nil)
}

// Files of more than one block, and of more than Windows' WebDAV client opens.
func TestLargeFilesAreTheSameThere(t *testing.T) {
	sizes := []int64{51_000_000}
	if os.Getenv("FILEX_SMB_1G") == "1" {
		sizes = append(sizes, 1<<30)
	}
	r := mounttest.NewRig(t, false)
	for _, size := range sizes {
		name := "large " + strconv.FormatInt(size, 10)
		f, err := diskOf(t, start(t, r.FS(nil), "docs")).Disk.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		sent, got := sha256.New(), sha256.New()
		if _, err := io.CopyBuffer(io.NewOffsetWriter(f, 0), io.TeeReader(io.LimitReader(rand.New(rand.NewSource(size)), size), sent), make([]byte, 1<<20)); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		// Another computer, so that nothing of this one's memory is read
		back, err := diskOf(t, start(t, r.FS(nil), "other")).Disk.Open(name, false)
		if err != nil {
			t.Fatal(err)
		}
		n, err := io.CopyBuffer(got, io.NewSectionReader(back, 0, 1<<62), make([]byte, 1<<20))
		if err != nil || n != size {
			t.Fatalf("%d of %d bytes, %v", n, size, err)
		}
		_ = back.Close()
		if string(sent.Sum(nil)) != string(got.Sum(nil)) {
			t.Errorf("%d bytes are others afterwards", size)
		}
	}
}

// The system's own files stay here, and the drive can be tried out through them.
func TestTheSystemsOwnFilesStayHere(t *testing.T) {
	r := mounttest.NewRig(t, false)
	s := start(t, r.FS(nil), "docs")
	d := diskOf(t, s)
	for _, name := range []string{".DS_Store", "Thumbs.db", "._a.docx", ".filex-trial-1"} {
		if err := d.Write(name, []byte("mine")); err != nil {
			t.Fatal(err)
		}
		if b, _ := s.drive.fs.Litter().Read(name); string(b) != "mine" {
			t.Errorf("%s is not in the store: %q", name, b)
		}
		if b, err := d.Read(name); err != nil || string(b) != "mine" {
			t.Errorf("%s: %q %v", name, b, err)
		}
	}
	if err := d.Rename("._a.docx", "._b.docx"); err != nil {
		t.Error(err)
	}
	if err := d.Remove("Thumbs.db"); err != nil {
		t.Error(err)
	}
	list, err := s.drive.ReadDir("")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, i := range list {
		names = append(names, i.Name)
	}
	sort.Strings(names)
	if got := strings.Join(names, ","); got != ".DS_Store,._b.docx,.filex-trial-1" {
		t.Errorf("listed: %s", got)
	}
	if n := r.Names(); len(n) != 0 {
		t.Errorf("on the server: %v", n)
	}
	// One that is there already is an ordinary file
	r.Save("desktop.ini", "theirs")
	if err := d.Write("desktop.ini", []byte("changed")); err != nil {
		t.Error(err)
	}
	r.Arrives("desktop.ini", "changed")
}

// system stands in for Windows or macOS.
type system struct {
	asked    osmount.SMB
	fail     error
	detached bool
	order    []string
}

func (y *system) mount(_ context.Context, s osmount.SMB) (*osmount.Mounted, error) {
	y.asked = s
	if y.fail != nil {
		return nil, y.fail
	}
	return &osmount.Mounted{Where: "Z:", Path: `Z:\`, Attached: func() bool { return !y.detached }, Unmount: func() error {
		nc, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port)))
		if err != nil {
			y.order = append(y.order, "the server had gone already")
		} else {
			_ = nc.Close()
		}
		return nil
	}}, nil
}

func TestTheServerEndsWithItsLastDrive(t *testing.T) {
	r := mounttest.NewRig(t, false)
	one, two := &system{}, &system{}
	a, err := attach(t.Context(), mountvia.Request{FS: r.FS(nil), Label: "Docs"}, one.mount)
	if err != nil {
		t.Fatal(err)
	}
	b, err := attach(t.Context(), mountvia.Request{FS: r.FS(nil), Label: "docs"}, two.mount)
	if err != nil {
		t.Fatal(err)
	}
	if one.asked.Port != two.asked.Port || one.asked.Username != two.asked.Username || one.asked.Share == two.asked.Share {
		t.Errorf("one server with two shares is wanted: %d %q, %d %q", one.asked.Port, one.asked.Share, two.asked.Port, two.asked.Share)
	}
	port := one.asked.Port
	if err := a.Unmount(); err != nil {
		t.Error(err)
	}
	a.Wait()
	if err := b.Unmount(); err != nil {
		t.Error(err)
	}
	if err := b.Unmount(); err != nil {
		t.Errorf("twice: %v", err)
	}
	if len(one.order)+len(two.order) != 0 {
		t.Errorf("before the drive was detached %v %v", one.order, two.order)
	}
	if _, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
		t.Error("the server is still there")
	}
	// The next one is what the system may still know: the port, and the login
	was := one.asked
	c, err := attach(t.Context(), mountvia.Request{FS: r.FS(nil), Label: "Docs"}, one.mount)
	if err != nil {
		t.Fatal(err)
	}
	if one.asked.Port != port || one.asked.Password != was.Password || one.asked.Username != was.Username {
		t.Errorf("port %d, had %d; or it is another login", one.asked.Port, port)
	}
	_ = c.Unmount()
}

func TestARefusalLeavesNothingBehind(t *testing.T) {
	r := mounttest.NewRig(t, false)
	y := &system{fail: errors.New("error 3227320331")}
	if _, err := attach(t.Context(), mountvia.Request{FS: r.FS(nil), Label: "docs"}, y.mount); !errors.Is(err, y.fail) {
		t.Errorf("err = %v", err)
	}
	if process.srv != nil || process.drives != 0 {
		t.Error("the server is still there")
	}
}

func TestADriveDetachedElsewhereEnds(t *testing.T) {
	r := mounttest.NewRig(t, false)
	y := &system{detached: true}
	m, err := attach(t.Context(), mountvia.Request{FS: r.FS(nil), Label: "docs"}, y.mount)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { m.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(4 * lookEvery):
		t.Fatal("it is not noticed")
	}
	if err := m.Unmount(); err != nil {
		t.Error(err)
	}
}

// ⚠ macOS waits 120 seconds for an answer, and then says that the copy failed.
func TestALongUploadDoesNotHoldTheClient(t *testing.T) {
	r := mounttest.NewRig(t, false)
	s := start(t, r.FS(nil), "docs")
	s.drive.patience = 100 * time.Millisecond
	let := make(chan struct{})
	r.Hook(func(w http.ResponseWriter, req *http.Request) bool {
		if req.Method == http.MethodPost || req.Method == http.MethodPut {
			<-let
		}
		return false
	})
	if err := diskOf(t, s).Write("long.bin", []byte("all of it")); err != nil {
		t.Errorf("err = %v", err)
	}
	if n := r.Names(); len(n) != 0 {
		t.Errorf("there already: %v", n)
	}
	stopped := make(chan struct{})
	go func() { s.stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Error("the drive ended before the upload")
	case <-time.After(200 * time.Millisecond):
	}
	close(let)
	<-stopped
	if got := r.OnServer("long.bin"); got != "all of it" {
		t.Errorf("on the server: %q", got)
	}
}

// One that is refused in time is an error in the program, as on any drive.
func TestARefusedSaveIsAnError(t *testing.T) {
	r := mounttest.NewRig(t, false)
	s := start(t, r.FS(nil), "docs")
	r.Hook(func(w http.ResponseWriter, req *http.Request) bool {
		if req.Method != http.MethodPost && req.Method != http.MethodPut {
			return false
		}
		http.Error(w, `{"error":"no"}`, http.StatusForbidden)
		return true
	})
	if err := diskOf(t, s).Write("refused.txt", []byte("x")); err == nil {
		t.Error("nobody is told")
	}
}

// LibreOffice empties the document, flushes it and writes it then.
func TestAnEmptiedFileIsNotAVersion(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("a.odt", "before")
	s := start(t, r.FS(nil), "docs")
	f, err := diskOf(t, s).Disk.Open("a.odt", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Truncate(0), f.Flush()); err != nil {
		t.Fatal(err)
	}
	if got := r.OnServer("a.odt"); got != "before" {
		t.Errorf("after the flush: %q", got)
	}
	if _, err := f.WriteAt([]byte("after"), 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Flush(), f.Close()); err != nil {
		t.Fatal(err)
	}
	r.Arrives("a.odt", "after")
	for _, v := range r.History("a.odt") {
		if v == "" {
			t.Errorf("the empty one is in the history: %q", r.History("a.odt"))
		}
	}
}

func TestShareNames(t *testing.T) {
	for label, want := range map[string]string{
		"Müşteri dosyaları": "Müşteri dosyaları", "docs://a/b": "docs___a_b", "": "filex", "..": "filex", "IPC$": "IPC_",
		`a\b"c`: "a_b_c", strings.Repeat("ğ", 100): strings.Repeat("ğ", 60),
	} {
		if got := shareName(label); got != want {
			t.Errorf("%q: %q, want %q", label, got, want)
		}
	}
}

// What somebody else does on the server is said to the system: a file manager
// with the folder open shows it by itself.
func TestTheSystemHearsWhatSomebodyElseDid(t *testing.T) {
	r := mounttest.NewRig(t, false)
	r.Save("plan.txt", "first")
	fs := r.FS(func(c *mountfs.Config) { c.AttrTTL = time.Hour })
	s := start(t, fs, "docs")
	d := diskOf(t, s)
	r.Follow(fs)
	sees := func(want string) {
		t.Helper()
		list, err := s.drive.ReadDir("")
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, i := range list {
			got += i.Name + ":" + strconv.FormatInt(i.Size, 10) + " "
		}
		if got != want {
			t.Errorf("the folder is %q, want %q", got, want)
		}
	}
	sees("plan.txt:5 ")
	client := func() func() bool {
		return smbtest.Login(t, d.Addr, d.Share, d.Username, d.Password).Watch("")
	}
	for _, c := range []struct {
		what string
		do   func()
		want string
	}{
		{"a new file", func() { r.Save("b.txt", "new") }, "b.txt:3 plan.txt:5 "},
		{"a save", func() { r.Save("plan.txt", "a second") }, "b.txt:3 plan.txt:8 "},
		{"a delete", func() {
			if _, err := r.Program().Remove(context.Background(), "docs://b.txt"); err != nil {
				t.Fatal(err)
			}
		}, "plan.txt:8 "},
	} {
		told := client()
		c.do()
		if !told() {
			t.Errorf("%s: the system is not told to look again", c.what)
		}
		sees(c.want)
	}
}

// In an encrypted folder with hidden names a name has one form. The program that
// gave the other one finds its file in the listing as it called it: Windows asks
// for no name the listing does not have.
func TestANameIsListedAsItWasGiven(t *testing.T) {
	apart, one := norm.NFD.String("Şöğüt.docx"), "Şöğüt.docx"
	list := func(names ...string) (out []*cliclient.Stat) {
		for _, n := range names {
			out = append(out, &cliclient.Stat{Name: n})
		}
		return out
	}
	var s spelled
	s.given("/a/" + apart)
	s.given("/a/plan.txt")
	for _, c := range []struct {
		dir, name string
		there     []string
		want      string
	}{
		{"/a", one, []string{one}, apart},
		{"/a", one, []string{one, apart}, one}, // two files
		{"/a", apart, []string{one, apart}, apart},
		{"/b", one, []string{one}, one},
		{"/a", "plan.txt", []string{"plan.txt"}, "plan.txt"},
	} {
		if got := s.as(c.dir, c.name, list(c.there...)); got != c.want {
			t.Errorf("%s in %s with %q: %q, want %q", c.name, c.dir, c.there, got, c.want)
		}
	}
}
