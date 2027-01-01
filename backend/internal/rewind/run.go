package rewind

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e/keychange"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// The run.
//
// Every item is noted as begun before anything is changed and gets its result
// after, so a server that goes away leaves a few items that may be half done.
// Those are measured, not done again: what the file is now says how far it
// got.
//
// ⚠⚠ The file is asked three times whether it is what the preview saw: before
// the item begins, and in the file's own turn, right before it is replaced,
// its row and its object. Somebody who saved it in between keeps what they
// saved.

const (
	workPage = 200
	// downAfter is how many files in a row the storage fails before the run
	// takes it for gone and stops.
	downAfter = 10
)

// tryAgain is the reasons that may be the storage's and not the file's: the
// files that failed for one are done again when the run is resumed.
var tryAgain = []string{"storage_error", "could_not_keep", "busy"}

// errChanged: the file is not what the preview saw.
var errChanged = errors.New("rewind: the file changed after the preview")

type runner struct {
	*Service
	w     *model.Rewind
	st    *model.Storage
	drv   storage.Driver
	sync  *protocolsync.Syncer
	until time.Time
	began time.Time // the run's first start

	foldersMu sync.Mutex
	asked     map[int64]bool // the trashed folders that cannot come back whole
	failing   atomic.Int32
}

func (s *Service) work(ctx context.Context, w *model.Rewind, run *ops.RewindRun) (ops.RewindCounts, error) {
	// ⚠ Every write is still on the disk before the next step is taken; the
	// files worked on at the same time only wait for it together.
	ctx = db.Together(ctx)
	if err := s.Store.BeginRewindItems(ctx, w.ID); err != nil {
		return ops.RewindCounts{}, err
	}
	sum, err := s.Sum(ctx, w.ID)
	if err != nil {
		return ops.RewindCounts{}, err
	}
	c := sum.counts()
	r := &runner{Service: s, w: w, sync: s.Syncer(), asked: map[int64]bool{},
		until: time.Now().Add(max(hold, recovery.Period(ctx, s.Store)))}
	if r.st, err = s.Store.GetStorage(ctx, w.StorageID); err != nil {
		return c, err
	}
	if r.st.ReadOnly || !r.st.Enabled {
		return c, Refusal("rewind_read_only")
	}
	if r.drv, err = s.Resolve(w.StorageID); err != nil {
		return c, err
	}
	if err := s.room(ctx, w, sum.BytesNeeded); err != nil {
		return c, err
	}
	if w.StartedMs != nil {
		r.began = time.UnixMilli(*w.StartedMs)
	}
	run.Step(ctx, c)
	for turn := turnRemove; turn <= turnContent; turn++ {
		for after := int64(0); ; {
			items, err := s.Store.NextRewindWork(ctx, w.ID, turn, after, workPage)
			if err != nil {
				return c, err
			}
			if len(items) == 0 {
				break
			}
			after = items[len(items)-1].ID
			// The person who started it may have lost the right to.
			if code := s.Refuses(ctx, run.ActorID, w.StorageID); code != "" {
				return c, Refusal(code)
			}
			if err := r.page(ctx, run, items, &c); err != nil {
				return c, err
			}
		}
	}
	return c, ctx.Err()
}

// slots is how many files are worked on at a time. Each spends most of its time
// waiting for the database, which writes for many at once what it would write
// for one (db.Together); what bounds them is how many requests the storage
// takes. An FTP or SFTP server has a limit of its own, often a low one.
func (r *runner) slots() int {
	switch {
	case r.AtOnce > 0:
		return r.AtOnce
	case r.st.Driver == "local":
		return 64
	case r.st.Driver == "s3":
		return 16
	}
	return 4
}

// page does the items, a few at a time.
func (r *runner) page(ctx context.Context, run *ops.RewindRun, items []*model.RewindItem, c *ops.RewindCounts) error {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		first error
		slots = make(chan struct{}, r.slots())
	)
	for _, i := range items {
		slots <- struct{}{}
		mu.Lock()
		stop := first != nil
		mu.Unlock()
		if stop || ctx.Err() != nil {
			<-slots
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			result, err := r.item(ctx, i)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				if first == nil {
					first = err
				}
				return
			case result == model.RewindItemFailed:
				c.Failed++
			case result == model.RewindItemLeft:
				c.Skipped++
			}
			c.Done++
			run.Step(ctx, *c)
		}()
	}
	wg.Wait()
	if first == nil {
		first = ctx.Err()
	}
	return first
}

// item does one item and writes down how it went. The error is one that ends
// the run, with the item to be done again.
func (r *runner) item(ctx context.Context, i *model.RewindItem) (string, error) {
	again := i.Result == model.RewindItemStarted
	if !again {
		if err := r.Store.SetRewindItemResult(ctx, i.ID, model.RewindItemStarted, ""); err != nil {
			return "", err
		}
	}
	err := r.do(ctx, i, again)
	wctx := context.WithoutCancel(ctx)
	result, reason := model.RewindItemDone, ""
	var left *leftAlone
	switch {
	case err == nil:
	case ctx.Err() != nil:
		// ⚠ Before anything it says: a question that was cut short is
		// answered "it changed".
		return "", ctx.Err()
	case errors.As(err, &left):
		result, reason = model.RewindItemLeft, left.why
	default:
		result, reason = model.RewindItemFailed, r.failure(err)
		slog.Warn("rewind: a file could not be put back", slog.Int64("rewind", r.w.ID), slog.Int64("node", i.NodeID),
			slog.String("path", i.Path), slog.String("err", err.Error()))
	}
	if !slices.Contains(tryAgain, reason) {
		r.failing.Store(0)
	} else if r.failing.Add(1) >= downAfter {
		// Not this file's fault: it is tried again with the rest.
		return "", Refusal("rewind_storage_down")
	}
	return result, r.Store.SetRewindItemResult(wctx, i.ID, result, reason)
}

// leftAlone is why an item was left as it is.
type leftAlone struct{ why string }

func (l *leftAlone) Error() string { return "rewind: left alone: " + l.why }

func leave(why string) error { return &leftAlone{why: why} }

// failure is the reason code of an item that failed.
func (r *runner) failure(err error) string {
	switch {
	case errors.Is(err, versioning.ErrVersionNotFound), errors.Is(err, trash.ErrNotInTrash):
		return "bytes_missing"
	case errors.Is(err, versioning.ErrNotKept):
		return "could_not_keep"
	case errors.Is(err, trash.ErrUnsupported):
		return "no_trash"
	case errors.Is(err, writehook.ErrBusy):
		return "busy"
	}
	return "storage_error"
}

func (r *runner) do(ctx context.Context, i *model.RewindItem, again bool) error {
	n, err := r.Store.GetNode(ctx, i.NodeID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && n == nil {
		if again && i.Action == model.RewindRemove && i.GoesTo != "" {
			// The run before moved it, and a scan found its place empty.
			if _, err := r.drv.Stat(ctx, Clean(i.SeenPath)); errors.Is(err, storage.ErrNotFound) {
				if own, err := r.unlisted(ctx, i.GoesTo, i.SeenSize); err != nil || own {
					return err
				}
			}
		}
		return leave("changed_since")
	}
	if err != nil {
		return err
	}
	switch i.Action {
	case model.RewindRemove:
		return r.remove(ctx, i, n, again)
	case model.RewindUntrash:
		return r.untrash(ctx, i, n)
	case model.RewindUntrashContent:
		if err := r.untrash(ctx, i, n); err != nil {
			return err
		}
		if n, err = r.Store.GetNode(ctx, i.NodeID); err != nil {
			return err
		}
		return r.content(ctx, i, n, Clean(i.Path), again)
	case model.RewindContent:
		return r.content(ctx, i, n, Clean(i.SeenPath), again)
	}
	return leave("changed_since")
}

// ask asks what every write asks, for the file as it is now.
func (r *runner) ask(ctx context.Context, i *model.RewindItem, n *model.Node) error {
	g, err := r.asks(ctx, r.w.StorageID, []int64{i.NodeID}, []string{i.Path})
	if err != nil {
		return err
	}
	edited := false
	if r.CoEdit != nil && n.DeletedAt == nil {
		s, err := r.CoEdit.Status(ctx, r.w.StorageID, i.Path)
		if err != nil {
			return err
		}
		edited = s != nil && len(s.Members) > 0
	}
	why, err := g.refuses(i, n, edited)
	if err != nil {
		return err
	}
	if why != "" {
		return leave(why)
	}
	return nil
}

func at(n *model.Node) string {
	if n.StorageKey != "" {
		return n.StorageKey
	}
	return n.Path
}

// asSeen: the row and the object are what the preview saw, at place.
func (r *runner) asSeen(i *model.RewindItem, place string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		n, err := r.Store.GetNode(ctx, i.NodeID)
		if errors.Is(err, sql.ErrNoRows) {
			return errChanged
		}
		if err != nil {
			return err
		}
		if n.DeletedAt != nil || Clean(n.Path) != place || !r.sameRow(ctx, i, n) {
			return errChanged
		}
		obj, err := r.drv.Stat(ctx, at(n))
		if errors.Is(err, storage.ErrNotFound) {
			return errChanged
		}
		if err != nil {
			return err
		}
		if !isStill(n, obj) {
			return errChanged
		}
		return nil
	}
}

// sameRow: the file holds what it held when the preview read it, by its row
// and by the journal, which is what tells two saves of one size apart on a
// storage without ETags. Not known is no.
func (r *runner) sameRow(ctx context.Context, i *model.RewindItem, n *model.Node) bool {
	if n.Etag != i.SeenEtag || n.Size != i.SeenSize {
		return false
	}
	since, err := r.Store.ContentChangedAfter(ctx, n.ID, i.SeenChange)
	return err == nil && !since
}

// isStill: the object is the content the row describes. One that was in the
// trash meanwhile may have another time.
func isStill(n *model.Node, obj storage.Object) bool {
	if n.MatchesContent(obj.Size, obj.Etag, obj.Mtime) {
		return true
	}
	if obj.Size != n.Size {
		return false
	}
	if n.Etag != "" && obj.Etag != "" {
		return n.Etag == obj.Etag
	}
	if n.BackendMtime == nil {
		return false
	}
	d := obj.Mtime.Sub(*n.BackendMtime)
	return d < time.Second && d > -time.Second
}

func changed(err error) error {
	if errors.Is(err, errChanged) || errors.Is(err, storage.ErrChangedMeanwhile) {
		return leave("changed_since")
	}
	return err
}

// ─── A new file ───

func (r *runner) remove(ctx context.Context, i *model.RewindItem, n *model.Node, again bool) error {
	if i.NewFiles == model.RewindKeep {
		return nil
	}
	if again && (n.DeletedAt != nil || Clean(n.Path) != Clean(i.SeenPath) && under(Clean(n.Path), r.w.NewFolder)) {
		return nil // the run before did it
	}
	if again && i.GoesTo != "" {
		// The storage may be done where the catalogue is not.
		if gone, err := r.wentTo(ctx, i, n); err != nil {
			return err
		} else if gone && i.NewFiles == model.RewindToFolder {
			return changed(r.sync.Relocate(ctx, r.st, Clean(n.Path), i.GoesTo, func(context.Context) error { return nil }, r.rowAsSeen(i, Clean(i.SeenPath))))
		} else if gone {
			return changed(r.sync.Trashed(ctx, r.st, r.drv, n.Path, i.GoesTo, r.rowAsSeen(i, Clean(i.SeenPath))))
		}
	}
	still := r.asSeen(i, Clean(i.SeenPath))
	if err := changed(still(ctx)); err != nil {
		return err
	}
	if err := r.ask(ctx, i, n); err != nil {
		return err
	}
	if i.NewFiles == model.RewindToFolder {
		return changed(r.aside(ctx, i, n, still))
	}
	// The key first: a run that is cut off finds the file by it.
	if i.GoesTo == "" || !trash.IsTrashPath(i.GoesTo) {
		if err := r.goesTo(ctx, i, trash.NewKey(path.Base(Clean(n.Path)))); err != nil {
			return err
		}
	}
	out, err := r.sync.DiscardTo(ctx, r.st, r.drv, n.Path, i.GoesTo, still)
	if err == nil && !out.Trashed {
		return leave("changed_since")
	}
	return changed(err)
}

func (r *runner) goesTo(ctx context.Context, i *model.RewindItem, to string) error {
	i.GoesTo = to
	return r.Store.SetRewindItemGoesTo(ctx, i.ID, to)
}

// wentTo: the file is not where its row says and is where a run before was
// taking it, with no row there.
func (r *runner) wentTo(ctx context.Context, i *model.RewindItem, n *model.Node) (bool, error) {
	if _, err := r.drv.Stat(ctx, at(n)); !errors.Is(err, storage.ErrNotFound) {
		return false, err
	}
	return r.unlisted(ctx, i.GoesTo, i.SeenSize)
}

// unlisted: a file of this size is at p, and the catalogue has none there.
func (r *runner) unlisted(ctx context.Context, p string, size int64) (bool, error) {
	obj, err := r.drv.Stat(ctx, p)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if err != nil || obj.Kind == storage.KindDirectory || obj.Size != size {
		return false, err
	}
	held, err := r.Store.GetNodeByPathIncludingDeleted(ctx, r.st.ID, pathkey.Hash(r.st.ID, Clean(p)))
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return held == nil, err
}

// aside moves a new file to the folder for them, below which it keeps the
// place it had.
func (r *runner) aside(ctx context.Context, i *model.RewindItem, n *model.Node, still protocolsync.Check) error {
	src := Clean(n.Path)
	if under(src, r.w.NewFolder) {
		return nil
	}
	want := r.w.NewFolder + strings.TrimPrefix(src, r.w.Path)
	if err := r.folder(ctx, dirOf(want)); err != nil {
		return err
	}
	door := plaindoor.Door{Store: r.Store, Resolve: r.Resolve}
	if err := door.Carried(ctx, r.st.ID, src, r.st.ID, want); plaindoor.Refused(err) {
		return leave("folder_encrypted")
	} else if err != nil {
		return err
	}
	for k := 1; ; k++ {
		dst := numbered(want, k)
		checks := []protocolsync.Check{still, r.sync.StillFree(r.st, r.drv, dst, src)}
		if dst == i.GoesTo {
			// A store that copies and then deletes was cut off between the two:
			// what is there is this file.
			own, err := r.unlisted(ctx, dst, i.SeenSize)
			if err == nil && own {
				own, err = r.beginsLike(ctx, dst, at(n))
			}
			if err != nil {
				return err
			}
			if own {
				checks = checks[:1]
			}
		} else if err := r.goesTo(ctx, i, dst); err != nil {
			return err
		}
		err := r.sync.Relocate(ctx, r.st, src, dst, func(ctx context.Context) error {
			return trash.Relocate(ctx, r.drv, src, dst)
		}, checks...)
		if errors.Is(err, storage.ErrTakenMeanwhile) && k < 100 {
			continue
		}
		return err
	}
}

func numbered(p string, k int) string {
	if k == 1 {
		return p
	}
	ext := path.Ext(p)
	if ext == path.Base(p) { // ".profile"
		ext = ""
	}
	return strings.TrimSuffix(p, ext) + " (" + strconv.Itoa(k) + ")" + ext
}

// folder makes a folder, on the storage and in the catalogue.
func (r *runner) folder(ctx context.Context, dir string) error {
	if dir == "" {
		return nil
	}
	r.foldersMu.Lock()
	defer r.foldersMu.Unlock()
	if n, err := r.Store.GetNodeByPath(ctx, r.st.ID, pathkey.Hash(r.st.ID, dir)); err == nil && n != nil && n.Type == model.NodeTypeDirectory {
		return nil
	}
	if mk, ok := r.drv.(storage.Mkdirer); ok {
		if err := mk.Mkdir(ctx, dir); err != nil && !errors.Is(err, storage.ErrUnsupported) {
			if obj, serr := r.drv.Stat(ctx, dir); serr != nil || obj.Kind != storage.KindDirectory {
				return err
			}
		}
	}
	_, err := r.sync.EnsureDirChain(ctx, r.st, dir)
	return err
}

// ─── Out of the trash ───

func (r *runner) untrash(ctx context.Context, i *model.RewindItem, n *model.Node) error {
	if n.DeletedAt == nil {
		if Clean(n.Path) != i.Path {
			return leave("changed_since")
		}
		return nil // back already: with its folder, or by a run before
	}
	if Clean(n.Path) != Clean(i.SeenPath) || trash.Vanished(n) {
		return leave("changed_since")
	}
	if err := r.ask(ctx, i, n); err != nil {
		return err
	}
	if back, err := r.wholeFolder(ctx, n); err != nil || back {
		return err
	}
	if err := r.folder(ctx, dirOf(i.Path)); err != nil {
		return err
	}
	err := r.putBack(ctx, n.ID)
	var left *leftAlone
	if !errors.As(err, &left) || left.why != "name_taken" {
		return err
	}
	if own, merr := r.halfBack(ctx, i, n); merr != nil || !own {
		return cmp.Or(merr, err)
	}
	return r.putBack(ctx, n.ID)
}

// halfBack: what is at the file's place is the file itself, brought back by a
// run (or with its folder) that was cut off before the catalogue followed. It
// goes into the trash again, and from there the ordinary way.
func (r *runner) halfBack(ctx context.Context, i *model.RewindItem, n *model.Node) (bool, error) {
	if own, err := r.unlisted(ctx, i.Path, n.Size); err != nil || !own {
		return false, err
	}
	obj, err := r.drv.Stat(ctx, n.Path)
	switch {
	case errors.Is(err, storage.ErrNotFound): // it is only there
	case err != nil:
		return false, err
	case obj.Size != n.Size:
		return false, nil
	default:
		if same, err := r.beginsLike(ctx, i.Path, n.Path); err != nil || !same {
			return false, err
		}
	}
	release, _ := rowgate.HoldCtx(ctx, r.st.ID)
	defer release()
	return true, trash.Relocate(ctx, r.drv, i.Path, n.Path)
}

func (r *runner) putBack(ctx context.Context, id int64) error {
	err := r.PutBack(ctx, r.st.ID, id)
	var taken *trash.ConflictError
	if errors.As(err, &taken) {
		return leave("name_taken")
	}
	if errors.Is(err, keychange.ErrReplaced) {
		return leave("encrypted_since")
	}
	return err
}

// wholeFolder takes the folder n went to the trash with out of it whole, when
// everything in it comes back anyway and its place is free: the folder keeps
// its identity, with its shares and permissions, and n is back with it.
func (r *runner) wholeFolder(ctx context.Context, n *model.Node) (back bool, err error) {
	segs := strings.SplitN(strings.TrimPrefix(Clean(n.Path), "/"), "/", 3)
	if len(segs) < 3 {
		return false, nil // it is an entry of its own
	}
	top := "/" + segs[0] + "/" + segs[1]
	r.foldersMu.Lock()
	defer r.foldersMu.Unlock()
	now, err := r.Store.GetNode(ctx, n.ID)
	if err != nil {
		return false, err
	}
	if now.DeletedAt == nil {
		return true, nil // another item brought it
	}
	f, err := r.Store.GetNodeByPathIncludingDeleted(ctx, r.st.ID, pathkey.Hash(r.st.ID, top))
	if err != nil || f == nil || f.Type != model.NodeTypeDirectory || f.DeletedAt == nil || r.asked[f.ID] {
		return false, nil
	}
	r.asked[f.ID] = true
	place, known := trash.OriginalPath(f)
	if !known {
		return false, nil
	}
	if held, err := r.Store.GetNodeByPath(ctx, r.st.ID, pathkey.Hash(r.st.ID, place)); err == nil && held != nil {
		return false, nil
	}
	if _, err := r.drv.Stat(ctx, place); !errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if more, err := r.Store.UncoveredUnder(ctx, r.w.ID, r.st.ID, f.Path); err != nil || more {
		return false, err
	}
	err = r.putBack(ctx, f.ID)
	var left *leftAlone
	if errors.As(err, &left) {
		return false, nil
	}
	return err == nil, err
}

// ─── Content ───

func (r *runner) content(ctx context.Context, i *model.RewindItem, n *model.Node, place string, again bool) error {
	if i.VersionID == nil {
		return leave("changed_since")
	}
	v, err := r.Store.GetNodeVersion(ctx, *i.VersionID)
	if errors.Is(err, sql.ErrNoRows) {
		return versioning.ErrVersionNotFound
	}
	if err != nil {
		return err
	}
	still := r.asSeen(i, place)
	if again {
		over, resume, err := r.halfDone(ctx, i, n, place, v)
		if err != nil || over {
			return err
		}
		if resume {
			// The object is part of the version: only the row can be asked.
			still = r.rowAsSeen(i, place)
		}
	}
	if err := changed(still(ctx)); err != nil {
		return err
	}
	if err := r.ask(ctx, i, n); err != nil {
		return err
	}
	var since time.Time
	if again {
		since = r.began
	}
	err = r.Versions.RestoreKeeping(ctx, n.ID, v.ID, r.until, since, writehook.Still(still))
	if plaindoor.Refused(err) || errors.Is(err, keychange.ErrReplaced) {
		return leave("encrypted_since")
	}
	if err != nil {
		return changed(err)
	}
	// The file is changed, whether or not the run goes on.
	ctx, cancel := storage.DetachMutation(ctx)
	defer cancel()
	r.Replaced(ctx, n.ID, n.Size, v.ID)
	return nil
}

func (r *runner) rowAsSeen(i *model.RewindItem, place string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		n, err := r.Store.GetNode(ctx, i.NodeID)
		if err != nil {
			return err
		}
		if n.DeletedAt != nil || Clean(n.Path) != place || !r.sameRow(ctx, i, n) {
			return errChanged
		}
		return nil
	}
}

// halfDone measures a file a run before had begun on. over: it holds the
// version already. resume: the copy broke off, and what the file held is a
// version. Neither: it was not touched, or somebody else's content is there,
// which the ordinary questions tell apart.
func (r *runner) halfDone(ctx context.Context, i *model.RewindItem, n *model.Node, place string, v *model.NodeVersion) (over, resume bool, err error) {
	if n.DeletedAt != nil || Clean(n.Path) != place {
		return false, false, nil
	}
	obj, err := r.drv.Stat(ctx, at(n))
	if errors.Is(err, storage.ErrNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	seen := r.sameRow(ctx, i, n)
	if seen && isStill(n, obj) {
		return false, false, nil
	}
	part, err := r.beginsLike(ctx, at(n), v.StorageKey)
	if err != nil || !part {
		return false, false, err
	}
	if !seen {
		// The row was written too: all of it is there.
		if obj.Size != v.Size {
			return false, false, nil
		}
		r.Replaced(ctx, n.ID, i.SeenSize, v.ID)
		return true, false, nil
	}
	all, err := r.Store.ListNodeVersions(ctx, n.ID)
	if err != nil || len(all) == 0 {
		return false, false, err
	}
	return false, versioning.KeptSince(all[0], n, r.began), nil
}

// beginsLike: everything at key is how whole begins.
func (r *runner) beginsLike(ctx context.Context, key, whole string) (bool, error) {
	a, err := r.drv.Read(ctx, key)
	if err != nil {
		return false, err
	}
	defer a.Close()
	b, err := r.drv.Read(ctx, whole)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer b.Close()
	ra, rb := bufio.NewReader(a), bufio.NewReader(b)
	pa, pb := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		k, err := io.ReadFull(ra, pa)
		if k > 0 {
			if m, _ := io.ReadFull(rb, pb[:k]); m != k || !bytes.Equal(pa[:k], pb[:k]) {
				return false, nil
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
}
