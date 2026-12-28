package protocolauth_test

import (
	"context"
	"testing"

	"github.com/brf-tech/filex/backend/internal/acl"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// A new password reaches the clients that got in with the old one: the
// connection already open is cut, and the old password is refused at once
// rather than when the credential cache runs out.
func TestNewPassword_EndsWhatTheOldOneOpened(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	u := mkUser(t, store, "reset@example.com", "user")
	mkToken(t, store, u.ID, "backup", "tok-by-hand", "read")
	// The default cache on purpose: it is what kept the old password alive.
	res := protocolauth.New(store, acl.New(store), false)

	enter := func(secret string) *protocolauth.LiveSession {
		t.Helper()
		p, err := res.Any(ctx, u.Email, secret)
		if err != nil {
			t.Fatalf("sign in: %v", err)
		}
		ls := res.Enter(p, "sftp", "10.0.0.9:5555", u.Email, nil)
		t.Cleanup(ls.Leave)
		return ls
	}
	byPassword, byToken := enter(testPassword), enter("tok-by-hand")
	if cut := res.Sweep(ctx); cut != 0 {
		t.Fatalf("sweep cut %d sessions before the password changed", cut)
	}

	hash, err := authlocal.HashPassword("Another-Passw0rd-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateUserPassword(ctx, u.ID, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Any(ctx, u.Email, testPassword); err == nil {
		t.Error("the old password still signs in")
	}
	if cut := res.Sweep(ctx); cut != 1 {
		t.Errorf("sweep cut %d sessions, want the one the old password opened", cut)
	}
	if !byPassword.Revoked() {
		t.Error("the session the old password opened goes on")
	}
	if byToken.Revoked() {
		t.Error("a session of a key was cut with the password's")
	}
	if p, err := res.Any(ctx, u.Email, "Another-Passw0rd-1"); err != nil || p == nil {
		t.Errorf("the new password is refused: %v", err)
	}
	// Remembered now, and still right.
	if _, err := res.Any(ctx, u.Email, "Another-Passw0rd-1"); err != nil {
		t.Errorf("the new password is refused the second time: %v", err)
	}
}
