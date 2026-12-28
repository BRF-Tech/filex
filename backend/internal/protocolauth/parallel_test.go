package protocolauth_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// Sign-ins that arrive together over WebDAV, FTPS and SFTP are held to the
// limit as one after another are.

// slowDirectory judges a password for as long as the test wants it to.
type slowDirectory struct {
	asked  atomic.Int32
	finish chan struct{}
	people map[string]*model.User // by e-mail; their password is testPassword
}

func (d *slowDirectory) VerifyPassword(_ context.Context, identifier, password string) (*model.User, error) {
	d.asked.Add(1)
	<-d.finish
	if u := d.people[identifier]; u != nil && password == testPassword {
		return u, nil
	}
	return nil, auth.ErrUnauthorized
}

func slow(t *testing.T) (*protocolauth.Resolver, db.Store, *slowDirectory) {
	t.Helper()
	r, store, g := guarded(t)
	g.MaxWait = 5 * time.Minute // no test waits this long
	d := &slowDirectory{finish: make(chan struct{}), people: map[string]*model.User{}}
	r.Directory = d
	return r, store, d
}

func inProgress(t *testing.T, r *protocolauth.Resolver, judged, waiting int) {
	t.Helper()
	require.Eventually(t, func() bool {
		j, w := r.Guard.InProgress()
		return j == judged && w == waiting
	}, time.Minute, time.Millisecond, "want %d compared and %d waiting", judged, waiting)
}

func TestWrongPasswordsSentTogetherOverTheProtocolsAreHeldToTheLimit(t *testing.T) {
	r, _, d := slow(t)
	doors := []string{loginguard.ProtoDAV, loginguard.ProtoFTP, loginguard.ProtoSFTP}
	errs := make(chan error, 60)
	for i := range 60 {
		go func() {
			_, err := r.Any(from(fmt.Sprintf("203.0.113.%d", i), doors[i%3]), "ada@example.com", fmt.Sprintf("wrong-%d", i))
			errs <- err
		}()
	}
	inProgress(t, r, 5, 55)
	close(d.finish)
	locked := 0
	for range 60 {
		err := <-errs
		require.ErrorIs(t, err, protocolauth.ErrUnauthorized)
		if _, ok := protocolauth.AsThrottled(err); ok {
			locked++
		}
	}
	require.EqualValues(t, 5, d.asked.Load(), "more passwords were compared than the limit allows")
	require.Equal(t, 56, locked, "the one that tripped the lock and everybody waiting")
	inProgress(t, r, 0, 0)
}

func TestRightPasswordsSentTogetherOverTheProtocolsAllGetIn(t *testing.T) {
	r, store, d := slow(t)
	for i := range 30 {
		email := fmt.Sprintf("user%d@example.com", i)
		d.people[email] = mkDirectoryUser(t, store, email)
	}
	errs := make(chan error, 30)
	for i := range 30 {
		go func() {
			_, err := r.Any(from("203.0.113.1", loginguard.ProtoDAV), fmt.Sprintf("user%d@example.com", i), testPassword)
			errs <- err
		}()
	}
	inProgress(t, r, 10, 20)
	close(d.finish)
	for range 30 {
		require.NoError(t, <-errs)
	}
	inProgress(t, r, 0, 0)
}

// The connections of one drive: the first comparison answers for the rest.
func TestAMappedDriveOpeningManyConnectionsGetsIn(t *testing.T) {
	r, store, d := slow(t)
	d.people["ada@example.com"] = mkDirectoryUser(t, store, "ada@example.com")
	errs := make(chan error, 40)
	for range 40 {
		go func() {
			_, err := r.Any(from("203.0.113.1", loginguard.ProtoDAV), "ada@example.com", testPassword)
			errs <- err
		}()
	}
	inProgress(t, r, 5, 35)
	close(d.finish)
	for range 40 {
		require.NoError(t, <-errs)
	}
	require.EqualValues(t, 5, d.asked.Load(), "the ones that waited are recognised")
}

// heldStore keeps every read of an account waiting until the test lets it go.
type heldStore struct {
	db.Store
	hold    atomic.Bool
	reading atomic.Int32
	finish  chan struct{}
}

func (s *heldStore) GetUser(ctx context.Context, id int64) (*model.User, error) {
	if s.hold.Load() {
		s.reading.Add(1)
		<-s.finish
	}
	return s.Store.GetUser(ctx, id)
}

// A remembered password keeps its place for the look in the memory only: more
// requests than the limit are served side by side.
func TestARememberedPasswordDoesNotWait(t *testing.T) {
	store := &heldStore{Store: newStore(t), finish: make(chan struct{})}
	r := mkResolver(store, false)
	r.Guard = loginguard.New(store.Store)
	r.Guard.MaxWait = 5 * time.Minute
	mkUser(t, store.Store, "ada@example.com", model.RoleUser)
	ctx := from("203.0.113.1", loginguard.ProtoDAV)
	_, err := r.Any(ctx, "ada@example.com", testPassword)
	require.NoError(t, err)

	store.hold.Store(true)
	errs := make(chan error, 25)
	for range 25 {
		go func() {
			_, err := r.Any(ctx, "ada@example.com", testPassword)
			errs <- err
		}()
	}
	require.Eventually(t, func() bool { return store.reading.Load() == 25 }, time.Minute, time.Millisecond)
	inProgress(t, r, 0, 0)
	store.hold.Store(false)
	close(store.finish)
	for range 25 {
		require.NoError(t, <-errs)
	}
}

// A token is no guess: it does not wait behind the passwords being compared.
// The remembered password does, or it would be told from a wrong one uncounted.
func TestATokenDoesNotWaitAndARememberedPasswordDoes(t *testing.T) {
	r, store, d := slow(t)
	u := mkUser(t, store, "ada@example.com", model.RoleUser)
	mkToken(t, store, u.ID, "cli", "tok-secret-1", "read")
	ctx := from("203.0.113.1", loginguard.ProtoDAV)
	_, err := r.Any(ctx, "ada@example.com", testPassword)
	require.NoError(t, err)

	var held []*loginguard.Try
	for range 5 {
		try, v := r.Guard.Begin(ctx, loginguard.Attempt{Identifier: "ada@example.com", IP: "198.51.100.1"}, nil)
		require.False(t, v.Blocked)
		held = append(held, try)
	}
	close(d.finish) // the directory answers at once from here on
	_, err = r.Any(ctx, "ada@example.com", "tok-secret-1")
	require.NoError(t, err, "a token waited for its turn, or was refused")

	left, leave := context.WithCancel(ctx)
	got := make(chan error, 1)
	go func() {
		_, err := r.Any(left, "ada@example.com", testPassword)
		got <- err
	}()
	inProgress(t, r, 5, 1)
	leave()
	err = <-got
	require.ErrorIs(t, err, protocolauth.ErrUnavailable, "the client is to try again, not to ask for another password")
	require.False(t, errors.Is(err, protocolauth.ErrUnauthorized))
	b, ok := protocolauth.AsBusy(err)
	require.True(t, ok)
	require.Positive(t, b.Verdict.RetryAfter)
	for _, try := range held {
		try.Release()
	}
	inProgress(t, r, 0, 0)
	_, err = r.Any(ctx, "ada@example.com", testPassword)
	require.NoError(t, err)
}
