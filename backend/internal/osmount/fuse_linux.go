//go:build linux

package osmount

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// WhyNoFUSE says what somebody can do about a FUSE mount at dir that failed,
// "" when it cannot tell: the driver's own error ("exit status 1", "no such
// file") names neither the package that is missing nor the rule that refused.
func WhyNoFUSE(dir string) string {
	release, _ := os.ReadFile("/etc/os-release")
	home := ""
	if u, err := user.Current(); err == nil {
		home = u.HomeDir
	}
	return fuseFacts{
		helper:   inPath("fusermount3") || inPath("fusermount"),
		device:   exists("/dev/fuse"),
		apparmor: exists("/etc/apparmor.d/fusermount3"),
		release:  string(release),
		home:     home,
	}.why(dir)
}

func inPath(name string) bool { _, err := exec.LookPath(name); return err == nil }
func exists(p string) bool    { _, err := os.Stat(p); return err == nil }

type fuseFacts struct {
	helper, device, apparmor bool
	release, home            string
}

func (f fuseFacts) why(dir string) string {
	switch {
	case !f.helper:
		return "fusermount3 is not installed. Install it once: " + installFUSE(f.release)
	case !f.device:
		return "this system has no /dev/fuse. A container needs --device /dev/fuse --cap-add SYS_ADMIN"
	case f.apparmor && !f.allowed(dir):
		return "this system's AppArmor rule (/etc/apparmor.d/fusermount3) allows such a mount only below your home folder, /mnt, /media, /tmp and /run/user, and " + dir + " is not there"
	}
	return ""
}

func (f fuseFacts) allowed(dir string) bool {
	dir = filepath.Clean(dir)
	for _, root := range []string{f.home, "/home", "/mnt", "/media", "/tmp", "/run/user"} {
		if root != "" && root != "/" && strings.HasPrefix(dir, root+"/") {
			return true
		}
	}
	return false
}

// installFUSE is the distribution's command for the package.
func installFUSE(release string) string {
	like := " "
	for _, line := range strings.Split(release, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && (k == "ID" || k == "ID_LIKE") {
			like += strings.Trim(strings.TrimSpace(v), `"'`) + " "
		}
	}
	for _, d := range []struct{ id, cmd string }{
		{"debian", "sudo apt install fuse3"},
		{"ubuntu", "sudo apt install fuse3"},
		{"fedora", "sudo dnf install fuse3"},
		{"rhel", "sudo dnf install fuse3"},
		{"arch", "sudo pacman -S fuse3"},
		{"suse", "sudo zypper install fuse3"},
		{"opensuse", "sudo zypper install fuse3"},
		{"alpine", "sudo apk add fuse3"},
	} {
		if strings.Contains(like, " "+d.id+" ") {
			return d.cmd
		}
	}
	return "the package is called fuse3 in most distributions"
}
