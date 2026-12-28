package handlers

// What a person's stream (media:stream) is bound to, and the question it
// asks again while it is read.
//
// A stream address is credential-free and lives for hours (wasmplugin
// media_session.go). It was opened by a person's request - an interface's
// call or a screen's event - that passed every door: the account, the
// session or token, the tenant, the root, the ACL, the encrypted folders.
// What let it open must still stand while it is read, the way a ticket's
// minter is read again when the ticket is used (ticket_minter.go): signed
// out, the session or token gone, the tenant without the storage, the file
// outside the request's root or in an encrypted folder now, the stream ends.

import (
	"context"
	"net/http"
	"strings"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
)

// withMediaGrant is r's context carrying what the request was made with
// (wasmplugin.MediaGrant), for a stream a call on it opens: the API token,
// or the sign-in session (asked again by its token while the stream is
// read), and the request's root.
func withMediaGrant(r *http.Request, store db.Store) context.Context {
	return wasmplugin.WithMediaGrant(r.Context(), mediaGrantOf(r, store))
}

func mediaGrantOf(r *http.Request, store db.Store) wasmplugin.MediaGrant {
	ctx := r.Context()
	var g wasmplugin.MediaGrant
	if root, ok := confine.CallerRoot(ctx); ok {
		g.Root = root.String()
	}
	if tok := auth.TokenFrom(ctx); tok != nil {
		g.TokenID = tok.ID
		return g
	}
	u := auth.UserFrom(ctx)
	raw := sessionTokenOf(r)
	if u == nil || raw == "" || store == nil {
		return g
	}
	// Bound only to the session that signed this request in: a cookie left
	// from another sign-in (a header proxy in front) is not the request's.
	if s, err := store.GetSessionByToken(ctx, raw); err != nil || s == nil || s.UserID != u.ID {
		return g
	}
	userID := u.ID
	g.Session = func(ctx context.Context) bool {
		s, err := store.GetSessionByToken(ctx, raw)
		return err == nil && s != nil && s.UserID == userID
	}
	return g
}

// signInOf is the credential that signed the request in, for a connection that
// outlives it (auth.HeldSignIn).
func signInOf(r *http.Request, store db.Store) auth.HeldSignIn {
	if tok := auth.TokenFrom(r.Context()); tok != nil {
		return auth.HeldSignIn{TokenID: tok.ID}
	}
	u, raw := auth.UserFrom(r.Context()), sessionTokenOf(r)
	if u == nil || raw == "" || store == nil {
		return auth.HeldSignIn{}
	}
	// As in the media grant above: a cookie left from another sign-in is not
	// the request's.
	if s, err := store.GetSessionByToken(r.Context(), raw); err != nil || s == nil || s.UserID != u.ID {
		return auth.HeldSignIn{}
	}
	return auth.HeldSignIn{Session: raw}
}

// sessionTokenOf is the sign-in session token a request carries, read the
// way the local driver reads it: a Bearer header first, then the cookie.
func sessionTokenOf(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, authlocal.BearerPrefix) {
		return strings.TrimSpace(h[len(authlocal.BearerPrefix):])
	}
	if c, err := r.Cookie(authlocal.SessionCookieName); err == nil {
		return c.Value
	}
	return ""
}

// MediaAccess is the question a person's stream asks again, every 30
// seconds while it is read (wasmplugin Registry.SetMediaAccess). Every part
// must hold; anything unreadable answers no, the stream ends with "access",
// and the app opens a new one when the person still may:
//
//   - the sign-in session the stream was opened with still stands (signed
//     out, expired or revoked: no);
//   - the account may still sign in, and the API token it was opened with
//     is still the owner's and not expired (ticketMinter: the one reading of
//     both for every credential-free URL);
//   - on a multi-tenant install, the tenant still has the storage;
//   - the file is still inside the request's root, and inside the token's
//     `root:` as the token says it now;
//   - the person may still read it (at least viewer, through the ACL);
//   - it is not in an encrypted folder, nor an encrypted file
//     (encryptedAtDoor, every app door's rule).
func MediaAccess(store db.Store, aclRes *acl.Resolver, multiTenant bool) func(ctx context.Context, q wasmplugin.MediaAccessQuery) bool {
	return func(ctx context.Context, q wasmplugin.MediaAccessQuery) bool {
		if store == nil {
			return false
		}
		if q.Grant.Session != nil && !q.Grant.Session(ctx) {
			return false
		}
		owner, token, fell := ticketMinter(ctx, store, multiTenant, q.UserID, q.Grant.TokenID)
		if fell != "" {
			return false
		}
		uctx := asTicketMinter(ctx, store, multiTenant, owner, token)
		if scope, confined := confinedScope(uctx); confined && !scope.CanAccessStorage(q.StorageID) {
			return false
		}
		st, err := store.GetStorage(uctx, q.StorageID)
		if err != nil || st == nil {
			return false
		}
		if q.Grant.Root != "" {
			root, ok := confine.ParseRoot(q.Grant.Root)
			if !ok || !root.Within(st.Name, q.Rel) {
				return false
			}
		}
		if root, ok := confine.RootFromToken(uctx); ok && !root.Within(st.Name, q.Rel) {
			return false
		}
		if !aclAllowID(uctx, aclRes, store, q.StorageID, q.Rel, acl.LevelViewer) {
			return false
		}
		return encryptedAtDoor(uctx, store, q.StorageID, q.Rel) == ""
	}
}
