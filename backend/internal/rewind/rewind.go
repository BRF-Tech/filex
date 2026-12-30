// Package rewind takes a storage, or a folder of one, back to an earlier
// moment (GitHub #213): what was replaced gets its content of then, what was
// put in the trash comes back, and what was made since goes to the trash, to a
// folder, or stays. With accounts chosen, only what those accounts did.
//
// It has two halves, both jobs of the queue (internal/ops, rewind_run.go):
//
//   - the preview (plan.go, judge.go) works out from the journal
//     (internal/history), the versions and the trash what would be done to
//     which file, one row each (rewind_items). It changes nothing;
//   - the run (run.go) does it to the rows that are selected.
//
// ⚠⚠ It has no way of its own to write a byte. Content comes back through
// versioning, the trash through trash, and both ask what every other write
// asks. Nothing is deleted for good: what is replaced is a version that is
// held (node_versions.hold_until), what is removed is in the trash.
//
// ⚠⚠ A file that is not what the preview saw is left alone, and so is one of
// which it is not certain what it was: that one is shown, not selected.
package rewind

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/coedit"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

const (
	// Fresh is how old a preview may be when it is started.
	Fresh = 24 * time.Hour
	// hold is how long at least the content a run replaced can be brought back;
	// the protection period when that is longer.
	hold = 30 * 24 * time.Hour
	// targetHold keeps the versions a run goes back to while it runs.
	targetHold = 7 * 24 * time.Hour
	// previewLife and reportLife are how long a preview nobody started, and the
	// report of a run, are kept.
	previewLife = 7 * 24 * time.Hour
	reportLife  = 180 * 24 * time.Hour
)

// Service is the two halves. Every field is set before the queue runs.
type Service struct {
	Store    db.Store
	Resolve  func(storageID int64) (storage.Driver, error)
	Versions *versioning.Service
	Queue    *ops.Service

	// What a write asks: the apps' locks, the files people locked (nil where
	// that is off), and who is editing together (nil without it).
	ACL    *acl.Resolver
	Locks  *filelock.Service
	CoEdit *coedit.Relay

	// Syncer is the trash and the moves with their rows, as every protocol has
	// them; PutBack takes an item out of the trash with everything that follows
	// from it; Replaced is told that a file's content was put back.
	Syncer   func() *protocolsync.Syncer
	PutBack  func(ctx context.Context, storageID, nodeID int64) error
	Replaced func(ctx context.Context, nodeID, sizeBefore, versionID int64)

	// Refuses says why userID may not take this storage back, "" when they
	// may: asked by every endpoint, and again whenever a job begins or goes on.
	Refuses func(ctx context.Context, userID, storageID int64) string

	// AtOnce is how many files a run works on at a time; 0 for what the storage takes (slots).
	AtOnce int

	fenced sync.Map // rewind id → release (Fence)
	shown  sync.Map // rewind id → *shownSum (Shown)
}

// Fence keeps the storage scan off the files a run was half way through when
// the server went away, until the run has gone on and ended (rowgate): an
// object that has moved while its row has not looks deleted to the scan, which
// starts sooner than the run does, and it would drop the row. Called once,
// before the scans begin.
//
// A run that ended failed keeps its fence as long as this server runs: it can
// be resumed, and what it left half done is still so.
func (s *Service) Fence(ctx context.Context) {
	runs, err := s.Store.ListRewindsBefore(ctx, math.MaxInt64, 100, model.RewindRunning)
	if err != nil {
		slog.Warn("rewind: the unfinished runs could not be read", slog.String("err", err.Error()))
		return
	}
	for _, w := range runs {
		items, err := s.Store.ListRewindItems(ctx, w.ID, model.RewindItemQuery{Result: model.RewindItemStarted, Limit: 1000})
		if err != nil {
			slog.Warn("rewind: the files of an unfinished run could not be read", slog.Int64("rewind", w.ID), slog.String("err", err.Error()))
			continue
		}
		var paths []string
		for _, i := range items {
			paths = append(paths, places(i)...)
		}
		if len(paths) == 0 {
			continue
		}
		if release, err := rowgate.FenceCtx(ctx, w.StorageID, paths...); err == nil {
			s.fenced.Store(w.ID, release)
		}
	}
}

// places is everywhere an item's file may be while it is being moved. One that
// went to the trash with its folder may come back with the folder.
func places(i *model.RewindItem) []string {
	var out []string
	for _, p := range []string{i.SeenPath, i.Path, i.GoesTo} {
		if p = Clean(p); p != "" {
			out = append(out, p)
		}
	}
	if segs := strings.SplitN(strings.TrimPrefix(Clean(i.SeenPath), "/"), "/", 3); len(segs) == 3 && trash.IsTrashPath(i.SeenPath) {
		out = append(out, "/"+segs[0]+"/"+segs[1])
		if folder, ok := strings.CutSuffix(Clean(i.Path), "/"+segs[2]); ok && folder != "" {
			out = append(out, folder)
		}
	}
	return out
}

// Active is the states a rewind has while a job works for it.
var Active = []string{model.RewindPreparing, model.RewindRunning}

func ms(t time.Time) int64 { return t.UnixMilli() }

func nowMs() *int64 { n := ms(time.Now()); return &n }

// Clean is a folder as a rewind keeps it: "" for the storage itself, else
// "/a/b".
func Clean(dir string) string {
	if c := path.Clean("/" + strings.Trim(dir, "/")); c != "/" {
		return c
	}
	return ""
}

// under reports whether p is below dir, or is it.
func under(p, dir string) bool {
	return dir == "" || p == dir || strings.HasPrefix(p, dir+"/")
}

// RecordSince is since when the journal has every change, or none is known.
// Its lines are kept for the protection period and a little longer.
func (s *Service) RecordSince(ctx context.Context) *int64 {
	since, ok := recovery.Since(ctx, s.Store)
	if !ok {
		return nil
	}
	if oldest := time.Now().Add(-recovery.Period(ctx, s.Store) - history.Slack); since.Before(oldest) {
		since = oldest
	}
	n := ms(since)
	return &n
}

// Preview makes w's row and starts working it out.
func (s *Service) Preview(ctx context.Context, w *model.Rewind) error {
	w.State, w.CreatedMs, w.RecordSince = model.RewindPreparing, ms(time.Now()), s.RecordSince(ctx)
	if err := s.Store.CreateRewind(ctx, w); err != nil {
		return err
	}
	if err := s.submit(ctx, w, ops.OpRewindPreview, 0, model.RewindPreparing); err != nil {
		_ = s.Store.DeleteRewind(context.WithoutCancel(ctx), w.ID)
		return err
	}
	s.sweep(context.WithoutCancel(ctx))
	return nil
}

// submit starts a job for w, whose row is in one of from still.
func (s *Service) submit(ctx context.Context, w *model.Rewind, kind string, total int, from ...string) error {
	_, err := s.Queue.SubmitRewind(ctx, kind, w.StorageID, w.Path, total, func(opID int64) error {
		w.OpID = opID
		ok, err := s.Store.MoveRewind(ctx, w, from...)
		if err == nil && !ok {
			err = Refusal("rewind_state")
		}
		return err
	})
	return err
}

// Refusal is an error the caller answers with a code.
func Refusal(code string) error { return apierr.New(code, nil, errors.New("rewind: "+code)) }

// Start runs a preview that is ready; Resume goes on with a run that stopped
// or broke off. The errors carry a code (apierr).
func (s *Service) Start(ctx context.Context, w *model.Rewind) error {
	if w.State != model.RewindReady {
		return Refusal("rewind_state")
	}
	if w.ReadyMs == nil || time.Since(time.UnixMilli(*w.ReadyMs)) > Fresh {
		return Refusal("rewind_too_old")
	}
	sum, err := s.Sum(ctx, w.ID)
	if err != nil {
		return err
	}
	if sum.Selected == 0 {
		return Refusal("rewind_nothing_selected")
	}
	return s.run(ctx, w, sum, model.RewindReady)
}

// Resume is Start for a run that was begun before.
func (s *Service) Resume(ctx context.Context, w *model.Rewind) error {
	if w.StartedMs == nil || (w.State != model.RewindStopped && w.State != model.RewindFailed) {
		return Refusal("rewind_state")
	}
	if err := s.Store.RetryRewindItems(ctx, w.ID, tryAgain...); err != nil {
		return err
	}
	sum, err := s.Sum(ctx, w.ID)
	if err != nil {
		return err
	}
	return s.run(ctx, w, sum, model.RewindStopped, model.RewindFailed)
}

func (s *Service) run(ctx context.Context, w *model.Rewind, sum *Sum, from ...string) error {
	st, err := s.Store.GetStorage(ctx, w.StorageID)
	if err != nil {
		return err
	}
	if st.ReadOnly || !st.Enabled {
		return Refusal("rewind_read_only")
	}
	busy, err := s.Store.ListRewindsIn(ctx, w.StorageID, model.RewindRunning)
	if err != nil {
		return err
	}
	if len(busy) > 0 {
		return Refusal("rewind_busy")
	}
	if err := s.room(ctx, w, sum.BytesNeeded); err != nil {
		return err
	}
	if err := s.Store.HoldRewindTargets(ctx, w.ID, time.Now().Add(targetHold).Unix()); err != nil {
		return err
	}
	w.State, w.FinishedMs, w.Error = model.RewindRunning, nil, ""
	if w.StartedMs == nil {
		w.StartedMs = nowMs()
	}
	return s.submit(ctx, w, ops.OpRewind, int(sum.Selected), from...)
}

// room asks the storage how much is free, and refuses a run that needs more.
func (s *Service) room(ctx context.Context, w *model.Rewind, need int64) error {
	w.BytesFree = s.free(ctx, w)
	if w.BytesFree != nil && need > *w.BytesFree {
		return Refusal("rewind_no_room")
	}
	return nil
}

func (s *Service) free(ctx context.Context, w *model.Rewind) *int64 {
	drv, err := s.Resolve(w.StorageID)
	if err != nil {
		return nil
	}
	room, err := storage.SpaceOf(ctx, drv, "")
	if err != nil {
		return nil
	}
	free := int64(min(room.Free, math.MaxInt64))
	return &free
}

// Stop ends the job of w: files in hand are finished, the others wait.
func (s *Service) Stop(ctx context.Context, w *model.Rewind) error {
	if w.State != model.RewindRunning {
		return Refusal("rewind_state")
	}
	_, err := s.Queue.Cancel(ctx, w.OpID)
	return err
}

// Drop deletes a preview nobody started.
func (s *Service) Drop(ctx context.Context, w *model.Rewind) error {
	if w.StartedMs != nil {
		return Refusal("rewind_started")
	}
	if w.State == model.RewindPreparing {
		if _, err := s.Queue.Cancel(ctx, w.OpID); err != nil {
			return err
		}
		if over := s.Queue.RewindOver(w.OpID); over != nil {
			select {
			case <-over:
			case <-time.After(30 * time.Second):
				return Refusal("rewind_state")
			}
		}
	}
	return s.Store.DeleteRewind(ctx, w.ID)
}

// sweep lets go of what nobody needs any more.
func (s *Service) sweep(ctx context.Context) {
	now := time.Now()
	old, err := s.Store.ListRewindsBefore(ctx, ms(now.Add(-previewLife)), 20, model.RewindReady, model.RewindFailed)
	if err == nil {
		var reports []*model.Rewind
		reports, err = s.Store.ListRewindsBefore(ctx, ms(now.Add(-reportLife)), 20, model.RewindDone, model.RewindStopped, model.RewindFailed)
		for _, w := range old {
			if w.StartedMs == nil {
				reports = append(reports, w)
			}
		}
		for _, w := range reports {
			if err == nil {
				err = s.Store.DeleteRewind(ctx, w.ID)
			}
		}
	}
	if err != nil {
		slog.Warn("rewind: old previews and reports were not removed", slog.String("err", err.Error()))
	}
}

// Sum is a rewind's items in numbers.
type Sum struct {
	Counts       map[string]int64 // by status
	SelectedBy   map[string]int64 // of the selected ones
	SelectedNew  map[string]int64 // the selected new files, by where they go
	Selected     int64
	BytesNeeded  int64
	Total        int64 // what a run has to do, or had
	Done         int64 // put back
	Failed, Left int64
	Finished     int64 // Done + Failed + Left
}

// Sum counts w's items.
func (s *Service) Sum(ctx context.Context, rewindID int64) (*Sum, error) {
	rows, err := s.Store.TallyRewind(ctx, rewindID)
	if err != nil {
		return nil, err
	}
	sum := &Sum{Counts: map[string]int64{}, SelectedBy: map[string]int64{}, SelectedNew: map[string]int64{}}
	for _, t := range rows {
		sum.Counts[t.Status] += t.Items
		if t.Selected {
			sum.Selected += t.Items
			sum.SelectedBy[t.Status] += t.Items
			if t.NewFiles != "" {
				sum.SelectedNew[t.NewFiles] += t.Items
			}
			switch t.Result {
			case "", model.RewindItemPending, model.RewindItemStarted:
				sum.BytesNeeded += t.Bytes
			}
		}
		if t.Result != "" {
			sum.Total += t.Items
		}
		switch t.Result {
		case model.RewindItemDone:
			sum.Done += t.Items
		case model.RewindItemFailed:
			sum.Failed += t.Items
		case model.RewindItemLeft:
			sum.Left += t.Items
		}
	}
	sum.Finished = sum.Done + sum.Failed + sum.Left
	return sum, nil
}

type shownSum struct {
	sum   *Sum
	until time.Time
}

// Shown is Sum for a screen that asks again and again while w runs. Counting a
// million files takes seconds, so what was counted is shown for ten times as
// long as the counting took.
func (s *Service) Shown(ctx context.Context, w *model.Rewind) (*Sum, error) {
	if w.State != model.RewindRunning {
		s.shown.Delete(w.ID)
		return s.Sum(ctx, w.ID)
	}
	if had, ok := s.shown.Load(w.ID); ok && time.Now().Before(had.(*shownSum).until) {
		return had.(*shownSum).sum, nil
	}
	from := time.Now()
	sum, err := s.Sum(ctx, w.ID)
	if err == nil {
		s.shown.Store(w.ID, &shownSum{sum: sum, until: time.Now().Add(10 * time.Since(from))})
	}
	return sum, err
}

func (s *Sum) counts() ops.RewindCounts {
	return ops.RewindCounts{Total: int(s.Total), Done: int(s.Finished), Failed: int(s.Failed), Skipped: int(s.Left)}
}

// RunRewind implements ops.Rewinder.
func (s *Service) RunRewind(ctx context.Context, run *ops.RewindRun) (ops.RewindCounts, error) {
	w, err := s.Store.GetRewindByOp(ctx, run.OpID)
	if err != nil {
		return ops.RewindCounts{}, err
	}
	if w == nil {
		return ops.RewindCounts{}, Refusal("rewind_not_found")
	}
	if code := s.Refuses(ctx, run.ActorID, w.StorageID); code != "" {
		return ops.RewindCounts{}, Refusal(code)
	}
	if run.Preview {
		return s.plan(ctx, w, run)
	}
	return s.work(ctx, w, run)
}

// RewindEnded implements ops.Rewinder.
func (s *Service) RewindEnded(ctx context.Context, opID int64, status string, err error) {
	w, gerr := s.Store.GetRewindByOp(ctx, opID)
	if gerr != nil || w == nil {
		return // a preview that was deleted
	}
	was := w.State
	switch {
	case status == ops.StatusFailed:
		w.State, w.Error = model.RewindFailed, codeOf(err)
	case status == ops.StatusCancelled && was == model.RewindPreparing:
		w.State, w.Error = model.RewindFailed, "rewind_cancelled"
	case status == ops.StatusCancelled:
		w.State = model.RewindStopped
	case was == model.RewindPreparing:
		w.State, w.ReadyMs, w.BytesFree = model.RewindReady, nowMs(), s.free(ctx, w)
	default:
		w.State = model.RewindDone
	}
	if was == model.RewindRunning {
		w.FinishedMs = nowMs()
	}
	if _, merr := s.Store.MoveRewind(ctx, w, Active...); merr != nil {
		slog.Error("rewind: how a job ended could not be written down", slog.Int64("rewind", w.ID), slog.String("err", merr.Error()))
		return
	}
	if was == model.RewindRunning {
		if release, held := s.fenced.Load(w.ID); held && w.State != model.RewindFailed {
			s.fenced.Delete(w.ID)
			release.(func())()
		}
		s.audit(ctx, w)
	}
}

func codeOf(err error) string {
	if code, _ := apierr.CodeOf(err); code != "" && code != ops.HeldCode {
		return code
	}
	if err != nil {
		slog.Error("rewind: a job broke off", slog.String("err", err.Error()))
	}
	return "rewind_broke_off"
}

// audit writes down how a run ended. Who began, stopped or resumed it is on
// their request's own row.
func (s *Service) audit(ctx context.Context, w *model.Rewind) {
	e := &model.AuditEntry{Action: "rewind.finish", TargetType: "rewind", TargetID: strconv.FormatInt(w.ID, 10),
		Metadata: map[string]any{"storage_id": w.StorageID, "path": "/" + strings.TrimPrefix(w.Path, "/"),
			"at": time.UnixMilli(w.AtMs).UTC().Format(time.RFC3339), "state": w.State}}
	if w.Error != "" {
		e.Metadata["reason"] = w.Error
	}
	if sum, err := s.Sum(ctx, w.ID); err == nil {
		e.Metadata["done"], e.Metadata["failed"], e.Metadata["skipped"] = sum.Done, sum.Failed, sum.Left
	}
	if op, err := s.Queue.Get(ctx, w.OpID); err == nil && op != nil {
		e.UserID = op.ActorID
	}
	if err := s.Store.InsertAuditEntry(ctx, e); err != nil {
		slog.Warn("rewind: the end of a run was not written to the audit log", slog.Int64("rewind", w.ID), slog.String("err", err.Error()))
	}
}
