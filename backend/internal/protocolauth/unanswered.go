package protocolauth

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// ErrUnavailable is a sign-in nobody could judge: the database did not answer.
// It is not ErrUnauthorized. A client told that its password is wrong asks for
// another one, or drops the one it kept, for a password that is right; told
// that the server is not answering, it tries again.
//
// It says nothing about the account, because the first question of every
// sign-in is asked of the same database whoever the caller claims to be. It is
// never counted as a wrong attempt.
var ErrUnavailable = errors.New("protocolauth: the database did not answer")

// unanswered is what one sign-in could not find out.
type unanswered struct {
	mu  sync.Mutex
	err error
}

type unansweredKey struct{}

// asking gives one sign-in its note. A sign-in inside another shares it.
func asking(ctx context.Context) (context.Context, *unanswered) {
	if n := noteOf(ctx); n != nil {
		return ctx, n
	}
	n := &unanswered{}
	return context.WithValue(ctx, unansweredKey{}, n), n
}

func noteOf(ctx context.Context) *unanswered {
	n, _ := ctx.Value(unansweredKey{}).(*unanswered)
	return n
}

func (n *unanswered) cause() error {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.err
}

// saw notes err when it is the database's failure and not an answer.
//
// ⚠ A caller that went away ends its own lookups, and that is not the
// database failing: counted as one, a client that closes its side while its
// password is compared would guess for ever, no attempt of it ever counted.
// Nor is a name the database cannot hold (PostgreSQL refuses a NUL and bytes
// that are not UTF-8 as an error): no such account is the answer to it.
func (n *unanswered) saw(ctx context.Context, err error, names ...string) {
	if err == nil || errors.Is(err, sql.ErrNoRows) || ctx.Err() != nil {
		return
	}
	for _, s := range names {
		if strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
			return
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err == nil {
		n.err = err
	}
}

// settle turns the result of a sign-in that some lookup failed under into
// ErrUnavailable: a refusal that may be wrong, and also a caller let in with
// less, or more, than the rows would have given (the tenant's storages, a
// suspended tenant). A lock in force stays what it is.
func (n *unanswered) settle(p **Principal, err *error) {
	cause := n.cause()
	if cause == nil {
		return
	}
	if _, locked := AsThrottled(*err); locked {
		return
	}
	if !errors.Is(*err, ErrUnavailable) {
		slog.Warn("protocolauth: a sign-in could not be judged, the database did not answer", slog.Any("err", cause))
	}
	*p, *err = nil, ErrUnavailable
}

// asked is the store as one sign-in reads it: every lookup a sign-in decides
// by leaves its failure on the note, also where the code that asked reads a
// failure as "no".
type asked struct {
	db.Store
	note *unanswered
}

// store is r.Store, watched when ctx belongs to a sign-in.
func (r *Resolver) store(ctx context.Context) db.Store {
	if n := noteOf(ctx); n != nil && r.Store != nil {
		return &asked{Store: r.Store, note: n}
	}
	return r.Store
}

func (s *asked) GetUser(ctx context.Context, id int64) (*model.User, error) {
	u, err := s.Store.GetUser(ctx, id)
	s.note.saw(ctx, err)
	return u, err
}

func (s *asked) GetUserByEmail(ctx context.Context, email string) (*model.User, error) {
	u, err := s.Store.GetUserByEmail(ctx, email)
	s.note.saw(ctx, err, email)
	return u, err
}

func (s *asked) GetUserByUsername(ctx context.Context, name string) (*model.User, error) {
	u, err := s.Store.GetUserByUsername(ctx, name)
	s.note.saw(ctx, err, name)
	return u, err
}

func (s *asked) GetProvider(ctx context.Context, id int64) (*model.Provider, error) {
	p, err := s.Store.GetProvider(ctx, id)
	s.note.saw(ctx, err)
	return p, err
}

func (s *asked) GetProviderByHost(ctx context.Context, host string) (*model.Provider, error) {
	p, err := s.Store.GetProviderByHost(ctx, host)
	s.note.saw(ctx, err, host)
	return p, err
}

func (s *asked) GetProviderByRealm(ctx context.Context, realm string) (*model.Provider, error) {
	p, err := s.Store.GetProviderByRealm(ctx, realm)
	s.note.saw(ctx, err, realm)
	return p, err
}

func (s *asked) GetSupertenant(ctx context.Context) (*model.Provider, error) {
	p, err := s.Store.GetSupertenant(ctx)
	s.note.saw(ctx, err)
	return p, err
}

func (s *asked) ListProviderStorageIDs(ctx context.Context, id int64) ([]int64, error) {
	ids, err := s.Store.ListProviderStorageIDs(ctx, id)
	s.note.saw(ctx, err)
	return ids, err
}

func (s *asked) GetAPITokenByHash(ctx context.Context, hash string) (*model.APIToken, error) {
	t, err := s.Store.GetAPITokenByHash(ctx, hash)
	s.note.saw(ctx, err)
	return t, err
}

func (s *asked) GetAPITokenByID(ctx context.Context, id int64) (*model.APIToken, error) {
	t, err := s.Store.GetAPITokenByID(ctx, id)
	s.note.saw(ctx, err)
	return t, err
}

func (s *asked) GetSSHPublicKey(ctx context.Context, fingerprint string) (*model.SSHPublicKey, error) {
	k, err := s.Store.GetSSHPublicKey(ctx, fingerprint)
	s.note.saw(ctx, err)
	return k, err
}

func (s *asked) GetS3AccessKey(ctx context.Context, id string) (*model.S3AccessKey, error) {
	k, err := s.Store.GetS3AccessKey(ctx, id)
	s.note.saw(ctx, err, id)
	return k, err
}

func (s *asked) GetNFSExport(ctx context.Context, hash string) (*model.NFSExport, error) {
	e, err := s.Store.GetNFSExport(ctx, hash)
	s.note.saw(ctx, err)
	return e, err
}
