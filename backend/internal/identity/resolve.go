package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/model"
)

// Sentinel errors. Callers match on these; the wrapped text is what a person
// reads, and the API boundary is where it gets translated.
var (
	ErrInvalidUsername  = errors.New("invalid username")
	ErrReservedUsername = errors.New("reserved username")
	ErrNotFound         = errors.New("no such account")
)

// Lookup is the slice of db.Store this package needs to resolve an identifier.
// Declared here rather than imported so identity stays a leaf package that the
// db drivers, the auth drivers and every protocol server can all depend on.
type Lookup interface {
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
	GetUserByUsername(ctx context.Context, username string) (*model.User, error)
}

// Claimer additionally assigns a username. Used by account creation and by the
// one-time backfill.
type Claimer interface {
	Lookup
	SetUserUsername(ctx context.Context, id int64, username string) error
}

// Resolve turns what a person typed into an account: e-mail or username, one
// interpretation each (see the package comment for why it never tries both).
//
// This is the ONLY function a login surface should call. The browser session,
// the desktop app, WebDAV Basic, FTPS, SFTP and the protocol credential pages
// all go through here, so "which identifiers work" has exactly one answer
// instead of one answer per surface.
//
// Returns ErrNotFound when there is no such account — including when the
// identifier is not even a well-formed username, because "no account" is the
// only thing a login surface may reveal about a failed lookup.
func Resolve(ctx context.Context, l Lookup, identifier string) (*model.User, error) {
	id := Normalize(identifier)
	if id == "" {
		return nil, ErrNotFound
	}

	var (
		u   *model.User
		err error
	)
	if LooksLikeEmail(id) {
		u, err = l.GetUserByEmail(ctx, id)
	} else {
		// A malformed username cannot match a row, so skip the query — but
		// report it as "not found" all the same. Telling a caller that their
		// input was structurally invalid would distinguish "you typed
		// nonsense" from "that account does not exist", and on a login form
		// those must look identical.
		//
		// ⚠ A RESERVED name is looked up all the same: the reservation is a
		// rule about claiming a name, not about finding one. No account can
		// claim one — except the first administrator, who holds "admin"
		// (ClaimBootstrap) and must be able to sign in with it on every
		// surface; refusing reserved names here left it answering only to its
		// e-mail.
		if p := Check(id); p != nil && p.Kind != ProblemReserved {
			return nil, ErrNotFound
		}
		u, err = l.GetUserByUsername(ctx, id)
	}

	// Drivers disagree about how absence is reported: the row-scanning paths
	// return sql.ErrNoRows, the tenant-scoped ones return (nil, nil). Fold both
	// into ErrNotFound so no caller has to know which one it just used.
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, ErrNotFound
	}
	return u, nil
}

// Tenant limits an account lookup to one tenant: the realm a sign-in is for on
// a multi-tenant install (auth.LoginRealm builds it). A nil *Tenant is "no
// tenants" — ResolveIn is then exactly Resolve.
type Tenant struct {
	// ProviderID is the tenant's row; 0 only for a platform with no
	// supertenant row at all.
	ProviderID int64
	// Realm is the tenant's realm for derived addresses (DeriveEmail); "" for
	// the platform's own tenant.
	Realm string
	// Main: this is the platform's own tenant, and an account with no tenant
	// (provider_id NULL — a bootstrap or legacy row) belongs to it.
	Main bool
	// Token is the installation's e-mail token (EmailToken; "" = default).
	Token string
}

// Owns reports whether an account belongs to the tenant.
func (t *Tenant) Owns(u *model.User) bool {
	if u == nil {
		return false
	}
	if t == nil {
		return true
	}
	if u.ProviderID == nil || *u.ProviderID == 0 {
		return t.Main
	}
	return t.ProviderID != 0 && *u.ProviderID == t.ProviderID
}

// ResolveIn is Resolve for a sign-in that names a tenant (its realm): the
// lookup never leaves that tenant — an account of another tenant is not found,
// whatever the identifier. The order (the owner's decision):
//
//  1. the address the provider would have derived for a login name in this
//     realm (`alex` in realm acme → `alex@acme.local`, DeriveEmail) — what a
//     directory or operating-system account is keyed by;
//  2. the username, inside the tenant (usernames stay unique across the whole
//     platform, so a tenant's `alex` may hold `alex2`; step 1 is what finds it
//     by the name the person knows);
//  3. the address as typed, when an address was typed (step 1 and 3 are then
//     the same lookup).
//
// ⚠ A candidate in another tenant is SKIPPED, not returned and not an error:
// "that name is somebody else's in another tenant" and "no such account" must
// read the same to whoever typed it.
func ResolveIn(ctx context.Context, l Lookup, t *Tenant, identifier string) (*model.User, error) {
	if t == nil {
		return Resolve(ctx, l, identifier)
	}
	id := Normalize(identifier)
	if id == "" {
		return nil, ErrNotFound
	}
	if LooksLikeEmail(id) {
		u, err := lookup(l.GetUserByEmail(ctx, id))
		return ownedOrNotFound(t, u, err)
	}
	u, err := lookup(l.GetUserByEmail(ctx, DeriveEmail(id, "", t.Realm, t.Token)))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	// ⚠ Only an address somebody vouched for: a person may write
	// `alex@acme.local` as their own address, and the name `alex` would then
	// mean their account instead of the one that holds the username.
	if t.Owns(u) && !u.EmailUnconfirmed {
		return u, nil
	}
	if p := Check(id); p != nil && p.Kind != ProblemReserved {
		return nil, ErrNotFound
	}
	u, err = lookup(l.GetUserByUsername(ctx, id))
	return ownedOrNotFound(t, u, err)
}

// lookup folds a store answer into (user, ErrNotFound | error | nil).
func lookup(u *model.User, err error) (*model.User, error) {
	if errors.Is(err, sql.ErrNoRows) || (err == nil && u == nil) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return u, nil
}

func ownedOrNotFound(t *Tenant, u *model.User, err error) (*model.User, error) {
	if err != nil {
		return nil, err
	}
	if !t.Owns(u) {
		return nil, ErrNotFound
	}
	return u, nil
}

// NamesIn is Names in a realm: the identifier may also be the login name the
// account's derived address was made from there (`alex` names
// `alex@acme.local` in realm acme). realm and token are read as DeriveEmail
// reads them.
func NamesIn(u *model.User, identifier, realm, token string) bool {
	if Names(u, identifier) {
		return true
	}
	id := Normalize(identifier)
	if u == nil || id == "" || LooksLikeEmail(id) {
		return false
	}
	return DeriveEmail(id, "", realm, token) == Normalize(u.Email)
}

// Names reports whether the identifier addresses this account — as its e-mail
// or as its username, case-insensitively.
//
// It exists for the surfaces that have already resolved a user by some other
// route and now need to confirm the typed identifier belongs to them: the
// WebDAV credential cache (is the cached account still the one being named?)
// and the WebDAV API-token path (does the Basic username name the token's
// owner?). Comparing only the e-mail there would let a credential work in the
// browser and fail over the protocol, which is the per-surface drift this
// package exists to prevent.
func Names(u *model.User, identifier string) bool {
	if u == nil {
		return false
	}
	id := Normalize(identifier)
	if id == "" {
		return false
	}
	// An empty username must never match an empty-ish identifier, hence the
	// check above and the explicit non-empty guard here.
	return id == Normalize(u.Email) || (u.Username != "" && id == Normalize(u.Username))
}

// maxClaimAttempts bounds the collision loop. Reaching it means either a
// genuinely crowded name or a bug; either way, failing loudly beats spinning.
const maxClaimAttempts = 50

// EnsureUsername assigns a username to an account that has none, derived from
// its e-mail, and returns the name it claimed. It is idempotent: an account
// that already has one is left alone, and re-running the backfill after an
// interruption renames nobody.
//
// Uniqueness is settled here rather than in Suggest because only this function
// can see the database. The suffix is a plain counter appended to the derived
// name — deterministic given the same order of arrival, and recognisable to its
// owner, which a random string would not be.
func EnsureUsername(ctx context.Context, c Claimer, u *model.User) (string, error) {
	if u == nil {
		return "", ErrNotFound
	}
	if u.Username != "" {
		return u.Username, nil
	}

	base := Suggest(u.Email)
	for attempt := 0; attempt < maxClaimAttempts; attempt++ {
		candidate := base
		if attempt > 0 {
			candidate = withSuffix(base, attempt+1)
		}
		if Validate(candidate) != nil {
			// A reserved or otherwise unusable base still gets an account: the
			// suffix makes "admin" into "admin2", which is not reserved.
			continue
		}
		existing, err := c.GetUserByUsername(ctx, candidate)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if existing != nil && existing.ID != u.ID {
			continue
		}
		if err := c.SetUserUsername(ctx, u.ID, candidate); err != nil {
			// Losing the race to a concurrent creation lands here, because the
			// unique index — not this check — is the real guard. Try the next
			// candidate rather than failing the account creation.
			continue
		}
		u.Username = candidate
		return candidate, nil
	}
	return "", fmt.Errorf("%w: no free name derived from %q after %d attempts", ErrInvalidUsername, u.Email, maxClaimAttempts)
}

// withSuffix appends n to base, trimming base first so the result still fits
// MaxLen. Trimming the NAME rather than the number keeps the suffix visible —
// a truncated counter would silently collide with the candidate before it.
func withSuffix(base string, n int) string {
	suffix := strconv.Itoa(n)
	if len(base)+len(suffix) > MaxLen {
		base = base[:MaxLen-len(suffix)]
	}
	base = trimTrailingSeparators(base)
	if base == "" {
		base = "u"
	}
	return base + suffix
}

func trimTrailingSeparators(s string) string {
	for len(s) > 0 {
		switch s[len(s)-1] {
		case '.', '-', '_':
			s = s[:len(s)-1]
			continue
		}
		break
	}
	return s
}

// BootstrapUsername is the login name of the administrator filex creates at
// first run — the one account allowed to hold a reserved name.
const BootstrapUsername = "admin"

// ClaimBootstrap gives the first-run administrator the username "admin".
//
// ⚠ The owner's decision (2026-09-22): the first administrator of a new
// install is "admin", not "admin2". "admin" is reserved so that nobody else
// can take it — a later `admin@…` account still becomes "admin2" through
// EnsureUsername, and no person can rename themselves to it (Check refuses
// it) — but the bootstrap account is the one the reservation was made FOR.
// Every screen named it "admin2" because EnsureUsername's collision loop
// stepped past the reserved name.
//
// Only server.FirstRun calls this, on an install with no accounts. Existing
// installs are not touched: an "admin2" stays "admin2" (no migration). A name
// already held by another account is left alone and reported.
func ClaimBootstrap(ctx context.Context, c Claimer, u *model.User) error {
	if u == nil {
		return ErrNotFound
	}
	if u.Username == BootstrapUsername {
		return nil
	}
	existing, err := c.GetUserByUsername(ctx, BootstrapUsername)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if existing != nil && existing.ID != u.ID {
		return fmt.Errorf("%w: %q already belongs to account %d", ErrReservedUsername, BootstrapUsername, existing.ID)
	}
	if err := c.SetUserUsername(ctx, u.ID, BootstrapUsername); err != nil {
		return err
	}
	u.Username = BootstrapUsername
	return nil
}
