// Package trash - strays.go
//
// A stray is a file under `.filex-trash/` that no row of the catalogue stands
// for (task #586): the trash listing never shows it, no retention removes it,
// and nobody can bring it back. It is what a delete left behind when it could
// not finish - the process died between the bytes and the row, or half way
// through a folder an object store moves one object at a time; the storage
// failed and stopped answering before filex could say what it had moved - and
// what a purge left when the storage refused the delete.
//
// ⚠ Nobody knows whose it was. Its name in the trash is all there is: the
// folder it came from went with the row. So only an administrator is shown
// the list, nothing is ever removed on its own, and what an administrator
// does not decide stays.
//
// ⚠⚠ A link in the trash leads out of it: a person's deleted link to a folder
// lies there like the folder itself, and every file "under" it is a live file
// somewhere else, with no row at that spelling. So no link is followed, on the
// way to a file or as the file (strayWay), and that is asked again right
// before each change.
package trash

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// StrayGrace is how old a trash key has to be before what is under it can be a
// stray: a delete puts the bytes in the trash first and writes the row after,
// so a key younger than this may belong to one that is still at work. A delete
// made within a request goes on after its client has left, for as long as
// storage.MutationCeiling; the ones of the queue are asked about on top
// (Service.DeletesSince).
const StrayGrace = storage.MutationCeiling + 15*time.Minute

const (
	// strayListMax ends a look between two trash keys once it has found this
	// many; the answer says where to go on (StrayList.Next).
	strayListMax = 500
	// strayFolderMax ends a look inside one key: a folder of more files is
	// shown in part (StrayList.Partial), and its rest on the next look.
	strayFolderMax = 5000
)

// ErrNotStray refuses a key that is not a stray (any more): not a file under
// the trash, gone, too young, or the catalogue has a row for it or for a
// folder it is in.
var ErrNotStray = errors.New("trash: not a file without an entry")

// ErrSharedTrash refuses a storage whose trash folder may be another's too:
// another storage of this server has the same place, or the trash folder is a
// link. Whether a file there has an entry cannot be told from this storage's
// rows alone.
var ErrSharedTrash = errors.New("trash: the trash folder is not this storage's alone")

// StrayEntry is one stray, as Admin → Trash lists it.
type StrayEntry struct {
	// Key is where it lies, and how it is named to PurgeStray and TakeStray:
	// `.filex-trash/<time>-<rand>__<name>[/…]`.
	Key string `json:"key"`
	// Path is the key without the trash and without the time and random part:
	// the name of what was deleted, and for a file of a folder the way to it
	// from that folder (`Acme/sub/a.txt`). Not where it was: nobody knows.
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	// DeletedAt is the time in the key, or the file's own when the key has
	// none; nil when neither says.
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// StrayList is one look at a storage's trash.
type StrayList struct {
	Entries []StrayEntry `json:"entries"`
	// Next is where the look stopped, to be handed back as `after`; "" when it
	// saw the whole trash.
	Next string `json:"next,omitempty"`
	// Partial: a folder in Entries has more files than are shown.
	Partial bool `json:"partial,omitempty"`
	// Recent is how many deletes (trash keys) without a row were left out for
	// being too young to judge (StrayGrace, Service.DeletesSince).
	Recent int `json:"recent,omitempty"`
	// Links is how much without a row was left out for what it is: links,
	// folders on a storage that cannot say whether they are links, and names
	// with a backslash, which some storages read as a way to somewhere else.
	Links int `json:"links,omitempty"`

	// cannotTell: the storage could not say of a folder whether it is a link,
	// and is not asked about the next one.
	cannotTell bool
}

// Strays looks through storageID's trash for files no row stands for. after is
// a previous look's Next. It stops at strayListMax files, or when ctx's
// deadline is near; whatever it found until then is the answer.
//
// ⚠ A row anywhere above a file stands for it: a folder deleted in one go has
// one row for the folder and may have none for a file nobody had catalogued,
// and the folder's restore and purge take that file along. And a question the
// database could not answer is an error, never "no row".
func (s *Service) Strays(ctx context.Context, storageID int64, after string) (StrayList, error) {
	out := StrayList{Entries: []StrayEntry{}}
	drv, err := s.strayDriver(storageID)
	if err != nil {
		return out, err
	}
	if err := s.StrayPlace(ctx, storageID); err != nil {
		return out, err
	}
	before, err := s.strayBefore(ctx, storageID)
	if err != nil {
		return out, err
	}
	top, err := drv.List(ctx, Prefix)
	if errors.Is(err, storage.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("trash: list the trash: %w", err)
	}
	sort.Slice(top, func(i, j int) bool { return top[i].Name < top[j].Name })
	rows := &trashRows{s: s, storageID: storageID}
	last := after
	for _, o := range top {
		key, ok := strayKey(o, Prefix)
		if !ok || path.Base(key) <= after {
			continue
		}
		if len(out.Entries) >= strayListMax || outOfTime(ctx) {
			out.Next = last
			return out, nil
		}
		if owned, err := rows.standFor(ctx, key); err != nil {
			return out, err
		} else if !owned {
			if !strayOld(key, o, before) {
				out.Recent++
			} else if err := s.strayFiles(ctx, drv, rows, key, o, 0, before, &out); err != nil {
				return out, err
			}
		}
		last = path.Base(key)
		if out.Partial {
			out.Next = last
			return out, nil
		}
	}
	return out, nil
}

// strayFiles adds o, or every file under it that no row stands for.
func (s *Service) strayFiles(ctx context.Context, drv storage.Driver, rows *trashRows, key string, o storage.Object, depth int, before time.Time, out *StrayList) error {
	if storage.LinkObject(o) || strings.Contains(key, `\`) {
		out.Links++
		return nil
	}
	if o.Kind != storage.KindDirectory {
		if !strayOld(key, o, before) || path.Base(key) == syspath.KeepMarker {
			return nil
		}
		out.Entries = append(out.Entries, strayEntry(key, o))
		return nil
	}
	if depth > maxWalkDepth {
		return nil
	}
	if out.cannotTell {
		out.Links++
		return nil
	}
	// ⚠ Asked, not read off the listing alone: a junction is listed as a plain
	// folder.
	switch link, err := storage.IsLink(ctx, drv, key); {
	case errors.Is(err, storage.ErrNotFound):
		return nil
	case link || errors.Is(err, storage.ErrUnsupported):
		out.Links++
		out.cannotTell = !link
		return nil
	case err != nil:
		return fmt.Errorf("trash: %q: %w", key, err)
	}
	objs, err := drv.List(ctx, key)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("trash: list %q: %w", key, err)
	}
	for _, c := range objs {
		if len(out.Entries) >= strayFolderMax || outOfTime(ctx) {
			out.Partial = true
			return nil
		}
		child, ok := strayKey(c, key)
		if !ok {
			continue
		}
		if owned, err := rows.standFor(ctx, child); err != nil {
			return err
		} else if owned {
			continue
		}
		if err := s.strayFiles(ctx, drv, rows, child, c, depth+1, before, out); err != nil {
			return err
		}
	}
	return nil
}

// Stray judges one key now, the way Strays judged it when it listed it: a
// restore, a purge or a delete may have changed the answer since. ErrNotStray
// when it is not one.
func (s *Service) Stray(ctx context.Context, storageID int64, key string) (StrayEntry, error) {
	// ⚠ A backslash is a separator to a storage on Windows or SMB:
	// `x\..\..\live` stays below the trash for path.Clean only.
	if key == "" || path.Clean(key) != key || !strings.HasPrefix(key, Prefix+"/") || strings.Contains(key, `\`) {
		return StrayEntry{}, ErrNotStray
	}
	drv, err := s.strayDriver(storageID)
	if err != nil {
		return StrayEntry{}, err
	}
	if err := strayWay(ctx, drv, key); err != nil {
		return StrayEntry{}, err
	}
	o, err := drv.Stat(ctx, key)
	if errors.Is(err, storage.ErrNotFound) {
		return StrayEntry{}, ErrNotStray
	}
	if err != nil {
		return StrayEntry{}, fmt.Errorf("trash: %q: %w", key, err)
	}
	before, err := s.strayBefore(ctx, storageID)
	if err != nil {
		return StrayEntry{}, err
	}
	if o.Kind != storage.KindFile || storage.LinkObject(o) || !strayOld(key, o, before) {
		return StrayEntry{}, ErrNotStray
	}
	if err := s.notOwned(ctx, storageID, key); err != nil {
		return StrayEntry{}, err
	}
	return strayEntry(key, o), nil
}

// strayWay refuses (ErrNotStray) a key with a link anywhere on the way to it,
// the trash folder first, or that is one. From the top down: what is below a
// link is not asked about.
func strayWay(ctx context.Context, drv storage.Driver, key string) error {
	at := Prefix
	below := strings.Split(strings.TrimPrefix(key, Prefix+"/"), "/")
	for i := -1; i < len(below); i++ {
		if i >= 0 {
			at += "/" + below[i]
		}
		link, err := storage.IsLink(ctx, drv, at)
		switch {
		case errors.Is(err, storage.ErrUnsupported):
			// A storage that cannot tell: only what lies directly in the trash,
			// which may still say that it is a link itself.
			if len(below) > 1 {
				return ErrNotStray
			}
		case link || errors.Is(err, storage.ErrNotFound):
			return ErrNotStray
		case err != nil:
			return fmt.Errorf("trash: %q: %w", at, err)
		}
	}
	return nil
}

// StrayPlace refuses (ErrSharedTrash) a storage whose trash folder another
// storage of this server also has, or whose trash folder is a link. Asked once
// per request, before Stray, PurgeStray and TakeStray.
func (s *Service) StrayPlace(ctx context.Context, storageID int64) error {
	drv, err := s.strayDriver(storageID)
	if err != nil {
		return err
	}
	link, err := storage.IsLink(ctx, drv, Prefix)
	if err != nil && !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, storage.ErrUnsupported) {
		return fmt.Errorf("trash: the trash folder: %w", err)
	}
	if link {
		return ErrSharedTrash
	}
	all, err := s.Store.ListStorages(ctx)
	if err != nil {
		return fmt.Errorf("trash: the other storages: %w", err)
	}
	mine := ""
	for _, st := range all {
		if st.ID == storageID {
			mine = storage.Place(st.Driver, st.ConfigJSON)
		}
	}
	if mine == "" {
		return fmt.Errorf("trash: storage %d is not there", storageID)
	}
	for _, st := range all {
		if st.ID == storageID {
			continue
		}
		at := storage.Place(st.Driver, st.ConfigJSON)
		if at == mine || strings.HasPrefix(at+"/", mine+"/"+Prefix+"/") {
			return ErrSharedTrash
		}
	}
	return nil
}

// PurgeStray deletes one stray for good. The caller holds the storage's row
// gate: the rows are asked about again right before the delete. The folders it
// leaves empty are TidyStrays'.
func (s *Service) PurgeStray(ctx context.Context, storageID int64, key string) error {
	if _, err := s.Stray(ctx, storageID, key); err != nil {
		return err
	}
	drv, err := s.strayDriver(storageID)
	if err != nil {
		return err
	}
	del, ok := drv.(storage.Deleter)
	if !ok {
		return ErrUnsupported
	}
	if err := strayWay(ctx, drv, key); err != nil {
		return err
	}
	if err := s.notOwned(ctx, storageID, key); err != nil {
		return err
	}
	if err := del.Delete(ctx, key); err != nil && !storage.Gone(err) {
		return fmt.Errorf("trash: delete %q: %w", key, err)
	}
	return nil
}

// TakeStray moves one stray out of the trash to dst, which the caller found
// free. The caller holds the storage's row gate and writes the row.
func (s *Service) TakeStray(ctx context.Context, storageID int64, key, dst string) error {
	if _, err := s.Stray(ctx, storageID, key); err != nil {
		return err
	}
	drv, err := s.strayDriver(storageID)
	if err != nil {
		return err
	}
	if err := strayWay(ctx, drv, key); err != nil {
		return err
	}
	if err := Relocate(ctx, drv, key, dst); err != nil {
		return fmt.Errorf("trash: take %q back: %w", key, err)
	}
	return nil
}

// TidyStrays removes the trash folders that keys, purged or taken a moment
// ago, left with nothing but keep markers in them. Best effort, once per
// folder, the deepest first, and never more than an empty folder
// (storage.RemoveEmptyDir): a storage that cannot do that keeps it.
func (s *Service) TidyStrays(ctx context.Context, storageID int64, keys []string) {
	drv, err := s.strayDriver(storageID)
	if err != nil {
		return
	}
	del, ok := drv.(storage.Deleter)
	if !ok {
		return
	}
	ctx = storage.WithTally(ctx, nil)
	seen := map[string]bool{}
	var dirs []string
	for _, key := range keys {
		for dir := path.Dir(key); strings.HasPrefix(dir, Prefix+"/") && !seen[dir]; dir = path.Dir(dir) {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	sort.SliceStable(dirs, func(i, j int) bool { return strings.Count(dirs[i], "/") > strings.Count(dirs[j], "/") })
	for _, dir := range dirs {
		if strayWay(ctx, drv, dir) != nil || s.notOwned(ctx, storageID, dir) != nil {
			continue
		}
		// What cannot be told from a link is not looked into either.
		if link, err := storage.IsLink(ctx, drv, dir); link || err != nil {
			continue
		}
		objs, err := drv.List(ctx, dir)
		if err != nil {
			continue
		}
		empty := true
		for _, o := range objs {
			empty = empty && o.Kind == storage.KindFile && !storage.LinkObject(o) && path.Base(strings.Trim(o.Name, "/")) == syspath.KeepMarker
		}
		if !empty {
			continue
		}
		if len(objs) > 0 {
			_ = del.Delete(ctx, dir+"/"+syspath.KeepMarker)
		}
		_ = storage.RemoveEmptyDir(ctx, drv, dir)
	}
}

func (s *Service) strayDriver(storageID int64) (storage.Driver, error) {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return nil, errors.New("trash: service not initialised")
	}
	return s.Resolver(storageID)
}

// strayBefore is the moment a key has to be older than: StrayGrace ago, or
// when the oldest delete still waiting or running on the storage was asked
// for - its keys are made after that, and it may take hours, or be carried on
// after a restart under the same key.
func (s *Service) strayBefore(ctx context.Context, storageID int64) (time.Time, error) {
	before := time.Now().Add(-StrayGrace)
	if s.DeletesSince == nil {
		return before, nil
	}
	since, waiting, err := s.DeletesSince(ctx, storageID)
	if err != nil {
		return time.Time{}, fmt.Errorf("trash: the deletes at work: %w", err)
	}
	// A minute for a database whose clock is not this machine's.
	if since = since.Add(-time.Minute); waiting && since.Before(before) {
		return since, nil
	}
	return before, nil
}

// trashRows answers which trash keys have an entry. Every question about that
// is asked here.
//
// ⚠⚠ A row's path is the key filex asked for, and what lies in the trash may
// have another name: a Windows disk or an SMB share drops a dot or a space at
// the end (storage.WindowsMade), a macOS disk gives the letters back
// decomposed. The key's time and random part is one delete's own, so the rows
// that share it are compared by what a disk may have made of their names
// (heldKey). In doubt a row stands for the file.
//
// The names are compared whatever the storage is: an SMB share finds an item by
// both names, and says of neither which it holds.
type trashRows struct {
	s         *Service
	storageID int64
	top       string          // the key directly in the trash that held is about
	held      map[string]bool // the rows of top's delete, by heldKey
}

// heldKey is what the names a disk may give one key have in common.
func heldKey(key string) string {
	return storage.Letters(storage.WindowsMadePath(strings.Trim(key, "/")))
}

// standFor reports whether a row stands for what lies at key itself, not for a
// folder it is in. An error is never "no row".
func (r *trashRows) standFor(ctx context.Context, key string) (bool, error) {
	name, _, below := strings.Cut(strings.TrimPrefix(key, Prefix+"/"), "/")
	stamp := keyStamp.FindString(name)
	if stamp == "" || !below {
		if has, err := r.s.hasRow(ctx, r.storageID, key); has || err != nil || stamp == "" {
			return has, err
		}
	}
	if r.top != name {
		paths, err := r.s.Store.ListPathsFrom(ctx, r.storageID, Prefix+"/"+stamp)
		if err != nil {
			return false, fmt.Errorf("trash: the rows of %q: %w", name, err)
		}
		held := make(map[string]bool, len(paths))
		for _, p := range paths {
			held[heldKey(p)] = true
		}
		r.top, r.held = name, held
	}
	return r.held[heldKey(key)], nil
}

// notOwned is ErrNotStray when a row stands for key or for a folder it is in.
func (s *Service) notOwned(ctx context.Context, storageID int64, key string) error {
	rows := &trashRows{s: s, storageID: storageID}
	for at := key; at != Prefix; at = path.Dir(at) {
		if owned, err := rows.standFor(ctx, at); err != nil {
			return err
		} else if owned {
			return ErrNotStray
		}
	}
	return nil
}

// hasRow reports whether the catalogue has any row at key, deleted or not.
func (s *Service) hasRow(ctx context.Context, storageID int64, key string) (bool, error) {
	n, err := s.Store.GetNodeByPathIncludingDeleted(ctx, storageID, pathkey.Hash(storageID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("trash: the row at %q: %w", key, err)
	}
	return n != nil, nil
}

// outOfTime: two seconds are left for the answer.
func outOfTime(ctx context.Context) bool {
	end, ok := ctx.Deadline()
	return ctx.Err() != nil || (ok && time.Until(end) < 2*time.Second)
}

// strayKey is o's key, o being listed in dir; false for anything that does not
// lie directly in it.
func strayKey(o storage.Object, dir string) (string, bool) {
	name := strings.Trim(o.Name, "/")
	if p := strings.Trim(o.Path, "/"); p != "" {
		// An object store may list the folder's own marker inside it.
		if path.Dir(p) != dir {
			return "", false
		}
		name = path.Base(p)
	}
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
		return "", false
	}
	return dir + "/" + name, true
}

// keyStamp is the time and random part NewKey begins a trash key with.
var keyStamp = regexp.MustCompile(`^(\d{9,11})-[0-9a-f]{6}__`)

// strayTime is when what lies at key was deleted, as far as anything says.
func strayTime(key string, o storage.Object) (time.Time, bool) {
	top, _, _ := strings.Cut(strings.TrimPrefix(key, Prefix+"/"), "/")
	if m := keyStamp.FindStringSubmatch(top); m != nil {
		if sec, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return time.Unix(sec, 0).UTC(), true
		}
	}
	if o.Mtime.IsZero() {
		return time.Time{}, false
	}
	return o.Mtime.UTC(), true
}

// strayOld: a key that says nothing about its age was not made by a delete of
// filex, so no delete is at work on it.
func strayOld(key string, o storage.Object, before time.Time) bool {
	at, known := strayTime(key, o)
	return !known || at.Before(before)
}

func strayEntry(key string, o storage.Object) StrayEntry {
	e := StrayEntry{Key: key, Path: nameInTrash(key), Size: o.Size}
	e.Name = path.Base(e.Path)
	if at, known := strayTime(key, o); known {
		e.DeletedAt = &at
	}
	return e
}
