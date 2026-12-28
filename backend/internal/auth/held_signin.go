package auth

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
)

// HeldSignIn names the credential a connection was opened with, for one that
// outlives its request: a socket. The account is asked again while it stays
// open (AccountBlock), and so is this, or a socket went on carrying the
// account's news after the sign-in that opened it had ended.
//
// The zero value is a connection opened with neither (a header proxy that
// signs every request in): there is nothing here to end.
type HeldSignIn struct {
	// Session is the browser or command-line session's token.
	Session string
	// TokenID is the API token's row.
	TokenID int64
}

// Ended reports that the credential no longer opens anything: signed out,
// expired, deleted. ⚠ A read that fails is not an answer: false, ask again.
func (h HeldSignIn) Ended(ctx context.Context, store db.Store) bool {
	if store == nil {
		return false
	}
	if h.TokenID > 0 {
		t, err := store.GetAPITokenByID(ctx, h.TokenID)
		if err != nil {
			return errors.Is(err, sql.ErrNoRows)
		}
		return t == nil || (t.ExpiresAt != nil && t.ExpiresAt.Before(time.Now()))
	}
	if h.Session != "" {
		_, err := store.GetSessionByToken(ctx, h.Session)
		return errors.Is(err, sql.ErrNoRows)
	}
	return false
}

// SignInEndedReason is why a socket whose sign-in ended is closed.
const SignInEndedReason = "signed_out"

var signInWatch = struct {
	sync.Mutex
	m map[int64]map[chan struct{}]struct{}
}{m: map[int64]map[chan struct{}]struct{}{}}

// WatchSignIns answers a channel that gets a value when the sign-ins of
// userID's account changed on this server, and the function that ends the
// watch. It only says when to ask again; the answer is Ended's.
func WatchSignIns(userID int64) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	signInWatch.Lock()
	defer signInWatch.Unlock()
	if signInWatch.m[userID] == nil {
		signInWatch.m[userID] = map[chan struct{}]struct{}{}
	}
	signInWatch.m[userID][ch] = struct{}{}
	return ch, func() {
		signInWatch.Lock()
		defer signInWatch.Unlock()
		delete(signInWatch.m[userID], ch)
		if len(signInWatch.m[userID]) == 0 {
			delete(signInWatch.m, userID)
		}
	}
}

// RecheckSignIns has every open connection of userID's account ask again now
// rather than at its next turn. Another server on the same database, and a
// change made with `filex admin`, are met at that turn.
func RecheckSignIns(userID int64) {
	signInWatch.Lock()
	defer signInWatch.Unlock()
	for ch := range signInWatch.m[userID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
