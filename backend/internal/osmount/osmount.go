// Package osmount asks the operating system to attach what filex serves on
// this computer: a drive letter on Windows, a folder on macOS and Linux. It
// knows the system's commands and nothing about what is served. `filex vault
// mount` and the drives of `filex mount` (internal/mountvia) share it.
//
// One file for each system and protocol: dav_<os>.go is WebDAV.
package osmount

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/brf-tech/filex/backend/internal/davlogin"
)

// DAV is a WebDAV server on this computer, to be attached.
type DAV struct {
	// URL is its address. ⚠ With the host `localhost`, not 127.0.0.1: Windows
	// takes the second for the internet, and Office opens a document from there
	// in Protected View.
	URL string
	// Mountpoint is where: a drive letter, a folder. "" is the system's choice.
	Mountpoint string
	// Label is the drive's name for the person.
	Label string
	// Home is the folder of the person's home a folder is made in when
	// Mountpoint is empty (macOS).
	Home string
	// Login is what its server asks for, nil when it asks for nothing. The
	// program that mounts gets it where no other account can read it.
	Login *davlogin.Login
	// Warn is told, line by line, what will not work on this computer and how
	// to change that. nil: nobody is.
	Warn func(string)
}

// Mounted is something the system has attached.
type Mounted struct {
	// Where is what to tell the person: a drive letter, a folder, a name.
	Where string
	// Path is the folder programs open files in, "" when there is none.
	Path string
	// Unmount detaches it, and removes the folder if one was made for it.
	Unmount func() error
	// Attached reports whether it is still there: a person can detach it
	// without telling filex.
	Attached func() bool
	// Left is what a crash of this process would leave behind (Guard).
	Left Attachment
}

// ErrNoClient is a system filex cannot ask for a mount like that.
var ErrNoClient = errors.New("filex does not know how to ask this system for such a mount")

// Why a drive has no letter.
var (
	ErrNoLetter = errors.New("no free drive letter")
	ErrInUse    = errors.New("the drive letter is already in use")
)

func (d DAV) warn(lines ...string) {
	if d.Warn != nil {
		for _, l := range lines {
			d.Warn(l)
		}
	}
}

// IsDriveLetter reports whether p is a bare Windows drive letter like `Z:`.
// Only on Windows; elsewhere it is an ordinary (if odd) folder name.
func IsDriveLetter(p string) bool { return runtime.GOOS == "windows" && isLetter(p) }

func isLetter(p string) bool {
	return len(p) == 2 && p[1] == ':' && p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z'
}

// DrivesHome is where the folders of `filex mount` are, in the person's home.
const DrivesHome = "filex-drives"

// Folder answers the folder to mount at: at itself, or home/<label> in the
// person's home when at is empty. One that is not there is made, and removed
// again by done, which leaves a folder with something in it alone.
//
// ⚠ In the home folder on purpose: macOS lets nobody make one in /Volumes,
// Ubuntu's AppArmor lets fusermount3 mount in few other places, and Flatpak
// programs see little else.
func Folder(at, home, label string) (dir string, done func(), err error) {
	dir = at
	if dir == "" {
		base, err := os.UserHomeDir()
		if err != nil {
			return "", nil, err
		}
		if dir, err = freeFolder(filepath.Join(base, home, VolumeName(label))); err != nil {
			return "", nil, err
		}
	}
	info, err := os.Stat(dir)
	switch {
	case err == nil && !info.IsDir():
		return "", nil, fmt.Errorf("%s is not a folder", dir)
	case err == nil:
		return dir, func() {}, nil
	case !os.IsNotExist(err):
		return "", nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	return dir, func() { _ = os.Remove(dir) }, nil
}

// freeFolder is dir, or "dir 2" and so on when something is in it: another
// drive of that name, or the person's files, which a mount would hide.
func freeFolder(dir string) (string, error) {
	for n := 1; n < 100; n++ {
		at := dir
		if n > 1 {
			at = fmt.Sprintf("%s %d", dir, n)
		}
		list, err := os.ReadDir(at)
		if os.IsNotExist(err) || (err == nil && len(list) == 0 && !isMount(at)) {
			return at, nil
		}
	}
	return "", fmt.Errorf("%s and the names after it are taken", dir)
}

// VolumeName is label as the name of a volume or a folder.
func VolumeName(label string) string {
	s := strings.Map(func(r rune) rune {
		if r == '/' || r == ':' || r < 0x20 {
			return '_'
		}
		return r
	}, label)
	if s == "" || s == "." || s == ".." {
		return "filex"
	}
	return s
}
