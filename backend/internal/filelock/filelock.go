// Package filelock says who is editing a file: one lock table for every
// client that takes one, a WebDAV client (RFC 4918 class 2, internal/davlock)
// and a `filex mount` drive (POST /api/files/locks).
//
// The rules, all decided here and nowhere else:
//
//   - a lock is on a path in a storage (Place), not on a file: the name is
//     what the next person opens, and an editor that saves by writing a new
//     file and renaming it over the old one still has that document open;
//   - it is a LEASE: it is live until its end, and whoever holds it moves the
//     end on by renewing. A client that is gone (the network, a crash, a
//     closed laptop) lets go by itself. No lock lasts longer than MaxLease
//     without a renewal, whatever the client asks for;
//   - one session holds one lock: the same person at a second computer meets
//     their own lock as anybody else's, for the two would overwrite each
//     other just the same;
//   - the token is handed out once and kept only as its SHA-256;
//   - a lock WARNS. WebDAV and the mounted drive ask it before they write.
//     The web page, the API, SFTP and S3 do not, and the check that keeps
//     two saves apart is the file's version, never this.
//
// The state is in the database (file_locks), not in this process: filex can
// run more than one process on one database. NewMemory is the same table for
// a server that has none (`filex vault mount`).
package filelock

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
)

const (
	// Lease is how long a lock taken over the API lasts without a renewal,
	// RenewEvery how often its holder renews it: two renewals may be lost
	// before the lock is.
	Lease      = 3 * time.Minute
	RenewEvery = time.Minute
	// MaxLease is the longest lease there is, and what a WebDAV client gets
	// that asks for a lock without an end.
	MaxLease = time.Hour
	// DefaultMaxPerUser is how many live locks one account may hold.
	DefaultMaxPerUser = 500

	// keepEnded is how long a lock that is over is remembered, and pruneEvery
	// how often the ones older than that are removed.
	keepEnded  = 24 * time.Hour
	pruneEvery = 10 * time.Minute

	maxRel      = 2048
	maxOwnerXML = 2048
	maxName     = 255
	maxDevice   = 64
)

// Why a lock is no longer its holder's (Lost).
const (
	// ReasonExpired: it ran out, or was never there.
	ReasonExpired = "expired"
	// ReasonBroken: somebody who may ended it.
	ReasonBroken = "broken"
	// ReasonTaken: it ran out and somebody else has the file now.
	ReasonTaken = "taken"
	// ReasonDenied: its holder may no longer change the file.
	ReasonDenied = "denied"
)

// Clients that take locks.
const (
	ClientWebDAV = "webdav"
	ClientMount  = "mount"
	// ClientCoEdit is an editing session (internal/coedit): one lock for all
	// of its writers, in the name of one of them.
	ClientCoEdit = "coedit"
)

var (
	// ErrLocked: a lock is in the way (*LockedError says whose).
	ErrLocked = errors.New("the file is locked")
	// ErrLimit: the account holds as many locks as it may.
	ErrLimit = db.ErrFileLockLimit
	// ErrPathTooLong: no lock is kept for a path this long.
	ErrPathTooLong = errors.New("the path is too long to be locked")
)

// LockedError names the lock that is in the way.
type LockedError struct{ Lock *model.FileLock }

func (e *LockedError) Error() string { return ErrLocked.Error() }
func (e *LockedError) Unwrap() error { return ErrLocked }

// Place is a path in a storage.
type Place struct {
	Storage int64
	// Rel is the clean path, "" for the storage itself (At).
	Rel string
}

// At is the place of rel in a storage.
func At(storage int64, rel string) Place {
	rel = strings.Trim(path.Clean("/"+rel), "/")
	return Place{Storage: storage, Rel: strings.ToValidUTF8(rel, "\uFFFD")}
}

// above is the hash of every folder p is in, the storage itself included.
func (p Place) above() []string {
	var out []string
	for rel := p.Rel; rel != ""; {
		rel = leafname.Folder(rel)
		out = append(out, model.FileLockHash(rel))
	}
	return out
}

// Holder is who takes a lock and with what.
type Holder struct {
	UserID int64
	Name   string
	Client string
	Label  string
	Device string
}

// Want is a lock to take.
type Want struct {
	Place
	// Infinite: a folder's lock, covering everything below it.
	Infinite bool
	Holder   Holder
	OwnerXML string
	// For is how long it lasts without a renewal, MaxLease at the most (and
	// for less than nothing, which is WebDAV's "infinite").
	For time.Duration
}

// Service takes, renews and ends locks.
type Service struct {
	store db.FileLockStore
	// MaxPerUser bounds the live locks of one account; 0 = no bound.
	MaxPerUser int
	pruned     atomic.Int64
	news       news
	renewals   renewals
}

// New is the service over store.
func New(store db.FileLockStore) *Service {
	return &Service{store: store, MaxPerUser: DefaultMaxPerUser}
}

// Store is the table the service is over.
func (s *Service) Store() db.FileLockStore { return s.store }

// NewMemory is a service whose locks end with the process.
func NewMemory() *Service { return New(&memory{}) }

// CapLease is the lease a client gets that asks for d.
func CapLease(d time.Duration) time.Duration {
	if d < 0 || d > MaxLease {
		return MaxLease
	}
	return d
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewToken is a new lock token. It is an absolute URI, as RFC 4918 §6.5 asks.
func NewToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("lock token: %w", err)
	}
	return "opaquelocktoken:" + hex.EncodeToString(b[:]), nil
}

func cut(s string, runes int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
	if r := []rune(s); len(r) > runes {
		return string(r[:runes])
	}
	return s
}

func (s *Service) row(w Want, token string, now time.Time, lease time.Duration) *model.FileLock {
	owner := w.OwnerXML
	if cut(owner, maxOwnerXML) != owner {
		// Half of an XML element is not one.
		owner = ""
	}
	return &model.FileLock{
		StorageID: w.Storage, PathHash: model.FileLockHash(w.Rel), Rel: w.Rel, Infinite: w.Infinite,
		TokenHash:    hashToken(token),
		HolderUserID: w.Holder.UserID, HolderName: cut(w.Holder.Name, maxName),
		Client: w.Holder.Client, Label: cut(w.Holder.Label, maxName), Device: cut(w.Holder.Device, maxDevice), OwnerXML: owner,
		DurationMs: lease.Milliseconds(), TakenMs: now.UnixMilli(), LeaseMs: now.Add(lease).UnixMilli(),
	}
}

// Take takes a lock and answers its token: *LockedError when one is in the
// way, ErrLimit when the account holds too many.
func (s *Service) Take(ctx context.Context, now time.Time, w Want) (string, *model.FileLock, error) {
	token, err := NewToken()
	if err != nil {
		return "", nil, err
	}
	l, err := s.take(ctx, now, w, token, CapLease(w.For), s.MaxPerUser)
	if err != nil {
		return "", nil, err
	}
	s.prune(ctx, now)
	s.tell(l)
	return token, l, nil
}

// Hand gives the live lock l over: to another holder, or to the same file's
// new name in the same storage. In one step, so that nobody else gets the file
// in between. *LockedError when another lock is in the new one's way; l is
// gone then too.
func (s *Service) Hand(ctx context.Context, now time.Time, l *model.FileLock, w Want) (*model.FileLock, error) {
	if w.Storage != l.StorageID {
		return nil, errors.New("a lock is handed over inside one storage")
	}
	if len([]rune(w.Rel)) > maxRel {
		return nil, ErrPathTooLong
	}
	token, err := NewToken()
	if err != nil {
		return nil, err
	}
	next := s.row(w, token, now, CapLease(w.For))
	there, err := s.store.HandFileLock(ctx, l.ID, next, now.UnixMilli(), w.above())
	if err != nil {
		return nil, err
	}
	s.tell(l)
	if there != nil {
		return nil, &LockedError{Lock: there}
	}
	s.tell(next)
	return next, nil
}

func (s *Service) take(ctx context.Context, now time.Time, w Want, token string, lease time.Duration, limit int) (*model.FileLock, error) {
	if len([]rune(w.Rel)) > maxRel {
		return nil, ErrPathTooLong
	}
	l := s.row(w, token, now, lease)
	inTheWay, err := s.store.TakeFileLock(ctx, l, now.UnixMilli(), w.above(), limit)
	if err != nil {
		return nil, err
	}
	if inTheWay != nil {
		return nil, &LockedError{Lock: inTheWay}
	}
	return l, nil
}

// prune forgets the locks that have been over for a day. A failure costs a
// few rows until the next time.
func (s *Service) prune(ctx context.Context, now time.Time) {
	last := s.pruned.Load()
	if now.UnixMilli()-last < pruneEvery.Milliseconds() || !s.pruned.CompareAndSwap(last, now.UnixMilli()) {
		return
	}
	if err := s.store.PruneFileLocks(ctx, now.Add(-keepEnded).UnixMilli()); err != nil {
		slog.Warn("file locks: cannot remove old rows", slog.String("err", err.Error()))
	}
}

// On answers the live lock that covers p: on it, or a folder's above it. nil
// when there is none.
func (s *Service) On(ctx context.Context, now time.Time, p Place) (*model.FileLock, error) {
	got, err := s.store.FileLocksAt(ctx, p.Storage, append([]string{model.FileLockHash(p.Rel)}, p.above()...), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	for _, l := range got {
		if model.FileLockInTheWay(l.Rel, l.Infinite, p.Rel, false) {
			return l, nil
		}
	}
	return nil, nil
}

// OnMany is On for many paths of one storage, by path as given.
func (s *Service) OnMany(ctx context.Context, now time.Time, storage int64, rels []string) (map[string]*model.FileLock, error) {
	seen := map[string]bool{}
	var hashes []string
	add := func(h string) {
		if !seen[h] {
			seen[h] = true
			hashes = append(hashes, h)
		}
	}
	places := make([]Place, len(rels))
	for i, rel := range rels {
		places[i] = At(storage, rel)
		add(model.FileLockHash(places[i].Rel))
		for _, h := range places[i].above() {
			add(h)
		}
	}
	got, err := s.store.FileLocksAt(ctx, storage, hashes, now.UnixMilli())
	if err != nil || len(got) == 0 {
		return nil, err
	}
	out := map[string]*model.FileLock{}
	for i, rel := range rels {
		for _, l := range got {
			if model.FileLockInTheWay(l.Rel, l.Infinite, places[i].Rel, false) {
				out[rel] = l
				break
			}
		}
	}
	return out, nil
}

// Under answers the live locks on p and below it.
func (s *Service) Under(ctx context.Context, now time.Time, p Place) ([]*model.FileLock, error) {
	all, err := s.store.FileLocksIn(ctx, p.Storage, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	var out []*model.FileLock
	for _, l := range all {
		if model.FileLockInTheWay(l.Rel, false, p.Rel, true) {
			out = append(out, l)
		}
	}
	return out, nil
}

// ByToken answers the live lock a token names in a storage, nil when none.
func (s *Service) ByToken(ctx context.Context, now time.Time, storage int64, token string) (*model.FileLock, error) {
	got, err := s.store.FileLocksByTokens(ctx, []string{hashToken(token)})
	if err != nil {
		return nil, err
	}
	for _, l := range got {
		if l.StorageID == storage && Live(l, now) {
			return l, nil
		}
	}
	return nil, nil
}

// Mine answers the lock a person took with token, live or over, nil when they
// took none with it.
func (s *Service) Mine(ctx context.Context, userID int64, token string) (*model.FileLock, error) {
	got, err := s.MineOf(ctx, userID, []string{token})
	return got[token], err
}

// MineOf is Mine for many tokens, by token.
func (s *Service) MineOf(ctx context.Context, userID int64, tokens []string) (map[string]*model.FileLock, error) {
	byHash := make(map[string]string, len(tokens))
	hashes := make([]string, 0, len(tokens))
	for _, token := range tokens {
		h := hashToken(token)
		if _, twice := byHash[h]; !twice {
			byHash[h] = token
			hashes = append(hashes, h)
		}
	}
	got, err := s.store.FileLocksByTokens(ctx, hashes)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*model.FileLock, len(got))
	for _, l := range got {
		if l.HolderUserID == userID {
			out[byHash[l.TokenHash]] = l
		}
	}
	return out, nil
}

// Live reports whether l is held at now.
func Live(l *model.FileLock, now time.Time) bool { return l != nil && isLive(l, now.UnixMilli()) }

// Renew moves a live lock's end to d from now; false when it is over, also
// when it ended while this waited for the table.
func (s *Service) Renew(ctx context.Context, now time.Time, l *model.FileLock, d time.Duration) (bool, error) {
	renewed, err := s.RenewMany(ctx, now, []*model.FileLock{l}, d)
	return renewed[l.ID], err
}

// RenewMany is Renew for many locks, of any storages, and answers the ids of
// those that go on, with an error also those it got to.
func (s *Service) RenewMany(ctx context.Context, now time.Time, locks []*model.FileLock, d time.Duration) (map[int64]bool, error) {
	d = CapLease(d)
	end := now.Add(d).UnixMilli()
	by := map[int64][]db.FileLockRenewal{}
	for _, l := range locks {
		by[l.StorageID] = append(by[l.StorageID], db.FileLockRenewal{Lock: l, Above: Place{Storage: l.StorageID, Rel: l.Rel}.above()})
	}
	renewed := make(map[int64]bool, len(locks))
	var failed error
	for storage, of := range by {
		part, cancel := context.WithTimeout(ctx, renewFor)
		got, err := s.store.RenewFileLocks(part, storage, of, d.Milliseconds(), end, now.UnixMilli())
		cancel()
		for _, r := range of {
			if got[r.Lock.ID] {
				renewed[r.Lock.ID] = true
				r.Lock.DurationMs, r.Lock.LeaseMs = d.Milliseconds(), end
			}
		}
		if err != nil {
			failed = err
		}
	}
	return renewed, failed
}

// Lost says how a lock that is over was lost: why, and the name of who has
// the file now (ReasonTaken) or ended the lock (ReasonBroken). l is the row,
// nil when there is none any more.
func (s *Service) Lost(ctx context.Context, now time.Time, l *model.FileLock) (reason, by string, err error) {
	if l == nil {
		return ReasonExpired, "", nil
	}
	if l.EndedReason != "" {
		return l.EndedReason, l.EndedBy, nil
	}
	next, err := s.On(ctx, now, Place{Storage: l.StorageID, Rel: l.Rel})
	if err != nil {
		return "", "", err
	}
	if next != nil {
		return ReasonTaken, next.HolderName, nil
	}
	return ReasonExpired, "", nil
}

// Release lets go of a lock.
func (s *Service) Release(ctx context.Context, l *model.FileLock) error {
	err := s.store.DeleteFileLock(ctx, l.ID)
	if err == nil {
		s.tell(l)
	}
	return err
}

// End ends somebody's lock and keeps why, for its holder to be told; false
// when it was over already.
func (s *Service) End(ctx context.Context, now time.Time, l *model.FileLock, reason, by string) (bool, error) {
	ended, err := s.store.EndFileLock(ctx, l.ID, reason, cut(by, maxName), now.UnixMilli())
	if ended {
		s.tell(l)
	}
	return ended, err
}

// NameOf is the name a lock shows for an account.
func NameOf(u *model.User) string {
	switch {
	case u == nil:
		return ""
	case u.DisplayName != "":
		return u.DisplayName
	case u.Username != "":
		return u.Username
	}
	return u.Email
}
