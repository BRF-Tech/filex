//go:build linux

package osmount

import (
	"strings"
	"testing"
)

func TestWhyNoFUSE(t *testing.T) {
	ubuntu := "NAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n"
	ok := fuseFacts{helper: true, device: true, apparmor: true, release: ubuntu, home: "/home/ayse"}
	no := func(change func(*fuseFacts)) fuseFacts { f := ok; change(&f); return f }
	for name, c := range map[string]struct {
		f    fuseFacts
		dir  string
		want string
	}{
		"nothing to say":      {ok, "/home/ayse/filex-drives/docs", ""},
		"ubuntu":              {no(func(f *fuseFacts) { f.helper = false }), "/x", "sudo apt install fuse3"},
		"fedora":              {fuseFacts{release: "ID=fedora"}, "/x", "sudo dnf install fuse3"},
		"rocky":               {fuseFacts{release: `ID_LIKE="rhel centos fedora"`}, "/x", "sudo dnf install fuse3"},
		"tumbleweed":          {fuseFacts{release: `ID_LIKE="opensuse suse"`}, "/x", "sudo zypper install fuse3"},
		"arch":                {fuseFacts{release: "ID=arch"}, "/x", "sudo pacman -S fuse3"},
		"something else":      {fuseFacts{}, "/x", "called fuse3"},
		"a container":         {no(func(f *fuseFacts) { f.device = false }), "/x", "--device /dev/fuse"},
		"refused by AppArmor": {ok, "/srv/docs", "AppArmor"},
		"no AppArmor":         {no(func(f *fuseFacts) { f.apparmor = false }), "/srv/docs", ""},
	} {
		got := c.f.why(c.dir)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q in it", name, got, c.want)
		}
	}
}

func TestGVFSPath(t *testing.T) {
	if got := gvfsPath("http://localhost:4711/abc/"); !strings.HasSuffix(got, "/gvfs/dav:host=localhost,port=4711,ssl=false,prefix=%2Fabc") {
		t.Error(got)
	}
}
