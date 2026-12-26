package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync/atomic"

	"github.com/brf-tech/filex/backend/internal/model"
)

// ── An account found by its e-mail address (docs/SSO.md) ────────────────────
//
// A sign-in through an identity provider, a directory, the operating system or
// a header proxy names a person by an address. An account bound to that
// person's identity (issuer + sub, a directory id) is found by the bind; any
// other one is found by the address, and from then on it is that person's:
// their groups are recorded on it, their role is given to it. Its password,
// sessions, keys and devices stay what they were.
//
// So the address must have been put there by somebody who may say whose it
// is: an administrator, the identity provider, the directory, or the mailbox
// (a confirmed sign-up). People may also change their own address, and nobody
// checks what they write; such an account carries
// model.User.EmailUnconfirmed, and is never handed to an outside identity by
// that address, whatever the identity provider says about ITS side of it.
//
// ⚠⚠ Every provider that looks an account up by address asks AccountByAddress
// before it signs in to it or writes to it - no provider decides by itself.
// TestEveryAddressLookupAsksTheRule reads the drivers' source for it.

// ReasonAddressUnconfirmed: the account with this address got it from the
// person using it, and nobody confirmed whose it is.
const ReasonAddressUnconfirmed = "address_unconfirmed"

// ErrAddressUnconfirmed: an account cannot be made an administrator on the
// strength of an address nobody confirmed (CheckAdminCandidate).
var ErrAddressUnconfirmed = errors.New("auth: the account's address was written by the person using it and nobody confirmed it")

// AddressMatch is one sign-in that found an account by its address.
type AddressMatch struct {
	// Driver names the provider, for the log and the audit row.
	Driver string
	// Identifier is what the person typed or the provider named them by.
	Identifier string
	// Quiet leaves out the log line and the audit row: for directory sync,
	// which reports the person in its own answer, and for a provider that asks
	// on every request and has already said it.
	Quiet bool
}

// AccountByAddress decides whether an account that was found by its e-mail
// address - and is bound to no outside identity yet - may be signed in to by
// the person the provider named. nil: it may. Otherwise a *FirstLoginRefusal
// (ReasonAddressUnconfirmed), logged and in the audit trail, which the caller
// hands on the way it hands on any refusal of the first-login rule
// (RefusedAfterPassword, RefusalToTell, SSOReason).
//
// Ask it AFTER the tenant boundary: an account of another tenant is refused
// without a reason, and this one names a reason.
func AccountByAddress(ctx context.Context, store any, u *model.User, m AddressMatch) error {
	if u == nil {
		return nil
	}
	if !u.EmailUnconfirmed {
		waiting, err := AddressesUnsettled(ctx, store)
		if err != nil {
			return fmt.Errorf("%s: read whether the accounts' addresses were looked over: %w", m.Driver, err)
		}
		if waiting {
			return refuseAccount(ctx, store, u, m, ReasonAddressUnconfirmed,
				"the upgrade has not looked over the accounts' addresses yet (the log says why); until it has, no account is given out by its address alone")
		}
		return nil
	}
	if !m.Quiet {
		tellAddressOwner(ctx, u)
	}
	return refuseAccount(ctx, store, u, m, ReasonAddressUnconfirmed,
		"the account with this address got it from the person using it and nobody confirmed it; its person confirms it from the account, or an administrator on the account's page")
}

// AddressUpgradeSetting is the setting migration 00163 writes, "pending", on a
// database that already had accounts, and authsetup.UpgradeEmailConfirmed
// turns to "done" once it has marked the addresses nobody vouched for.
const AddressUpgradeSetting = "auth.email_confirmed.upgrade"

// AddressesUnsettled reports whether that look is still to come. Which
// addresses are the word of the people using them is not known until then, so
// an account is found by its identity, and not by its address. It is kept in
// the database, not in the process: every server on it answers the same.
func AddressesUnsettled(ctx context.Context, store any) (bool, error) {
	s, ok := store.(interface {
		GetSetting(ctx context.Context, key string) (string, error)
	})
	if !ok {
		return false, nil
	}
	v, err := s.GetSetting(ctx, AddressUpgradeSetting)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return v == "pending", err
}

// refuseAccount logs and audits the refusal of an account found by address.
func refuseAccount(ctx context.Context, store any, u *model.User, m AddressMatch, reason, why string) error {
	refusal := &FirstLoginRefusal{Reason: reason}
	if m.Quiet {
		return refusal
	}
	host := LoginHostFrom(ctx)
	slog.Warn(m.Driver+": sign-in refused: "+why,
		slog.Int64("user_id", u.ID), slog.String("identifier", m.Identifier), slog.String("host", host))
	AddAuditDetail(ctx, "first_login_refused", reason)
	if w, ok := store.(auditWriter); ok {
		meta := map[string]any{"provider": m.Driver, "reason": reason, "identifier": m.Identifier, "email": u.Email}
		if host != "" {
			meta["host"] = host
		}
		// The account's own tenant on the row: its administrator is the one
		// who can settle it.
		if err := w.InsertAuditEntry(ctx, &model.AuditEntry{
			Action: AuditFirstLoginRefused, TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10),
			TenantID: u.ProviderID, Metadata: meta,
		}); err != nil {
			slog.Warn(m.Driver+": could not write the audit row of a refused first sign-in", slog.String("err", err.Error()))
		}
	}
	return refusal
}

// AddressOwnerNotice is told about a sign-in refused because nobody confirmed
// the account's address, so the server can mail that address the link that
// confirms it (handlers.EmailChanges). It must not hold the sign-in up.
type AddressOwnerNotice func(ctx context.Context, u *model.User)

var addressOwnerNotice atomic.Pointer[AddressOwnerNotice]

// SetAddressOwnerNotice installs the notice; nil removes it.
func SetAddressOwnerNotice(n AddressOwnerNotice) {
	if n == nil {
		addressOwnerNotice.Store(nil)
		return
	}
	addressOwnerNotice.Store(&n)
}

func tellAddressOwner(ctx context.Context, u *model.User) {
	if n := addressOwnerNotice.Load(); n != nil {
		(*n)(ctx, u)
	}
}
