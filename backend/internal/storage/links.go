package storage

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// LinkTeller says whether the entry AT path is a link to something else: a
// symbolic link, a junction, a reparse point. It looks at the entry itself,
// never behind it, and at no folder above it. ErrNotFound when nothing is
// there.
//
// A driver implements it whose List or Stat may describe a link as the folder
// or the file it leads to.
type LinkTeller interface {
	IsLink(ctx context.Context, path string) (bool, error)
}

// IsLink asks d whether the entry at p is a link. ErrUnsupported when d cannot
// tell: a WebDAV server follows a link without saying so, and an FTP or an SMB
// server may show one as a plain folder. Those two say which links they do
// see, and never that a folder is not one.
//
// ⚠ For what removes or moves by path: through a link in the way, the path
// names a file somewhere else, which nobody meant.
func IsLink(ctx context.Context, d Driver, p string) (bool, error) {
	d = primaryOf(d)
	if t, ok := d.(LinkTeller); ok {
		return t.IsLink(ctx, p)
	}
	if ObjectByObject(d) {
		return false, nil // keys, no links
	}
	return false, ErrUnsupported
}

// LinkObject reports whether a listing says o is a link, followed or not.
func LinkObject(o Object) bool {
	return o.Kind == KindSymlink || o.Metadata[MetaLinkState] != "" || o.Metadata[MetaLinkTarget] != ""
}

// EmptyDirRemover removes the folder at path if nothing is in it, and fails,
// with nothing removed, when something is. Deleter.Delete is not that: on most
// drivers it takes a folder with all it holds.
type EmptyDirRemover interface {
	RemoveEmptyDir(ctx context.Context, path string) error
}

// RemoveEmptyDir removes an empty folder of d; ErrUnsupported when d has no
// way to remove only an empty one. The replica of a replicated storage is not
// asked: this is for filex's own folders, which it does not carry.
func RemoveEmptyDir(ctx context.Context, d Driver, p string) error {
	if r, ok := primaryOf(d).(EmptyDirRemover); ok {
		return r.RemoveEmptyDir(ctx, p)
	}
	return ErrUnsupported
}

// primaryOf is d, or what a replicated storage reads from.
func primaryOf(d Driver) Driver {
	if r, ok := d.(interface{ Primary() Driver }); ok {
		return r.Primary()
	}
	return d
}

// realPath is p with its links followed (on Windows its short names too). What
// is not there yet stays as written under the folder that is: a place about to
// be made is still seen to be inside the one it will be made in.
func realPath(p string) string {
	rest := ""
	for at := p; ; {
		if real, err := filepath.EvalSymlinks(at); err == nil {
			return filepath.Join(real, rest)
		}
		up := filepath.Dir(at)
		if up == at {
			return p
		}
		rest = filepath.Join(filepath.Base(at), rest)
		at = up
	}
}

// Place names where a storage of this configuration keeps its files, so two
// storages can be compared: the same place is the same text, and a place
// inside another begins with it and a "/". Who signs in is left out: two
// accounts may see one folder.
//
// ⚠ Not every way to one folder is seen: a bucket behind two addresses, or a
// disk that is also shared over SFTP, has two names here.
func Place(driver string, configJSON []byte) string {
	cfg := map[string]any{}
	_ = json.Unmarshal(configJSON, &cfg)
	str := func(keys ...string) string { return strings.TrimSpace(ConfigString(cfg, keys[0], keys[1:]...)) }
	root := func(p string) string { return strings.Trim(path.Clean("/"+strings.ReplaceAll(p, `\`, "/")), "/") }
	at := func(parts ...string) string {
		return driver + ":" + strings.TrimRight(strings.Join(parts, "/"), "/")
	}
	port := func(usual string) string {
		if p, ok := ConfigInt(cfg["port"]); ok && p > 0 {
			usual = strconv.Itoa(p)
		}
		return usual
	}
	switch driver {
	case "local":
		p := str("path", "root")
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.ToSlash(realPath(p))
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			p = strings.ToLower(p)
		}
		return at(p)
	case "s3":
		return at(hostOf(str("endpoint")), str("bucket"), root(str("prefix")))
	case "sftp":
		return at(strings.ToLower(str("host"))+":"+port("22"), root(str("root", "base_path", "remote_path")))
	case "ftp":
		return at(strings.ToLower(str("host"))+":"+port("21"), root(str("root", "base_path", "remote_path")))
	case "smb":
		return at(strings.ToLower(str("host"))+":"+port("445"), strings.ToLower(str("share", "share_name")),
			strings.ToLower(root(str("root", "base_path", "path"))))
	case "webdav":
		u, err := url.Parse(str("url"))
		if err != nil {
			return at(str("url"), root(str("root", "base_path", "remote_path")))
		}
		return at(hostOf(u.String()), root(u.Path+"/"+str("root", "base_path", "remote_path")))
	}
	// A driver this does not know: the same configuration is the same place.
	raw, _ := json.Marshal(cfg)
	return at(string(raw))
}

// hostOf is an address's host and port in lower case, the usual port left out.
func hostOf(addr string) string {
	if addr == "" {
		return ""
	}
	if !strings.Contains(addr, "://") {
		addr = "https://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil {
		return strings.ToLower(addr)
	}
	h := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && !(u.Scheme == "https" && p == "443") && !(u.Scheme == "http" && p == "80") {
		h += ":" + p
	}
	return h
}
