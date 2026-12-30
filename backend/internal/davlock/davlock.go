// Package davlock is the WebDAV lock system: golang.org/x/net/webdav's
// LockSystem over filex's one table of file locks (internal/filelock), and
// the Handler that ends the locks the library leaves behind (handler.go).
//
// # Where a lock is
//
// The library's own webdav.NewMemLS keeps every lock in a Go map, so a restart
// silently forgot them all: a client that took a lock before a deploy presented
// a token that named nothing afterwards, its PUT got 412, and the server would
// meanwhile have let somebody else lock the same file. A lock a client took is
// therefore in the table, by the hash of its token, and the token goes on
// meaning the same lock across a restart. A mounted drive's locks are in the
// same table, so the two stop each other, and so do two filex processes on one
// database.
//
// What belongs to one running request is NOT in the table (System.busy): the
// hold the library takes on a path for a request that presented no lock, and
// the claim on a lock whose token was presented. Nobody has such a hold's
// token and it has no end; written down, one left by a server stopped in the
// middle of an upload kept that path locked for good. ⚠ So two processes do
// not see each other's running requests, only each other's locks.
//
// ⚠ WebDAV locks are advisory (RFC 4918 §6.3): they coordinate polite clients,
// they do not stop the S3 endpoint or the web explorer from writing the same
// file. That is the protocol's design, not a gap here.
package davlock

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"golang.org/x/net/webdav"

	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/model"
)

// System is the lock state every request of a WebDAV server shares.
type System struct {
	table *filelock.Service

	mu sync.Mutex
	// busy is what running requests hold, by token.
	busy map[string]hold
}

// hold is a path a running request has to itself. passing: the request's own
// (it presented no lock); otherwise the claim on a lock in the table, which
// stands for as long as the request runs even if the lock runs out meanwhile.
type hold struct {
	// over is closed when the hold is let go of.
	over     chan struct{}
	at       filelock.Place
	infinite bool
	passing  bool
}

// New is a lock system over table.
func New(table *filelock.Service) *System {
	return &System{table: table, busy: map[string]hold{}}
}

// NewMemory is a lock system whose locks end with the process, for a server
// without a database.
func NewMemory() *System { return New(filelock.NewMemory()) }

// Running is how many paths running requests hold for themselves.
func (s *System) Running() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, h := range s.busy {
		if h.passing {
			n++
		}
	}
	return n
}

// claim adds h under token unless a running request is in its way. over is then
// closed when that request lets go; nil: it is on a lock it presented.
func (s *System) claim(token string, h hold) (over <-chan struct{}, claimed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.busy {
		if b.at.Storage == h.at.Storage && model.FileLockInTheWay(b.at.Rel, b.infinite, h.at.Rel, h.infinite) {
			return b.over, false
		}
	}
	h.over = make(chan struct{})
	s.busy[token] = h
	return nil, true
}

// claimLocks claims every lock of ls, or none.
func (s *System) claimLocks(ls map[string]*model.FileLock) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token := range ls {
		if _, held := s.busy[token]; held {
			return false
		}
	}
	for token, l := range ls {
		s.busy[token] = hold{at: filelock.Place{Storage: l.StorageID, Rel: l.Rel}, infinite: l.Infinite}
	}
	return true
}

func (s *System) held(token string) (hold, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.busy[token]
	return h, ok
}

func (s *System) letGo(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, held := s.busy[token]; held && h.over != nil {
		close(h.over)
	}
	delete(s.busy, token)
}

// Session is the lock system as one caller sees it: the names the library
// speaks are the caller's (place), and the locks it takes are the caller's.
type Session struct {
	sys *System
	ctx context.Context
	// place is where a name is; nil = the name itself, in storage 0.
	place func(ctx context.Context, name string) (filelock.Place, error)
	who   filelock.Holder
	// storage is where a token presented without a name is looked for.
	storage func() (int64, error)
}

var _ webdav.LockSystem = (*Session)(nil)

// Session is the lock system for a caller whose names are paths of storage 0.
func (s *System) Session(ctx context.Context, who filelock.Holder) *Session {
	return &Session{sys: s, ctx: ctx, who: who}
}

func (s *Session) at(name string) (filelock.Place, error) {
	if s.place == nil {
		return filelock.At(0, name), nil
	}
	return s.place(s.ctx, name)
}

func (s *Session) byToken(now time.Time, token string) (*model.FileLock, error) {
	var storage int64
	if s.storage != nil {
		var err error
		if storage, err = s.storage(); err != nil {
			return nil, err
		}
	}
	return s.sys.table.ByToken(s.ctx, now, storage, token)
}

// Confirm claims the locks that cover name0/name1 for one request.
func (s *Session) Confirm(now time.Time, name0, name1 string, conditions ...webdav.Condition) (func(), error) {
	claims := map[string]*model.FileLock{}
	for _, name := range []string{name0, name1} {
		if name == "" {
			continue
		}
		token, l, err := s.lookup(now, name, conditions...)
		if err != nil {
			return nil, err
		}
		if l == nil {
			return nil, webdav.ErrConfirmationFailed
		}
		// One lock can cover both names.
		claims[token] = l
	}
	if !s.sys.claimLocks(claims) {
		return nil, webdav.ErrConfirmationFailed
	}
	return func() {
		for token := range claims {
			s.sys.letGo(token)
		}
	}, nil
}

// lookup finds the lock that covers name and matches one of the conditions.
//
// The lock may be on an ANCESTOR of name: an infinite-depth lock on a
// collection locks everything under it, which is how a client locks a folder
// once and then writes twenty files inside it.
func (s *Session) lookup(now time.Time, name string, conditions ...webdav.Condition) (string, *model.FileLock, error) {
	at, err := s.at(name)
	if err != nil {
		return "", nil, err
	}
	// ⚠ Condition.Not and Condition.ETag are not evaluated, the same gap
	// x/net/webdav has. Every real client presents a plain token here; a
	// condition this does not understand simply fails to match, which refuses
	// the request rather than granting something unverified.
	for _, c := range conditions {
		if c.Token == "" {
			continue
		}
		if _, held := s.sys.held(c.Token); held {
			continue
		}
		l, err := s.sys.table.ByToken(s.ctx, now, at.Storage, c.Token)
		if err != nil {
			return "", nil, err
		}
		if l != nil && model.FileLockInTheWay(l.Rel, l.Infinite, at.Rel, false) {
			return c.Token, l, nil
		}
	}
	return "", nil, nil
}

// Create takes a new lock, or refuses with ErrLocked (→ 423).
//
// ⚠ An account that holds too many locks, and a path too long to be kept, are
// refused the same way: 423 is the one refusal the library has, and a client
// that cannot have the lock opens the file read-only, which is what is wanted.
func (s *Session) Create(now time.Time, details webdav.LockDetails) (string, error) {
	at, err := s.at(details.Root)
	if err != nil {
		return "", err
	}
	// Held as a running request's while the table is asked, so that an upload
	// that began before the lock and one that begins now both count.
	reserve, err := filelock.NewToken()
	if err != nil {
		return "", err
	}
	if _, claimed := s.sys.claim(reserve, hold{at: at, infinite: !details.ZeroDepth, passing: true}); !claimed {
		return "", webdav.ErrLocked
	}
	defer s.sys.letGo(reserve)
	token, _, err := s.sys.table.Take(s.ctx, now, filelock.Want{
		Place: at, Infinite: !details.ZeroDepth, Holder: s.who, OwnerXML: details.OwnerXML, For: details.Duration,
	})
	if errors.Is(err, filelock.ErrLocked) || errors.Is(err, filelock.ErrLimit) || errors.Is(err, filelock.ErrPathTooLong) {
		return "", webdav.ErrLocked
	}
	return token, err
}

// hold is a request's own hold on a path, for a request that presented no
// lock: it stops everybody else as a lock does, ends with the request, and is
// never written down.
func (s *Session) hold(now time.Time, name string) (string, error) {
	at, err := s.at(name)
	if err != nil {
		return "", err
	}
	token, _, err := s.tryHold(now, at)
	return token, err
}

// tryHold is hold. Refused because another request is on the name, it says
// when that one has let go of it: over is closed then.
func (s *Session) tryHold(now time.Time, at filelock.Place) (token string, over <-chan struct{}, err error) {
	token, err = filelock.NewToken()
	if err != nil {
		return "", nil, err
	}
	if over, claimed := s.sys.claim(token, hold{at: at, passing: true}); !claimed {
		return "", over, webdav.ErrLocked
	}
	l, err := s.sys.table.On(s.ctx, now, at)
	if err != nil {
		// ⚠ Not a refusal: a lock warns, and a save is not lost because
		// nobody can say whether there is one.
		slog.Warn("webdav: the lock table does not answer, a request goes on without asking it", slog.String("err", err.Error()))
	}
	if l != nil {
		s.sys.letGo(token)
		return "", nil, webdav.ErrLocked
	}
	return token, nil, nil
}

// turnWait bounds how long a request waits for another one's hold to end.
const turnWait = 30 * time.Second

// holdInTurn is hold for a request that makes a folder. Another request that
// is on the same name is waited for: it is most often making that very folder
// (a program that copies files side by side asks for it once for each), and
// when it is done this one hears that the folder is there. A 423 said that
// somebody had locked it, and the file that was to go into it was not copied.
//
// ⚠ Only a running request's own hold is waited for, never a lock somebody
// took. The waiting request holds nothing itself, so no two can wait for each
// other.
func (s *Session) holdInTurn(now time.Time, name string) (string, error) {
	at, err := s.at(name)
	if err != nil {
		return "", err
	}
	limit := time.NewTimer(turnWait)
	defer limit.Stop()
	for {
		token, over, err := s.tryHold(now, at)
		if over == nil {
			return token, err
		}
		select {
		case <-over:
			now = time.Now()
		case <-limit.C:
			return "", err
		case <-s.ctx.Done():
			return "", err
		}
	}
}

// Refresh extends a lock's life.
func (s *Session) Refresh(now time.Time, token string, duration time.Duration) (webdav.LockDetails, error) {
	l, err := s.byToken(now, token)
	if err != nil {
		return webdav.LockDetails{}, err
	}
	if l == nil {
		return webdav.LockDetails{}, webdav.ErrNoSuchLock
	}
	if _, held := s.sys.held(token); held {
		return webdav.LockDetails{}, webdav.ErrLocked
	}
	ok, err := s.sys.table.Renew(s.ctx, now, l, duration)
	if err != nil {
		return webdav.LockDetails{}, err
	}
	if !ok {
		return webdav.LockDetails{}, webdav.ErrNoSuchLock
	}
	return webdav.LockDetails{
		Root:      "/" + l.Rel,
		Duration:  time.Duration(l.DurationMs) * time.Millisecond,
		OwnerXML:  l.OwnerXML,
		ZeroDepth: !l.Infinite,
	}, nil
}

// Unlock releases a lock, or a request's own hold.
func (s *Session) Unlock(now time.Time, token string) error {
	if h, held := s.sys.held(token); held {
		if !h.passing {
			return webdav.ErrLocked
		}
		s.sys.letGo(token)
		return nil
	}
	l, err := s.byToken(now, token)
	if err != nil {
		return err
	}
	if l == nil {
		return webdav.ErrNoSuchLock
	}
	return s.sys.table.Release(s.ctx, l)
}

// end destroys the locks on name or below it: the request that took away what
// was there calls it (Handler). gone, when given, is asked for each root
// first.
//
// ⚠ A lock a request has claimed goes too, unlike in Unlock. The request that
// claimed it is this one (its own token for what it deleted), or one still
// writing under a folder that was deleted around it; either way what the lock
// was on is gone. Another request's passing hold is left alone: it ends with
// that request.
func (s *Session) end(ctx context.Context, name string, gone func(at filelock.Place) bool) error {
	at, err := s.at(name)
	if err != nil {
		return err
	}
	on, err := s.sys.table.Under(ctx, time.Now(), at)
	if err != nil {
		return err
	}
	for _, l := range on {
		if gone != nil && !gone(filelock.Place{Storage: l.StorageID, Rel: l.Rel}) {
			continue
		}
		if rerr := s.sys.table.Release(ctx, l); rerr != nil {
			err = rerr
		}
	}
	return err
}

// othersBelow reports whether somebody else has a lock on something below
// name. A lock whose holder is not known (one carried over from an older
// filex) is nobody else's.
func (s *Session) othersBelow(now time.Time, name string) (bool, error) {
	at, err := s.at(name)
	if err != nil {
		return false, err
	}
	on, err := s.sys.table.Under(s.ctx, now, at)
	if err != nil {
		return false, err
	}
	for _, l := range on {
		if l.Rel != at.Rel && l.HolderUserID != 0 && l.HolderUserID != s.who.UserID {
			return true, nil
		}
	}
	return false, nil
}
