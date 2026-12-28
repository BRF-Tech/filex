// Package protocolauth is the single door through which every non-HTTP
// protocol gets its caller.
//
// # The failure it exists to prevent
//
// `tenant.FromContext` returns (nil, false) when no scope is set, and the
// package contract says absence means "unscoped — see everything"
// (tenant/context.go:40-47). That is correct for single-tenant installs and it
// is why the type was designed that way. The consequence is the problem: **an
// entry point that authenticates on its own starts unscoped**, and stays that
// way until a human remembers to attach a scope.
//
// This is not hypothetical. It already happened on the one protocol we had
// shipped: /dav authenticates with HTTP Basic, so it sat outside the chain
// where auth.TenantResolver runs, ListEnabledStorages saw an unscoped context,
// and the root collection listed every tenant's storages. A tenant admin who
// mapped /dav got all ten tenants of a multi-tenant deployment read-write (H4, 2026-08-05).
//
// S3, SFTP, FTP, NFS and FUSE all authenticate outside the HTTP middleware
// chain *by definition* — their credentials are not a session cookie. So /dav
// was not a mistake someone made; it was the first instance of a shape that
// reproduces once per protocol.
//
// # The rule
//
// A protocol handler must not be able to construct a caller by itself. There
// is one entry point, and it returns everything at once, so that "forgot to
// attach the scope" stops being expressible. The glue this replaces already
// existed and was merely scattered — auth.ScopeForUser, auth.LoginAllowed,
// acl.Resolver.LoadSet, confine — and a protocol that has to *remember* to call
// four things will eventually skip one.
//
// # What it deliberately does NOT do
//
// It does not decide whether a caller may perform an operation. That is
// Principal.ACL plus the per-protocol verb mapping, because the shape of a
// denial is protocol-specific: x/net/webdav maps filesystem errors to 404/405
// and never 403, while S3 must answer NoSuchKey rather than AccessDenied or the
// endpoint becomes an existence oracle across tenants. Each protocol owns its
// refusal; none of them owns identity.
package protocolauth

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/httpx"
	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/secretbox"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// ErrUnauthorized is the only failure a protocol may report to the wire.
//
// It is deliberately the single error: "no such account", "wrong password",
// "disabled account", "suspended tenant" and "that credential may not be used
// here" must be indistinguishable to a caller, or the endpoint becomes an
// account-enumeration oracle. Operators get the detail from the logs.
//
// The one other answer is ErrUnavailable: nobody could tell.
var ErrUnauthorized = errors.New("protocolauth: unauthorized")

// ConfinePolicy says what to do with a credential that carries a path
// confinement (an API token with a `root:` scope).
type ConfinePolicy int

const (
	// ConfineRefuse rejects such a credential outright. Correct for a protocol
	// that cannot enforce the restriction, because accepting one would silently
	// promote a subtree-limited credential to whole-tree access. This is what
	// /dav has always done (dav.go:186-190) and it is the safe default: a
	// protocol that has not yet been taught about confinement gets it for free.
	ConfineRefuse ConfinePolicy = iota
	// ConfineHonor accepts it and carries the Root on the Principal, for a
	// protocol that enforces it on every path. S3 is the natural case — an
	// access key's shape is already (bucket, prefix), which is IAM's own model.
	ConfineHonor
)

// ⚠⚠ The policy is the PROTOCOL's, not the resolver's (GitHub #151, 0.65).
// One Resolver serves every protocol (api/routes.go builds it once, the
// listeners share it), so its Confine field is the default a protocol gets
// by calling Any: refuse. A protocol that enforces a confinement on every
// path asks for it at its own call, with AnyFor(ctx, ConfineHonor, …):
// /dav, SFTP and FTPS since 0.65 - each takes its grant sets from
// Principal.ACL, which bounds them to the credential's folder. Until 0.65
// SFTP and FTPS had the enforcement and never got the policy, so a key
// limited to a folder was refused on all three.

// Principal is one resolved caller. Everything a protocol needs to be tenant-
// and permission-aware arrives together; nothing here can be forgotten,
// because nothing here has to be fetched.
type Principal struct {
	// User is the account. Never nil on a successful resolve.
	User *model.User
	// Token is the API token used, or nil for password authentication.
	Token *model.APIToken
	// Scope is the tenant scope. NEVER nil when the install is multi-tenant —
	// tenant.DenyAll when it could not be resolved, so an unresolvable caller
	// sees nothing rather than everything.
	Scope *tenant.Scope
	// Confine is the path restriction the credential carries, or nil when it
	// carries none. A protocol that asked for ConfineHonor MUST enforce it.
	Confine *confine.Root
	// AccessKey is the S3 credential this caller signed with, or nil for every
	// other authentication route. Carried so the S3 layer can report the key in
	// the audit trail without a second lookup.
	AccessKey *model.S3AccessKey
	// SSHKey is the registered public key this caller authenticated with, or
	// nil. Export is the NFS export the mount was bound to, or nil.
	//
	// ⚠ These two are not decoration. Together with Token and AccessKey they
	// are what a live session is re-checked against (see Recheck): a credential
	// the Principal cannot name is a credential that cannot be revoked out from
	// under an open connection.
	SSHKey *model.SSHPublicKey
	Export *model.NFSExport

	acl    *acl.Resolver
	aclTTL time.Duration
	// passwordHash is the account's password_hash at the sign-in (Recheck).
	passwordHash string

	mu   sync.Mutex
	sets map[int64]aclEntry
}

type aclEntry struct {
	set *acl.Set
	exp time.Time
}

// WithContext stamps the request context with everything downstream code reads
// from it. Protocols call this once per request (or once per session, for
// stream protocols), and then behave exactly like an HTTP handler that went
// through the middleware chain.
//
// ⚠ Both halves matter and both have been forgotten before. Without the user,
// a write produces a node owned by nobody — so its bytes are never counted
// against a quota — and a file event with no actor, so the audit trail cannot
// say who did it (fixed for /dav in 2026-08-15). Without the scope, the caller
// sees every tenant.
func (p *Principal) WithContext(ctx context.Context) context.Context {
	if p == nil {
		return ctx
	}
	ctx = auth.WithUser(ctx, p.User)
	if p.Scope != nil {
		// /dav and /s3 resolve the tenant here instead of in
		// auth.TenantResolver, so this is where the access log learns it.
		httpx.RequestLogFrom(ctx).NoteTenant(p.Scope.Slug)
		ctx = tenant.WithScope(ctx, p.Scope)
	}
	return ctx
}

// ACL returns the caller's grant set for one storage, loading it at most once
// per TTL.
//
// Caching here rather than per request is what makes the set usable by a
// stream protocol: an SFTP session issues thousands of stats, and LoadSet is a
// query.
//
// ⚠⚠ The TTL is not a performance knob, it is the answer to "I took away
// somebody's access — when does it stop working?". A Principal outlives one
// request: an SFTP or FTPS session is open for hours and a mount for days, so a
// set cached for the life of the Principal would mean a grant removed at
// 09:00 keeps serving files until the user logs out. It is the same number as
// the password cache (Resolver.CacheTTL) so there is ONE answer to that
// question rather than one per protocol.
func (p *Principal) ACL(ctx context.Context, s *model.Storage) (*acl.Set, error) {
	if p == nil || p.acl == nil {
		return nil, ErrUnauthorized
	}
	var key int64
	if s != nil {
		key = s.ID
	}
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if ent, ok := p.sets[key]; ok && (p.aclTTL <= 0 || ent.exp.After(now)) {
		return ent.set, nil
	}
	set, err := p.acl.LoadSet(ctx, p.User, s)
	if err != nil {
		return nil, err
	}
	set = p.bound(set, s)
	if p.sets == nil {
		p.sets = map[int64]aclEntry{}
	}
	p.sets[key] = aclEntry{set: set, exp: now.Add(p.aclTTL)}
	return set, nil
}

// bound narrows a grant set to the credential's confinement (acl.Set.Bounded):
// on the confined storage its folder and what is inside it - the path read
// the way confine reads one, both ways round a backslash - and the folders on
// the way there; on any other storage, nothing. A credential without a
// confinement gets the set as it is.
//
// ⚠ Here, in the one place every protocol's set comes from, and not in each
// protocol: a listing, a stat, a read, a write and a delete then ask the
// confinement through the checks each door already makes, and a door added
// later cannot forget it.
func (p *Principal) bound(set *acl.Set, s *model.Storage) *acl.Set {
	c := p.Confine
	if c == nil || set == nil {
		return set
	}
	if s == nil || (c.Adapter != "" && c.Adapter != s.Name) {
		return set.Bounded("", nil)
	}
	root, name := confine.Root{Adapter: s.Name, Rel: c.Rel}, s.Name
	return set.Bounded(c.Rel, func(rel string) bool { return root.Within(name, rel) })
}

// ReachesStorage reports whether the credential may reach the storage named
// name at all: every storage without a confinement, only its own with one. A
// protocol asks it where it lists or resolves storages by name, so a confined
// client is never shown another storage, and asking for one answers as a
// storage that does not exist.
func (p *Principal) ReachesStorage(name string) bool {
	if p == nil {
		return false
	}
	c := p.Confine
	return c == nil || c.Adapter == "" || c.Adapter == name
}

// IsConfineRoot reports whether rel on the storage named name is the folder the
// credential is confined to - what a storage's root is to anybody else: the
// bound set refuses to delete, rename or move it (acl.Set.AllowsAt), and a
// protocol that can say why in its answer asks this first.
func (p *Principal) IsConfineRoot(name, rel string) bool {
	if p == nil || p.Confine == nil || p.Confine.Rel == "" || !p.ReachesStorage(name) {
		return false
	}
	return acl.CleanRel(rel) == acl.CleanRel(p.Confine.Rel)
}

// byPassword reports that the account's password opened this session, and no
// credential of its own.
func (p *Principal) byPassword() bool {
	return p.Token == nil && p.AccessKey == nil && p.SSHKey == nil && p.Export == nil
}

// ForgetACL drops the cached grant sets, so the next question hits the
// database. Called when a session is re-checked and the account changed under
// it — the alternative is waiting out the TTL twice.
func (p *Principal) ForgetACL() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sets = nil
}

// HasScope reports whether the credential grants an API-token verb scope.
// Password authentication carries every scope; a token consults its allow-list.
func (p *Principal) HasScope(scope string) bool {
	if p == nil {
		return false
	}
	if p.Token == nil {
		return true
	}
	return p.Token.HasScope(scope)
}

// Directory is an external password authority — today internal/auth/drivers/
// ldap. It returns the LOCAL account the directory credentials resolve to
// (upserting it on first sight), and auth.ErrUnauthorized when the directory
// judged the credentials and said no.
//
// ⚠ The distinction matters: any other error means the directory could not
// judge (unreachable, TLS, bad service bind). A protocol must still answer
// ErrUnauthorized to the wire, but the operator has to be able to find the
// difference in the log.
type Directory interface {
	VerifyPassword(ctx context.Context, identifier, password string) (*model.User, error)
}

// Resolver turns credentials into principals.
type Resolver struct {
	Store db.Store
	ACL   *acl.Resolver
	// MultiTenant mirrors config.MultiTenant. When true a Principal always
	// carries a Scope.
	MultiTenant bool
	// Confine says how to treat a path-confined credential. The zero value is
	// ConfineRefuse, which is the conservative direction on purpose.
	Confine ConfinePolicy
	// Secrets seals and opens the credentials that must be recoverable rather
	// than hashed — today the S3 access keys, because SigV4 verifies by
	// recomputing an HMAC chain. Nil (or keyless) means no key is configured,
	// and issuing one then FAILS rather than storing plaintext.
	Secrets *secretbox.Box
	// Directory verifies a password that the local users table cannot judge —
	// the LDAP/AD driver, when one is configured. Nil means "local passwords
	// only", which is exactly what every install had before.
	//
	// ⚠ Why the protocols need this at all: a directory account is upserted
	// into users with an EMPTY password_hash, because filex never learns the
	// password. So the bcrypt branch below refuses it forever, and it refuses
	// it identically to a wrong password — an AD user could sign in to the web
	// UI and still be told 401 by WebDAV, SFTP, FTPS and S3 with nothing in the
	// log to say why.
	Directory Directory
	// CacheTTL is how long a successful PASSWORD verification is remembered.
	//
	// ⚠ This number is a security statement: it is how long a revoked password
	// keeps working. It exists because Basic-auth-style protocols present the
	// password on EVERY request and bcrypt costs ~100ms — without a cache a
	// WebDAV PROPFIND storm or an S3 client at a few hundred requests a second
	// would spend all its time hashing. Zero disables the cache.
	CacheTTL time.Duration
	// Guard limits wrong password attempts (internal/loginguard), for every
	// protocol at once because every protocol's password arrives through
	// Password or Any. Nil = no limit, as before it existed.
	Guard *loginguard.Guard
	// EmailToken is the installation's e-mail token (identity.EmailToken; ""
	// = the default): a realm's derived addresses end in it
	// (`alex@acme.local`), and `acme/alex` is looked up by it.
	EmailToken string

	mu    sync.Mutex
	creds map[[32]byte]credEntry
	// live is the registry of open stream-protocol sessions (see live.go).
	// Guarded by the same mutex; the maps are small and never touched on a hot
	// path.
	live     map[uint64]*LiveSession
	nextLive atomic.Uint64
}

type credEntry struct {
	userID int64
	exp    time.Time
	// pinned is the tenant a directory provider's pin homed the sign-in in
	// (auth.LoginRealm.NotePinned), carried so a cached answer is admitted the
	// way the fresh one was.
	pinned int64
	// directory records that the DIRECTORY judged this password, not the local
	// password_hash. The re-checks below differ for the two, and conflating
	// them meant a directory user could never be cached at all: their hash is
	// empty by construction, so the local re-check threw every entry away and
	// each WebDAV PROPFIND became a fresh LDAPS round trip.
	directory bool
	// hash is the account's password_hash when the password was verified. A
	// new password ends the entry, or the old one went on opening WebDAV, SFTP
	// and FTPS for the rest of the TTL.
	hash string
}

// DefaultCacheTTL matches what /dav has used since it shipped.
const DefaultCacheTTL = 5 * time.Minute

// New builds a Resolver with the default cache TTL.
func New(store db.Store, aclResolver *acl.Resolver, multiTenant bool) *Resolver {
	return &Resolver{
		Store:       store,
		ACL:         aclResolver,
		MultiTenant: multiTenant,
		CacheTTL:    DefaultCacheTTL,
	}
}

// Password resolves an identifier (e-mail OR username — identity.Resolve owns
// which) plus an account password.
//
// ⚠ An account with TOTP enabled is REFUSED here, on every protocol. None of
// these protocols has a second-factor channel, so accepting the password would
// make each of them a documented 2FA bypass: whoever knows the password gets in
// without ever meeting the second factor. Such an account must mint an API
// token (or, later, an access key or a registered public key) — credentials
// that are individually revocable, which is the whole point of the app-specific
// password pattern.
func (r *Resolver) Password(ctx context.Context, identifier, password string) (*Principal, error) {
	return r.judge(ctx, func(ctx context.Context) (*Principal, error) {
		return r.passwordOnly(ctx, identifier, password)
	})
}

// judge runs one sign-in and answers ErrUnavailable when the database left
// something it decides by unanswered (unanswered.settle).
func (r *Resolver) judge(ctx context.Context, signIn func(ctx context.Context) (*Principal, error)) (*Principal, error) {
	ctx, note := asking(ctx)
	p, err := signIn(ctx)
	note.settle(&p, &err)
	return p, err
}

func (r *Resolver) passwordOnly(ctx context.Context, identifier, password string) (*Principal, error) {
	return r.signIn(ctx, identifier, password, nil, nil)
}

// signIn judges one password under the attempt limit. token, when the door
// takes one, is what the secret is tried as once it is no password; isToken
// reports whether it is one at all, for a sign-in that would have to wait.
func (r *Resolver) signIn(ctx context.Context, identifier, secret string,
	token func(ctx context.Context, lr *auth.LoginRealm, name string) (*Principal, error), isToken func() bool) (*Principal, error) {
	ctx, name, lr, realmErr := r.realmOf(ctx, identifier)
	try, err := r.gate(ctx, name, lr, isToken)
	if err != nil {
		return nil, err
	}
	defer func() { try.Release() }()
	if realmErr != nil {
		return nil, r.realmRefused(ctx, try, lr, realmErr)
	}
	ident := identity.Normalize(name)
	if r.remembers(ctx, ident, secret) {
		// A mapped drive sends its password with every request, many at a
		// time. The secret is known right, so its place is given back before
		// anything is read from the database: only the look in the memory
		// itself is held to the limit.
		//
		// ⚠ That look has to be. Asked before the gate, "is this the
		// remembered password?" is a comparison nobody counts.
		try.Release()
		if u := r.cached(ctx, ident, secret); u != nil {
			p, err := r.principal(ctx, u, nil)
			if err != nil {
				return nil, ErrUnauthorized
			}
			return p, nil
		}
		// Remembered, and no longer true: an attempt like any other.
		if try, err = r.gate(ctx, name, lr, isToken); err != nil {
			return nil, err
		}
	}
	p, err := r.password(ctx, name, secret)
	if err == nil {
		// The lock is asked again before anybody is let in.
		if v := try.Succeeded(ctx); v.Blocked {
			return nil, refusal(v)
		}
		return p, nil
	}
	var refused *refusedError
	if errors.As(err, &refused) {
		return nil, ErrUnauthorized
	}
	// ⚠ A token is NOT a password attempt: it neither counts when it fails
	// (the secret may simply have been a token that is wrong in some other
	// way — there is no attempt limit on 256-bit values) nor resets the
	// account's counter when it succeeds. A busy token client would otherwise
	// wipe the counter with every request and hand a password guesser an
	// unlimited number of tries.
	if token != nil {
		if tp, terr := token(ctx, lr, name); terr == nil {
			return tp, nil
		}
	}
	return nil, r.failed(ctx, try)
}

// password verifies the password now (a bcrypt compare or a directory answer),
// without the attempt limit and without the credential cache: signIn is where
// both are asked.
func (r *Resolver) password(ctx context.Context, identifier, password string) (*Principal, error) {
	ident := identity.Normalize(identifier)
	if ident == "" || password == "" {
		return nil, ErrUnauthorized
	}

	// The local account, when there is one. A directory user signing in for the
	// very first time over a protocol has no row yet, and that is not a failure
	// — the directory is asked below either way. On a multi-tenant install the
	// lookup stays inside the sign-in's realm (auth.ResolveAccount).
	u, err := auth.ResolveAccount(ctx, r.store(ctx), ident)
	if err != nil {
		u = nil
	}
	if u != nil && u.TOTPEnabled {
		// Refused before any password work, local or remote: see the doc
		// comment. Asking the directory here would also make an account's
		// second factor depend on which protocol it was presented to.
		return nil, ErrUnauthorized
	}
	// A rule requires this account to have 2FA and it has not enrolled: its
	// password is refused here as an enrolled account's is, or the protocols
	// would be the way round the rule (auth.MustEnrol). ⚠ r.Store, not
	// r.store: the rules are cached per store.
	if pending, err := auth.MustEnrol(ctx, r.Store, u); err != nil {
		noteOf(ctx).saw(ctx, err)
		return nil, ErrUnauthorized // or, noted, ErrUnavailable
	} else if pending {
		return nil, ErrUnauthorized
	}
	// Local password first: a bcrypt compare against a row we already hold,
	// with no network in it. Keeping this ahead of the directory is what makes
	// admin@local and every break-glass password answerable while the
	// directory is down.
	if u != nil && u.PasswordHash != "" &&
		bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) == nil {
		r.remember(ctx, ident, password, u, false)
		return r.verified(ctx, u)
	}
	if du := r.viaDirectory(ctx, ident, u, password); du != nil {
		// ⚠ The last word on the tenant boundary, whatever the directory
		// answered: an account of another tenant is not signed in to through
		// this realm (and the attempt counts as a wrong one).
		if !auth.LoginRealmAdmits(ctx, du) {
			slog.Warn("protocolauth: the directory's account is not in the realm the sign-in was for",
				slog.Int64("user_id", du.ID), slog.String("realm", auth.LoginRealmFrom(ctx).CounterRealm()))
			return nil, ErrUnauthorized
		}
		r.remember(ctx, ident, password, du, true)
		return r.verified(ctx, du)
	}
	return nil, ErrUnauthorized
}

// realmOf is where a protocol sign-in stands on a multi-tenant install
// (auth.LoginRealm): the realm typed as `realm/name`, the address the client
// reached (auth.LoginHostFrom — WebDAV's Host, FTPS's SNI), else the platform's
// own tenant. It returns the context carrying it, and the name without its
// realm. A single-tenant install reads nothing: (ctx, identifier, nil, nil).
func (r *Resolver) realmOf(ctx context.Context, identifier string) (context.Context, string, *auth.LoginRealm, error) {
	if !r.MultiTenant || r.Store == nil {
		return ctx, identifier, nil, nil
	}
	typed, name, named := tenant.SplitLogin(identifier)
	lr, err := auth.ResolveLoginRealm(ctx, r.store(ctx), typed, named, auth.LoginHostFrom(ctx), r.EmailToken)
	return auth.WithLoginRealm(ctx, lr), name, lr, err
}

// realmRefused answers a sign-in whose realm could not be settled: a realm
// nobody has, or one that is not the address's tenant, is a wrong attempt like
// any other (counted, one answer — no realm oracle); a store failure is not
// the person's and is not counted.
func (r *Resolver) realmRefused(ctx context.Context, try *loginguard.Try, lr *auth.LoginRealm, err error) error {
	if errors.Is(err, auth.ErrUnknownRealm) || errors.Is(err, auth.ErrRealmConflict) {
		slog.Debug("protocolauth: sign-in refused", slog.String("reason", err.Error()), slog.String("realm", lr.CounterRealm()))
		return r.failed(ctx, try)
	}
	slog.Warn("protocolauth: could not tell which tenant the sign-in is for", slog.Any("err", err))
	return ErrUnauthorized
}

// namesAccount reports whether the name a client typed addresses the account
// a token or a key belongs to. On a multi-tenant install a login name also
// names the address derived for it in the ACCOUNT's own realm (`alex` names
// `alex@acme.local`): such a credential identifies its account by itself, so
// the realm it is read in is the account's.
func (r *Resolver) namesAccount(ctx context.Context, u *model.User, name string) bool {
	if u == nil {
		return false
	}
	realm := ""
	if !r.MultiTenant {
		if identity.Names(u, name) {
			return true
		}
	} else {
		if u.ProviderID != nil {
			if p, err := r.store(ctx).GetProvider(ctx, *u.ProviderID); err == nil {
				realm = p.LoginRealm()
			}
		}
		if identity.NamesIn(u, name, realm, r.EmailToken) {
			return true
		}
	}
	// The name of a person whose account has another address by now.
	return r.namesPerson(ctx, u, identity.DeriveEmail(name, "", realm, r.EmailToken))
}

// namesPerson reports whether the account is bound to the person a provider
// derives this address for.
func (r *Resolver) namesPerson(ctx context.Context, u *model.User, address string) bool {
	rows, err := r.store(ctx).ListUserIdentities(ctx, u.ID)
	if err != nil {
		return false
	}
	for _, i := range rows {
		if address != "" && i.LoginAddress == address {
			return true
		}
	}
	return false
}

// verified finishes a FRESH password verification: the password was right, and
// the account may still be refused (a suspended tenant, maintenance mode). That
// refusal is not a wrong attempt and is not counted as one.
func (r *Resolver) verified(ctx context.Context, u *model.User) (*Principal, error) {
	p, err := r.principal(ctx, u, nil)
	if err != nil {
		return nil, &refusedError{err}
	}
	return p, nil
}

// refusedError marks a refusal that came AFTER the password was verified. It
// reads as ErrUnauthorized to everything, and the attempt limit leaves it
// uncounted.
type refusedError struct{ err error }

func (e *refusedError) Error() string { return e.err.Error() }
func (e *refusedError) Unwrap() error { return ErrUnauthorized }

// viaDirectory asks the configured directory to judge the password, or returns
// nil when there is no directory, it refused, or it could not answer.
func (r *Resolver) viaDirectory(ctx context.Context, ident string, local *model.User, password string) *model.User {
	if r.Directory == nil {
		return nil
	}
	// ⚠ Which identifier goes to the directory. A protocol login may arrive as
	// a filex USERNAME (SFTP and FTPS have no other field), while the directory
	// filter matches an e-mail or a UPN. When the local row already exists —
	// which it does from the moment the account first signs in anywhere — its
	// canonical e-mail is what the directory stored in email_attr, so that is
	// the form to ask with. Without this, "sign in to the web UI, then mount
	// over SFTP with the same name" fails on the second half.
	dirIdent := ident
	if local != nil && local.Email != "" {
		dirIdent = local.Email
	}
	du, err := r.Directory.VerifyPassword(ctx, dirIdent, password)
	if err != nil {
		if !errors.Is(err, auth.ErrUnauthorized) {
			slog.Warn("protocolauth: directory could not judge the credentials",
				slog.String("identifier", dirIdent), slog.Any("err", err))
		}
		return nil
	}
	if du == nil || du.TOTPEnabled {
		return nil
	}
	return du
}

// Token resolves an API token. When identifier is non-empty the token must
// belong to the account it names — the protocols that carry a username field
// (WebDAV Basic, FTP USER, SFTP) should pass it, so a token pasted against the
// wrong account is refused rather than silently acting as its real owner.
//
// On a multi-tenant install a token names its account by itself, so no realm
// is needed — but a realm that IS named (`realm/name`, or the tenant's own
// address) must be the account's, or the token is refused.
func (r *Resolver) Token(ctx context.Context, identifier, token string) (*Principal, error) {
	return r.judge(ctx, func(ctx context.Context) (*Principal, error) {
		return r.tokenOnly(ctx, identifier, token)
	})
}

func (r *Resolver) tokenOnly(ctx context.Context, identifier, token string) (*Principal, error) {
	ctx, name, lr, err := r.realmOf(ctx, identifier)
	if err != nil {
		return nil, ErrUnauthorized
	}
	return r.token(ctx, r.Confine, lr, name, token)
}

// token is Token once the realm is settled. policy is what a token confined
// to a folder gets: the resolver's own (Any, Token) or the protocol's (AnyFor).
func (r *Resolver) token(ctx context.Context, policy ConfinePolicy, lr *auth.LoginRealm, identifier, token string) (*Principal, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrUnauthorized
	}
	tok, err := r.store(ctx).GetAPITokenByHash(ctx, apitoken.HashToken(token))
	if err != nil || tok == nil {
		return nil, ErrUnauthorized
	}
	if tok.ExpiresAt != nil && tok.ExpiresAt.Before(time.Now()) {
		return nil, ErrUnauthorized
	}

	root, confined := tokenRoot(tok)
	if confined && policy == ConfineRefuse {
		return nil, ErrUnauthorized
	}

	u, err := r.store(ctx).GetUser(ctx, tok.UserID)
	if err != nil || u == nil {
		return nil, ErrUnauthorized
	}
	if !lr.AdmitsCredential(u) {
		return nil, ErrUnauthorized
	}
	if identifier != "" && !r.namesAccount(ctx, u, identifier) {
		return nil, ErrUnauthorized
	}
	_ = r.Store.TouchAPIToken(ctx, tok.ID)

	p, err := r.principal(ctx, u, tok)
	if err != nil {
		return nil, err
	}
	if confined {
		p.Confine = &root
	}
	return p, nil
}

// PublicKey resolves a registered SSH public key by fingerprint.
//
// ⚠ It does NOT prove possession — x/crypto/ssh has already verified the
// signature by the time this is called. What it decides is which account the
// key belongs to, and whether that account may log in at all.
//
// ⚠ Unlike Password, an account with TOTP enabled is ACCEPTED here, and that is
// deliberate: a registered key is a second, individually revocable credential —
// exactly the app-specific-password pattern TOTP accounts are pointed at. The
// key can be switched off from the account's own settings without touching the
// password.
//
// ⚠ No realm is needed on a multi-tenant install (the owner's decision): the
// key belongs to one account, and the tenant is that account's. A realm the
// client DID write (`acme/alex`) must be the account's all the same — the key
// of beta's alex is refused as `acme/alex`.
func (r *Resolver) PublicKey(ctx context.Context, identifier, fingerprint string) (*Principal, error) {
	return r.judge(ctx, func(ctx context.Context) (*Principal, error) {
		return r.publicKey(ctx, identifier, fingerprint)
	})
}

func (r *Resolver) publicKey(ctx context.Context, identifier, fingerprint string) (*Principal, error) {
	ctx, identifier, lr, err := r.realmOf(ctx, identifier)
	if err != nil {
		return nil, ErrUnauthorized
	}
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return nil, ErrUnauthorized
	}
	k, err := r.store(ctx).GetSSHPublicKey(ctx, fingerprint)
	if err != nil || k == nil || !k.Usable() {
		return nil, ErrUnauthorized
	}
	u, err := r.store(ctx).GetUser(ctx, k.UserID)
	if err != nil || u == nil {
		return nil, ErrUnauthorized
	}
	// ⚠ The key must belong to the account the client NAMED. Without this a
	// key registered by one user logs in as whoever the client typed, which is
	// impersonation with a valid signature.
	if !lr.AdmitsCredential(u) {
		return nil, ErrUnauthorized
	}
	if identifier != "" && !r.namesAccount(ctx, u, identifier) {
		return nil, ErrUnauthorized
	}
	p, err := r.principal(ctx, u, nil)
	if err != nil {
		return nil, err
	}
	p.SSHKey = k
	_ = r.Store.TouchSSHPublicKey(ctx, k.ID)
	return p, nil
}

// Any is the order the password-carrying protocols use: try the secret as an
// account password, then as an API token. It exists so every such protocol
// makes the same choice — the alternative is each one inventing its own order,
// and the order is observable (it decides which credential wins when a token
// happens to equal a password).
//
// ⚠ It is also where the sign-in attempt limit is applied for WebDAV, FTPS and
// SFTP (see Guard): asked before any credential is judged, counted only when
// the secret was neither a password nor a token.
func (r *Resolver) Any(ctx context.Context, identifier, secret string) (*Principal, error) {
	return r.AnyFor(ctx, r.Confine, identifier, secret)
}

// AnyFor is Any for a protocol that says itself what a token confined to a
// folder gets (see ConfinePolicy): ConfineHonor lets such a token in with its
// Root on the Principal, ConfineRefuse refuses it as any wrong secret. Only a
// protocol that holds the Principal to its Root on every path asks for
// ConfineHonor - one that takes its grant sets from Principal.ACL does.
func (r *Resolver) AnyFor(ctx context.Context, policy ConfinePolicy, identifier, secret string) (*Principal, error) {
	return r.judge(ctx, func(ctx context.Context) (*Principal, error) {
		return r.anyFor(ctx, policy, identifier, secret)
	})
}

func (r *Resolver) anyFor(ctx context.Context, policy ConfinePolicy, identifier, secret string) (*Principal, error) {
	return r.signIn(ctx, identifier, secret,
		func(ctx context.Context, lr *auth.LoginRealm, name string) (*Principal, error) {
			return r.token(ctx, policy, lr, name, secret)
		},
		// A token client opens many connections and is never counted, so it
		// does not wait behind the passwords being compared either. ⚠ Only
		// that the secret IS a live token, never that it is the password.
		func() bool {
			tok, err := r.Store.GetAPITokenByHash(ctx, apitoken.HashToken(secret))
			return err == nil && tok != nil && (tok.ExpiresAt == nil || tok.ExpiresAt.After(time.Now()))
		})
}

// principal applies the policy checks every credential type shares and
// assembles the caller.
func (r *Resolver) principal(ctx context.Context, u *model.User, tok *model.APIToken) (*Principal, error) {
	// A filex-watch key opens its own door and no protocol (model.APIToken.
	// DoorOnly), however it was reached: as a password, or as the parent of
	// an S3 key or an NFS export.
	if tok.DoorOnly() {
		return nil, ErrUnauthorized
	}
	if !auth.LoginAllowed(ctx, r.store(ctx), r.MultiTenant, u) {
		return nil, ErrUnauthorized
	}
	p := &Principal{User: u, Token: tok, passwordHash: u.PasswordHash, acl: r.ACL, aclTTL: r.CacheTTL}
	if r.MultiTenant {
		// Never nil in multi-tenant mode: ScopeForUser answers tenant.DenyAll
		// when the account has no resolvable provider, so an unresolvable
		// caller sees nothing instead of everything.
		p.Scope = auth.ScopeForUser(ctx, r.store(ctx), u)
	}
	return p, nil
}

// tokenRoot extracts a `root:<adapter>://<rel>` confinement scope from a token.
func tokenRoot(tok *model.APIToken) (confine.Root, bool) {
	if tok == nil {
		return confine.Root{}, false
	}
	for _, s := range strings.Split(tok.Scopes, ",") {
		s = strings.TrimSpace(s)
		if !strings.HasPrefix(s, apitoken.ScopeRootPrefix) {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(s, apitoken.ScopeRootPrefix))
		if root, ok := confine.ParseRoot(raw); ok {
			return root, true
		}
	}
	return confine.Root{}, false
}

// ───────────────────────────── credential cache ─────────────────────────────

// cacheKey is the credential cache's key. On a multi-tenant install the
// sign-in's tenant is part of it: `alex` + a password in realm acme and the same
// pair in realm beta (or at the platform's address) are two different sign-ins
// that may name two different people.
func (r *Resolver) cacheKey(ctx context.Context, ident, password string) [32]byte {
	scope := ""
	if lr := auth.LoginRealmFrom(ctx); lr != nil {
		var id int64
		if lr.Tenant != nil {
			id = lr.Tenant.ID
		}
		scope = strconv.FormatInt(id, 10) + "/" + strconv.FormatBool(lr.Named)
	}
	return sha256.Sum256([]byte(scope + "\x00" + ident + "\x00" + password))
}

// remembers reports whether the cache holds this very name and password, from
// memory alone. cached decides whether that still opens the account.
func (r *Resolver) remembers(ctx context.Context, ident, password string) bool {
	if r.CacheTTL <= 0 || ident == "" || password == "" {
		return false
	}
	key := r.cacheKey(ctx, ident, password)
	r.mu.Lock()
	defer r.mu.Unlock()
	ent, ok := r.creds[key]
	return ok && ent.exp.After(time.Now())
}

// cached returns the account a previous successful verification recorded, or
// nil. It re-reads the account rather than trusting the cached copy, and
// re-checks what must still hold: that TOTP has not been switched on since,
// and — for a locally verified password — that the identifier still names this
// account and the account still HAS a password.
//
// ⚠ A directory-verified entry skips those last two on purpose, and neither is
// a weakening. The account's password does not live in filex at all, so an
// empty password_hash is its normal state rather than a revocation; and the
// identifier was judged by the directory's own filter, which is free to accept
// a UPN that filex's local naming knows nothing about. What still bounds the
// entry is CacheTTL — the same statement the local path makes: that is how long
// a password revoked at the directory keeps working over the protocols.
func (r *Resolver) cached(ctx context.Context, ident, password string) *model.User {
	if r.CacheTTL <= 0 {
		return nil
	}
	key := r.cacheKey(ctx, ident, password)
	r.mu.Lock()
	ent, ok := r.creds[key]
	r.mu.Unlock()
	if !ok || !ent.exp.After(time.Now()) {
		return nil
	}
	u, err := r.store(ctx).GetUser(ctx, ent.userID)
	if err != nil || u == nil {
		return nil
	}
	if u.TOTPEnabled || u.PasswordHash != ent.hash {
		return nil
	}
	lr := auth.LoginRealmFrom(ctx)
	if !ent.directory && (!identity.NamesIn(u, ident, lr.DeriveRealm(), r.EmailToken) || u.PasswordHash == "") {
		return nil
	}
	// The tenant boundary is re-asked, not remembered: the account may have
	// been moved to another tenant since.
	lr.NotePinned(ent.pinned)
	if !auth.LoginRealmAdmits(ctx, u) {
		return nil
	}
	return u
}

// remember records a successful password verification. Only POSITIVE results
// are cached: caching a failure would let a caller keep a lockout or a
// rate-limit decision alive past the point where the real check would pass.
func (r *Resolver) remember(ctx context.Context, ident, password string, u *model.User, directory bool) {
	if r.CacheTTL <= 0 {
		return
	}
	key := r.cacheKey(ctx, ident, password)
	var pinned int64
	if lr := auth.LoginRealmFrom(ctx); lr != nil {
		pinned = lr.PinnedTenant()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.creds == nil {
		r.creds = map[[32]byte]credEntry{}
	}
	if len(r.creds) > 4096 { // crude bound; entries also expire via TTL
		r.creds = map[[32]byte]credEntry{}
	}
	r.creds[key] = credEntry{userID: u.ID, hash: u.PasswordHash, exp: time.Now().Add(r.CacheTTL), directory: directory, pinned: pinned}
}

// Forget drops every cached password result. Called when a credential is
// revoked so the TTL is an upper bound, not the only bound.
func (r *Resolver) Forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creds = nil
}

// Allows reports whether the account holds per-user permission q (package
// perm). A resolver without a store (tests) answers yes; a resolution error
// answers no.
func (p *Principal) Allows(ctx context.Context, q perm.Perm) bool {
	if p == nil || p.acl == nil {
		return false
	}
	res, err := p.acl.Perms(ctx, p.User)
	if err != nil {
		return false
	}
	return res == nil || res.Can(q)
}

// Admit is the last step of every protocol login: the account must hold the
// protocol's access permission (access.webdav, access.sftp, …). Refused, it
// answers ErrUnauthorized like any other failed login — the wire must not
// learn that the password was right — and says why in the log.
//
// ⚠ Checked when a connection authenticates, so taking the permission away
// ends access at the next login (the "on reconnect" rule), not mid-session.
// File actions inside an open session are different: they are judged against
// the Principal's ACL set, which reloads every aclTTL — the same answer the
// grants have always had.
func (r *Resolver) Admit(ctx context.Context, p *Principal, access perm.Perm, protocol string) (*Principal, error) {
	if p == nil {
		return nil, ErrUnauthorized
	}
	if _, err := p.acl.Perms(ctx, p.User); err != nil && ctx.Err() == nil {
		// Not a permission the account lacks: one nobody could look up.
		slog.Warn("protocolauth: the account's permissions could not be read", slog.String("protocol", protocol), slog.Any("err", err))
		return nil, ErrUnavailable
	}
	if !p.Allows(ctx, access) {
		slog.Info("protocol login refused: account lacks the protocol permission",
			slog.String("protocol", protocol), slog.Int64("user_id", p.User.ID), slog.String("permission", string(access)))
		return nil, ErrUnauthorized
	}
	return p, nil
}
