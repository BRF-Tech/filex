package webdav

// The folders above what is written (task #299).
//
// A WebDAV server refuses a PUT, MOVE or COPY into a folder that is not there
// (409, RFC 4918), and the other drivers all make it on the way. This one did
// not: a replication target whose folder nobody had made by hand refused every
// change.
//
// ⚠ The folder is made BEFORE the write, not after a 409: by then the stream
// has been read, and it cannot be sent twice. So that a write does not cost a
// request more each time, a folder once seen is remembered.

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"
)

// maxKnownFolders bounds the memory; past it the driver starts over.
const maxKnownFolders = 4096

type knownFolders struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (k *knownFolders) has(dir string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.seen[dir]
}

func (k *knownFolders) add(dir string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.seen == nil || len(k.seen) >= maxKnownFolders {
		k.seen = map[string]bool{}
	}
	k.seen[dir] = true
}

// forget drops p and what is under it: it is being deleted or moved away.
func (k *knownFolders) forget(p string) {
	p = clean(p)
	k.mu.Lock()
	defer k.mu.Unlock()
	for dir := range k.seen {
		if dir == p || p == "" || strings.HasPrefix(dir, p+"/") {
			delete(k.seen, dir)
		}
	}
}

// check reads the answer to a write at p: a folder above it that somebody else
// deleted is asked for again the next time.
func (k *knownFolders) check(p string, status int) {
	if status == http.StatusConflict || status == http.StatusNotFound {
		k.mu.Lock()
		defer k.mu.Unlock()
		for dir := parent(p); dir != ""; dir = parent(dir) {
			delete(k.seen, dir)
		}
	}
}

func clean(p string) string { return strings.TrimLeft(path.Clean("/"+p), "/") }

func parent(p string) string { return clean(path.Dir("/" + clean(p))) }

// made: the server made the folder, or it was there (405).
func made(status int) bool { return status/100 == 2 || status == http.StatusMethodNotAllowed }

func (d *Driver) mkcol(ctx context.Context, p string) (int, error) {
	resp, err := d.exchange(ctx, call{method: "MKCOL", path: p}, false)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// makeParent makes the folders above p that are not there. The storage's own
// root is the operator's to make.
//
// ⚠ A refusal is not an error here: a server may keep a folder we may write
// into from being asked for (403), and the write itself has the last word.
func (d *Driver) makeParent(ctx context.Context, p string) error {
	dir := parent(p)
	if dir == "" || d.folders.has(dir) {
		return nil
	}
	status, err := d.mkcol(ctx, dir)
	if err != nil {
		return err
	}
	if status == http.StatusConflict {
		if err := d.makeParent(ctx, dir); err != nil {
			return err
		}
		if status, err = d.mkcol(ctx, dir); err != nil {
			return err
		}
	}
	if status == http.StatusUnauthorized {
		// The sign-in is refused: the write would only be refused again.
		return fmt.Errorf("webdav: mkdir http %d", status)
	}
	if made(status) {
		d.folders.add(dir)
	}
	return nil
}
