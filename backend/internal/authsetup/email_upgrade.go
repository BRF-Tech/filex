package authsetup

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// ── Addresses written before anybody kept whose word they were ──────────────
//
// An account is given to the person an identity provider or a directory names
// by address only when somebody vouched for the address
// (auth.AccountByAddress). A database from before that rule does not say who
// wrote an address, so the first start looks for it once, in the audit log,
// and marks (model.User.EmailUnconfirmed) the accounts whose address was, or
// may have been, written by the person using them:
//
//   - PROVEN: the address differs from the one the account was made with (an
//     administrator's `user.create` row names it), or the account signed up
//     and never opened the mailed link;
//   - POSSIBLE: the person has saved their own page at least once - which is
//     where an address is changed, and the row does not say what was - nothing
//     in the log says the address is the one they had before that, and the
//     account can be used without the outside identity a first sign-in would
//     give it to: it has a password of its own, or is bound to an SSO identity
//     already. The bound person keeps signing in by the bind; somebody a
//     second provider names by that address does not get the account.
//
// NOT MARKED but named, by id, in the audit row and the log: an account that
// saved its page and has neither a password nor a bind. Before 0.75 only an
// outside provider could sign in to it, and marking it would lock its own
// person out; so an administrator is told to look at its address.
//
// Everybody else keeps a vouched address, and signs in as before: an account
// whose person never saved their page, one whose address is still the one it
// was made with or had before the first save, an administrator's, and a
// directory's own (it writes the address).
//
// A marked account works as ever. What stops is only its FIRST sign-in through
// an outside provider, which says so (address_unconfirmed) and waits for an
// administrator to confirm the address. ⚠ Windows, PAM, the header proxy and a
// directory without permanent ids kept no bind before 0.75: for them the
// first sign-in after the upgrade is that first one, of everybody.

// AuditEmailUpgrade is the audit row that says which accounts the upgrade
// marked, and which it only names.
const AuditEmailUpgrade = "auth.addresses_to_confirm"

// UpgradeEmailConfirmed runs once, at the first start on a database that had
// accounts before migration 00163: the marks and "done" are written together
// or not at all. Until it is done no account is given out by its address
// alone (auth.AddressesUnsettled), so an error here holds first sign-ins up
// and nothing else. A later try leaves an address alone that an administrator
// or a mailbox vouched for meanwhile.
func UpgradeEmailConfirmed(ctx context.Context, store db.Store, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	waiting, err := auth.AddressesUnsettled(ctx, store)
	if err != nil {
		return fmt.Errorf("read %s: %w", auth.AddressUpgradeSetting, err)
	}
	if !waiting {
		return nil
	}
	origins, err := readAddressOrigins(ctx, store)
	if err != nil {
		return err
	}
	users, err := store.ListUsers(ctx)
	if err != nil {
		return err
	}
	marked, named := []int64{}, []int64{}
	for _, u := range users {
		if u.EmailUnconfirmed {
			continue
		}
		switch origins.judge(u) {
		case addressSuspect:
			marked = append(marked, u.ID)
		case addressToLookAt:
			named = append(named, u.ID)
		}
	}
	if err := store.WithTx(ctx, func(ctx context.Context) error {
		for _, id := range marked {
			if err := store.SetUserEmailUnconfirmed(ctx, id); err != nil {
				return fmt.Errorf("mark account %d: %w", id, err)
			}
		}
		return store.UpsertSetting(ctx, auth.AddressUpgradeSetting, "done")
	}); err != nil {
		return err
	}
	if len(marked) > 0 {
		log.Warn("auth: some accounts' e-mail addresses may have been written by the people using them; their first sign-in through an identity provider or a directory waits until an administrator confirms the address (Admin → Users)",
			slog.Int("accounts", len(marked)))
	}
	if len(named) > 0 {
		log.Warn("auth: some accounts have no password and no bind, and their people have saved their profile before: check that each address is that person's (Admin → Users); all ids are in the audit log ("+AuditEmailUpgrade+")",
			slog.Int("accounts", len(named)), slog.Any("user_ids", named[:min(len(named), 100)]))
	}
	if len(marked)+len(named) > 0 {
		if err := store.InsertAuditEntry(ctx, &model.AuditEntry{
			Action: AuditEmailUpgrade, TargetType: "user",
			Metadata: map[string]any{"count": len(marked), "user_ids": marked, "check_user_ids": named},
		}); err != nil {
			log.Warn("auth: could not write the audit row of the addresses to confirm", slog.String("detail", err.Error()))
		}
	}
	return nil
}

// RetryEmailConfirmed tries UpgradeEmailConfirmed again until it is done or
// ctx ends: after wait, then after twice as long each time, at most
// emailUpgradeMaxWait.
func RetryEmailConfirmed(ctx context.Context, store db.Store, log *slog.Logger, wait time.Duration) {
	if log == nil {
		log = slog.Default()
	}
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		err := UpgradeEmailConfirmed(ctx, store, log)
		if err == nil {
			log.Info("auth: the accounts' addresses are looked over; first sign-ins by address work again")
			return
		}
		wait = min(2*wait, emailUpgradeMaxWait)
		log.Error("auth: "+EmailUpgradeFailed, slog.Any("err", err), slog.Duration("next_try", wait))
	}
}

const (
	emailUpgradeMaxWait = 30 * time.Minute
	// EmailUpgradeFailed is what the log says while the look is still to come.
	EmailUpgradeFailed = "the accounts whose address nobody confirmed could not be looked for; until that works, nobody is signed in to an account for the first time by its address"
)

// addressOrigins is what the audit log says about the accounts' addresses.
type addressOrigins struct {
	// madeWith is the address an administrator made the account with.
	madeWith map[int64]string
	// signedUp is the address a sign-up picked, and confirmed the one its
	// mailed link confirmed.
	signedUp, confirmed map[int64]string
	// vouched is the address an administrator or the mailbox vouched for
	// since 0.75: only a later try finds one.
	vouched map[int64]string
	// ownPage is the audit row of the first time the person saved their page.
	ownPage map[int64]int64
	// named is every address a row about the account names, with the row.
	named map[int64][]namedAddress
}

type namedAddress struct {
	row     int64
	address string
}

func readAddressOrigins(ctx context.Context, store db.Store) (out addressOrigins, err error) {
	if out.ownPage, err = store.FirstAuditRows(ctx, "profile.update"); err != nil {
		return out, err
	}
	out.named = map[int64][]namedAddress{}
	for _, read := range []struct {
		into    *map[int64]string
		keys    []string
		actions []string
	}{
		{&out.madeWith, []string{"target_name"}, []string{"user.create", "ai.user.create"}},
		{&out.signedUp, []string{"email"}, []string{"auth.signup"}},
		{&out.confirmed, []string{"email"}, []string{"auth.signup_confirmed"}},
		{&out.vouched, []string{"email_to", "email_confirmed"}, []string{"user.update", "ai.user.update", "profile.email_confirm"}},
		{nil, []string{"target_name"}, []string{"user.permissions_set", "ai.user.permissions_set", "user.roles_set", "ai.user.roles_set"}},
	} {
		newest, err := out.readAddresses(ctx, store, read.keys, read.actions)
		if err != nil {
			return out, err
		}
		if read.into != nil {
			*read.into = newest
		}
	}
	return out, nil
}

// readAddresses adds what the rows of these actions name to named, and returns
// the newest of them for each account (an id a database gave out twice is the
// newer account's).
func (o addressOrigins) readAddresses(ctx context.Context, store db.Store, keys, actions []string) (map[int64]string, error) {
	const page = 500
	out, at := map[int64]string{}, map[int64]int64{}
	for _, action := range actions {
		for offset := 0; ; offset += page {
			rows, _, err := store.ListAuditPage(ctx, db.AuditQuery{Action: action, Limit: page, Offset: offset})
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				id, err := strconv.ParseInt(r.Entry.TargetID, 10, 64)
				if err != nil && strings.HasPrefix(action, "profile.") && r.Entry.UserID != nil {
					id, err = *r.Entry.UserID, nil // the person's own act names nobody else
				}
				for _, key := range keys {
					addr, _ := r.Entry.Metadata[key].(string)
					addr = normalAddress(addr)
					if err != nil || !strings.Contains(addr, "@") {
						continue
					}
					o.named[id] = append(o.named[id], namedAddress{r.Entry.ID, addr})
					if r.Entry.ID > at[id] {
						out[id], at[id] = addr, r.Entry.ID
					}
				}
			}
			if len(rows) < page {
				break
			}
		}
	}
	return out, nil
}

// addressVerdict is what the log says about one account's address.
type addressVerdict int

const (
	addressVouched addressVerdict = iota
	// addressSuspect: written by the person using the account, or possibly so.
	addressSuspect
	// addressToLookAt: possibly so, on an account the mark would lock its own
	// person out of.
	addressToLookAt
)

// judge applies the rules at the top.
func (o addressOrigins) judge(u *model.User) addressVerdict {
	now := normalAddress(u.Email)
	verdict := func(suspect bool) addressVerdict {
		if suspect {
			return addressSuspect
		}
		return addressVouched
	}
	switch {
	case !strings.Contains(now, "@"):
		// No address, or an older build's bare login name: nobody can write
		// one on their own page (it has to be an address).
		return addressVouched
	case u.IsAdmin():
		// An administrator's own word is an administrator's.
		return addressVouched
	case u.DirectoryID != "":
		// The directory writes this address again at every sign-in.
		return addressVouched
	case o.vouched[u.ID] == now:
		return addressVouched
	}
	if addr, ok := o.confirmed[u.ID]; ok {
		return verdict(addr != now)
	}
	if _, ok := o.signedUp[u.ID]; ok {
		return addressSuspect
	}
	if addr, ok := o.madeWith[u.ID]; ok {
		return verdict(addr != now)
	}
	first, saved := o.ownPage[u.ID]
	if !saved {
		return addressVouched
	}
	// Named before the person could have written it: they saved a name or a
	// language, not an address.
	for _, n := range o.named[u.ID] {
		if n.row < first && n.address == now {
			return addressVouched
		}
	}
	if u.PasswordHash != "" || u.SSOLinked {
		return addressSuspect
	}
	return addressToLookAt
}

func normalAddress(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
