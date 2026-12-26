package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
)

// ── The permanent identity a person is recognised by (docs/SSO.md) ──────────
//
// An address finds an account ONCE: at the person's first sign-in through a
// provider. That sign-in binds the account to the identity the provider knows
// the person by, and every later one finds it by the identity - so a person
// who changes their address keeps their account, and somebody who comes to
// have their old address does not get it.
//
//	oidc          issuer + sub              (on the account, migration 00079)
//	ldap          entryUUID / objectGUID    (on the account, migration 00085);
//	              a directory that sends neither: the address it has for the
//	              person (AddressSubject)
//	windows       the account's SID
//	pam           the uid with the login name (a uid is given out again when an
//	              account is deleted; the pair is not)
//	proxy-header  the identity header, else the user header
//
// The last four are rows of user_identities (migration 00164). An account has
// one identity of a provider; one that is bound to another identity of it is
// not opened by its address (SSOReasonIdentityMismatch), and an administrator can
// remove the bind (sso_unlink).

// identityStore is the slice of db.Store the binds need.
type identityStore interface {
	GetUser(ctx context.Context, id int64) (*model.User, error)
	GetUserIdentity(ctx context.Context, provider string, tenantID int64, subject string) (*model.UserIdentity, error)
	ListUserIdentities(ctx context.Context, userID int64) ([]*model.UserIdentity, error)
	BindUserIdentity(ctx context.Context, i model.UserIdentity) (bool, error)
	RebindUserIdentity(ctx context.Context, i model.UserIdentity, from string) (bool, error)
}

// SignInIdentity is who a provider says is signing in.
type SignInIdentity struct {
	// Provider names the sign-in provider (model.UserIdentity.Provider).
	Provider string
	// Tenant is the tenant the sign-in is for: 0 the platform's own.
	Tenant int64
	// Subject is the permanent identity. "": the provider has none for this
	// person, and the account is found by its address every time.
	Subject string
	// Earlier is what the same person was bound by before the provider
	// learned Subject (an identity header configured later): an account still
	// bound to it is this person's, and moves to Subject.
	Earlier string
	// Address is the address the provider derives for the person.
	Address string
}

// maxSubject keeps a subject inside the narrowest column (MySQL's 255).
const maxSubject = 200

func boundedSubject(s string) string {
	if len(s) <= maxSubject {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// AddressSubject is the identity of a person whose provider has nothing more
// permanent than the address it knows them by. It is still worth keeping: the
// person may change the address of their account here and stays its person,
// and an account somebody else holds under that address is not theirs.
func AddressSubject(address string) string {
	return "address:" + strings.ToLower(strings.TrimSpace(address))
}

// AccountByIdentity is the account bound to the identity, or (nil, nil). A
// changed login address is written down in passing.
//
// It is the only place a bind is rewritten, and only from what it just read:
// a first sign-in (ClaimByAddress, BindNew) adds a bind and replaces none.
//
// ⚠ Ask the tenant boundary of the account it returns, as of any other.
func AccountByIdentity(ctx context.Context, store identityStore, id SignInIdentity) (*model.User, error) {
	for _, subject := range []string{id.Subject, id.Earlier} {
		if subject == "" {
			continue
		}
		row, err := store.GetUserIdentity(ctx, id.Provider, id.Tenant, boundedSubject(subject))
		if err != nil {
			return nil, fmt.Errorf("%s: look the account up by its identity: %w", id.Provider, err)
		}
		if row == nil {
			continue
		}
		u, err := store.GetUser(ctx, row.UserID)
		if err != nil || u == nil {
			return nil, fmt.Errorf("%s: read the account of an identity: %w", id.Provider, errors.Join(err, errNoUser(u)))
		}
		if id.Subject != "" && (subject != id.Subject || row.LoginAddress != id.Address) {
			moved, err := store.RebindUserIdentity(ctx, id.row(u.ID), row.Subject)
			switch {
			case subject == id.Subject:
				// Only the address the provider derives: it can wait.
				if err != nil {
					slog.Warn(id.Provider+": could not update an account's identity", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
				}
			case err != nil:
				return nil, fmt.Errorf("%s: move account %d to its person's identity: %w", id.Provider, u.ID, err)
			case !moved:
				// Somebody else with the earlier identity took it a moment ago.
				continue
			}
		}
		return u, nil
	}
	return nil, nil
}

func errNoUser(u *model.User) error {
	if u == nil {
		return errors.New("no such account")
	}
	return nil
}

// ClaimByAddress decides whether an account that was found by its ADDRESS is
// the person's, and binds it to their identity when it is, so the address is
// not asked again:
//
//   - bound to another identity of this provider: refused
//     (SSOReasonIdentityMismatch);
//   - an address nobody confirmed: refused (AccountByAddress).
//
// Both are *FirstLoginRefusal, handed on like any refusal of the first-login
// rule. Any other error is the store's: the sign-in could not be decided.
//
// ⚠⚠ Every provider that looks an account up by address asks this, or
// AccountByAddress when it keeps the bind itself (oidc, a directory's id),
// AFTER the tenant boundary. TestEveryAddressLookupAsksTheRule reads their
// source for it.
func ClaimByAddress(ctx context.Context, store identityStore, u *model.User, id SignInIdentity, m AddressMatch) error {
	bound, err := boundTo(ctx, store, u, id.Provider)
	if err != nil {
		return err
	}
	if bound != nil {
		if id.Subject != "" && (bound.Subject == boundedSubject(id.Subject) || (id.Earlier != "" && bound.Subject == boundedSubject(id.Earlier))) {
			return nil // this person, bound in another realm of the provider
		}
		return RefuseOtherIdentity(ctx, store, u, m)
	}
	if err := AccountByAddress(ctx, store, u, m); err != nil {
		return err
	}
	if id.Subject == "" {
		return nil
	}
	bind, err := store.BindUserIdentity(ctx, id.row(u.ID))
	if err != nil {
		return fmt.Errorf("%s: bind account %d to its person: %w", id.Provider, u.ID, err)
	}
	if !bind {
		// Two people at once with one address: the other one was first.
		return RefuseOtherIdentity(ctx, store, u, m)
	}
	return nil
}

// RefuseOtherIdentity records and returns the refusal of an account bound to
// another person of the same provider.
func RefuseOtherIdentity(ctx context.Context, store any, u *model.User, m AddressMatch) error {
	return refuseAccount(ctx, store, u, m, SSOReasonIdentityMismatch,
		"the account with this address is bound to another person of this provider; an administrator can remove the bind on the account's page")
}

// BindNew binds an account a first sign-in opened (or took over) to its
// person. A failure is loud and not fatal: the next sign-in finds the account
// by its address, which the provider wrote, and binds it then.
func BindNew(ctx context.Context, store identityStore, u *model.User, id SignInIdentity) {
	if u == nil || id.Subject == "" {
		return
	}
	bind, err := store.BindUserIdentity(ctx, id.row(u.ID))
	if err != nil || !bind {
		slog.Warn(id.Provider+": could not bind a new account to its person", slog.Int64("user_id", u.ID), slog.Any("err", err))
	}
}

// row is the bind of an account to this identity.
func (id SignInIdentity) row(userID int64) model.UserIdentity {
	return model.UserIdentity{
		UserID: userID, Provider: id.Provider, TenantID: id.Tenant,
		Subject: boundedSubject(id.Subject), LoginAddress: id.Address,
	}
}

func boundTo(ctx context.Context, store identityStore, u *model.User, provider string) (*model.UserIdentity, error) {
	rows, err := store.ListUserIdentities(ctx, u.ID)
	if err != nil {
		return nil, fmt.Errorf("%s: read the identities of account %d: %w", provider, u.ID, err)
	}
	for _, r := range rows {
		if r.Provider == provider {
			return r, nil
		}
	}
	return nil, nil
}

// personStore is what SignInPerson works on.
type personStore interface {
	identityStore
	ProvisionStore
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
}

// PersonSignIn is a sign-in an operating-system provider has accepted: the
// password was right and the account may sign in.
type PersonSignIn struct {
	SignInIdentity
	// Driver names the provider, for the log and the audit row.
	Driver string
	// Identifier is what the person typed.
	Identifier string
	Groups     []string
	Policy     FirstLoginPolicy
	Homing     TenantHoming
	// Home and ViaPin are TenantHoming.DirectoryRealm's answer.
	Home   *model.Provider
	ViaPin bool
}

// SignInPerson finds, or opens, the account of a person an operating system
// signed in (windows, pam): by their identity, else by the address the
// provider derives (ClaimByAddress), else a new one under the first-login
// rule. created reports a new account.
//
// The refusals are *FirstLoginRefusal, or ErrUnauthorized for an account of
// another tenant, which has no reason to tell.
func SignInPerson(ctx context.Context, store personStore, p PersonSignIn) (u *model.User, created bool, err error) {
	byIdentity := true
	if u, err = AccountByIdentity(ctx, store, p.SignInIdentity); err != nil {
		return nil, false, err
	}
	if u == nil {
		byIdentity = false
		u, err = store.GetUserByEmail(ctx, p.Address)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, false, fmt.Errorf("%s: look the account up: %w", p.Driver, err)
		}
	}
	if u != nil {
		// ⚠ An address can be the same in every realm (a domain account's, one
		// with a mail domain), so it can be another tenant's account: never
		// signed in to - or written to - through this realm.
		NoteHome(ctx, p.Home, p.ViaPin)
		if !LoginRealmAdmits(ctx, u) {
			slog.Warn(p.Driver+": the account is in another tenant than the sign-in's realm; refused", slog.Int64("user_id", u.ID))
			return nil, false, ErrUnauthorized
		}
		if !byIdentity {
			if err := ClaimByAddress(ctx, store, u, p.SignInIdentity, AddressMatch{Driver: p.Driver, Identifier: p.Identifier}); err != nil {
				return nil, false, err
			}
		}
		return u, false, nil
	}
	u, err = ProvisionFirstLogin(ctx, store, FirstLogin{
		Driver: p.Driver, Identifier: p.Identifier, Email: p.Address, Role: model.RoleUser,
		Groups: p.Groups, Policy: p.Policy, Homing: p.Homing,
	})
	if err != nil {
		return nil, false, err
	}
	BindNew(ctx, store, u, p.SignInIdentity)
	slog.Info(p.Driver+": provisioned an account", slog.String("email", p.Address))
	NoteHome(ctx, p.Home, p.ViaPin)
	return u, true, nil
}

// ProviderLogin is what to ask a password provider about a person who typed,
// or was named by, the address of their account: the address the provider
// knows them by, when the account is bound to one of its people and has a
// different address by now. Anything else comes back as it is.
func ProviderLogin(ctx context.Context, store interface {
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
	ListUserIdentities(ctx context.Context, userID int64) ([]*model.UserIdentity, error)
}, provider, identifier string) string {
	address := strings.ToLower(strings.TrimSpace(identifier))
	if !strings.Contains(address, "@") {
		return identifier
	}
	u, err := store.GetUserByEmail(ctx, address)
	if err != nil || u == nil {
		return identifier
	}
	rows, err := store.ListUserIdentities(ctx, u.ID)
	if err != nil {
		return identifier
	}
	for _, r := range rows {
		if r.Provider == provider && r.LoginAddress != "" && r.LoginAddress != address {
			return r.LoginAddress
		}
	}
	return identifier
}

// IdentityTenant is SignInIdentity.Tenant for the tenant a directory-style
// sign-in is homed in (TenantHoming.DirectoryRealm): nil and the platform's
// own are 0.
func IdentityTenant(home *model.Provider) int64 {
	if home == nil || home.IsSupertenant {
		return 0
	}
	return home.ID
}

// ErrOtherIdentity: the account at the address is bound to another person of
// the provider (AccountOfLogin).
var ErrOtherIdentity = errors.New("auth: the account with this address belongs to another person of the provider")

// loginStore is what finding the account of a sign-in reads.
type loginStore interface {
	identityStore
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
}

// AccountOfLogin is the account of a person a provider has just signed in (a
// setup test's account), read without changing anything: the one bound to
// them in this tenant, whatever its address is now, else the one at the
// address, unless that one is bound to another person of the provider
// (ErrOtherIdentity). (nil, nil) without one.
func AccountOfLogin(ctx context.Context, store loginStore, id SignInIdentity) (*model.User, error) {
	if id.Subject != "" {
		row, err := store.GetUserIdentity(ctx, id.Provider, id.Tenant, boundedSubject(id.Subject))
		if err != nil {
			return nil, err
		}
		if row != nil {
			return store.GetUser(ctx, row.UserID)
		}
	}
	u, err := store.GetUserByEmail(ctx, id.Address)
	if err != nil || u == nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return nil, err
	}
	bound, err := boundTo(ctx, store, u, id.Provider)
	if err != nil {
		return nil, err
	}
	if bound != nil && (id.Subject == "" || bound.Subject != boundedSubject(id.Subject)) {
		return nil, ErrOtherIdentity
	}
	return u, nil
}
