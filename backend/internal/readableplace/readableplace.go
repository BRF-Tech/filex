// Package readableplace knows the places of this computer where the content of
// an end-to-end encrypted folder reads as plain text: a drive of `filex
// mount`, and a vault `filex vault mount` opened.
//
// ⚠⚠ What copies files from here to a server without a person looking at each
// one (a synced folder) must not start in such a place, nor over one: the
// server would get the plain text. Who attached the drive, and with which
// version, makes no difference, so the system is asked and not filex: every
// `filex mount` calls its file system filex, and what else filex shows as a
// drive it serves to the system from this computer.
//
// The desktop app asks the same of a single document (desktop/src/
// filex-place.ts), where the answer is also which file on the server it is.
package readableplace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/brf-tech/filex/backend/internal/localdav"
)

// Kind is what was found.
type Kind int

const (
	// Drive is a drive of `filex mount`, or a vault filex opened.
	Drive Kind = iota + 1
	// Served is a drive a program of this computer serves over WebDAV or SMB,
	// as filex does too, and it did not say that it is filex.
	Served
	// Unknown is a place the system does not describe that may be either.
	Unknown
)

// Error says that a folder is no place to copy to a server from.
type Error struct {
	// Path is the folder asked about, or the drive that lies in it (Inside).
	Path   string
	Kind   Kind
	Inside bool
	// Key names what was found, for the folder it was found for: with it a
	// person allows this place and no other (Check).
	Key string
}

// Certain: it is filex's. ⚠ A person can allow any other place, never this.
func (e *Error) Certain() bool { return e.Kind == Drive }

func (e *Error) Error() string {
	const why = "what an encrypted folder holds would go to the server readable, so nothing was synced or changed"
	switch {
	case e.Inside && e.Certain():
		return fmt.Sprintf("the filex drive or open vault %s lies in this folder: %s", e.Path, why)
	case e.Inside:
		return fmt.Sprintf("%s in this folder is a drive a program of this computer serves, and it may be a filex drive or an open vault: %s", e.Path, why)
	case e.Kind == Served:
		return fmt.Sprintf("%s is on a drive a program of this computer serves, and it may be a filex drive or an open vault: %s", e.Path, why)
	case e.Kind == Unknown:
		return fmt.Sprintf("the system does not say what %s is on, and it may be a filex drive or an open vault: %s", e.Path, why)
	default:
		return fmt.Sprintf("%s is on a filex drive or in an open vault: %s", e.Path, why)
	}
}

// Check reports whether dir, or anything attached inside it, is such a place:
// nil, or an *Error. A folder that does not exist yet is judged by the one it
// would be made in.
//
// allowed are the Keys of what a person said is no drive of filex.
func Check(dir string, allowed ...string) error { return judged(dir, true, allowed) }

// CheckFile is Check for a single file.
func CheckFile(file string, allowed ...string) error {
	return judged(filepath.Dir(file), false, allowed)
}

// OnDrive asks the drives of `filex mount` on this computer whether path is
// on one. The command sets it (their control channel, internal/mountctl).
var OnDrive func(path string) bool

// found is a place that is, or may be, one of filex.
type found struct {
	path   string // as it is named to a person
	at     string // where the system has it
	kind   Kind
	inside bool
	from   string // what it is attached from
	web    string // the address (host:port) of a WebDAV server, to ask it
}

// isFilex is a variable for the tests.
var isFilex = func(addr string) bool { return localdav.Is(context.Background(), addr) }

func judged(dir string, tree bool, allowed []string) error {
	root := existing(dir)
	for _, f := range check(dir, root, tree) {
		if f.kind != Drive && (f.web != "" && isFilex(f.web) || OnDrive != nil && OnDrive(f.at)) {
			f.kind = Drive
		}
		e := &Error{Path: f.path, Kind: f.kind, Inside: f.inside}
		if e.Certain() {
			return e
		}
		// ⚠ Hashed: the address of a vault's server is a secret of its own.
		sum := sha256.Sum256([]byte(strings.Join([]string{root, f.at, f.from, fmt.Sprint(f.kind)}, "\x00")))
		if e.Key = hex.EncodeToString(sum[:16]); !slices.Contains(allowed, e.Key) {
			return e
		}
	}
	return nil
}

// existing is dir with every link in it followed, as far as it exists.
func existing(dir string) string {
	dir = filepath.Clean(dir)
	rest := ""
	for p := dir; ; {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(real, rest)
		}
		up := filepath.Dir(p)
		if !errors.Is(err, fs.ErrNotExist) || up == p {
			// It is there and does not answer (a drive whose process died).
			return dir
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = up
	}
}

// attached is one mount as the system lists it.
type attached struct{ at, fstype, from string }

// parts of a slash path.
func parts(p string) []string {
	return strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
}

// judge finds what dir is on, and what lies in it, by the system's list of
// mounts. fold: names that differ in case only are one (macOS).
func judge(asked, dir string, list []attached, tree, fold bool) (out []found) {
	same := func(a, b string) bool { return a == b || fold && strings.EqualFold(a, b) }
	in := func(whole, head []string) bool {
		if len(head) > len(whole) {
			return false
		}
		for i := range head {
			if !same(whole[i], head[i]) {
				return false
			}
		}
		return true
	}
	here := parts(dir)
	var on *attached
	depth := -1
	for i := range list {
		// Later ones lie over earlier ones.
		if at := parts(list[i].at); len(at) >= depth && in(here, at) {
			on, depth = &list[i], len(at)
		}
	}
	if on == nil {
		return []found{{path: asked, at: dir, kind: Unknown}}
	}
	if k, web := on.kind(here[depth:]); k != 0 {
		out = append(out, found{path: asked, at: dir, kind: k, from: on.from, web: web})
	}
	if !tree {
		return out
	}
	for _, m := range list {
		if at := parts(m.at); len(at) > len(here) && in(at, here) {
			if k, web := m.kind(nil); k != 0 {
				out = append(out, found{path: m.at, at: m.at, kind: k, inside: true, from: m.from, web: web})
			}
		}
	}
	return out
}

var smbFrom = regexp.MustCompile(`^//(?:[^@/]*@)?(\[[^\]]+\]|[^:/]+)`)

// webAt is the address to ask a plain WebDAV server at; filex's own are.
func webAt(ssl bool, host, port string) string {
	if ssl {
		return ""
	}
	if port == "" {
		port = "80"
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), port)
}

// kind is what the mount is, for the path rest below it; 0 for any other. web
// is where its server can be asked.
func (m attached) kind(rest []string) (k Kind, web string) {
	lower := strings.ToLower(m.from)
	switch {
	case m.fstype == "fuse.filex", strings.HasPrefix(m.fstype, "fuse") && m.from == "filex":
		return Drive, ""
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		// davfs2, and macOS's own WebDAV.
		u, err := url.Parse(m.from)
		if err != nil {
			return Served, ""
		}
		if Loopback(u.Hostname()) {
			return Served, webAt(u.Scheme == "https", u.Hostname(), u.Port())
		}
	case m.fstype == "cifs", m.fstype == "smb3", m.fstype == "smbfs":
		if h := smbFrom.FindStringSubmatch(m.from); h == nil || Loopback(h[1]) {
			return Served, ""
		}
	case m.fstype == "fuse.gvfsd-fuse" && len(rest) > 0:
		// GNOME: `dav:host=127.0.0.1,port=41234,ssl=false,prefix=%2F9f3c`.
		scheme, fields, _ := strings.Cut(rest[0], ":")
		if scheme != "dav" && scheme != "davs" && scheme != "smb-share" {
			return 0, ""
		}
		by := map[string]string{}
		for _, f := range strings.Split(fields, ",") {
			k, v, _ := strings.Cut(f, "=")
			if by[k], _ = url.PathUnescape(v); by[k] == "" {
				by[k] = v
			}
		}
		if scheme == "smb-share" {
			if Loopback(by["server"]) {
				return Served, ""
			}
			return 0, ""
		}
		if Loopback(by["host"]) {
			return Served, webAt(scheme == "davs" || by["ssl"] == "true", by["host"], by["port"])
		}
	case m.fstype == "fuse.kio-fuse" && len(rest) > 1:
		// KDE: `webdav/user@localhost:41234/…`.
		if rest[0] != "webdav" && rest[0] != "webdavs" && rest[0] != "smb" {
			return 0, ""
		}
		host, port := rest[1][strings.LastIndexByte(rest[1], '@')+1:], ""
		if h, p, err := net.SplitHostPort(host); err == nil {
			host, port = h, p
		}
		if Loopback(host) {
			if rest[0] == "smb" {
				return Served, ""
			}
			return Served, webAt(rest[0] == "webdavs", host, port)
		}
	}
	return 0, ""
}

// Loopback reports whether host names this computer's own loopback.
// ⚠ wsl.localhost is no server: Windows shows WSL's disks under it.
func Loopback(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	if h == "localhost" || h == "0.0.0.0" || strings.HasSuffix(h, ".localhost") && h != "wsl.localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// uncKind is what a Windows network path is: \\localhost@49152\DavWWWRoot\x,
// \\?\UNC\localhost\share. ok is false for a path that is none; from is the
// server and what of it, web where it can be asked.
func uncKind(p string) (f found, ok bool) {
	s := strings.ReplaceAll(p, "/", `\`)
	if len(s) > 8 && strings.EqualFold(s[:8], `\\?\UNC\`) {
		s = `\\` + s[8:]
	}
	if !strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, `\\?\`) || strings.HasPrefix(s, `\\.\`) {
		return f, false
	}
	names := strings.FieldsFunc(s, func(r rune) bool { return r == '\\' })
	if len(names) == 0 {
		return found{kind: Unknown}, true
	}
	host, marks, dav := strings.Cut(names[0], "@")
	// An administrative share (\\localhost\C$) is the disk itself.
	if !Loopback(host) || len(names) > 1 && strings.HasSuffix(names[1], "$") {
		return f, true
	}
	f = found{kind: Served, from: strings.ToLower(strings.Join(names[:min(len(names), 2)], `\`))}
	if dav || len(names) > 1 && strings.EqualFold(names[1], "DavWWWRoot") {
		ssl, port := false, ""
		for _, m := range strings.Split(marks, "@") {
			if strings.EqualFold(m, "SSL") {
				ssl = true
			} else if m != "" {
				port = m
			}
		}
		f.web = webAt(ssl, host, port)
	}
	return f, true
}

// volumeKind is what a Windows volume is by its label and its file system.
// WinFsp calls every `filex mount` filex; a disk somebody named so has a
// disk's file system.
func volumeKind(label, fsname string) Kind {
	if !strings.EqualFold(label, "filex") {
		return 0
	}
	switch strings.ToUpper(fsname) {
	case "NTFS", "REFS", "EXFAT", "FAT", "FAT32", "CDFS", "UDF":
		return 0
	}
	return Drive
}

// octal undoes the escapes of /proc/self/mountinfo: a space, a tab, a line
// end and the backslash itself.
var octal = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func parseMountinfo(text string) []attached {
	var out []attached
	for _, line := range strings.Split(text, "\n") {
		head, tail, ok := strings.Cut(line, " - ")
		h, t := strings.Fields(head), strings.Fields(tail)
		if !ok || len(h) < 5 || len(t) < 2 {
			continue
		}
		out = append(out, attached{at: octal.Replace(h[4]), fstype: t[0], from: octal.Replace(t[1])})
	}
	return out
}

// readMountinfo is a variable for the tests.
var readMountinfo = func() ([]byte, error) { return os.ReadFile("/proc/self/mountinfo") }
