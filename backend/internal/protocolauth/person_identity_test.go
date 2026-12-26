package protocolauth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// A person's token goes with the login name their operating system knows,
// whatever address their account has by now, and with nobody else's.
func TestTokenAcceptsTheLoginNameOfAnAccountWhoseAddressChanged(t *testing.T) {
	ctx := context.Background()
	store := newStore(t)
	u := mkUser(t, store, "alice@example.com", model.RoleUser)
	mkToken(t, store, u.ID, "sftp", "tok-alice-0123456789", "read,write")
	bind := model.UserIdentity{UserID: u.ID, Provider: model.IdentityPAM, Subject: "uid:1001:asmith", LoginAddress: "asmith@local"}
	if ok, err := store.BindUserIdentity(ctx, bind); err != nil || !ok {
		t.Fatalf("bind: %v %v", ok, err)
	}
	r := mkResolver(store, false)
	p, err := r.Token(ctx, "asmith", "tok-alice-0123456789")
	if err != nil {
		t.Fatalf("the operating system's login name was refused: %v", err)
	}
	if p.User.ID != u.ID {
		t.Fatalf("got user %d, want %d", p.User.ID, u.ID)
	}
	if _, err := r.Token(ctx, "bsmith", "tok-alice-0123456789"); !errors.Is(err, protocolauth.ErrUnauthorized) {
		t.Fatalf("somebody else's login name: got %v, want ErrUnauthorized", err)
	}
}
