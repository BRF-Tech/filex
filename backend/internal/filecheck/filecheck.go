// Package filecheck reads stored files again and compares them with the
// SHA-256 recorded for them, so a file a disk or an object store has damaged
// is found while a good copy of it may still exist.
//
// Off by default and held to a rate (settings.go). A pass walks every live
// file in id order and remembers where it is, so a restart goes on instead of
// starting over.
//
// ⚠ Damage is only what cannot be explained otherwise. The storage's own
// answer about the file (size and etag, or size and time) must be the content
// the digest was recorded for, before AND after the read; the bytes must be
// wrong twice in a row. What is left is a program that changes a file and puts
// its time back (an encrypted container): docs/PROTECTION.md says so. A file somebody changed outside filex is the storage
// sync's business, and a storage that does not answer says nothing about its
// files.
//
// A file that has no digest (written before digests were kept, or through a
// door that keeps none) gets one from its first read; from then on it is
// compared like the others. Nothing is ever repaired or deleted here.
package filecheck

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path"
	"slices"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// StateKey is the settings row the pass keeps its place in.
const StateKey = "file_check.state"

const (
	pageSize = 200
	// idle is how often a check that has nothing to do looks again.
	idle = time.Minute
	// saveEvery is how much of a pass a crash can make it repeat, about.
	saveEvery = 30 * time.Second
	// settingsEvery is how often a running pass reads its settings again.
	settingsEvery = 5 * time.Second
	// tellEvery keeps a dying disk from sending a notice per file.
	tellEvery = time.Hour
	// giveUpAfter is how many files in a row may fail in one folder, or on one
	// storage, before the rest of the pass leaves it out. A storage is asked
	// for its root first (answers): one that still lists it is not left out
	// for a folder nobody may read.
	giveUpAfter = 5
	probeWait   = 30 * time.Second
	// asksPerSecond is the most requests a pass makes: an object store charges
	// for each, and small files make many of them well under the byte rate.
	asksPerSecond = 20
	bufSize       = 256 << 10
)

// errOff ends a pass whose switch was turned off; its place is kept.
var errOff = errors.New("filecheck: switched off")

// State is where the check is and what its latest pass has done.
type State struct {
	// Cursor is the last file id dealt with.
	Cursor int64 `json:"cursor"`
	// StartedAt / FinishedAt of the latest pass; FinishedAt is zero while it
	// is under way.
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	// Files and Bytes were read to the end. Recorded of them had no digest
	// and got one. Unread could not be read; Skipped had changed on the
	// storage, or stand on one that is switched off.
	Files    int64 `json:"files"`
	Bytes    int64 `json:"bytes"`
	Recorded int64 `json:"recorded"`
	Unread   int64 `json:"unread"`
	Skipped  int64 `json:"skipped"`
	// Left are the storages this pass left out because they did not answer.
	Left []int64 `json:"left,omitempty"`
}

// Running says whether a pass is under way.
func (s State) Running() bool { return !s.StartedAt.IsZero() && s.FinishedAt.IsZero() }

// LoadState reads the state; none, or one that does not parse, is the zero
// State (a pass from the start).
func LoadState(ctx context.Context, store db.Store) State {
	var st State
	raw, err := store.GetSetting(ctx, StateKey)
	if err != nil || raw == "" {
		return st
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return State{}
	}
	return st
}

// Service runs the check.
type Service struct {
	Store   db.Store
	Resolve func(storageID int64) (storage.Driver, error)
	Notify  notify.Service

	// Now and Sleep are the clock (the real one when nil).
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error

	lastTold time.Time
}

// New constructs the service.
func New(store db.Store, resolve func(int64) (storage.Driver, error), n notify.Service) *Service {
	return &Service{Store: store, Resolve: resolve, Notify: n}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) sleep(ctx context.Context, d time.Duration) error {
	if s.Sleep != nil {
		return s.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Run checks until ctx ends.
func (s *Service) Run(ctx context.Context) {
	for {
		if err := s.sleep(ctx, idle); err != nil {
			return
		}
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("file check: the pass stopped; it goes on from where it was",
				slog.String("err", err.Error()))
		}
	}
}

// Tick runs a pass when the check is on and one is due, or was left under way.
func (s *Service) Tick(ctx context.Context) error {
	if !EnabledSetting.Resolve(ctx, s.Store) {
		return nil
	}
	st := LoadState(ctx, s.Store)
	if !st.Running() {
		every := time.Duration(EveryDaysSetting.Resolve(ctx, s.Store)) * 24 * time.Hour
		if !st.FinishedAt.IsZero() && s.now().Before(st.FinishedAt.Add(every)) {
			return nil
		}
		st = State{StartedAt: s.now().UTC()}
		if err := s.Store.ForgetSettledFileDamage(ctx); err != nil {
			return err
		}
		if err := s.save(ctx, st); err != nil {
			return err
		}
	}
	p := &pass{s: s, st: st, failures: map[int64]int{}, folders: map[folder]int{},
		left: map[int64]bool{}, off: map[int64]bool{}}
	err := p.run(ctx)
	// The place is kept however the pass ended, a stopping server's too.
	if saveErr := s.save(context.WithoutCancel(ctx), p.st); err == nil {
		err = saveErr
	}
	if errors.Is(err, errOff) {
		return nil
	}
	return err
}

func (s *Service) save(ctx context.Context, st State) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.Store.UpsertSetting(ctx, StateKey, string(raw))
}

// tell notifies the administrators of findings nobody heard about yet: at the
// end of a pass, and at most once an hour during one. The rows remember it, so
// a restart neither loses nor repeats a notice.
func (s *Service) tell(ctx context.Context, passEnded bool) {
	if s.Notify == nil || (!passEnded && !s.lastTold.IsZero() && s.now().Sub(s.lastTold) < tellEvery) {
		return
	}
	n, err := s.Store.ClaimUntoldFileDamage(ctx)
	if err != nil {
		slog.Warn("file check: findings not told", slog.String("err", err.Error()))
		return
	}
	if n == 0 {
		return
	}
	s.lastTold = s.now()
	ev := notify.Event{
		Event:    notify.EventFileDamaged,
		Severity: notify.SeverityError,
		Meta:     map[string]any{"count": n},
	}
	// One file: a click opens it. More: the page that lists them
	// (notify place.go). What was just claimed is the newest there is.
	if n == 1 {
		if found, _, err := s.Store.ListFileDamage(ctx, 1); err == nil && len(found) == 1 {
			d := found[0]
			ev.Node = &notify.NodeRef{StorageID: d.StorageID, Path: d.Path, Name: d.Name, Size: d.Size}
		}
	}
	if _, err := s.Notify.Send(ctx, ev); err != nil {
		slog.Warn("file check: notice not sent", slog.String("err", err.Error()))
	}
}

type pass struct {
	s        *Service
	st       State
	failures map[int64]int  // storage id → files in a row it failed
	folders  map[folder]int // the same for one folder
	left     map[int64]bool // storage id → did not answer, left out
	off      map[int64]bool // storage id → switched off (cached for the pass)
	nextAsk  time.Time      // when the next request may go out

	// The rate window: bytes read since windowAt.
	rate       int64
	windowAt   time.Time
	windowRead int64
	buf        []byte
}

// folder is one folder of one storage.
type folder struct {
	storage int64
	dir     string
}

func folderOf(n *model.Node) folder { return folder{n.StorageID, path.Dir(n.Path)} }

func (p *pass) run(ctx context.Context) error {
	savedAt := p.s.now()
	for {
		ids, err := p.s.Store.ListNodeIDsToCheck(ctx, p.st.Cursor, pageSize)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			p.st.FinishedAt = p.s.now().UTC()
			p.s.tell(ctx, true)
			slog.Info("file check: pass finished",
				slog.Int64("files", p.st.Files), slog.Int64("bytes", p.st.Bytes),
				slog.Int64("recorded", p.st.Recorded), slog.Int64("unread", p.st.Unread),
				slog.Int64("skipped", p.st.Skipped))
			return nil
		}
		for _, id := range ids {
			if err := p.pace(ctx, 0); err != nil {
				return err
			}
			if err := p.file(ctx, id); err != nil {
				return err
			}
			p.st.Cursor = id
			if now := p.s.now(); now.Sub(savedAt) >= saveEvery {
				savedAt = now
				if err := p.s.save(ctx, p.st); err != nil {
					return err
				}
			}
		}
	}
}

// pace accounts for n bytes read: it waits until the rate allows them, and
// takes over a changed setting.
func (p *pass) pace(ctx context.Context, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := p.s.now()
	if p.rate == 0 || now.Sub(p.windowAt) >= settingsEvery {
		if !EnabledSetting.Resolve(ctx, p.s.Store) {
			return errOff
		}
		p.rate = int64(RateSetting.Resolve(ctx, p.s.Store)) << 20
		p.windowAt, p.windowRead = now, 0
	}
	p.windowRead += int64(n)
	due := time.Duration(float64(p.windowRead) / float64(p.rate) * float64(time.Second))
	if wait := due - now.Sub(p.windowAt); wait > 0 {
		return p.s.sleep(ctx, wait)
	}
	return nil
}

// ask waits for the turn of one request to a storage (asksPerSecond).
func (p *pass) ask(ctx context.Context) error {
	now := p.s.now()
	if wait := p.nextAsk.Sub(now); wait > 0 {
		if err := p.s.sleep(ctx, wait); err != nil {
			return err
		}
		now = p.s.now()
	}
	p.nextAsk = now.Add(time.Second / asksPerSecond)
	return nil
}

// file checks one file. An error ends the pass: the database's, or ctx's.
func (p *pass) file(ctx context.Context, id int64) error {
	n, err := p.s.Store.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Listed a while ago: whatever it is by now decides.
	if n == nil || n.DeletedAt != nil || n.Type != model.NodeTypeFile || n.Unavailable ||
		n.TransferState == model.TransferStateStaged || n.TransferState == model.TransferStateFailed ||
		syspath.Hidden(n.Path) {
		return nil
	}
	if p.left[n.StorageID] || p.folders[folderOf(n)] >= giveUpAfter {
		p.st.Unread++
		return nil
	}
	off, known := p.off[n.StorageID]
	if !known {
		st, err := p.s.Store.GetStorage(ctx, n.StorageID)
		if err != nil {
			return err
		}
		off = !st.Enabled
		p.off[n.StorageID] = off
	}
	if off {
		p.st.Skipped++
		return nil
	}

	drv, err := p.s.Resolve(n.StorageID)
	if err != nil {
		return p.unread(ctx, n, err)
	}
	digest, same, err := p.read(ctx, drv, n)
	if err != nil {
		return p.unread(ctx, n, err)
	}
	if !same {
		p.st.Skipped++
		return nil
	}
	want := n.SHA256
	if want != "" && digest != want {
		// Once more before saying so: a transfer can go wrong on the way.
		again, same, err := p.read(ctx, drv, n)
		if err != nil {
			return p.unread(ctx, n, err)
		}
		if !same {
			p.st.Skipped++
			return nil
		}
		digest = again
	}
	p.failures[n.StorageID] = 0
	delete(p.folders, folderOf(n))
	p.st.Files++
	p.st.Bytes += n.Size
	switch {
	case want == "":
		p.st.Recorded++
		return p.s.Store.RecordNodeDigest(ctx, n, digest)
	case digest == want:
		return p.s.Store.ClearFileDamage(ctx, n.ID)
	}
	slog.Error("file check: a stored file does not match its recorded SHA-256",
		slog.Int64("storage", n.StorageID), slog.String("path", n.Path),
		slog.String("expected", want), slog.String("found", digest))
	if err := p.s.Store.MarkFileDamaged(ctx, db.FileDamage{
		NodeID: n.ID, Expected: want, Found: digest,
		Fingerprint: n.ContentFingerprint(), CheckedAt: p.s.now().Unix(),
	}); err != nil {
		return err
	}
	p.s.tell(ctx, false)
	return nil
}

// unread counts a file that could not be read. Only a stop is an error.
func (p *pass) unread(ctx context.Context, n *model.Node, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errOff) {
		return err
	}
	if errors.Is(err, storage.ErrNotFound) {
		// Gone from the storage: the sync says so.
		p.st.Skipped++
		return nil
	}
	p.st.Unread++
	p.failures[n.StorageID]++
	p.folders[folderOf(n)]++
	slog.Warn("file check: a file could not be read",
		slog.Int64("storage", n.StorageID), slog.String("path", n.Path), slog.String("err", err.Error()))
	if p.failures[n.StorageID] < giveUpAfter {
		return nil
	}
	p.failures[n.StorageID] = 0
	err = p.answers(ctx, n.StorageID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		slog.Warn("file check: the storage does not answer; the rest of this pass leaves it out",
			slog.Int64("storage", n.StorageID), slog.String("err", err.Error()))
		p.left[n.StorageID] = true
		if !slices.Contains(p.st.Left, n.StorageID) {
			p.st.Left = append(p.st.Left, n.StorageID)
		}
	}
	return nil
}

// answers asks the storage for its root.
func (p *pass) answers(ctx context.Context, storageID int64) error {
	drv, err := p.s.Resolve(storageID)
	if err != nil {
		return err
	}
	if err := p.ask(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	_, err = drv.List(ctx, "")
	return err
}

// read hashes the file as the storage holds it, never a cached copy. same is
// false when it is not, or stopped being, the content n describes. Bytes that
// are the recorded ones need no second look at that: one request less.
func (p *pass) read(ctx context.Context, drv storage.Driver, n *model.Node) (digest string, same bool, err error) {
	rel := n.Path
	if n.StorageKey != "" {
		rel = n.StorageKey
	}
	is := func() (bool, error) {
		if err := p.ask(ctx); err != nil {
			return false, err
		}
		o, err := drv.Stat(ctx, rel)
		if err != nil {
			return false, err
		}
		return n.MatchesContent(o.Size, o.Etag, o.Mtime), nil
	}
	if ok, err := is(); err != nil || !ok {
		return "", false, err
	}
	if err := p.ask(ctx); err != nil {
		return "", false, err
	}
	rc, err := drv.Read(ctx, rel)
	if err != nil {
		return "", false, err
	}
	defer rc.Close()
	if p.buf == nil {
		p.buf = make([]byte, bufSize)
	}
	h := sha256.New()
	for {
		k, rerr := rc.Read(p.buf)
		h.Write(p.buf[:k])
		if err := p.pace(ctx, k); err != nil {
			return "", false, err
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", false, rerr
		}
	}
	digest = hex.EncodeToString(h.Sum(nil))
	if digest == n.SHA256 {
		return digest, true, nil
	}
	if ok, err := is(); err != nil || !ok {
		return "", false, err
	}
	return digest, true, nil
}
