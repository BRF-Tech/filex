package mountfs

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/unsaved"
)

// What a crash leaves of a file being written.
//
// The spool of a file lies in the folder for what was not saved, and a record
// says what it is before the first byte a program writes into it
// (internal/unsaved). The record goes when the server has the file or the file
// is deleted; what a killed process or a computer without power leaves is found
// by the next mount and by `filex mount recover` (recover.go).
//
// ⚠ A record that cannot be written stops no program: the file is saved as ever,
// and only a crash would lose it.

// home is this mount's folder for spools, nil when there is none to be had.
func (f *FS) home() *unsaved.Dir {
	f.homeMu.Lock()
	defer f.homeMu.Unlock()
	if f.homeDir == nil {
		d, err := unsaved.Open(f.cfg.UnsavedDir, f.cfg.SpoolDir)
		if err != nil {
			slog.Warn("mount: a crash would lose what is not uploaded yet: there is no folder to write it down in", "err", err)
			return nil
		}
		f.homeDir = d
	}
	return f.homeDir
}

// leaveHome gives the folder back, at the end of the mount.
func (f *FS) leaveHome() {
	f.homeMu.Lock()
	defer f.homeMu.Unlock()
	if f.homeDir != nil {
		f.homeDir.Close()
		f.homeDir = nil
	}
}

// writes comes before the spool changes. The caller holds wr.
func (c *content) writes() {
	c.mu.Lock()
	it, sp, gone := c.item, c.spool, c.gone
	c.mu.Unlock()
	if it != nil {
		err := it.Writing()
		if err == nil {
			return
		}
		// ⚠ A record that calls half a file whole is worse than none.
		slog.Warn("mount: the record of a file being written is given up", "err", err)
		c.unrecord()
		sp.id = ""
		return
	}
	if !gone {
		c.record()
	}
}

// record writes down what c is, when nothing is yet. The caller holds wr, or is
// c's only holder.
func (c *content) record() {
	sp := c.spool
	if sp.id == "" {
		return
	}
	home := c.fs.home()
	if home == nil {
		return
	}
	it, err := home.Record(c.entry(), slices.Clone(sp.key), sp.seals(), sp.hides())
	if err != nil {
		slog.Warn("mount: a crash would lose a file that is being written: it could not be written down", "err", err)
		return
	}
	c.mu.Lock()
	c.item = it
	c.mu.Unlock()
	c.moved() // it may have been named meanwhile
}

func (c *content) entry() unsaved.Entry {
	f := c.fs
	remote, _ := f.remoteOf(c.called())
	c.mu.Lock()
	defer c.mu.Unlock()
	e := unsaved.Entry{
		ID: c.spool.id, Server: f.cfg.Server, Account: f.cfg.Account, AccountName: f.cfg.AccountName,
		Remote: remote, There: c.there, Base: c.ver, BaseSum: c.baseSum, Since: time.Now(),
	}
	if folder := c.spool.folder; folder != nil {
		e.Folder = folder.Root()
	}
	return e
}

// seals and hides are what a record of the spool needs of its folder.
func (s *spool) seals() unsaved.Seal {
	if s.folder == nil {
		return nil
	}
	return func(dir, name string, b []byte) error {
		return s.folder.Keep(dir, name, bytes.NewReader(b), int64(len(b)))
	}
}

func (s *spool) hides() bool { return s.folder != nil && s.folder.HidesNames() }

// settle has the spool whole on this computer's disk, before it is uploaded.
// The caller holds wr.
func (c *content) settle() {
	c.mu.Lock()
	it, sp, size := c.item, c.spool, c.size
	c.mu.Unlock()
	if it == nil && size == 0 && sp != nil {
		// Written down before the first byte, and here none comes: an empty
		// file is a file as well.
		c.record()
		c.mu.Lock()
		it = c.item
		c.mu.Unlock()
	}
	if it == nil || it.IsReady() {
		return
	}
	err := sp.sync()
	if err == nil {
		err = it.Ready(size, sp.index())
	}
	if err != nil {
		slog.Warn("mount: a crash would lose a file that is being uploaded", "err", err)
	}
	c.mu.Lock()
	c.ended.Broadcast()
	c.mu.Unlock()
}

// unrecord: there is nothing to recover of c any more.
func (c *content) unrecord() {
	c.mu.Lock()
	it := c.item
	c.item = nil
	c.mu.Unlock()
	if it != nil {
		it.Drop()
	}
}

// moved has the record go by the name the file has now.
func (c *content) moved() {
	c.mu.Lock()
	it := c.item
	c.mu.Unlock()
	if it == nil {
		return
	}
	remote, _ := c.fs.remoteOf(c.called())
	if err := it.Move(remote); err != nil {
		slog.Warn("mount: the record of a file being written has its old name", "err", err)
	}
}

// safeWithin is how long KeepMeanwhile waits for the disk.
const safeWithin = time.Minute

// KeepMeanwhile returns once what h's upload has not brought to the server yet
// would outlive this process: a program is about to be told that it is saved.
func (h *File) KeepMeanwhile() {
	if h.own != nil {
		return
	}
	c := h.c
	ctx, cancel := context.WithTimeout(context.Background(), safeWithin)
	defer cancel()
	defer context.AfterFunc(ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.ended.Broadcast()
	})()
	c.mu.Lock()
	defer c.mu.Unlock()
	for ctx.Err() == nil && c.ending > 0 && c.dirty && !c.gone && c.item != nil && !c.item.IsReady() {
		c.ended.Wait()
	}
}

// called is what a person calls the file: the document it is a new copy of,
// when a program has said so (MeantFor).
func (c *content) called() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.meant != "" {
		return c.meant
	}
	return c.path
}

// MeantFor is told that the file at p gets the name doc once it has arrived.
// What is said and kept of it goes by that name.
func (f *FS) MeantFor(p, doc string) {
	f.openMu.Lock()
	c := f.current[normalize(p)]
	f.openMu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	c.meant = normalize(doc)
	c.mu.Unlock()
	c.moved()
}

// TellLeft tells the person of the files of this account an earlier mount did
// not live to upload, until they have decided about them.
func (f *FS) TellLeft(ctx context.Context) {
	var left []LeftFile
	for _, l := range f.Left(ctx, true) {
		if l.Problem == ProblemAccount {
			continue
		}
		if l.Problem == ProblemUnreadable {
			// Nobody can do anything about it: it is said once.
			f.tellPerson(Notice{Kind: NoticeLeft, Path: l.Path, Folder: l.Folder,
				Text: srvtext.Text(f.cfg.Lang, "server.mount.left_unreadable", srvtext.Vars{"path": l.name(), "time": l.when()})})
			_, _ = f.Recover(ctx, Recovery{ID: l.ID, Action: RecoverDiscard})
			continue
		}
		left = append(left, l)
	}
	switch len(left) {
	case 0:
	case 1:
		l := left[0]
		f.tellPerson(Notice{Kind: NoticeLeft, Path: l.Path, Folder: l.Folder, Actions: []NoticeAction{ActionRecover},
			Text: srvtext.Text(f.cfg.Lang, "server.mount.left", srvtext.Vars{"path": l.name(), "time": l.when()})})
	default:
		names := make([]string, 0, 4)
		for _, l := range left[:min(3, len(left))] {
			names = append(names, l.name())
		}
		if len(left) > len(names) {
			names = append(names, "…")
		}
		f.tellPerson(Notice{Kind: NoticeLeft, Actions: []NoticeAction{ActionRecover},
			Text: srvtext.Text(f.cfg.Lang, "server.mount.left_files", srvtext.Vars{"count": strconv.Itoa(len(left)), "names": strings.Join(names, ", ")})})
	}
}

// name is what a person calls the file.
func (l LeftFile) name() string {
	switch {
	case l.Path != "":
		return l.Path
	case l.Remote != "":
		return l.Remote
	}
	return l.Folder
}

func (l LeftFile) when() string { return l.Since.Local().Format("2006-01-02 15:04") }

// ─────────────────────────── what is on its way ───────────────────────────

// UploadState is where a file is on its way to the server.
type UploadState string

const (
	// UploadOpen: a program has the file open and has written to it. It is
	// uploaded when that saves or closes it.
	UploadOpen UploadState = "open"
	// UploadQueued: its upload is about to begin, or to be tried again.
	UploadQueued UploadState = "queued"
	UploadGoing  UploadState = "uploading"
	// UploadFailed: the last try failed, and a program still has it open.
	UploadFailed UploadState = "failed"
	// UploadLocked: it waits for its encrypted folder to be unlocked.
	UploadLocked UploadState = "locked"
)

// Upload is a file this mount has a newer version of than the server.
type Upload struct {
	Path  string      `json:"path"` // in the mount
	State UploadState `json:"state"`
	Size  int64       `json:"size"`
	Sent  int64       `json:"sent"`
	Error string      `json:"error,omitempty"`
}

// Uploads are the files that are not on the server as they are here, by path.
func (f *FS) Uploads() []Upload {
	out := []Upload{}
	for _, c := range f.opened() {
		c.mu.Lock()
		u := Upload{Path: c.path, State: UploadOpen, Size: c.size}
		if c.meant != "" {
			u.Path = c.meant
		}
		todo := c.dirty && !c.gone
		switch {
		case c.waiting:
			u.State = UploadLocked
		case c.sending:
			u.State, u.Sent = UploadGoing, min(c.up.Load(), c.size)
		case c.ending > 0:
			u.State = UploadQueued
		case c.failed != nil:
			u.State, u.Error = UploadFailed, printable(c.failed.Error())
		}
		c.mu.Unlock()
		if todo {
			out = append(out, u)
		}
	}
	f.openMu.Lock()
	owes := f.owes
	f.openMu.Unlock()
	if owes != nil {
		for _, p := range owes() {
			if p = normalize(p); !slices.ContainsFunc(out, func(u Upload) bool { return u.Path == p }) {
				out = append(out, Upload{Path: p, State: UploadQueued})
			}
		}
	}
	slices.SortFunc(out, func(a, b Upload) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Owes has paths answer the documents whose new version has arrived and does
// not have its name on the server yet (a face that renames later).
func (f *FS) Owes(paths func() []string) {
	f.openMu.Lock()
	defer f.openMu.Unlock()
	f.owes = paths
}
