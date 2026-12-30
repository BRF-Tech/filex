// Package unsaved is what of a mount (internal/mountfs) is on this computer's
// disk and not on the server yet, written down so that somebody finds it after
// the mount or the computer has gone down.
//
// Every mount has a folder of its own under <root>/.uploading and holds a lock
// in it for as long as it runs. A file being written is there as
//
//	<id>.json    what it is: name, server, account, the version it replaces
//	<id>.secret  of an encrypted folder: what may not lie here readable (Secret)
//	<id>         the bytes
//	<id>.ready   there once the bytes are whole, with what is needed to read them
//
// ⚠⚠ The order is the point. The record is on the disk before the first byte
// somebody wrote, so there are never bytes nobody can name; ready is there only
// while the bytes are whole and on the disk, and goes before the next one is
// written, so half a file is never taken for a whole one. A record goes when
// the server has the file.
//
// What could not be saved while the mount ran on is a record too (Kept): its
// bytes are a copy the person was told of, and it is anybody's to decide about.
package unsaved

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/filesync"
)

const (
	uploading   = ".uploading"
	heldName    = "held"
	placeName   = "place" // the folder of the bytes, when it is not this one
	placePrefix = "filex-mount-"

	recordExt = ".json"
	secretExt = ".secret"
	readyExt  = ".ready"
	lockExt   = ".lock"
	// secretFile is what the sealed Secret is called in its folder.
	secretFile = "entry.json"
)

// Entry is one file that is not on the server.
type Entry struct {
	ID string `json:"id"`
	// Server and Account are whose file it is; Account is the account's id
	// there, AccountName what a person calls it.
	Server      string `json:"server"`
	Account     string `json:"account"`
	AccountName string `json:"account_name,omitempty"`
	// Remote is where on the server it belongs. "" when the name is a secret of
	// its folder: then it is in the Secret.
	Remote string `json:"remote,omitempty"`
	// Folder is the encrypted folder it belongs to, by its path on the server.
	Folder string `json:"folder,omitempty"`
	// There: it replaces Base. Not so for a file that was made here.
	There   bool                  `json:"there"`
	Base    cliclient.FileVersion `json:"base,omitzero"`
	BaseSum []byte                `json:"base_sum,omitempty"`
	Since   time.Time             `json:"since"`

	// Kept: File is the copy in the folder for what was not saved, a file or, of
	// an encrypted folder, a folder; Size is its content's, and Reason is why
	// the server does not have it.
	Kept   bool   `json:"kept,omitempty"`
	File   string `json:"file"`
	Size   int64  `json:"size"`
	Reason string `json:"reason,omitempty"`
	// Copy is one more copy the person was told of, while the bytes wait to be
	// saved.
	Copy string `json:"copy,omitempty"`

	// Whole: the bytes are all of what the program saved. Not so for a file
	// that was still being written.
	Whole bool `json:"-"`

	dir string
}

// Encrypted: the bytes are.
func (e *Entry) Encrypted() bool { return e.Folder != "" }

// Secret is what of an entry only the key of its folder opens.
type Secret struct {
	Remote string `json:"remote"`
	// Key opens the bytes (internal/sealedspool), nil for a kept copy.
	Key []byte `json:"key,omitempty"`
}

// Seal writes b into dir, an empty folder, as name, for nobody but whoever has
// the folder's key.
type Seal func(dir, name string, b []byte) error

func (e *Entry) at(ext string) string { return filepath.Join(e.dir, e.ID+ext) }

// SecretDir is the folder Seal wrote the Secret in.
func (e *Entry) SecretDir() string { return e.at(secretExt) }

// Index is what a sealed spool needs to be read (sealedspool.Open).
func (e *Entry) Index() ([]byte, error) { return os.ReadFile(e.at(readyExt)) }

// ─────────────────────────── a mount's own ───────────────────────────

// Dir is the folder of one mount that runs.
type Dir struct {
	at, place string
	release   func()
}

// Open makes a mount's folder under root, the folder for what was not saved.
// The bytes are in place instead when that is not "".
func Open(root, place string) (*Dir, error) {
	in := filepath.Join(root, uploading)
	var why error
	for n := range 20 {
		if why != nil {
			time.Sleep(time.Duration(n) * time.Millisecond)
		}
		// Somebody may be deleting it, being empty. ⚠ Each system has an error of
		// its own for a name in a folder that goes.
		if why = os.MkdirAll(in, 0o700); why != nil {
			continue
		}
		at, err := os.MkdirTemp(in, "")
		if why = err; why != nil {
			continue
		}
		release, _, err := filesync.HoldNew(filepath.Join(at, heldName))
		if err != nil {
			continue // somebody looks at it and takes it for a dead one
		}
		if _, err := os.Stat(filepath.Join(at, heldName)); err != nil {
			release()
			continue
		}
		d := &Dir{at: at, place: at, release: release}
		if place != "" {
			if d.place, err = os.MkdirTemp(place, placePrefix); err == nil {
				err = put(filepath.Join(at, placeName), []byte(d.place))
			}
			if err != nil {
				d.Close()
				return nil, err
			}
		}
		return d, nil
	}
	if why != nil {
		return nil, why
	}
	return nil, fmt.Errorf("no folder for a mount could be made in %s", in)
}

// Close gives the folder back. What is in it that the server does not have is
// left for whoever comes next.
func (d *Dir) Close() {
	_ = clearAway(d.at, d.release)
	removeEmpty(filepath.Dir(d.at))
}

// list is what is in dir. ⚠ Windows opens no folder for a moment while somebody
// tries to delete it, also in vain.
func list(dir string) (all []os.DirEntry, err error) {
	for n := range 5 {
		if all, err = os.ReadDir(dir); err == nil || runtime.GOOS != "windows" || errors.Is(err, fs.ErrNotExist) {
			break
		}
		time.Sleep(time.Duration(n+1) * 2 * time.Millisecond)
	}
	return all, err
}

// removeEmpty deletes dir when it is empty, and does not try otherwise (list).
func removeEmpty(dir string) {
	if all, err := list(dir); err == nil && len(all) == 0 {
		_ = os.Remove(dir)
	}
}

// New is an id and an empty file for the bytes of one entry.
func (d *Dir) New() (string, *os.File, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	id := hex.EncodeToString(b)
	f, err := os.OpenFile(filepath.Join(d.place, id), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	return id, f, err
}

// Item is an entry while its mount runs.
type Item struct {
	mu    sync.Mutex
	e     Entry
	key   []byte
	seal  Seal
	hides bool
	ready bool
	gone  bool
}

// Record writes e down, whose ID is New's. seal is nil for a file that is no
// encrypted folder's, key opens the bytes of one that is, and hides says that
// its name may not lie here either.
func (d *Dir) Record(e Entry, key []byte, seal Seal, hides bool) (*Item, error) {
	e.dir, e.File = d.at, filepath.Join(d.place, e.ID)
	it := &Item{e: e, key: key, seal: seal, hides: hides}
	err := it.writeSecret()
	if err == nil {
		err = it.write()
	}
	if err != nil {
		it.forget()
		return nil, err
	}
	return it, nil
}

// writeSecret puts the Secret on the disk, and write the record after it. The
// caller holds mu, or is alone.
func (it *Item) writeSecret() error {
	if it.seal == nil {
		return nil
	}
	b, err := json.Marshal(Secret{Remote: it.e.Remote, Key: it.key})
	if err != nil {
		return err
	}
	defer clear(b)
	next, at := it.e.at(secretExt)+".new", it.e.at(secretExt)
	_ = os.RemoveAll(next)
	if err := os.Mkdir(next, 0o700); err != nil {
		return err
	}
	if err := it.seal(next, secretFile, b); err != nil {
		return err
	}
	_ = os.RemoveAll(at)
	return os.Rename(next, at)
}

func (it *Item) write() error {
	e := it.e
	if it.hides {
		e.Remote = ""
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return put(e.at(recordExt), b)
}

// put writes b as the whole of the file at name, and has it on the disk.
func put(name string, b []byte) error {
	tmp := name + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(filepath.Dir(name))
	return nil
}

// syncDir has names that came or went be on the disk. Windows has no such call
// and orders them itself.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// Move says that the file belongs at remote now.
func (it *Item) Move(remote string) error {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.gone || it.e.Remote == remote {
		return nil
	}
	it.e.Remote = remote
	if it.hides {
		return it.writeSecret() // the record says nothing of it
	}
	return it.write()
}

// Ready says that the bytes are on the disk, all size of them; index is a
// sealed spool's, nil for a plain file.
func (it *Item) Ready(size int64, index []byte) error {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.gone || it.ready {
		return nil
	}
	if index == nil {
		index = binary.BigEndian.AppendUint64(nil, uint64(size))
	}
	err := put(it.e.at(readyExt), index)
	it.ready = err == nil
	return err
}

// IsReady reports whether a crash would lose nothing.
func (it *Item) IsReady() bool {
	it.mu.Lock()
	defer it.mu.Unlock()
	return it.ready
}

// Writing says that the bytes are about to change.
func (it *Item) Writing() error {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.gone || !it.ready {
		return nil
	}
	if err := os.Remove(it.e.at(readyExt)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	syncDir(it.e.dir)
	it.ready = false
	return nil
}

// Keep says that the server did not take it, why, and that file is the copy the
// person was told of. The bytes are the caller's to delete then.
func (it *Item) Keep(file string, size int64, why string) error {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.gone {
		return nil
	}
	// The Secret stays as it is: its folder may be locked by now.
	it.e.Kept, it.e.File, it.e.Size, it.e.Reason, it.e.Copy = true, file, size, why, ""
	if err := it.write(); err != nil {
		return err
	}
	_ = os.Remove(it.e.at(readyExt))
	return nil
}

// Copied says that the copy at file goes with the entry, or none any more when
// that is "".
func (it *Item) Copied(file string) {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.gone || it.e.Copy == file {
		return
	}
	it.e.Copy = file
	if err := it.write(); err != nil {
		slog.Warn("mount: the copy of an unsaved file is not in its record", "err", err)
	}
}

// Drop forgets it: the server has the file, or it was deleted. The bytes are
// the caller's.
func (it *Item) Drop() {
	it.mu.Lock()
	defer it.mu.Unlock()
	if !it.gone {
		it.forget()
	}
}

func (it *Item) forget() {
	it.gone = true
	clear(it.key)
	it.e.forget()
}

// forget deletes the record first: what is left of it without one is nobody's.
func (e *Entry) forget() {
	_ = os.Remove(e.at(recordExt))
	for _, ext := range []string{readyExt, secretExt, secretExt + ".new", recordExt + ".new", readyExt + ".new"} {
		_ = os.RemoveAll(e.at(ext))
	}
}

// ─────────────────────────── what is left ───────────────────────────

// Left are the entries no running mount will save any more, the oldest first.
// What a mount left that nobody needs is cleared away.
func Left(root string) []*Entry {
	in := filepath.Join(root, uploading)
	dirs, err := list(in)
	if err != nil {
		return nil
	}
	var out []*Entry
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(in, d.Name())
		dead, err := look(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) { // not one that somebody cleared away meanwhile
			slog.Warn("mount: an unsaved file's record cannot be read, so nothing beside it is touched", "err", err)
		}
		// ⚠ Its lock is given back: a mount that starts may have the folder now.
		list, _ := read(dir, false)
		for _, e := range list {
			if e.Kept || dead {
				out = append(out, e)
			}
		}
	}
	if len(out) == 0 {
		removeEmpty(in)
	}
	slices.SortStableFunc(out, func(a, b *Entry) int { return a.Since.Compare(b.Since) })
	return out
}

// look reports whether the mount of dir has ended, and clears away what it has
// left behind of no use. Where the file system cannot lock, a running mount
// looks the same as an ended one, and nothing is deleted.
//
// ⚠ Any number of processes look at the same moment, each several times, and
// none may take another for the mount: its files would be missing from the
// list. So a mount has its folder's lock alone and lookers share it. All of
// them may clear away, because nobody makes the lock's file but the mount, once
// (Open): a folder that was looked at before its mount had it is never used.
func look(dir string) (dead bool, err error) {
	release, sure, err := filesync.Look(filepath.Join(dir, heldName))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// A mount that starts, or one that ended while it started or while its
		// folder was being deleted. None of them has a record.
		if st, err := os.Stat(dir); err == nil && time.Since(st.ModTime()) > time.Minute {
			removeEmpty(dir)
		}
		all, _ := list(dir)
		return slices.ContainsFunc(all, func(one os.DirEntry) bool { return strings.HasSuffix(one.Name(), recordExt) }), nil
	case err != nil:
		return false, nil
	case !sure:
		release()
		return true, nil
	}
	return true, clearAway(dir, release)
}

// read is the entries of dir. An error is that one of them cannot be read.
// ended says that the mount of dir has ended for sure: only then is what looks
// like nothing deleted.
func read(dir string, ended bool) (out []*Entry, unreadable error) {
	all, err := list(dir)
	if err != nil {
		return nil, err
	}
	for _, one := range all {
		id, isRecord := strings.CutSuffix(one.Name(), recordExt)
		if !isRecord {
			continue
		}
		name := filepath.Join(dir, one.Name())
		b, err := os.ReadFile(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		e := &Entry{}
		if err == nil {
			err = json.Unmarshal(b, e)
		}
		if err == nil && (e.ID != id || e.File == "") {
			err = errors.New("it is no record of an unsaved file")
		}
		if err != nil {
			unreadable = errors.Join(unreadable, fmt.Errorf("%s: %w", name, err))
			continue
		}
		e.dir = dir
		if !e.measure(ended) {
			continue
		}
		out = append(out, e)
	}
	return out, unreadable
}

// measure finds out whether the bytes are whole. false: there are none, because
// somebody has deleted them by hand, or none was written.
//
// ⚠ A file a running mount has just begun is empty as well. Deleting it then
// took the bytes from under the upload, and from the next start.
func (e *Entry) measure(ended bool) bool {
	st, err := os.Stat(e.File)
	if err != nil {
		// ⚠ A disk that is not there today is no deleted file.
		if _, perr := os.Stat(filepath.Dir(e.File)); errors.Is(err, fs.ErrNotExist) && perr == nil && (ended || e.Kept) {
			e.forget()
		}
		return false
	}
	if e.Kept {
		e.Whole = true
		return true
	}
	e.Size = st.Size()
	b, err := os.ReadFile(e.at(readyExt))
	if err == nil && len(b) >= 8 {
		size := int64(binary.BigEndian.Uint64(b))
		// A sealed spool has holes and whole blocks, and is checked when it is read.
		e.Whole = e.Encrypted() || st.Size() == size
		if e.Whole {
			e.Size = size
		}
	}
	if !e.Whole && st.Size() == 0 {
		if ended {
			e.forget()
			_ = os.Remove(e.File)
		}
		return false
	}
	return true
}

// clearAway deletes from a dead mount's folder what no record names, and the
// folder when nothing is left. ⚠ Nothing at all while a record cannot be read:
// it may be the one that names what is beside it. The caller has the folder's
// lock, and release gives it back.
func clearAway(dir string, release func()) error {
	release = sync.OnceFunc(release)
	defer release()
	list, err := read(dir, true)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, e := range list {
		ids[e.ID] = true
	}
	place := dir
	if b, err := os.ReadFile(filepath.Join(dir, placeName)); err == nil {
		// ⚠ Only a folder of ours.
		if p := string(b); strings.HasPrefix(filepath.Base(p), placePrefix) && filepath.IsAbs(p) {
			place = p
		}
	}
	for _, in := range slices.Compact([]string{place, dir}) {
		all, err := os.ReadDir(in)
		if err != nil {
			continue
		}
		for _, one := range all {
			id, _, _ := strings.Cut(one.Name(), ".")
			if ids[id] || (in == dir && (one.Name() == heldName || one.Name() == placeName)) {
				continue
			}
			_ = os.RemoveAll(filepath.Join(in, one.Name()))
		}
	}
	if len(ids) > 0 {
		return nil
	}
	if place != dir {
		_ = os.Remove(place)
	}
	_ = os.Remove(filepath.Join(dir, placeName))
	if runtime.GOOS == "windows" {
		// It deletes no open file, neither this one's nor that of a mount that
		// takes the folder now.
		release()
	}
	_ = os.Remove(filepath.Join(dir, heldName))
	_ = os.Remove(dir)
	return nil
}

// ErrBusy: somebody else is deciding about the entry.
var ErrBusy = errors.New("somebody else is deciding about this file right now")

// ErrNone: there is no such entry, or not any more.
var ErrNone = errors.New("there is no unsaved file of that name")

// Hold is the entry id, or the one whose id begins with it, for one caller to
// decide about until release.
func Hold(root, id string) (e *Entry, release func(), err error) {
	find := func() *Entry {
		var found *Entry
		for _, one := range Left(root) {
			if one.ID == id {
				return one
			}
			if id != "" && strings.HasPrefix(one.ID, id) {
				if found != nil {
					return nil
				}
				found = one
			}
		}
		return found
	}
	if e = find(); e == nil {
		return nil, nil, ErrNone
	}
	lock := e.at(lockExt)
	free, _, err := filesync.HoldFile(lock)
	if err != nil {
		return nil, nil, ErrBusy
	}
	release = func() {
		free()
		if _, err := os.Stat(e.at(recordExt)); err != nil {
			_ = os.Remove(lock)
			_, _ = look(e.dir)
			removeEmpty(filepath.Dir(e.dir))
		}
	}
	// It may have been decided about a moment ago.
	if now := find(); now == nil || now.ID != e.ID {
		release()
		return nil, nil, ErrNone
	}
	return e, release, nil
}

// Drop forgets a decided entry, its bytes included. ⚠ The record goes first: a
// crash in between leaves bytes that are cleared away, and not an entry
// somebody is asked about again.
func (e *Entry) Drop() {
	e.forget()
	_ = os.RemoveAll(e.File)
	if e.Copy != "" {
		_ = os.RemoveAll(e.Copy)
	}
}
