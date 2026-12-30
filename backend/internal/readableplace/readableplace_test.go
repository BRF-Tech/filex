package readableplace

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const linuxMounts = `22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw
40 22 0:35 / /home/ada/filex rw,nosuid,nodev - fuse.filex filex rw,user_id=1000
41 22 0:36 / /home/ada/my\040drive rw - fuse.filex filex rw
42 22 0:37 / /run/user/1000/gvfs rw - fuse.gvfsd-fuse gvfsd-fuse rw
43 22 0:38 / /home/ada/work/kasa rw - fuse http://127.0.0.1:41234/9f3c/ rw
44 22 0:39 / /mnt/cloud rw - fuse https://cloud.example.org/dav/ rw
45 22 0:40 / /mnt/nas rw - cifs //nas/share rw
46 22 0:41 / /mnt/share rw - cifs //localhost/docs rw
47 22 0:42 / /run/user/1000/kio-fuse-ab rw - fuse.kio-fuse kio-fuse rw
48 22 0:43 / /mnt/pool rw - fuse.mergerfs a:b rw`

var macMounts = []attached{
	{"/", "apfs", "/dev/disk3s1s1"},
	{"/System/Volumes/Data", "apfs", "/dev/disk3s5"},
	{"/Users/ada/filex-vaults/Kasa", "webdav", "http://localhost:52011/5c1e/"},
	{"/Users/ada/filex-drives/docs", "smbfs", "//filex@localhost:52012/docs"},
	{"/Volumes/Media", "smbfs", "//ada@nas._smb._tcp.local/Media"},
}

func TestJudge(t *testing.T) {
	linux := parseMountinfo(linuxMounts)
	for _, c := range []struct {
		dir    string
		list   []attached
		want   Kind
		inside string
	}{
		{dir: "/home/ada/filex", list: linux, want: Drive},
		{dir: "/home/ada/filex/docs/A", list: linux, want: Drive},
		{dir: "/home/ada/my drive/docs", list: linux, want: Drive},
		{dir: "/home/ada/filex2", list: linux},
		{dir: "/home/ada/Documents", list: linux},
		{dir: "/home/ada", list: linux, want: Drive, inside: "/home/ada/filex"},
		{dir: "/home/ada/work", list: linux, want: Served, inside: "/home/ada/work/kasa"},
		{dir: "/home/ada/work/kasa/x", list: linux, want: Served},
		{dir: "/run/user/1000/gvfs/dav:host=127.0.0.1,port=41234,ssl=false,prefix=%2F9f3c/a", list: linux, want: Served},
		{dir: "/run/user/1000/gvfs/dav:host=cloud.example.org,ssl=true/a", list: linux},
		{dir: "/run/user/1000/kio-fuse-ab/webdav/u@localhost:41234/9f3c", list: linux, want: Served},
		{dir: "/mnt/cloud", list: linux},
		{dir: "/mnt/nas/x", list: linux},
		{dir: "/mnt/pool/x", list: linux},
		{dir: "/mnt/share", list: linux, want: Served},
		{dir: "/x", list: nil, want: Unknown},
		{dir: "/users/ada/filex-vaults/kasa/x", list: macMounts, want: Served},
		{dir: "/Users/ada/filex-drives/docs", list: macMounts, want: Served},
		{dir: "/Users/ada/Documents", list: macMounts},
		{dir: "/Volumes/Media/x", list: macMounts},
	} {
		got := judge(c.dir, c.dir, c.list, true, len(c.list) == len(macMounts))
		if c.want == 0 {
			if len(got) != 0 {
				t.Errorf("%s: %+v", c.dir, got)
			}
			continue
		}
		if len(got) == 0 || got[0].kind != c.want || got[0].inside != (c.inside != "") || got[0].inside && got[0].path != c.inside {
			t.Errorf("%s: %+v, want kind %d inside %q", c.dir, got, c.want, c.inside)
		}
	}
	// A single file is not held for what lies beside it.
	if got := judge("/home/ada", "/home/ada", linux, false, false); len(got) != 0 {
		t.Errorf("a file beside a drive: %+v", got)
	}
	// Where a WebDAV server of this computer can be asked what it is.
	for dir, want := range map[string]string{
		"/home/ada/work/kasa": "127.0.0.1:41234",
		"/run/user/1000/gvfs/dav:host=127.0.0.1,port=41234,ssl=false,prefix=%2F9f3c/a": "127.0.0.1:41234",
		"/run/user/1000/gvfs/dav:host=localhost,port=1,ssl=true/a":                     "",
		"/run/user/1000/kio-fuse-ab/webdav/u@localhost:41234/9f3c":                     "localhost:41234",
		"/mnt/share": "",
	} {
		if got := judge(dir, dir, linux, true, false); len(got) != 1 || got[0].web != want {
			t.Errorf("%s: %+v, want %q", dir, got, want)
		}
	}
}

// What is not known to be filex's a person can allow, once, for one folder.
func TestAPlaceIsAllowed(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads the list of mounts of Linux")
	}
	wasList, wasFilex, wasDrive := readMountinfo, isFilex, OnDrive
	t.Cleanup(func() { readMountinfo, isFilex, OnDrive = wasList, wasFilex, wasDrive })
	list := linuxMounts
	readMountinfo = func() ([]byte, error) { return []byte(list), nil }
	filexAt := ""
	isFilex = func(addr string) bool { return addr == filexAt }
	OnDrive = nil
	ask := func(dir string, allowed ...string) *Error {
		t.Helper()
		err := Check(dir, allowed...)
		if err == nil {
			return nil
		}
		var e *Error
		if !errors.As(err, &e) {
			t.Fatal(err)
		}
		return e
	}

	for _, dir := range []string{"/home/ada/work/kasa", "/home/ada/work", "/mnt/share"} {
		e := ask(dir)
		if e == nil || e.Certain() || e.Key == "" {
			t.Fatalf("%s: %#v", dir, e)
		}
		if ask(dir, e.Key) != nil {
			t.Errorf("%s: asked again", dir)
		}
		// Another folder, though it lies on the same drive.
		if ask("/mnt/share/below", e.Key) == nil {
			t.Errorf("%s: the word was taken for another folder", dir)
		}
	}
	// Another drive at the same folder.
	key := ask("/home/ada/work/kasa").Key
	list = strings.Replace(linuxMounts, "41234/9f3c", "50000/77aa", 1)
	if ask("/home/ada/work/kasa", key) == nil {
		t.Error("the word was taken for another drive")
	}
	list = linuxMounts
	// It says that it is filex, or a drive says that the folder is its own.
	filexAt = "127.0.0.1:41234"
	if e := ask("/home/ada/work/kasa", key); e == nil || !e.Certain() || e.Key != "" {
		t.Errorf("a vault that says what it is: %#v", e)
	}
	filexAt = ""
	OnDrive = func(p string) bool { return p == "/home/ada/work/kasa" }
	if e := ask("/home/ada/work/kasa", key); e == nil || !e.Certain() {
		t.Errorf("a drive that knows the folder: %#v", e)
	}
	// What lies in an allowed folder is asked about too.
	OnDrive = nil
	list = linuxMounts + "\n50 43 0:50 / /mnt/share/filex rw - fuse.filex filex rw"
	if e := ask("/mnt/share", ask("/mnt/share").Key); e == nil || !e.Certain() || !e.Inside {
		t.Errorf("a drive in an allowed folder: %#v", e)
	}
	if e := ask("/home/ada/filex"); e == nil || !e.Certain() {
		t.Errorf("a drive: %#v", e)
	}
}

func TestWindowsNames(t *testing.T) {
	for p, want := range map[string]Kind{
		`\\localhost@49152\DavWWWRoot\9f3c`:         Served,
		`\\?\UNC\127.0.0.1@49152\DavWWWRoot\9f3c\a`: Served,
		`\\localhost\docs\a`:                        Served,
		`\\localhost\C$\Users`:                      0,
		`\\wsl.localhost\Ubuntu\home`:               0,
		`\\nas\share`:                               0,
		`\\fm.example.com@SSL\DavWWWRoot\dav`:       0,
	} {
		if f, ok := uncKind(p); !ok || f.kind != want {
			t.Errorf("%s: %+v %v, want %d", p, f, ok, want)
		}
	}
	for p, want := range map[string]string{
		`\\localhost@49152\DavWWWRoot\9f3c`:   "localhost:49152",
		`\\localhost\DavWWWRoot\dav`:          "localhost:80",
		`\\localhost@SSL@8443\DavWWWRoot\dav`: "",
		`\\localhost\docs`:                    "",
	} {
		if f, _ := uncKind(p); f.web != want {
			t.Errorf("%s: %+v, want %q", p, f, want)
		}
	}
	for _, p := range []string{`C:\x`, `\\?\C:\x`} {
		if _, ok := uncKind(p); ok {
			t.Errorf("%s is no network path", p)
		}
	}
	if volumeKind("filex", "FUSE-filex") != Drive || volumeKind("filex", "exFAT") != 0 || volumeKind("Data", "NTFS") != 0 {
		t.Error("volumeKind")
	}
}

func TestAnOrdinaryFolder(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{dir, filepath.Join(dir, "not", "there", "yet")} {
		if err := Check(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if err := CheckFile(filepath.Join(dir, "a.txt")); err != nil {
		t.Error(err)
	}
	// A link is judged by where it leads.
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	want, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if got := existing(filepath.Join(link, "new")); got != filepath.Join(want, "new") {
		t.Errorf("existing: %s", got)
	}
}
