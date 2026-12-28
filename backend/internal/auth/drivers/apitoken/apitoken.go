// Package apitoken implements bearer-token authentication for
// non-interactive callers: AI agents, the work.example.com FilexClient, and the
// embedded MCP server.
//
// A token is a 64-char hex string handed out once at create time
// (POST /api/admin/ai-tokens). Only its sha256 hash is stored in the
// api_tokens table. Every token is bound to a user, and a request
// authenticated by this driver carries BOTH the user and the token through
// auth.Middleware (see AuthenticateToken), so the gates downstream — RequireAdmin
// among them — judge it by what the token grants, not by the account's role.
//
// Credentials are read from either header:
//
//	X-Filex-Token: <token>
//	Authorization: Bearer <token>
//
// The matched *model.APIToken is attached to the request context so
// downstream handlers can enforce per-token scopes (see auth.TokenFrom).
package apitoken

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/tokenperm"
)

func init() {
	auth.Register("api-token", func() auth.Driver { return &Driver{} })
}

// HeaderName is the dedicated header AI/MCP callers send.
const HeaderName = "X-Filex-Token"

// bearerPrefix detects `Authorization: Bearer <token>`.
const bearerPrefix = "Bearer "

// Issuable token scopes. A token grants exactly the scopes in its list — an
// empty list grants NOTHING (see ParseIssued in issue.go for why, and for the
// one rule every door that mints a token applies). RequireScope gates each
// verb against these; the issuers reject anything not in the set so an
// operator can't mint a token carrying a typo'd scope that silently grants
// nothing.
//
//	read   — list / info / download / search (REST) — read-only file ops
//	write  — upload / mkdir / move (REST)            — file mutations
//	delete — delete (REST)                            — soft-delete files
//	mcp    — the streamable-HTTP MCP server at /api/ai/mcp
//	admin  — the full admin surface at /api/ai/admin/* and the admin_*
//	         MCP tools (users, storages, settings, replica, queue, …)
//
// Beside the verbs a list may name a permission at a level, `comments:rw`
// (package tokenperm); one it does not name holds its default.
const (
	ScopeRead   = "read"
	ScopeWrite  = "write"
	ScopeDelete = "delete"
	ScopeMCP    = "mcp"
	ScopeAdmin  = "admin"
)

// ScopeRootPrefix marks a path-confinement scope: `root:<adapter>://<rel>`.
// Unlike the verb scopes it carries a value and is enforced by package confine
// as a hard path ceiling — across both /api/files and the AI surface. A token
// may combine verb scopes with at most one root scope.
const ScopeRootPrefix = "root:"

// ValidScopes is the canonical, ordered set of issuable VERB scopes. The
// `root:` confinement scope is validated separately (see IsValidScope).
var ValidScopes = []string{ScopeRead, ScopeWrite, ScopeDelete, ScopeMCP, ScopeAdmin}

// IsValidScope reports whether s is a known issuable scope — a verb scope, a
// well-formed `root:<adapter>://<rel>` confinement scope, or a permission of
// package tokenperm at one of its levels (`comments:read`, `comments:rw`).
//
// A filex-watch key's `watch:<storage id>` (model.WatchScopePrefix) is NOT
// issuable here: the storage page mints those, and a door that issues ordinary
// tokens answers it as an unknown scope.
//
// ⚠ "Well-formed" is decided by the confinement parser itself, not by a
// non-empty check. A root scope it cannot read (`root:projects`, no storage
// named) used to be accepted here and then ignored by every surface that
// enforces confinement, so the operator believed they had issued a folder
// credential and had in fact issued an unconfined one.
func IsValidScope(s string) bool {
	switch s {
	case ScopeRead, ScopeWrite, ScopeDelete, ScopeMCP, ScopeAdmin:
		return true
	}
	if strings.HasPrefix(s, ScopeRootPrefix) {
		_, ok := confine.ParseRoot(strings.TrimPrefix(s, ScopeRootPrefix))
		return ok
	}
	if _, _, isPerm, err := tokenperm.ParseEntry(s); isPerm {
		return err == nil
	}
	return false
}

// Driver is the API-token auth driver.
type Driver struct {
	store db.Store
}

// New constructs a driver bound to a store. Init must still be called.
func New(store db.Store) *Driver { return &Driver{store: store} }

// Name implements auth.Driver.
func (d *Driver) Name() string { return "api-token" }

// Init validates the driver has a store.
func (d *Driver) Init(_ context.Context, _ map[string]any) error {
	if d.store == nil {
		return errors.New("apitoken: nil store")
	}
	return nil
}

// Capabilities — token auth is headless; no interactive sign-in surface.
func (d *Driver) Capabilities() auth.Capabilities {
	return auth.Capabilities{}
}

// Authenticate resolves a bearer/X-Filex-Token credential to its bound
// user. Returns auth.ErrUnauthorized (so the middleware falls through to
// the next driver) when no credential is present or it doesn't validate, and
// auth.ErrUnavailable when the database did not answer.
//
// ⚠ The user alone is not the whole answer for a token: see AuthenticateToken,
// which is what auth.Middleware actually calls.
func (d *Driver) Authenticate(r *http.Request) (*model.User, error) {
	u, _, err := d.AuthenticateToken(r)
	return u, err
}

// AuthenticateToken implements auth.TokenAuthenticator: it returns the bound
// user AND the matched token, so the chain attaches the token to the request
// context and every scope and confinement check downstream can see it.
//
// ⚠ Returning only the user was the defect: a request authenticated here then
// looked, to every gate after it, like the account's own session, and was
// judged by the account's role instead of by the token's scopes.
func (d *Driver) AuthenticateToken(r *http.Request) (*model.User, *model.APIToken, error) {
	raw := ExtractToken(r)
	if raw == "" {
		return nil, nil, auth.ErrUnauthorized
	}
	ctx := r.Context()
	tok, err := d.store.GetAPITokenByHash(ctx, HashToken(raw))
	if auth.Unanswered(err) {
		return nil, nil, fmt.Errorf("%w: %w", auth.ErrUnavailable, err)
	}
	if err != nil || tok == nil {
		return nil, nil, auth.ErrUnauthorized
	}
	if tok.ExpiresAt != nil && tok.ExpiresAt.Before(time.Now()) {
		return nil, nil, auth.ErrUnauthorized
	}
	user, err := d.store.GetUser(ctx, tok.UserID)
	if auth.Unanswered(err) {
		return nil, nil, fmt.Errorf("%w: %w", auth.ErrUnavailable, err)
	}
	if err != nil || user == nil {
		return nil, nil, auth.ErrUnauthorized
	}
	// A disabled owner (or a suspended tenant's) is returned, not refused:
	// auth.Middleware answers it with the 403 every door gives such an account
	// (auth.RefuseBlockedAccount), where an ErrUnauthorized here would read as
	// "no credential" and 401.
	//
	// access.api / access.desktop (package perm): an account that may no
	// longer use tokens is refused like a token that does not exist.
	mayUse, err := auth.TokenUse(ctx, d.store, user, tok)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", auth.ErrUnavailable, err)
	}
	if !mayUse {
		return nil, nil, auth.ErrUnauthorized
	}
	// Best-effort usage stamp — never fail the request on a write error.
	_ = d.store.TouchAPIToken(ctx, tok.ID)
	return user, tok, nil
}

// ExtractToken pulls the raw token from the X-Filex-Token header first,
// then falls back to `Authorization: Bearer <token>`.
func ExtractToken(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get(HeaderName)); v != "" {
		return v
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, bearerPrefix) {
		return strings.TrimSpace(h[len(bearerPrefix):])
	}
	return ""
}

// HashToken returns the sha256 hex digest stored in api_tokens.token_hash.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// watchKeyDomain is put in front of a filex-watch key before it is hashed.
const watchKeyDomain = "filex-watch\x00"

// HashWatchKey is the stored form of a filex-watch key
// (model.TokenSourceWatch): the sha256 of the key with a domain of its own in
// front. Every other door looks a credential up by HashToken(raw), so a watch
// key presented anywhere but its own door matches no row at all - the same
// "no other door can even find it" an uploader's key gets from living in its
// own table. Only handlers/storage_watch.go hashes this way.
func HashWatchKey(raw string) string {
	return HashToken(watchKeyDomain + raw)
}
