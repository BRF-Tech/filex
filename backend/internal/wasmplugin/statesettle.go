package wasmplugin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// StateSettler settles the per-file records an older version left (task
// #425). Up to 0.65.1 a record stayed on the path its file had when it was
// written, whatever happened to the file, so a new file made under a name
// another one had left answered with the other one's records. From this
// version on a record goes where its file goes; this puts the old ones where
// they belong, once:
//
//  1. In the catalogue (db.Store.SettleLegacyAppPluginState, once): the
//     records of an item that is in the trash go into the trash with it, and
//     a record from before migration 00048 on a catalogued file gets its path.
//  2. Storage by storage, for every record where the catalogue has no live
//     row: the storage is ASKED whether a file or a folder stands at its path
//     (the driver's Stat; the owner's rule, 2026-12-08: "look at the storage,
//     keep it if the file is there"). There is: the record stays - a file no
//     listing or scan has reached, a signature request still under way on
//     it. There is not: the record goes, and can never be the record of the
//     next file made there. A record from before 00048 that no catalogued
//     file gave a path has nothing to ask about, and goes too.
//
// ⚠ A storage that does not answer - its driver does not open, the network
// fails, its time budget runs out - is not touched past what it answered, and
// is not marked settled: the next start asks it again, from where it stopped.
// One storage that does not answer holds up none of the others.
//
// It runs in the background (Start), never before the server serves: asking a
// storage about thousands of paths would hold the start for as long as it
// takes. Pages of Batch places; a page is applied only once every place in it
// answered. The server serving meanwhile is why a record written after the
// pass began is never removed (db.Store.DropUnplacedAppPluginState).
//
// Progress is in settings: model.SettingAppStateSettledCatalogue, one
// model.SettingAppStateSettledStorage key per storage, and
// model.SettingAppStateSettled once every storage is settled - from then on
// a start does nothing.
type StateSettler struct {
	Store db.Store
	// Resolve opens a storage's driver (the server's resolver).
	Resolve func(storageID int64) (storage.Driver, error)
	// Budget is the time one storage may take to answer in one pass, every
	// Stat together (0: two minutes). What is left is asked at the next
	// start.
	Budget time.Duration
	// StatTimeout bounds one Stat (0: fifteen seconds).
	StatTimeout time.Duration
	// Batch is the places read, asked about and applied at a time (0: 500).
	Batch int
	// Now is the clock (nil: time.Now); the pass removes only records written
	// before it began.
	Now func() time.Time

	mu   sync.Mutex
	done chan struct{}
}

// StateSettleReport is what one pass did.
type StateSettleReport struct {
	// AlreadyDone: every storage was settled by an earlier start.
	AlreadyDone bool
	// Catalogue is the catalogue's half, when this pass ran it.
	Catalogue *db.AppStateSettled
	// Storages is one line per storage this pass looked at.
	Storages []StorageSettled
	// Done: every storage is settled now (model.SettingAppStateSettled set).
	Done bool
}

// StorageSettled is what a pass did on one storage, in records (one per app,
// key and file).
type StorageSettled struct {
	StorageID int64
	// Name is the storage's name ("" for a storage that no longer exists).
	Name string
	// Kept counts the records where the storage said a file or folder
	// stands; Dropped the records removed because nothing does.
	Kept, Dropped int
	// Deferred counts the records left for a later start; DeferReason says
	// why ("disabled", "unreachable", "time budget", "stopped"), "" when the
	// storage is settled.
	Deferred    int
	DeferReason string
}

// Start runs one pass in the background on ctx - the server's, so a shutdown
// stops it between two places - and returns at once. Wait waits for it.
func (s *StateSettler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.done != nil {
		s.mu.Unlock()
		return
	}
	done := make(chan struct{})
	s.done = done
	s.mu.Unlock()
	go func() {
		defer close(done)
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("apps: settling the per-file records of an older version panicked; the next start tries again",
					slog.Any("recover", rec))
			}
		}()
		rep, err := s.Run(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("apps: the per-file records left by an older version were not all settled; the next start tries again",
				slog.String("err", err.Error()))
			return
		}
		if rep.Done && !rep.AlreadyDone {
			slog.Info("apps: every storage's per-file records left by an older version are settled")
		}
	}()
}

// Wait waits up to timeout for a pass Start began, and reports whether it
// ended. The server waits before it closes the database and the drivers.
func (s *StateSettler) Wait(timeout time.Duration) bool {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done == nil {
		return true
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		return false
	}
}

func (s *StateSettler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Run is one pass, in the caller's goroutine (Start runs it in its own).
func (s *StateSettler) Run(ctx context.Context) (StateSettleReport, error) {
	var rep StateSettleReport
	if done, err := s.setting(ctx, model.SettingAppStateSettled); err != nil {
		return rep, err
	} else if done != "" {
		rep.AlreadyDone, rep.Done = true, true
		return rep, nil
	}
	// Only what was written before the pass began may be removed.
	began := s.now().UTC().Truncate(time.Second)

	// The catalogue's half first, and once: the records of an item in the
	// trash must go into the trash before the storage is asked, which would
	// find nothing at the path the item left.
	if done, err := s.setting(ctx, model.SettingAppStateSettledCatalogue); err != nil {
		return rep, err
	} else if done == "" {
		res, err := s.Store.SettleLegacyAppPluginState(ctx)
		if err != nil {
			return rep, err
		}
		rep.Catalogue = &res
		if res.Carried > 0 || res.Filled > 0 {
			slog.Info("apps: per-file records left by an older version were settled in the catalogue",
				slog.Int("trash_entries", res.Entries), slog.Int("carried_into_trash", res.Carried),
				slog.Int("given_their_path", res.Filled))
		}
		if err := s.Store.UpsertSetting(ctx, model.SettingAppStateSettledCatalogue, began.Format(time.RFC3339)); err != nil {
			return rep, err
		}
	}

	ids, err := s.Store.AppPluginStateStorages(ctx)
	if err != nil {
		return rep, err
	}
	all := true
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		key := fmt.Sprintf("%s%d", model.SettingAppStateSettledStorage, id)
		progress, err := s.setting(ctx, key)
		if err != nil {
			return rep, err
		}
		if strings.HasPrefix(progress, "done ") {
			continue
		}
		after, _ := strings.CutPrefix(progress, "after ")
		line, err := s.settleStorage(ctx, id, key, after, began)
		if err != nil {
			return rep, err
		}
		rep.Storages = append(rep.Storages, line)
		logStorageSettled(line)
		if line.DeferReason != "" {
			all = false
		}
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	if !all {
		return rep, nil
	}
	if err := s.Store.UpsertSetting(ctx, model.SettingAppStateSettled, began.Format(time.RFC3339)); err != nil {
		return rep, err
	}
	rep.Done = true
	return rep, nil
}

// setting reads a setting, "" when it is not there.
func (s *StateSettler) setting(ctx context.Context, key string) (string, error) {
	v, err := s.Store.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// settleStorage asks one storage about its unplaced records, from the place
// after `after`, and records its progress under key. An error is the
// database's; a storage that does not answer is a deferral, in the line.
//
// ⚠ Named results: the deferred count writes into the line being returned.
func (s *StateSettler) settleStorage(ctx context.Context, id int64, key, after string, began time.Time) (line StorageSettled, err error) {
	line.StorageID = id
	defer func() {
		if err != nil || line.DeferReason == "" {
			return
		}
		// What is left, for the log: counted on the database, which answers
		// even when the storage does not.
		if n, err := s.Store.CountUnplacedAppPluginState(context.WithoutCancel(ctx), id, after); err == nil {
			line.Deferred = n
		}
	}()

	st, gerr := s.Store.GetStorage(ctx, id)
	gone := errors.Is(gerr, sql.ErrNoRows) || (gerr == nil && st == nil)
	if gerr != nil && !gone {
		return line, gerr
	}
	budget := s.Budget
	if budget <= 0 {
		budget = 2 * time.Minute
	}
	statTimeout := s.StatTimeout
	if statTimeout <= 0 {
		statTimeout = 15 * time.Second
	}
	var drv storage.Driver
	switch {
	case gone:
		// The storage no longer exists: no file stands anywhere on it, and
		// a storage made later under the same id must not find these.
	case !st.Enabled:
		line.Name = st.Name
		line.DeferReason = "disabled"
		return line, nil
	default:
		line.Name = st.Name
		if drv = s.resolveWithin(ctx, id, statTimeout); drv == nil {
			line.DeferReason = "unreachable"
			if ctx.Err() != nil {
				line.DeferReason = "stopped"
			}
			return line, nil
		}
	}
	batch := s.Batch
	if batch <= 0 {
		batch = 500
	}
	bctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	for {
		places, err := s.Store.UnplacedAppPluginState(ctx, id, after, batch)
		if err != nil {
			return line, err
		}
		if len(places) == 0 {
			break
		}
		var drop []string
		kept, dropping := 0, 0
		for _, pl := range places {
			stands, reason := s.stands(ctx, bctx, drv, gone, pl, statTimeout)
			switch {
			case reason != "":
				// Nothing of this page is applied: the next start asks
				// again from its first place.
				line.DeferReason = reason
				return line, nil
			case stands:
				kept += pl.Records
			default:
				drop = append(drop, pl.Hash)
				dropping += pl.Records
			}
		}
		n, err := s.Store.DropUnplacedAppPluginState(ctx, id, drop, began)
		if err != nil {
			return line, err
		}
		line.Kept += kept + (dropping - n) // written meanwhile, or catalogued since: stays
		line.Dropped += n
		after = places[len(places)-1].Hash
		if err := s.Store.UpsertSetting(ctx, key, "after "+after); err != nil {
			return line, err
		}
		if len(places) < batch {
			break
		}
	}
	return line, s.Store.UpsertSetting(ctx, key, "done "+began.Format(time.RFC3339))
}

// resolveWithin opens a storage's driver, giving up after timeout: opening a
// network storage connects to it, and one that hangs must not hold the others
// up. Nil when it did not open in time (the attempt may still finish, and the
// driver cache keeps what it built).
func (s *StateSettler) resolveWithin(ctx context.Context, id int64, timeout time.Duration) storage.Driver {
	if s.Resolve == nil {
		return nil
	}
	type opened struct {
		drv storage.Driver
		err error
	}
	ch := make(chan opened, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				ch <- opened{err: fmt.Errorf("open panicked: %v", rec)}
			}
		}()
		drv, err := s.Resolve(id)
		ch <- opened{drv, err}
	}()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case o := <-ch:
		if o.err != nil {
			return nil
		}
		return o.drv
	case <-t.C:
		return nil
	case <-ctx.Done():
		return nil
	}
}

// stands asks the storage whether a file or a folder stands at a place, and
// answers a deferral reason instead when it cannot tell: only "not found"
// means nothing is there.
func (s *StateSettler) stands(ctx, bctx context.Context, drv storage.Driver, gone bool, pl db.AppStatePlace, timeout time.Duration) (bool, string) {
	if gone || pl.Rel == "" || syspath.InTrash(pl.Rel) {
		// A storage that no longer exists holds nothing; a record with no
		// path has nothing to ask about. (The trash is never listed; the
		// check is a second lock on that door.)
		return syspath.InTrash(pl.Rel), ""
	}
	sctx, cancel := context.WithTimeout(bctx, timeout)
	defer cancel()
	_, err := drv.Stat(sctx, pl.Rel)
	switch {
	case err == nil:
		return true, ""
	case errors.Is(err, storage.ErrHeldOtherwise), errors.Is(err, storage.ErrNotFound) && !storage.Gone(err):
		// Held under another spelling, or a path this storage names nothing
		// by: no answer that the file is gone, and none that will change.
		return true, ""
	case storage.Gone(err) || errors.Is(err, fs.ErrNotExist):
		return false, ""
	case ctx.Err() != nil:
		return false, "stopped"
	case bctx.Err() != nil:
		return false, "time budget"
	default:
		return false, "unreachable"
	}
}

// logStorageSettled writes one line per storage: its name and the counts,
// never a path.
func logStorageSettled(l StorageSettled) {
	attrs := []any{slog.Int64("storage_id", l.StorageID), slog.String("storage", l.Name),
		slog.Int("kept", l.Kept), slog.Int("removed", l.Dropped)}
	if l.DeferReason != "" {
		slog.Warn("apps: per-file records left by an older version on this storage wait for a later start",
			append(attrs, slog.Int("deferred", l.Deferred), slog.String("reason", l.DeferReason))...)
		return
	}
	slog.Info("apps: per-file records left by an older version are settled on this storage", attrs...)
}
