// Package history writes down what happens to the files (file_changes,
// migration 00170): created, content replaced, moved, put in the trash, taken
// out of it, gone. Together with the versions and the trash it is what
// restoring a storage to an earlier moment is worked out from (GitHub #213).
//
// It is a wrapper around the store, because the store is the one place every
// change passes: a browser, the desktop app, WebDAV, SFTP, FTPS, NFS, S3, the
// API, an app, a job of the queue and the storage scan. A hook in each of them
// would miss the next one.
//
// ⚠⚠ The change comes first. A file operation never fails because its line in
// the journal could not be written: the line is left out, and a gap row says
// so at the first chance.
package history

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// remember is how long an answer the wrapper needs at every write (is the
// period on, has the storage kept versions) is used again before it is asked
// anew: another process on the same database may have changed it.
const remember = 10 * time.Second

// Store is a db.Store that journals. It belongs INSIDE internal/quotastore,
// which hands it the row it read (db.WithRowRead).
type Store struct {
	db.Store

	mu     sync.Mutex
	on     bool           // the protection period is
	ruled  map[int64]bool // the storages a rule waits for arrivals on
	asked  time.Time
	kept   map[int64]keptAnswer
	missed map[int64]int64 // storage -> when its first lost line was, unix ms
}

type keptAnswer struct {
	any bool
	at  time.Time
}

// New wraps s.
func New(s db.Store) *Store {
	return &Store{Store: s, kept: map[int64]keptAnswer{}, missed: map[int64]int64{}}
}

// Unwrap is the store this one wraps (db.Innermost).
func (s *Store) Unwrap() db.Store { return s.Store }

var _ db.Store = (*Store)(nil)

type scanKey struct{}

// Scanned marks ctx as the storage scan's. first: it lists this folder for the
// first time, so what it finds was there before filex looked and is not a file
// somebody made.
func Scanned(ctx context.Context, first bool) context.Context {
	return context.WithValue(ctx, scanKey{}, first)
}

// journals reports whether what happens on a storage is written down: on every
// one while the protection period is on, else on those a rule waits for
// arrivals on (internal/rules reads them here). any: whether there is any.
//
// ⚠⚠ Without the second half a rule on an install whose protection period is 0
// never ran, and nothing said so. Lines written for a rule alone are no
// promise that the storage can be put back to a moment: only the period is.
func (s *Store) journals(ctx context.Context, storageID int64) bool {
	if activity.SourceFrom(ctx).Rule > 0 {
		return true // its history says where the file went
	}
	on, ruled := s.wanted(ctx)
	return on || ruled[storageID]
}

func (s *Store) any(ctx context.Context) bool {
	if activity.SourceFrom(ctx).Rule > 0 {
		return true
	}
	on, ruled := s.wanted(ctx)
	return on || len(ruled) > 0
}

func (s *Store) wanted(ctx context.Context) (bool, map[int64]bool) {
	s.mu.Lock()
	if time.Since(s.asked) < remember {
		defer s.mu.Unlock()
		return s.on, s.ruled
	}
	last := s.ruled
	s.mu.Unlock()
	on := recovery.Days(ctx, s.Store) > 0
	ruled := last
	if rules, err := s.Store.ListFileRules(ctx, model.FileRuleFilter{}); err == nil {
		ruled = map[int64]bool{}
		for _, r := range rules {
			if r.Enabled && r.Trigger == model.RuleArrive {
				ruled[r.StorageID] = true
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.on, s.ruled, s.asked = on, ruled, time.Now()
	return on, ruled
}

// forget makes the next change ask anew what is written down.
func (s *Store) forget() {
	s.mu.Lock()
	s.asked = time.Time{}
	s.mu.Unlock()
}

// CreateFileRule, UpdateFileRule and DeleteFileRule also forget which storages
// a rule waits on: the first file after a rule is saved counts.
func (s *Store) CreateFileRule(ctx context.Context, r *model.FileRule) (*model.FileRule, error) {
	defer s.forget()
	return s.Store.CreateFileRule(ctx, r)
}

func (s *Store) UpdateFileRule(ctx context.Context, r *model.FileRule, was int) (bool, error) {
	defer s.forget()
	return s.Store.UpdateFileRule(ctx, r, was)
}

func (s *Store) DeleteFileRule(ctx context.Context, id int64) error {
	defer s.forget()
	return s.Store.DeleteFileRule(ctx, id)
}

// UpsertSetting also forgets what the wrapper remembers of the period.
func (s *Store) UpsertSetting(ctx context.Context, key, value string) error {
	err := s.Store.UpsertSetting(ctx, key, value)
	if key == recovery.SettingKey {
		s.forget()
	}
	return err
}

// write runs op and adds the line of what it did. In one transaction, so that
// neither can be there without the other; with a caller's transaction, in that
// one. line is asked after op.
func (s *Store) write(ctx context.Context, op func(ctx context.Context) error, line func() *model.FileChange) error {
	if db.InAnyTx(ctx) {
		if err := op(ctx); err != nil {
			return err
		}
		s.after(ctx, line())
		return nil
	}
	var failed, lost error
	var c *model.FileChange
	// op is one call of the store below this one; s.mu is never held over one.
	err := s.Store.WithTx(db.OnlySQL(ctx), func(ctx context.Context) error {
		if failed = op(ctx); failed != nil {
			return failed
		}
		if c = line(); c != nil {
			lost = s.append(ctx, c)
		}
		return lost
	})
	if failed != nil || lost == nil {
		return err
	}
	// The line is what failed: the change alone, as without a journal.
	if err := op(ctx); err != nil {
		return err
	}
	s.lose(c, lost)
	return nil
}

// after adds the line of a change that is made already.
func (s *Store) after(ctx context.Context, c *model.FileChange) {
	if c == nil {
		return
	}
	if err := s.append(ctx, c); err != nil {
		s.lose(c, err)
	}
}

// append writes c, and before it the gap of lines lost earlier.
func (s *Store) append(ctx context.Context, c *model.FileChange) error {
	s.mu.Lock()
	since, gap := s.missed[c.StorageID]
	s.mu.Unlock()
	if gap {
		if err := s.Store.AppendFileChange(ctx, &model.FileChange{
			AtMs: time.Now().UnixMilli(), StorageID: c.StorageID, Kind: model.ChangeGap, Source: model.ChangeByFilex,
		}); err != nil {
			return err
		}
	}
	if err := s.Store.AppendFileChange(ctx, c); err != nil {
		return err
	}
	if gap {
		s.mu.Lock()
		if s.missed[c.StorageID] == since {
			delete(s.missed, c.StorageID)
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *Store) lose(c *model.FileChange, err error) {
	s.mu.Lock()
	_, known := s.missed[c.StorageID]
	if !known {
		s.missed[c.StorageID] = c.AtMs
	}
	s.mu.Unlock()
	if !known { // once until a line gets through again
		slog.Warn("history: a file change could not be written down; restoring to an earlier moment will say that changes may be missing",
			slog.Int64("storage", c.StorageID), slog.String("err", err.Error()))
	}
}

// line is a change of n as it was before.
func line(ctx context.Context, kind string, n *model.Node) *model.FileChange {
	c := &model.FileChange{
		AtMs: time.Now().UnixMilli(), StorageID: n.StorageID, NodeID: n.ID, Kind: kind, NodeType: n.Type,
		Path: n.Path, Size: n.Size, Etag: n.Etag, Source: model.ChangeByFilex,
	}
	if _, scan := ctx.Value(scanKey{}).(bool); scan {
		c.Source = model.ChangeByScan
	} else if id := quotastore.ActorFrom(ctx); id > 0 {
		c.ActorID = &id
	}
	if src := activity.SourceFrom(ctx); src.Rule > 0 {
		c.RuleID, c.RuleRunID = &src.Rule, &src.RuleRun
	}
	return c
}

// before is the row a change is about, as it is now; nil when it is not
// journalled: nothing asks for its storage, or it is one of filex's own files.
func (s *Store) before(ctx context.Context, id int64) *model.Node {
	if !s.any(ctx) {
		return nil
	}
	n := db.RowRead(ctx, id)
	if n == nil {
		n, _ = s.Store.GetNode(ctx, id)
	}
	if n == nil || !s.journals(ctx, n.StorageID) {
		return nil
	}
	return n
}

// CreateNode journals a file or folder that was made, and gives a file at the
// path of one deleted on the storage the versions kept of it (issue #666).
func (s *Store) CreateNode(ctx context.Context, n *model.Node) (*model.Node, error) {
	first, _ := ctx.Value(scanKey{}).(bool)
	if n == nil || first || syspath.Hidden(n.Path) || !s.journals(ctx, n.StorageID) {
		created, err := s.Store.CreateNode(ctx, n)
		if err == nil && created != nil {
			s.returned(ctx, created)
		}
		return created, err
	}
	// The drivers may write into the row they are handed: a second try starts
	// from what the caller asked for.
	asked := *n
	var created *model.Node
	err := s.write(ctx, func(ctx context.Context) error {
		*n = asked
		var err error
		created, err = s.Store.CreateNode(ctx, n)
		return err
	}, func() *model.FileChange {
		if created == nil {
			return nil
		}
		return line(ctx, model.ChangeCreate, created)
	})
	if err != nil {
		return nil, err
	}
	if created != nil {
		s.returned(ctx, created)
	}
	return created, nil
}

// UpdateNodeMeta journals content that was replaced.
func (s *Store) UpdateNodeMeta(ctx context.Context, id int64, size int64, mime, etag string, mtime time.Time) error {
	op := func(ctx context.Context) error { return s.Store.UpdateNodeMeta(ctx, id, size, mime, etag, mtime) }
	n := s.before(ctx, id)
	if n == nil || n.Type != model.NodeTypeFile || n.DeletedAt != nil || syspath.Hidden(n.Path) || !replaced(n, size, etag, mtime) {
		return op(ctx)
	}
	c := line(ctx, model.ChangeContent, n)
	return s.write(ctx, op, func() *model.FileChange { return c })
}

// replaced reports whether the row n is about to describe other content.
func replaced(n *model.Node, size int64, etag string, mtime time.Time) bool {
	if n.Size != size || n.Etag != etag {
		return true
	}
	return etag == "" && (n.BackendMtime == nil || !n.BackendMtime.Equal(mtime))
}

// MoveNode journals a move or a rename. A folder's move calls it once for each
// row below the folder too; those keep their folder and their name, and the
// folder's own line covers them.
func (s *Store) MoveNode(ctx context.Context, id int64, parentID *int64, name, fullPath, pathHash string) error {
	op := func(ctx context.Context) error { return s.Store.MoveNode(ctx, id, parentID, name, fullPath, pathHash) }
	n := s.before(ctx, id)
	if n == nil || n.DeletedAt != nil || n.Path == fullPath || (n.Name == name && sameID(n.ParentID, parentID)) ||
		(syspath.Hidden(n.Path) && syspath.Hidden(fullPath)) {
		return op(ctx)
	}
	c := line(ctx, model.ChangeMove, n)
	c.DestPath = fullPath
	return s.write(ctx, op, func() *model.FileChange { return c })
}

func sameID(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// SoftDeleteAndRetag journals an item put in the trash, a folder as one.
func (s *Store) SoftDeleteAndRetag(ctx context.Context, id int64, trashPath, trashHash, origPath string) error {
	op := func(ctx context.Context) error {
		return s.Store.SoftDeleteAndRetag(ctx, id, trashPath, trashHash, origPath)
	}
	n := s.before(ctx, id)
	if n == nil || n.DeletedAt != nil || syspath.Hidden(origPath) || syspath.InTrash(n.Path) {
		return op(ctx)
	}
	c := line(ctx, model.ChangeTrash, n)
	c.Path, c.DestPath = origPath, trashPath
	return s.whole(ctx, n, op, c)
}

// whole is write for a change of an item with everything below it. ⚠ Not in
// one transaction for a folder: it may be a hundred thousand rows, and on
// SQLite nobody else could read or write until the last. A line lost to a
// crash in between is one the row itself still tells (deleted_at and its
// original path).
func (s *Store) whole(ctx context.Context, n *model.Node, op func(ctx context.Context) error, c *model.FileChange) error {
	if n.Type != model.NodeTypeDirectory {
		return s.write(ctx, op, func() *model.FileChange { return c })
	}
	if err := op(ctx); err != nil {
		return err
	}
	s.after(ctx, c)
	return nil
}

// SoftDeleteNode journals a row deleted where it stood: its file is gone.
func (s *Store) SoftDeleteNode(ctx context.Context, id int64) error {
	op := func(ctx context.Context) error { return s.Store.SoftDeleteNode(ctx, id) }
	return s.gone(ctx, id, op)
}

// HardDeleteNode journals a live row that goes for good. One in the trash
// adds nothing: the line of its delete is there already.
func (s *Store) HardDeleteNode(ctx context.Context, id int64) error {
	op := func(ctx context.Context) error { return s.Store.HardDeleteNode(ctx, id) }
	return s.gone(ctx, id, op)
}

func (s *Store) gone(ctx context.Context, id int64, op func(ctx context.Context) error) error {
	n := s.before(ctx, id)
	if n == nil || n.DeletedAt != nil || syspath.Hidden(n.Path) {
		return op(ctx)
	}
	c := line(ctx, model.ChangeGone, n)
	return s.write(ctx, op, func() *model.FileChange { return c })
}

// RestoreNode journals an item taken out of the trash where it stands.
func (s *Store) RestoreNode(ctx context.Context, id int64) error {
	op := func(ctx context.Context) error { return s.Store.RestoreNode(ctx, id) }
	n := s.before(ctx, id)
	if n == nil || n.DeletedAt == nil || syspath.Hidden(n.Path) {
		return op(ctx)
	}
	c := line(ctx, model.ChangeUntrash, n)
	c.DestPath = n.Path
	return s.write(ctx, op, func() *model.FileChange { return c })
}

// RestoreNodeAt journals an item taken out of the trash, a folder as one.
func (s *Store) RestoreNodeAt(ctx context.Context, id int64, parentID *int64, origPath string) error {
	op := func(ctx context.Context) error { return s.Store.RestoreNodeAt(ctx, id, parentID, origPath) }
	n := s.before(ctx, id)
	if n == nil || syspath.Hidden(origPath) {
		return op(ctx)
	}
	c := line(ctx, model.ChangeUntrash, n)
	c.DestPath = origPath
	return s.whole(ctx, n, op, c)
}

// KeepNodeVersions also remembers that the storage has kept versions now.
func (s *Store) KeepNodeVersions(ctx context.Context, n *model.Node, droppedAt int64) (int, error) {
	kept, err := s.Store.KeepNodeVersions(ctx, n, droppedAt)
	if err == nil && kept > 0 {
		s.mu.Lock()
		s.kept[n.StorageID] = keptAnswer{any: true, at: time.Now()}
		s.mu.Unlock()
	}
	return kept, err
}

// returned gives a new file the versions kept for its path.
func (s *Store) returned(ctx context.Context, n *model.Node) {
	if n.Type != model.NodeTypeFile {
		return
	}
	s.mu.Lock()
	k, known := s.kept[n.StorageID]
	s.mu.Unlock()
	if !known || time.Since(k.at) >= remember {
		any, err := s.Store.HasKeptVersions(ctx, n.StorageID)
		if err != nil {
			return
		}
		k = keptAnswer{any: any, at: time.Now()}
		s.mu.Lock()
		s.kept[n.StorageID] = k
		s.mu.Unlock()
	}
	if !k.any {
		return
	}
	back, err := s.Store.AttachKeptVersions(ctx, n.StorageID, n.PathHash, n.ID)
	switch {
	case err != nil:
		slog.Warn("history: the versions of a file that is back could not be given to it",
			slog.Int64("node", n.ID), slog.String("path", n.Path), slog.String("err", err.Error()))
	case back > 0:
		slog.Info("history: a file is back at its path; its versions are too",
			slog.Int64("node", n.ID), slog.String("path", n.Path), slog.Int("versions", back))
	}
}
