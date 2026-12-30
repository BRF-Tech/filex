package ondemand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/cloudfiles"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/regfile"
)

// Settle is how long a new or edited file must have been left alone before
// it is uploaded: a program saving it may still be writing.
var Settle = 3 * time.Second

// now is the clock; tests move it.
var now = time.Now

// writtenAMomentAgo reports whether a file last modified at mod is left for
// a later pass: changed less than Settle before the clock. A modification
// time ahead of the clock (a file from a machine or a camera whose clock runs
// ahead, an archive that kept a later date) is not a moment ago, and waiting
// for it would hold the file until the clock passes that date: it is
// uploaded at once (task #466).
func writtenAMomentAgo(mod time.Time) bool {
	d := now().Sub(mod)
	return d >= 0 && d < Settle
}

// local is what a directory entry is to the platform.
type local struct {
	path string
	name string
	info os.FileInfo
	st   cloudfiles.State
	id   *Identity // nil for an ordinary item or an unreadable identity
}

func (p *Provider) readLocal(dir string) ([]local, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]local, 0, len(entries))
	for _, e := range entries {
		if filesync.IgnoredName(e.Name()) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		st, err := p.P.State(path)
		if err != nil {
			p.report(Event{Code: "ondemand.state_failed", Path: path, Params: map[string]any{"error": err.Error()}})
			continue
		}
		l := local{path: path, name: e.Name(), info: info, st: st}
		if st.Placeholder {
			if id, err := DecodeIdentity(st.Identity); err == nil {
				l.id = &id
			}
		}
		out = append(out, l)
	}
	return out, nil
}

// skipped reports whether path belongs to something else (a kept pair
// inside the root): Provider.Skip decides.
func (p *Provider) skipped(path string) bool { return p.Skip != nil && p.Skip(path) }

// walkPopulated calls fn for the root and every folder below it whose
// listing is here (a populated placeholder folder, or an ordinary folder
// made here), parents before children; pinned says whether the folder is
// marked "Always keep on this device" (itself or from above). A folder
// Windows has not listed yet is not visited: nobody has seen it, so there
// is nothing to keep in step (Scan lists a pinned one first).
func (p *Provider) walkPopulated(ctx context.Context, fn func(dir string, pinned bool) error) error {
	var visit func(dir string, pinned bool) error
	visit = func(dir string, pinned bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(dir, pinned); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if !e.IsDir() || filesync.IgnoredName(e.Name()) {
				continue
			}
			sub := filepath.Join(dir, e.Name())
			if p.skipped(sub) {
				continue
			}
			st, err := p.P.State(sub)
			if err != nil || (st.Placeholder && st.Partial) {
				continue
			}
			if err := visit(sub, pinnedBelow(pinned, st)); err != nil {
				return err
			}
		}
		return nil
	}
	st, _ := p.P.State(p.Root)
	return visit(p.Root, st.Pinned)
}

// pinnedBelow is whether an item counts as pinned: its own mark, or its
// folder's when it has none of its own.
func pinnedBelow(parent bool, st cloudfiles.State) bool {
	return st.Pinned || (parent && !st.Unpinned)
}

// Refresh brings the placeholders of the listed folders in dirs (every
// listed folder when dirs is empty) in step with the server. Run it only
// with an empty queue: a rename or delete made here that the server has
// not seen yet would otherwise look like a server change and be undone.
func (p *Provider) Refresh(ctx context.Context, dirs []string) error {
	if p.busy() {
		return errBusy
	}
	dirs = append(dirs, p.takeChanged()...)
	if len(dirs) == 0 {
		return p.walkPopulated(ctx, func(dir string, _ bool) error { return p.refreshDir(ctx, dir) })
	}
	seen := map[string]bool{}
	for _, d := range dirs {
		if seen[d] {
			continue
		}
		seen[d] = true
		if st, err := p.P.State(d); err == nil && st.Placeholder && st.Partial {
			continue // not listed here: Windows lists it fresh when opened
		}
		if err := p.refreshDir(ctx, d); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// errBusy: a change made here is on its way to the server; the refresh
// waits for the next tick rather than undo it.
var errBusy = errors.New("ondemand: changes here are on their way to the server")

func (p *Provider) refreshDir(ctx context.Context, dir string) error {
	if p.skipped(dir) {
		return nil
	}
	remote, err := p.remoteOf(dir, nil)
	if err != nil {
		return err
	}
	l, err := p.list(ctx, remote)
	if errors.Is(err, ErrNotFound) {
		return nil // the folder itself went: its parent's refresh handles it
	}
	if err != nil {
		return err
	}
	locals, err := p.readLocal(dir)
	if err != nil {
		return err
	}
	byServer := map[string]local{}
	taken := map[string]bool{}
	for _, lc := range locals {
		taken[localname.Key(lc.name, p.goos())] = true
		if lc.st.Placeholder {
			byServer[p.serverName(lc.name, lc.id)] = lc
		}
	}
	// Listing took a round trip: anything done here meanwhile wins.
	if p.busy() {
		return errBusy
	}
	listed := map[string]bool{}
	var fresh []Entry
	for _, e := range l.Entries {
		if e.E2E {
			continue
		}
		listed[e.Name] = true
		lc, ok := byServer[e.Name]
		if !ok {
			fresh = append(fresh, e)
			continue
		}
		if lc.id == nil || lc.id.Dir != e.Dir || e.Dir || lc.id.sameSignature(e) {
			continue
		}
		if !lc.st.InSync {
			continue // edited here too: Scan's upload finds the conflict
		}
		ph, err := placeholderFor(lc.name, e, l.ReadOnly)
		if err != nil {
			continue
		}
		if err := p.P.UpdatePlaceholder(lc.path, ph, cloudfiles.UpdateOptions{Dehydrate: lc.st.OnDisk > 0, MarkInSync: true}); err != nil {
			p.report(Event{Code: "ondemand.update_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
			continue
		}
		p.report(Event{Code: "ondemand.updated", Path: lc.path})
		if lc.st.Pinned {
			p.hydrate(lc.path)
		}
	}
	for name, lc := range byServer {
		if listed[name] {
			continue
		}
		p.goneOnServer(ctx, lc)
	}
	for _, ph := range p.placeholders(dir, remote, &Listing{Entries: fresh, ReadOnly: l.ReadOnly}, taken) {
		if err := p.P.CreatePlaceholder(dir, ph); err != nil {
			p.report(Event{Code: "ondemand.create_failed", Path: filepath.Join(dir, ph.Name), Params: map[string]any{"error": err.Error()}})
			continue
		}
		p.report(Event{Code: "ondemand.added", Path: filepath.Join(dir, ph.Name)})
	}
	return nil
}

// goneOnServer handles a placeholder whose server item is gone: removed
// here when nothing local would be lost, otherwise kept (an edit beats a
// delete) and uploaded back.
func (p *Provider) goneOnServer(ctx context.Context, lc local) {
	if lc.info.IsDir() {
		if keep := p.unsyncedBelow(lc.path); keep != "" {
			// Something here is not on the server: the folder comes back
			// there, its in-sync files go at its own refresh, and what was
			// changed here is uploaded into it.
			if remote, err := p.remoteOf(lc.path, nil); err == nil {
				if err := p.R.Mkdir(ctx, remote); err != nil {
					p.report(Event{Code: "ondemand.upload_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
				}
			}
			p.report(Event{Code: "ondemand.kept_folder", Path: lc.path, Params: map[string]any{"because": keep}})
			return
		}
		if err := p.selfDo(lc.path, func() error { return p.osRemove(lc.path) }); err != nil {
			p.report(Event{Code: "ondemand.remove_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
			return
		}
		p.report(Event{Code: "ondemand.removed_here", Path: lc.path})
		return
	}
	if lc.st.InSync || lc.st.OnDisk == 0 {
		if err := p.selfDo(lc.path, func() error { return p.osRemove(lc.path) }); err != nil {
			p.report(Event{Code: "ondemand.remove_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
			return
		}
		p.report(Event{Code: "ondemand.removed_here", Path: lc.path})
		return
	}
	remote, err := p.remoteOf(lc.path, nil)
	if err != nil {
		return
	}
	e, err := p.R.Upload(ctx, lc.path, remote, "none")
	if err != nil {
		p.report(Event{Code: "ondemand.upload_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
		return
	}
	p.settled(lc.path, lc.name, e)
	p.report(Event{Code: "ondemand.kept_edit", Path: lc.path})
}

// unsyncedBelow names the first thing under dir that is not exactly what
// the server had ("" when there is none).
func (p *Provider) unsyncedBelow(dir string) string {
	found := ""
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || found != "" || path == dir {
			return nil
		}
		if filesync.IgnoredName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		st, err := p.P.State(path)
		switch {
		case err != nil:
			found = path
		case !st.Placeholder:
			found = path
		case !d.IsDir() && !st.InSync && st.OnDisk > 0:
			found = path
		case d.IsDir() && st.Partial:
			// Not listed here: nothing below it is on this disk, and
			// reading it would ask the server (see removeTree).
			return filepath.SkipDir
		}
		return nil
	})
	return found
}

// Scan carries what happened here to the server, over every listed folder:
// new files and folders are uploaded and become placeholders in sync,
// edited files are uploaded (both kept when the server changed too), files
// marked "Always keep on this device" are downloaded and files marked
// "Free up space" give their space back.
func (p *Provider) Scan(ctx context.Context) error {
	return p.walkPopulated(ctx, func(dir string, pinned bool) error {
		locals, err := p.readLocal(dir)
		if err != nil {
			return nil
		}
		for _, lc := range locals {
			if err := ctx.Err(); err != nil {
				return err
			}
			if p.skipped(lc.path) {
				continue
			}
			p.scanOne(ctx, lc, pinnedBelow(pinned, lc.st))
		}
		return nil
	})
}

func (p *Provider) scanOne(ctx context.Context, lc local, pinned bool) {
	if !lc.st.Placeholder && p.storageLevel(lc.path) {
		p.storageFolder(ctx, lc)
		return
	}
	switch {
	case !lc.st.Placeholder && lc.info.IsDir():
		p.uploadFolder(ctx, lc)
	case !lc.st.Placeholder:
		if writtenAMomentAgo(lc.info.ModTime()) {
			p.markUnsettled()
			return
		}
		p.uploadNew(ctx, lc)
	case lc.info.IsDir():
		// A pinned folder Windows has not listed is listed now, so the
		// walk reaches its files and keeps them.
		if pinned && lc.st.Partial {
			if err := p.Populate(ctx, lc.path); err != nil {
				p.report(Event{Code: "ondemand.list_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
			}
		}
	case !lc.st.InSync && lc.st.OnDisk > 0:
		if writtenAMomentAgo(lc.info.ModTime()) {
			p.markUnsettled()
			return
		}
		p.uploadEdit(ctx, lc)
	case pinned && (lc.st.Partial || lc.st.OnDisk < lc.info.Size()):
		p.hydrate(lc.path)
	case lc.st.Unpinned && lc.st.OnDisk > 0 && lc.st.InSync:
		p.FreeUnpinned(lc.path)
	}
}

// Waiting is a file or folder made or changed here that is not on the server.
type Waiting struct {
	Remote string
	Dir    bool
	New    bool
	Mod    time.Time
}

// Waiting lists what the next Scan would send, over the listed folders. It
// asks nobody but this disk, so a process that does not host the root may
// call it, on a Provider of Root, Remote, P and Skip alone. A new folder is
// said by what is in it, an empty one by itself.
func (p *Provider) Waiting(ctx context.Context) ([]Waiting, error) {
	var out []Waiting
	made := map[string]Waiting{} // new folders with nothing in them so far, by path
	err := p.walkPopulated(ctx, func(dir string, _ bool) error {
		locals, err := p.readLocal(dir)
		if err != nil {
			return nil
		}
		for _, lc := range locals {
			if p.skipped(lc.path) || !lc.st.Placeholder && p.storageLevel(lc.path) {
				continue
			}
			w := Waiting{Dir: lc.info.IsDir(), New: !lc.st.Placeholder, Mod: lc.info.ModTime()}
			if !w.New && (w.Dir || lc.st.InSync || lc.st.OnDisk == 0) {
				continue
			}
			if w.Remote, err = p.remoteOf(lc.path, nil); err != nil {
				continue
			}
			delete(made, dir)
			if w.Dir {
				made[lc.path] = w
				continue
			}
			out = append(out, w)
		}
		return nil
	})
	for _, w := range made {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Remote < out[j].Remote })
	return out, err
}

// FreeUnpinned gives back the space of the file at path when it is marked
// "Free up space" (unpinned), its bytes are here and they are the server's
// (in sync). Explorer's verb and attrib +U mark files that way, and so does
// Windows for another program's CfDehydratePlaceholder on a root registered
// without auto-dehydration, which then waits, with no limit, until the file
// is freed (lab run 48262352009, #432). The host calls it for every change
// Windows reports, paused or not: it touches nothing on the server. Scan
// calls it too, for what happened while nothing was connected.
func (p *Provider) FreeUnpinned(path string) {
	p.freeMu.Lock()
	defer p.freeMu.Unlock()
	st, err := p.P.State(path)
	if err != nil || !st.Placeholder || !st.Unpinned || st.OnDisk == 0 || !st.InSync {
		return
	}
	if fi, err := os.Lstat(path); err != nil || fi.IsDir() {
		return
	}
	if err := p.P.Dehydrate(path); err != nil {
		p.report(Event{Code: "ondemand.dehydrate_failed", Path: path, Params: map[string]any{"error": err.Error()}})
		return
	}
	// "Free up space" is done; the file opens (and comes back) as any
	// other, so the request is cleared rather than repeated.
	_ = p.P.SetPin(path, cloudfiles.PinUnspecified, false)
	p.report(Event{Code: "ondemand.freed", Path: path})
}

func (p *Provider) hydrate(path string) {
	if err := p.P.Hydrate(path); err != nil {
		p.report(Event{Code: "ondemand.hydrate_failed", Path: path, Params: map[string]any{"error": err.Error()}})
		return
	}
	p.report(Event{Code: "ondemand.kept", Path: path})
}

// uploadFolder creates a folder made here on the server and makes it a
// placeholder whose listing is here (its contents follow in the same walk).
func (p *Provider) uploadFolder(ctx context.Context, lc local) {
	remote, err := p.remoteOf(lc.path, nil)
	if err != nil {
		return
	}
	if err := p.R.Mkdir(ctx, remote); err != nil {
		p.report(Event{Code: "ondemand.upload_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
		return
	}
	if !p.convertFolder(lc) {
		return
	}
	p.report(Event{Code: "ondemand.uploaded", Path: lc.path, Params: map[string]any{"dir": true}})
}

// convertFolder makes the ordinary folder lc a placeholder whose listing is
// here, named lc.name; false (said as ondemand.convert_failed when Windows
// refuses) leaves it as it was.
func (p *Provider) convertFolder(lc local) bool {
	b, err := Identity{Name: lc.name, Dir: true}.Encode()
	if err != nil {
		return false
	}
	if err := p.P.Convert(lc.path, b, true, false); err != nil {
		p.report(Event{Code: "ondemand.convert_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
		return false
	}
	return true
}

// uploadNew uploads a file made here; a name the server already has keeps
// both (the local file takes a conflict name on both sides), unless the two
// are the same: a folder taken out of sync and turned on again still holds
// what had been downloaded.
func (p *Provider) uploadNew(ctx context.Context, lc local) {
	remote, err := p.remoteOf(lc.path, nil)
	if err != nil {
		return
	}
	e, err := p.R.Upload(ctx, lc.path, remote, "none")
	if errors.Is(err, ErrChanged) {
		if same := p.sameOnServer(ctx, lc.path, remote); same != nil {
			_ = p.convert(lc.path, lc.name, same)
			return
		}
		p.keepBoth(ctx, lc, false)
		return
	}
	if err != nil {
		p.report(Event{Code: "ondemand.upload_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
		return
	}
	if err := p.convert(lc.path, lc.name, e); err != nil {
		return
	}
	p.report(Event{Code: "ondemand.uploaded", Path: lc.path})
}

// sameOnServer is the server's file at remote when it holds the very bytes
// of the file at path, nil otherwise (also when that cannot be told). Only
// files of one size are read, and only as far as they agree.
func (p *Provider) sameOnServer(ctx context.Context, path, remote string) *Entry {
	before, err := os.Stat(path)
	if err != nil {
		return nil
	}
	e, err := p.R.Stat(ctx, remote)
	if err != nil || e.Dir || e.E2E || e.Size != before.Size() {
		return nil
	}
	f, err := regfile.OpenShared(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	for off := int64(0); off < e.Size; {
		n := min(p.block(), e.Size-off)
		theirs, err := p.R.ReadRange(ctx, remote, off, n)
		if err != nil || len(theirs) == 0 || int64(len(theirs)) > n {
			return nil
		}
		ours := make([]byte, len(theirs))
		if _, err := io.ReadFull(f, ours); err != nil || !bytes.Equal(ours, theirs) {
			return nil
		}
		off += int64(len(theirs))
	}
	// Neither side may have changed while they were compared.
	after, err := os.Stat(path)
	if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil
	}
	if now, err := p.R.Stat(ctx, remote); err != nil || now.Size != e.Size || now.MTime != e.MTime {
		return nil
	}
	return e
}

// uploadEdit uploads an edited placeholder, on the condition that the
// server still has the version it was made from.
func (p *Provider) uploadEdit(ctx context.Context, lc local) {
	if lc.id == nil {
		return
	}
	// Windows takes the mark off a file that is only renamed or moved.
	if lc.info.Size() == lc.id.Size && lc.info.ModTime().UnixMilli() == lc.id.MTime {
		if err := p.P.SetInSync(lc.path, true); err != nil {
			p.report(Event{Code: "ondemand.update_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
		}
		return
	}
	remote, err := p.remoteOf(lc.path, nil)
	if err != nil {
		return
	}
	e, err := p.R.Upload(ctx, lc.path, remote, lc.id.Expect())
	if errors.Is(err, ErrChanged) {
		if _, serr := p.R.Stat(ctx, remote); errors.Is(serr, ErrNotFound) {
			// Deleted on the server meanwhile: an edit beats a delete.
			e, err = p.R.Upload(ctx, lc.path, remote, "none")
		} else if e = p.sameOnServer(ctx, lc.path, remote); e != nil {
			err = nil // the same change was made there
		} else {
			p.keepBoth(ctx, lc, true)
			return
		}
	}
	if err != nil {
		p.report(Event{Code: "ondemand.upload_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
		return
	}
	p.settled(lc.path, lc.name, e)
	p.report(Event{Code: "ondemand.uploaded", Path: lc.path})
}

// settled records the server's answer to an upload on the placeholder:
// its identity is the new version and it is in sync.
func (p *Provider) settled(path, localName string, e *Entry) {
	ent := Entry{Name: p.serverName(localName, nil)}
	if e != nil {
		ent = *e
	}
	b, err := identityOf(ent, false).Encode()
	if err != nil {
		return
	}
	if err := p.P.UpdatePlaceholder(path, cloudfiles.Placeholder{Name: localName, Identity: b}, cloudfiles.UpdateOptions{KeepMetadata: true, MarkInSync: true}); err != nil {
		p.report(Event{Code: "ondemand.update_failed", Path: path, Params: map[string]any{"error": err.Error()}})
	}
}

// convert makes an uploaded ordinary file a placeholder in sync.
func (p *Provider) convert(path, localName string, e *Entry) error {
	ent := Entry{Name: localName}
	if e != nil {
		ent = *e
	}
	b, err := identityOf(ent, false).Encode()
	if err != nil {
		return err
	}
	if err := p.P.Convert(path, b, true, false); err != nil {
		p.report(Event{Code: "ondemand.convert_failed", Path: path, Params: map[string]any{"error": err.Error()}})
		return err
	}
	return nil
}

// keepBoth: the server has another version under this name. The local
// file is renamed to a conflict name, uploaded under it and kept as a
// placeholder in sync; the next refresh brings the server's version back
// under the original name. Nothing is overwritten on either side.
func (p *Provider) keepBoth(ctx context.Context, lc local, wasPlaceholder bool) {
	name := conflictName(lc.name, now())
	doc, docErr := p.remoteOf(lc.path, nil) // by the identity it still has here
	target := filepath.Join(filepath.Dir(lc.path), name)
	if _, err := os.Lstat(target); err == nil {
		return // a conflict copy from this very minute: next pass
	}
	p.markSelf(target)
	if err := p.selfDo(lc.path, func() error { return p.osRename(lc.path, target) }); err != nil {
		p.report(Event{Code: "ondemand.conflict_failed", Path: lc.path, Params: map[string]any{"error": err.Error()}})
		return
	}
	remote, err := p.remoteOf(target, nil)
	if err == nil && wasPlaceholder {
		// The renamed file still carries the old identity, whose server
		// name would win in remoteOf: the conflict name is what it is now.
		remote = joinRemote(parentRemote(remote), name)
	}
	if err != nil {
		return
	}
	e, err := p.R.Upload(ctx, target, remote, "none")
	if err != nil {
		p.report(Event{Code: "ondemand.upload_failed", Path: target, Params: map[string]any{"error": err.Error()}})
		return
	}
	if wasPlaceholder {
		p.settled(target, name, e)
	} else {
		err = p.convert(target, name, e)
	}
	// ⚠ Only now: it asks the server, and an edit made while that takes its
	// time would be marked as in sync by the lines above.
	if docErr == nil {
		p.R.ConflictKept(ctx, doc, remote[strings.LastIndexByte(remote, '/')+1:], false)
	}
	if err != nil {
		return
	}
	p.report(Event{Code: "ondemand.conflict", Path: target, Params: map[string]any{"original": lc.path}})
	p.markChanged(filepath.Dir(lc.path))
}

// conflictName is `<stem> (conflict <date> <time>)<ext>` (localname.Conflict).
func conflictName(name string, t time.Time) string { return localname.Conflict(name, t, 1) }

// Populate lists a folder Windows has not listed yet and marks it listed
// (what "Always keep on this device" on such a folder needs: its files
// must exist before they can be downloaded). Reading the folder from this
// process may already make Windows ask for the listing (FETCH_PLACEHOLDERS,
// answered by this provider); what is still missing after that is created
// here.
func (p *Provider) Populate(ctx context.Context, dir string) error {
	st, err := p.P.State(dir)
	if err != nil {
		return err
	}
	if !st.Placeholder || !st.Partial {
		return nil
	}
	locals, err := p.readLocal(dir)
	if err != nil {
		return err
	}
	if st, err = p.P.State(dir); err != nil || !st.Partial {
		return err
	}
	remote, err := p.remoteOf(dir, nil)
	if err != nil {
		return err
	}
	l, err := p.list(ctx, remote)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for _, lc := range locals {
		taken[localname.Key(lc.name, p.goos())] = true
	}
	for _, ph := range p.placeholders(dir, remote, l, taken) {
		if err := p.P.CreatePlaceholder(dir, ph); err != nil {
			return fmt.Errorf("ondemand: %s: %w", filepath.Join(dir, ph.Name), err)
		}
	}
	return p.P.UpdatePlaceholder(dir, cloudfiles.Placeholder{Name: filepath.Base(dir), Dir: true, Identity: st.Identity}, cloudfiles.UpdateOptions{KeepMetadata: true, Populated: true})
}

// storageFolder handles an ordinary item directly in a root that shows
// storages. A folder named like a storage is the filex folder's own layout
// from before (a kept folder lives at <root>/<storage>/<path>): it becomes
// that storage's placeholder folder, its contents stay as they are and the
// rest of the storage is shown beside them at the next refresh. Anything
// else cannot go to the server (nothing sits beside the storages) and is
// reported once.
func (p *Provider) storageFolder(ctx context.Context, lc local) {
	if lc.info.IsDir() && p.isStorage(ctx, lc.name) {
		if !p.convertFolder(lc) {
			return
		}
		p.report(Event{Code: "ondemand.storage_adopted", Path: lc.path})
		p.markChanged(lc.path)
		return
	}
	p.mu.Lock()
	if p.told == nil {
		p.told = map[string]bool{}
	}
	told := p.told[lc.path]
	p.told[lc.path] = true
	p.mu.Unlock()
	if !told {
		p.report(Event{Code: "ondemand.beside_storages", Path: lc.path})
	}
}

// isStorage reports whether name is one of the storages the root shows.
func (p *Provider) isStorage(ctx context.Context, name string) bool {
	if len(p.Storages) > 0 {
		for _, s := range p.Storages {
			if s == name {
				return true
			}
		}
		return false
	}
	l, err := p.R.List(ctx, "")
	if err != nil {
		return false
	}
	for _, e := range l.Entries {
		if e.Name == name {
			return true
		}
	}
	return false
}

// localOf is the local folder that shows the server folder remote, found
// by walking down from the root through folders whose listing is here
// (never reading one that is not: see removeTree). ok is false when the
// folder is not shown here, or not listed yet.
func (p *Provider) localOf(remote string) (string, bool) {
	var segs []string
	if p.Remote == "" {
		i := strings.Index(remote, "://")
		if i < 0 {
			return "", false
		}
		segs = append(segs, remote[:i])
		if rel := strings.Trim(remote[i+3:], "/"); rel != "" {
			segs = append(segs, strings.Split(rel, "/")...)
		}
	} else {
		base := p.Remote
		if !strings.HasSuffix(base, "/") {
			base += "/"
		}
		switch {
		case remote == base || remote+"/" == base:
		case strings.HasPrefix(remote, base):
			if rel := strings.Trim(remote[len(base):], "/"); rel != "" {
				segs = strings.Split(rel, "/")
			}
		default:
			return "", false
		}
	}
	dir := p.Root
	for _, seg := range segs {
		if st, err := p.P.State(dir); err != nil || (st.Placeholder && st.Partial) {
			return "", false
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return "", false
		}
		next := ""
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if p.serverName(e.Name(), p.identityAt(path)) == seg {
				next = path
				break
			}
		}
		if next == "" {
			return "", false
		}
		dir = next
	}
	return dir, true
}
