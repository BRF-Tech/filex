package rules

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// Refusal is why the owner may not, or cannot now, do what a rule asks.
type Refusal struct {
	Code string
	// Retry: it may be otherwise in a while (a lock, a storage that does not
	// answer). A permission, a quota and an encrypted folder are not asked
	// about again.
	Retry bool
}

// Doer does what a rule asks as its owner, through the doors a request of
// theirs goes through (handlers/rules_do.go). nil: done, or allowed.
//
// ⚠⚠ The engine asks nothing of the queue but how a job stands: ops.SubmitTo
// checks no permission.
type Doer interface {
	// As is ctx with the owner on it as they are now, in their tenant.
	As(ctx context.Context, r *model.FileRule) (context.Context, *Refusal)
	// Folder asks whether the caller may look into a folder, and whether it
	// is one no rule enters (encrypted).
	Folder(ctx context.Context, storageID int64, rel string) *Refusal
	// Sees answers which paths of a storage the caller may look at. A file
	// they may not is no file of theirs: it is not taken up, and not named.
	Sees(ctx context.Context, storageID int64) (func(rel string) bool, *Refusal)
	Tag(ctx context.Context, n *model.Node, tags []Tag) *Refusal
	// Submit asks for a copy, a move or a delete and answers the queue's job.
	Submit(ctx context.Context, what string, n *model.Node, destStorageID int64, dest string) (int64, *Refusal)
	// Again asks for a job that failed to be carried on.
	Again(ctx context.Context, opID int64) *Refusal
}

// Queue is how a job stands (*ops.Service).
type Queue interface {
	Get(ctx context.Context, id int64) (*ops.Op, error)
	FindRuleOp(ctx context.Context, actorID, runID int64, step int) (int64, error)
}

// Options are what the engine works with.
type Options struct {
	Store    db.Store
	Do       Doer
	Queue    Queue
	Notify   notify.Service
	Switches *Switches
	// Off: rules never run on this server (demo mode).
	Off bool
	Log *slog.Logger
	// Now is the clock, for tests.
	Now func() time.Time
}

// The engine's times.
const (
	// Settle is how long a file has to stay as it is before a rule touches it.
	Settle = 30 * time.Second
	// reread is how far back every pass reads the journal again.
	reread = 10 * time.Minute
	// lease is how long a server holds what it took.
	lease = 5 * time.Minute
	// every is how often the journal is read when nothing wakes the engine.
	every = 30 * time.Second
	// wakeGap is the least time between two readings.
	wakeGap = 5 * time.Second
	// tellAfter is how long finished runs wait for others to be told with:
	// arrivals come as they come, a due time is told once it is all done, or
	// when a file of it is still tried again after tellDueAfter.
	tellAfter    = time.Minute
	tellDueAfter = time.Hour
	// neverFinished is when an upload that does not end is given up.
	neverFinished = 7 * 24 * time.Hour
	// KeepRuns is how long the history is kept.
	KeepRuns = 30 * 24 * time.Hour
	batch    = 10
	page     = 1000
)

// CursorKey is the setting that says up to when the journal was read, or that
// rules were off.
const CursorKey = "rules.cursor"

const cursorOff = "off"

// SettingKey is the administrator's switch (instancesettings).
const SettingKey = "rules.enabled"

var retryAfter = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

// Service is the engine.
type Service struct {
	o    Options
	who  string
	wake chan struct{}

	mu sync.Mutex // one pass at a time
	// seen are the changes each rule has looked at, by the change's time:
	// they come round again for ten minutes.
	seen map[seenKey]int64
	// was are the paths a watched folder had: a line of the journal names the
	// folder as it was called then.
	was      map[int64][]string
	prunedAt time.Time
}

type seenKey struct {
	rule     int64
	revision int
	change   int64
}

// New builds the engine.
func New(o Options) *Service {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return &Service{o: o, who: hex.EncodeToString(b), wake: make(chan struct{}, 1), seen: map[seenKey]int64{}, was: map[int64][]string{}}
}

// Twin is the engine of another server over the same database and doors, with
// a clock of its own: for the tests of two servers, and of what a time brings.
func (s *Service) Twin(now func() time.Time) *Service {
	o := s.o
	o.Now = now
	return New(o)
}

// Wake makes the engine look soon. It never waits.
func (s *Service) Wake() {
	if s == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Start runs the engine until ctx ends.
func (s *Service) Start(ctx context.Context) {
	if s == nil || s.o.Do == nil || s.o.Queue == nil {
		return
	}
	if s.o.Off {
		s.o.Log.Info("rules: off (demo mode)")
		return
	}
	go func() {
		var read time.Time
		for {
			now := time.Now()
			more := now.Sub(read) < wakeGap // woken too soon: read again shortly
			if !more {
				read = now
				s.guard("read", func() error { return s.Collect(ctx) })
			}
			var runs bool
			s.guard("run", func() (err error) { runs, err = s.Work(ctx); return err })
			wait := every
			if more || runs {
				wait = time.Second
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			case <-s.wake:
				timer.Stop()
				// A burst of writes is one reading.
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
	}()
}

func (s *Service) guard(what string, f func() error) {
	defer func() {
		if p := recover(); p != nil {
			s.o.Log.Error("rules: panic", slog.String("in", what), slog.Any("panic", p))
		}
	}()
	if err := f(); err != nil && !errors.Is(err, context.Canceled) {
		s.o.Log.Warn("rules: a pass did not finish", slog.String("in", what), slog.String("err", err.Error()))
	}
}

func (s *Service) ms() int64 { return s.o.Now().UnixMilli() }

// Collect opens a run for every file a rule has to do something with: those
// that arrived, and those in the folder of a schedule that is due.
func (s *Service) Collect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	from, on, err := s.cursor(ctx)
	if err != nil || !on {
		return err
	}
	started := s.ms()
	rows, err := s.o.Store.ListFileRules(ctx, model.FileRuleFilter{})
	if err != nil {
		return err
	}
	watching := map[int64][]*Parsed{}
	var failed error
	for _, row := range rows {
		p, err := Parse(row)
		if err != nil {
			failed = fmt.Errorf("rule %d: %w", row.ID, err)
			continue
		}
		if _, ok := p.MayRun(); !ok || p.PausedCode != "" {
			continue
		}
		if row.Trigger == model.RuleSchedule {
			if row.NextDueMs > 0 && row.NextDueMs <= started {
				failed = errors.Join(failed, s.due(ctx, p))
			}
			continue
		}
		if ok, err := s.place(ctx, p); err != nil || !ok {
			failed = errors.Join(failed, err)
			continue
		}
		watching[p.StorageID] = append(watching[p.StorageID], p)
	}
	for storageID, rules := range watching {
		failed = errors.Join(failed, s.arrivals(ctx, storageID, rules, from))
	}
	if failed != nil {
		return failed // the cursor stays: all of it is read again
	}
	for k, at := range s.seen {
		if at < started-2*reread.Milliseconds() {
			delete(s.seen, k)
		}
	}
	return s.o.Store.UpsertSetting(ctx, CursorKey, strconv.FormatInt(started, 10))
}

// enabled reads the administrator's switch, which another server may have
// turned: a row that is not there, or cannot be read, changes nothing.
func (s *Service) enabled(ctx context.Context) bool {
	if raw, err := s.o.Store.GetSetting(ctx, SettingKey); err == nil && s.o.Switches != nil {
		if on, ok := dbsetting.ParseBool(raw); ok {
			s.o.Switches.SetEnabled(on)
		}
	}
	return s.o.Switches.Enabled()
}

// cursor is from when the journal has to be read, and whether rules are on.
// Rules that were off look at nothing that arrived meanwhile.
func (s *Service) cursor(ctx context.Context) (int64, bool, error) {
	at, err := s.o.Store.GetSetting(ctx, CursorKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	if !s.enabled(ctx) {
		if at != cursorOff {
			return 0, false, s.o.Store.UpsertSetting(ctx, CursorKey, cursorOff)
		}
		return 0, false, nil
	}
	now := s.ms()
	if at == cursorOff {
		if err := s.o.Store.RestartFileRules(ctx, now); err != nil {
			return 0, false, err
		}
		return now, true, s.o.Store.UpsertSetting(ctx, CursorKey, strconv.FormatInt(now, 10))
	}
	last, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		last = now
	}
	return min(last, now) - reread.Milliseconds(), true, nil
}

// place finds where the watched folder is now. One that is gone stops the
// rule.
func (s *Service) place(ctx context.Context, p *Parsed) (bool, error) {
	at := ""
	if p.FolderNodeID != 0 {
		n, gone, err := s.node(ctx, p.FolderNodeID)
		if err != nil {
			return false, err
		}
		if gone || n.Type != model.NodeTypeDirectory || n.StorageID != p.StorageID {
			return false, s.stop(ctx, p, CodeFolderGone)
		}
		at = Rel(n.Path)
	} else if st, err := s.o.Store.GetStorage(ctx, p.StorageID); err != nil || st == nil {
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			return false, s.stop(ctx, p, CodeFolderGone)
		}
		return false, err
	}
	known := s.was[p.ID]
	if len(known) == 0 {
		known = []string{Rel(p.FolderPath)}
	}
	if known[len(known)-1] != at {
		known = append(known, at)
	}
	s.was[p.ID] = known
	if Rel(p.FolderPath) != at {
		p.FolderPath = "/" + at
		return true, s.o.Store.SetFileRuleFolder(ctx, p.ID, p.FolderPath)
	}
	return true, nil
}

// node reads a live row; gone when it has none, or lies in the trash.
func (s *Service) node(ctx context.Context, id int64) (n *model.Node, gone bool, err error) {
	n, err = s.o.Store.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && n == nil) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	return n, n.DeletedAt != nil, nil
}

// watched reports whether a path of the journal was in the rule's folder, by
// any name the folder had.
func (s *Service) watched(p *Parsed, rel string) bool {
	for _, dir := range s.was[p.ID] {
		if Inside(dir, rel, p.Subfolders) {
			return true
		}
	}
	return false
}

// arrivals reads a storage's journal for the rules that watch it.
func (s *Service) arrivals(ctx context.Context, storageID int64, rules []*Parsed, from int64) error {
	first := int64(-1)
	for _, p := range rules {
		if at := max(from, p.SinceMs); first < 0 || at < first {
			first = at
		}
	}
	taken := map[int64]*intake{}
	for after := int64(0); ; {
		lines, err := s.o.Store.ListFileChanges(ctx, storageID, first, after, page)
		if err != nil {
			return err
		}
		for _, c := range lines {
			after = c.ID
			// ⚠⚠ What a rule did starts no rule: not this one, not another.
			if c.RuleID != nil || (c.Kind != model.ChangeCreate && c.Kind != model.ChangeMove) {
				continue
			}
			for _, p := range rules {
				k := seenKey{p.ID, p.Revision, c.ID}
				if _, before := s.seen[k]; before || c.AtMs < p.SinceMs {
					continue
				}
				in := taken[p.ID]
				if in == nil {
					in = &intake{}
					taken[p.ID] = in
				}
				if in.full {
					continue
				}
				if err := s.arrival(ctx, p, c, in); err != nil {
					return err
				}
				if !in.full {
					s.seen[k] = c.AtMs
				}
			}
		}
		if len(lines) < page {
			break
		}
	}
	for id, in := range taken {
		if in.opened > 0 {
			if err := s.o.Store.CountFileRulePass(ctx, id, s.ms()); err != nil {
				return err
			}
		}
	}
	return nil
}

// intake is what a rule took up in this pass.
type intake struct {
	opened int
	left   int // of the hour's, once asked
	asked  bool
	full   bool
	sees   func(rel string) bool
}

// may asks, once a pass, what of the storage the rule's owner sees; false
// when the rule stopped over it.
func (s *Service) may(ctx context.Context, p *Parsed, in *intake) (bool, error) {
	if in.sees != nil {
		return true, nil
	}
	asOwner, no := s.o.Do.As(ctx, p.FileRule)
	if no == nil {
		in.sees, no = s.o.Do.Sees(asOwner, p.StorageID)
	}
	if no == nil {
		return true, nil
	}
	if no.Retry {
		return false, errors.New(no.Code)
	}
	in.full = true
	return false, s.stop(ctx, p, no.Code)
}

// arrival opens runs for what one change brought into the folder: a file, or
// the files of a folder that was moved in.
func (s *Service) arrival(ctx context.Context, p *Parsed, c *model.FileChange, in *intake) error {
	at := c.Path
	if c.Kind == model.ChangeMove {
		at = c.DestPath
	}
	key := func(node int64) string { return fmt.Sprintf("c:%d:%d", c.ID, node) }
	if c.NodeType == model.NodeTypeDirectory {
		// A new folder is empty; what comes into it has lines of its own.
		if c.Kind != model.ChangeMove || !p.Subfolders || !s.watched(p, at) || s.watched(p, c.Path) {
			return nil
		}
		dir, gone, err := s.node(ctx, c.NodeID)
		if err != nil || gone {
			return err
		}
		below, _, err := Files(ctx, s.o.Store, Scope{StorageID: dir.StorageID, NodeID: dir.ID, Path: dir.Path, Deep: true}, PerHour+1,
			func(n *model.Node) bool { return p.Cond.NameFits(n.Name) })
		if err != nil {
			return err
		}
		for _, n := range below {
			if err := s.take(ctx, p, n, key(n.ID), Settle, in); err != nil || in.full {
				return err
			}
		}
		return nil
	}
	// The name it came with, not the one it has now: a file that got the name the
	// rule waits for later has a line of that too, and is taken once.
	if c.NodeType != model.NodeTypeFile || !s.watched(p, at) || !p.Cond.NameFits(path.Base(at)) {
		return nil
	}
	if c.Kind == model.ChangeMove && s.watched(p, c.Path) &&
		// Renamed where it was. That is no arrival, except for a name the rule
		// waits for: a program that writes `report.pdf.part` and renames it
		// when it is whole.
		(p.Cond.NameFits(path.Base(c.Path)) || !p.Cond.NameFits(path.Base(at))) {
		return nil
	}
	n, gone, err := s.node(ctx, c.NodeID)
	if err != nil || gone {
		return err
	}
	return s.take(ctx, p, n, key(n.ID), Settle, in)
}

// take opens a run for a file, unless its name says it is not the rule's.
func (s *Service) take(ctx context.Context, p *Parsed, n *model.Node, key string, wait time.Duration, in *intake) error {
	if n.Type != model.NodeTypeFile || syspath.Hidden(n.Path) || !p.Cond.NameFits(n.Name) {
		return nil
	}
	if ok, err := s.may(ctx, p, in); err != nil || !ok || !in.sees(Rel(n.Path)) {
		return err
	}
	now := s.ms()
	if !in.asked {
		had, err := s.o.Store.CountFileRuleRuns(ctx, p.ID, max(now-time.Hour.Milliseconds(), p.SinceMs))
		if err != nil {
			return err
		}
		in.asked, in.left = true, PerHour-had
	}
	if in.left <= 0 {
		// The ones it has are carried out; no more are taken.
		in.full = true
		return s.stop(ctx, p, CodeTooMany)
	}
	added, err := s.o.Store.AddFileRuleRun(ctx, &model.FileRuleRun{
		RuleID: p.ID, RuleRevision: p.Revision, TriggerKey: key, NodeID: n.ID, Path: n.Path,
		State: model.RuleRunWaiting, Seen: looks(n), NotBeforeMs: now + wait.Milliseconds(), CreatedMs: now,
	})
	if err != nil {
		return err
	}
	if added {
		in.opened++
		in.left--
	}
	return nil
}

// looks is what a file is, for telling that it changed since.
func looks(n *model.Node) string {
	at := ""
	if n.BackendMtime != nil {
		at = strconv.FormatInt(n.BackendMtime.UnixMilli(), 10)
	}
	etag := n.Etag
	if len(etag) > 120 {
		etag = etag[:120]
	}
	return fmt.Sprintf("%s|%d|%s|%s", n.TransferState, n.Size, at, etag)
}

// due opens the runs of a schedule whose time has come. One that was missed
// while the server was down comes once, now.
func (s *Service) due(ctx context.Context, p *Parsed) error {
	now := s.o.Now()
	when := p.NextDueMs
	got, err := s.o.Store.ClaimFileRuleDue(ctx, p.ID, when, s.who, now.UnixMilli(), now.Add(lease).UnixMilli())
	if err != nil || !got {
		return err
	}
	next, err := p.When.Next(p.TimeZone, now)
	if err != nil {
		return s.stop(ctx, p, CodeBadSchedule)
	}
	in := &intake{}
	ok, err := s.place(ctx, p)
	if err == nil && ok {
		var files []*model.Node
		if ok, err = s.may(ctx, p, in); err == nil && ok {
			files, _, err = Files(ctx, s.o.Store, p.Scope(), PerHour+1, func(n *model.Node) bool {
				return p.Cond.Fits(n, now) && in.sees(Rel(n.Path))
			})
		}
		if err == nil {
			for _, n := range files {
				if err = s.take(ctx, p, n, fmt.Sprintf("s:%d:%d", when, n.ID), 0, in); err != nil || in.full {
					break
				}
			}
		}
	}
	if err != nil {
		return err // the lease runs out and the due time is taken again
	}
	if ok && in.opened == 0 && !in.full {
		if _, err := s.o.Store.AddFileRuleRun(ctx, &model.FileRuleRun{
			RuleID: p.ID, RuleRevision: p.Revision, TriggerKey: fmt.Sprintf("s:%d:0", when),
			State: model.RuleRunDone, Code: CodeNothing, CreatedMs: now.UnixMilli(), EndedMs: now.UnixMilli(),
		}); err != nil {
			return err
		}
	}
	if err := s.o.Store.CountFileRulePass(ctx, p.ID, now.UnixMilli()); err != nil {
		return err
	}
	return s.o.Store.EndFileRuleDue(ctx, p.ID, when, s.who, next.UnixMilli())
}

// Work carries on the runs whose turn has come, and says whether more is to be
// done within the next seconds.
func (s *Service) Work(ctx context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled(ctx) {
		return false, nil
	}
	now := s.o.Now()
	for {
		runs, err := s.o.Store.ClaimFileRuleRuns(ctx, s.who, now.UnixMilli(), s.held(), batch)
		if err != nil {
			return false, err
		}
		for _, run := range runs {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if err := s.turn(ctx, run); err != nil {
				s.o.Log.Warn("rules: a run did not go on", slog.Int64("run", run.ID), slog.String("err", err.Error()))
			}
		}
		if len(runs) < batch {
			break
		}
	}
	if err := s.tell(ctx); err != nil {
		return false, err
	}
	if now.Sub(s.prunedAt) >= time.Hour {
		s.prunedAt = now
		if _, err := s.o.Store.PruneFileRuleRuns(ctx, now.Add(-KeepRuns).UnixMilli()); err != nil {
			return false, err
		}
	}
	next, err := s.o.Store.NextFileRuleRun(ctx)
	return next > 0 && next <= s.o.Now().Add(every).UnixMilli(), err
}

func (s *Service) held() int64 { return s.o.Now().Add(lease).UnixMilli() }

// turn carries one run as far as it goes without waiting.
func (s *Service) turn(ctx context.Context, run *model.FileRuleRun) error {
	row, err := s.o.Store.GetFileRule(ctx, run.RuleID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // deleted, and its runs with it
	}
	if err != nil {
		return err
	}
	p, err := Parse(row)
	if err != nil {
		return err
	}
	if run.State == model.RuleRunRunning && run.OpID == 0 {
		// Whoever had this run was about to queue a job, or had just done so.
		if run.OpID, err = s.o.Queue.FindRuleOp(ctx, p.OwnerID, run.ID, run.Step); err != nil {
			return err
		}
	}
	if run.OpID > 0 {
		if on, err := s.follow(ctx, p, run); err != nil || !on {
			return err
		}
		if run.Step >= len(p.Actions) && run.RuleRevision == p.Revision {
			return s.end(ctx, p, run, model.RuleRunDone, "")
		}
	}
	// ⚠⚠ Asked before every action, of the rule as it is now.
	switch code, ok := p.MayRun(); {
	case !ok:
		return s.end(ctx, p, run, model.RuleRunSkipped, code)
	case run.RuleRevision != p.Revision:
		return s.end(ctx, p, run, model.RuleRunSkipped, CodeChanged)
	case run.CreatedMs < p.SinceMs:
		return s.end(ctx, p, run, model.RuleRunSkipped, CodeStopped)
	}
	asOwner, no := s.o.Do.As(ctx, p.FileRule)
	if no != nil {
		return s.refusedAll(ctx, p, run, no)
	}
	n, gone, err := s.node(ctx, run.NodeID)
	if err != nil {
		return err
	}
	if gone && run.Step < len(p.Actions) && p.Actions[run.Step].Type != ActNotify {
		return s.end(ctx, p, run, model.RuleRunSkipped, CodeMovedAway)
	}
	if run.Step == 0 {
		if on, err := s.ready(ctx, asOwner, p, run, n); err != nil || !on {
			return err
		}
	}
	for run.Step < len(p.Actions) {
		a := p.Actions[run.Step]
		switch a.Type {
		case ActNotify:
			run.Notice = 1
		case ActTag:
			if no := s.o.Do.Tag(asOwner, n, a.Tags); no != nil {
				return s.refused(ctx, p, run, no)
			}
		case ActCopy, ActMove, ActTrash:
			return s.submit(ctx, asOwner, p, run, n, a)
		default:
			return s.end(ctx, p, run, model.RuleRunFailed, CodeChanged)
		}
		run.Step++
		if ok, err := s.o.Store.SaveFileRuleRun(ctx, run, s.who, s.held()); err != nil || !ok {
			return err
		}
	}
	return s.end(ctx, p, run, model.RuleRunDone, "")
}

// ready asks, before the first action, whether the file is still the one the
// rule is about, whole and left alone.
func (s *Service) ready(ctx, asOwner context.Context, p *Parsed, run *model.FileRuleRun, n *model.Node) (bool, error) {
	if ok, err := s.place(ctx, p); err != nil {
		return false, err
	} else if !ok {
		return false, s.end(ctx, p, run, model.RuleRunSkipped, CodeFolderGone)
	}
	if no := s.o.Do.Folder(asOwner, p.StorageID, Rel(p.FolderPath)); no != nil {
		return false, s.refusedAll(ctx, p, run, no)
	}
	if n.StorageID != p.StorageID || n.Type != model.NodeTypeFile || !Inside(p.FolderPath, n.Path, p.Subfolders) {
		return false, s.end(ctx, p, run, model.RuleRunSkipped, CodeMovedAway)
	}
	sees, no := s.o.Do.Sees(asOwner, n.StorageID)
	if no != nil {
		return false, s.refusedAll(ctx, p, run, no)
	}
	if !sees(Rel(n.Path)) {
		return false, s.end(ctx, p, run, model.RuleRunSkipped, model.RuleNoMatch)
	}
	run.Path = n.Path
	now := s.o.Now()
	if n.TransferState == model.TransferStateStaged || looks(n) != run.Seen {
		// Still on its way, or changed while the rule waited: it waits again.
		if now.Sub(time.UnixMilli(run.CreatedMs)) > neverFinished {
			return false, s.end(ctx, p, run, model.RuleRunSkipped, CodeNotFinished)
		}
		run.Seen, run.State = looks(n), model.RuleRunWaiting
		run.NotBeforeMs = now.Add(Settle).UnixMilli()
		_, err := s.o.Store.SaveFileRuleRun(ctx, run, s.who, 0)
		return false, err
	}
	if !p.Cond.Fits(n, now) {
		return false, s.end(ctx, p, run, model.RuleRunSkipped, model.RuleNoMatch)
	}
	// A rule on a folder does not go into an encrypted one below it.
	if _, enc, err := e2e.FindRootOrErr(ctx, s.o.Store, n.StorageID, leafname.Folder(Rel(n.Path))); err != nil {
		return false, err
	} else if enc {
		return false, s.end(ctx, p, run, model.RuleRunSkipped, CodeEncrypted)
	}
	return true, nil
}

// submit asks for a copy, a move or a delete, as the owner.
func (s *Service) submit(ctx, asOwner context.Context, p *Parsed, run *model.FileRuleRun, n *model.Node, a Action) error {
	dest := ""
	if a.Type != ActTrash {
		if a.NodeID != 0 {
			d, gone, err := s.node(ctx, a.NodeID)
			if err != nil {
				return err
			}
			if gone || d.Type != model.NodeTypeDirectory || d.StorageID != a.StorageID {
				if err := s.stop(ctx, p, CodeFolderGone); err != nil {
					return err
				}
				return s.end(ctx, p, run, model.RuleRunSkipped, CodeFolderGone)
			}
			dest = Rel(d.Path)
		}
		// Asked when it was saved, and again: either folder may have moved.
		if a.StorageID == p.StorageID && Covers(p.FolderPath, dest, p.Subfolders) {
			if err := s.stop(ctx, p, CodeDestInside); err != nil {
				return err
			}
			return s.end(ctx, p, run, model.RuleRunSkipped, CodeDestInside)
		}
		if no := s.o.Do.Folder(asOwner, a.StorageID, dest); no != nil {
			return s.refusedAll(ctx, p, run, no)
		}
	}
	// Written before it is asked for, under the claim: from here on, whoever
	// finds this run looks for its job first.
	run.State, run.OpID, run.Code = model.RuleRunRunning, 0, ""
	if ok, err := s.o.Store.SaveFileRuleRun(ctx, run, s.who, s.held()); err != nil || !ok {
		return err
	}
	// ⚠⚠ The last question before a file goes to the trash is asked of the rule
	// as it is in the database now, not as it was when this turn began.
	row, err := s.o.Store.GetFileRule(ctx, p.ID)
	if err != nil {
		return err
	}
	now, err := Parse(row)
	if err != nil {
		return err
	}
	if code, ok := now.MayRun(); !ok || now.Revision != p.Revision {
		if ok {
			code = CodeChanged
		}
		return s.end(ctx, p, run, model.RuleRunSkipped, code)
	}
	asRule := activity.WithSource(asOwner, activity.Source{
		Protocol: activity.ProtocolSystem, Rule: p.ID, RuleRun: run.ID, RuleStep: run.Step, RuleName: p.Name,
	})
	id, no := s.o.Do.Submit(asRule, a.Type, n, a.StorageID, dest)
	if no != nil {
		return s.refused(ctx, p, run, no)
	}
	run.OpID = id
	return s.wait(ctx, run, time.Second)
}

// jobDenied is the queue's answer for an item the account may no longer change
// (handlers.JobGuard).
const jobDenied = "job_item_denied"

// wait lets go of a run until d is over.
func (s *Service) wait(ctx context.Context, run *model.FileRuleRun, d time.Duration) error {
	run.NotBeforeMs = s.o.Now().Add(d).UnixMilli()
	_, err := s.o.Store.SaveFileRuleRun(ctx, run, s.who, 0)
	return err
}

// follow looks at the job of the action under way; true when it is done and
// the run goes on.
func (s *Service) follow(ctx context.Context, p *Parsed, run *model.FileRuleRun) (bool, error) {
	op, err := s.o.Queue.Get(ctx, run.OpID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, s.end(ctx, p, run, model.RuleRunFailed, CodeCancelled)
	}
	if err != nil {
		return false, err
	}
	switch op.Status {
	case ops.StatusOK:
	case ops.StatusCancelled:
		return false, s.end(ctx, p, run, model.RuleRunFailed, CodeCancelled)
	case ops.StatusFailed, ops.StatusPartial:
		if run.Code == CodeOpFailed { // its time to try again has come
			asOwner, no := s.o.Do.As(ctx, p.FileRule)
			if no != nil {
				return false, s.refusedAll(ctx, p, run, no)
			}
			if code, ok := p.MayRun(); !ok {
				return false, s.end(ctx, p, run, model.RuleRunSkipped, code)
			}
			run.Code = ""
			if op.DestStorageID == 0 || op.DestStorageID == op.StorageID || op.ErrorCode == jobDenied {
				// Within a storage it did nothing, and neither did one whose
				// owner lost the right as its turn came: asked for again, and
				// the doors then say what is missing.
				run.OpID, run.State = 0, model.RuleRunWaiting
				return true, nil
			}
			// Between two, what it carried over is there: the same job goes on.
			if no := s.o.Do.Again(asOwner, run.OpID); no != nil {
				return false, s.end(ctx, p, run, model.RuleRunFailed, no.Code)
			}
			return false, s.wait(ctx, run, time.Second)
		}
		if strings.Contains(op.ErrorCode, "quota") {
			return false, s.end(ctx, p, run, model.RuleRunFailed, CodeQuota)
		}
		if run.Attempts >= len(retryAfter) {
			return false, s.end(ctx, p, run, model.RuleRunFailed, CodeOpFailed)
		}
		run.Code = CodeOpFailed
		run.Attempts++
		return false, s.wait(ctx, run, retryAfter[run.Attempts-1])
	case ops.StatusPaused:
		return false, s.wait(ctx, run, time.Minute)
	default:
		return false, s.wait(ctx, run, 2*time.Second)
	}
	did, err := s.o.Store.ListRuleRunChanges(ctx, run.ID)
	if err != nil {
		return false, err
	}
	for _, c := range did {
		if c.NodeType != model.NodeTypeFile || (c.Kind != model.ChangeCreate && c.Kind != model.ChangeMove) {
			continue
		}
		at := c.Path
		if c.Kind == model.ChangeMove {
			at = c.DestPath
		}
		if st, err := s.o.Store.GetStorage(ctx, c.StorageID); err == nil && st != nil {
			run.DestPath = st.Name + "://" + Rel(at)
		}
		if run.Step < len(p.Actions) && p.Actions[run.Step].Type == ActMove {
			run.NodeID = c.NodeID
		}
	}
	if no, err := s.tagAgain(ctx, p, run); err != nil {
		return false, err
	} else if no != nil {
		return false, s.end(ctx, p, run, model.RuleRunFailed, no.Code)
	}
	run.OpID, run.Attempts, run.Code = 0, 0, ""
	run.Step++
	run.State = model.RuleRunWaiting
	return s.o.Store.SaveFileRuleRun(ctx, run, s.who, s.held())
}

// tagAgain puts the tags of the actions before a move on the file it became:
// a move to another storage makes a new file there, and tags do not follow it.
func (s *Service) tagAgain(ctx context.Context, p *Parsed, run *model.FileRuleRun) (*Refusal, error) {
	if run.Step >= len(p.Actions) || p.Actions[run.Step].Type != ActMove || p.Actions[run.Step].StorageID == p.StorageID {
		return nil, nil
	}
	for _, a := range p.Actions[:run.Step] {
		if a.Type != ActTag {
			continue
		}
		n, gone, err := s.node(ctx, run.NodeID)
		if err != nil || gone {
			return nil, err
		}
		asOwner, no := s.o.Do.As(ctx, p.FileRule)
		if no == nil {
			no = s.o.Do.Tag(asOwner, n, a.Tags)
		}
		if no != nil {
			return no, nil
		}
	}
	return nil, nil
}

// refused is a no to one file: later perhaps, or not at all.
func (s *Service) refused(ctx context.Context, p *Parsed, run *model.FileRuleRun, no *Refusal) error {
	if !no.Retry || run.Attempts >= len(retryAfter) {
		return s.end(ctx, p, run, model.RuleRunFailed, no.Code)
	}
	run.State, run.Code = model.RuleRunWaiting, no.Code
	run.Attempts++
	return s.wait(ctx, run, retryAfter[run.Attempts-1])
}

// refusedAll is a no that holds for every file: the owner is gone, or their
// way into the folder is. The rule stops.
func (s *Service) refusedAll(ctx context.Context, p *Parsed, run *model.FileRuleRun, no *Refusal) error {
	if no.Retry {
		return s.refused(ctx, p, run, no)
	}
	if err := s.stop(ctx, p, no.Code); err != nil {
		return err
	}
	return s.end(ctx, p, run, model.RuleRunSkipped, no.Code)
}

func (s *Service) end(ctx context.Context, p *Parsed, run *model.FileRuleRun, state, code string) error {
	if state == model.RuleRunSkipped && run.Step > 0 {
		state = model.RuleRunDone // in part: the code says why no further
	}
	run.State, run.Code, run.EndedMs = state, code, s.ms()
	if state == model.RuleRunFailed {
		run.Notice = 1 // asked for or not: what went wrong is said
	}
	if ok, err := s.o.Store.SaveFileRuleRun(ctx, run, s.who, 0); err != nil || !ok || code == model.RuleNoMatch {
		return err
	}
	streak, err := s.o.Store.CountFileRuleRun(ctx, p.ID, *run)
	if err == nil && state == model.RuleRunFailed && streak >= MaxFailures {
		return s.stop(ctx, p, CodeTooManyErrors)
	}
	return err
}

// stop stops a rule and tells its owner, once.
func (s *Service) stop(ctx context.Context, p *Parsed, code string) error {
	did, err := s.o.Store.PauseFileRule(ctx, p.ID, code, s.ms())
	if err != nil || !did {
		return err
	}
	p.PausedCode = code
	if code != CodeTooMany {
		if err := s.o.Store.SkipFileRuleRuns(ctx, p.ID, code, s.ms()); err != nil {
			return err
		}
	}
	s.o.Log.Info("rules: a rule stopped", slog.Int64("rule", p.ID), slog.String("why", code))
	meta := map[string]any{"code": code, "by": "filex", "owner_id": p.OwnerID}
	if p.TenantID != nil {
		meta["tenant_id"] = *p.TenantID
	}
	meta["target_name"] = p.Name
	if err := s.o.Store.InsertAuditEntry(ctx, &model.AuditEntry{
		Action: AuditActionPause, TargetType: AuditTarget, TargetID: strconv.FormatInt(p.ID, 10),
		Metadata: meta, TenantID: p.TenantID, CreatedAt: s.o.Now(),
	}); err != nil {
		s.o.Log.Warn("rules: audit row not written", slog.String("err", err.Error()))
	}
	s.send(ctx, notify.Event{
		Event: notify.EventRulePaused, Severity: notify.SeverityWarning, UserID: &p.OwnerID,
		Target: notify.SettingsTarget("rules"),
		Meta:   map[string]any{"rule": p.Name, "rule_id": p.ID, "reason_code": "file_rule_" + code, "reason": code},
	})
	return nil
}

func (s *Service) send(ctx context.Context, ev notify.Event) {
	if s.o.Notify == nil {
		return
	}
	if _, err := s.o.Notify.Send(context.WithoutCancel(ctx), ev); err != nil {
		s.o.Log.Warn("rules: a notice was not sent", slog.String("event", string(ev.Event)), slog.String("err", err.Error()))
	}
}

// tell sends the owner one notice for all the files of a pass, when the rule
// has nothing more under way or the first has waited long enough: those it was
// asked to tell of, and those that went wrong. It is all the owner hears: the
// jobs a rule asks for ring nobody's bell (writehook.emit).
func (s *Service) tell(ctx context.Context) error {
	rows, err := s.o.Store.ListFileRuleNotices(ctx, page)
	if err != nil {
		return err
	}
	for i := 0; i < len(rows); {
		j := i
		for j < len(rows) && rows[j].RuleID == rows[i].RuleID {
			j++
		}
		mine := rows[i:j]
		i = j
		rule, err := s.o.Store.GetFileRule(ctx, mine[0].RuleID)
		if err != nil {
			continue
		}
		oldest, wait := mine[0].EndedMs, tellAfter
		for _, r := range mine {
			oldest = min(oldest, r.EndedMs)
		}
		if rule.Trigger == model.RuleSchedule {
			wait = tellDueAfter
		}
		if oldest > s.ms()-wait.Milliseconds() {
			if open, err := s.o.Store.OpenFileRuleRuns(ctx, mine[0].RuleID); err != nil {
				return err
			} else if open > 0 {
				continue
			}
		}
		ids := make([]int64, len(mine))
		for k, r := range mine {
			ids[k] = r.ID
		}
		n, err := s.o.Store.TakeFileRuleNotices(ctx, ids)
		if err != nil {
			return err
		}
		if n == 0 {
			continue // another server has told them
		}
		s.send(ctx, s.notice(ctx, rule, mine, int(n)))
	}
	return nil
}

// notice is what is said of the files of a pass: how many were dealt with, or
// the first that was not and why. n of them were still to be told.
func (s *Service) notice(ctx context.Context, rule *model.FileRule, told []*model.FileRuleRun, n int) notify.Event {
	first, failed := told[0], 0
	for _, r := range told {
		if r.State != model.RuleRunFailed {
			continue
		}
		if failed++; failed == 1 {
			first = r
		}
	}
	ev := notify.Event{
		Event: notify.EventRuleNotice, Severity: notify.SeverityInfo, UserID: &rule.OwnerID,
		Target: notify.SettingsTarget("rules"),
		Meta:   map[string]any{"rule": rule.Name, "rule_id": rule.ID, "count": max(n-failed, 0)},
	}
	if failed > 0 {
		ev.Severity = notify.SeverityWarning
		ev.Meta["failed_count"], ev.Meta["reason"], ev.Meta["reason_code"] = failed, first.Code, "file_rule_"+first.Code
	}
	rel, storageID := Rel(first.Path), rule.StorageID
	if node, err := s.o.Store.GetNode(ctx, first.NodeID); err == nil && node != nil && node.DeletedAt == nil {
		rel, storageID = Rel(node.Path), node.StorageID
		if failed == 0 {
			ev.Target = notify.FileTarget(rel)
		}
	}
	ev.Node = &notify.NodeRef{StorageID: storageID, Path: rel, Name: path.Base(rel)}
	return ev
}

// The audit log's rows about rules.
const (
	AuditTarget        = "file_rule"
	AuditActionCreate  = "file_rule.create"
	AuditActionUpdate  = "file_rule.update"
	AuditActionDelete  = "file_rule.delete"
	AuditActionEnable  = "file_rule.enable"
	AuditActionPause   = "file_rule.pause"
	AuditActionRun     = "file_rule.run"
	AuditActionApprove = "file_rule.approve"
	AuditActionReject  = "file_rule.reject"
)
