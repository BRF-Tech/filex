package authsetup_test

// The upgrade that looks, once, for the accounts whose address may be the word
// of the person using them (authsetup.UpgradeEmailConfirmed).

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/authsetup"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func TestUpgradeEmailConfirmed_MarksWhatThePersonMayHaveWritten(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	type acct struct {
		email, hash, role string
		prep              func(id int64)
		want              bool
		// named: not marked, and an administrator is told its id.
		named bool
	}
	row := func(actor *int64, action string, target int64, meta map[string]any) {
		e := &model.AuditEntry{UserID: actor, Action: action, TargetType: "user", Metadata: meta}
		if target != 0 {
			e.TargetID = strconv.FormatInt(target, 10)
		}
		require.NoError(t, store.InsertAuditEntry(ctx, e))
	}
	saved := func(id int64) { row(&id, "profile.update", 0, nil) }
	made := func(address string, also ...func(int64)) func(int64) {
		return func(id int64) {
			row(nil, "user.create", id, map[string]any{"target_name": address})
			for _, f := range also {
				f(id)
			}
		}
	}
	cases := map[string]acct{
		// Proven.
		"changed since it was made": {email: "changed@x.test", hash: "h", prep: made("before@x.test", saved), want: true},
		"made by a key, changed": {email: "keymade@x.test", hash: "h", prep: func(id int64) {
			row(nil, "ai.user.create", id, map[string]any{"target_name": "other@x.test"})
		}, want: true},
		"changed and bound to SSO since": {email: "boundchanged@x.test", hash: "h", prep: made("before2@x.test", func(id int64) {
			require.NoError(t, store.SetUserOIDCIdentity(ctx, id, "https://idp.example", "sub-1"))
		}), want: true},
		"signed up, link never opened": {email: "signup@x.test", hash: "h", prep: func(id int64) {
			row(&id, "auth.signup", id, map[string]any{"email": "signup@x.test", "status": "active"})
		}, want: true},
		"signed up, confirmed, changed": {email: "signup3@x.test", hash: "h", prep: func(id int64) {
			row(&id, "auth.signup", id, map[string]any{"email": "signup2@x.test"})
			row(&id, "auth.signup_confirmed", id, map[string]any{"email": "signup2@x.test"})
			saved(id)
		}, want: true},
		// Possible: nothing names the address it was made with.
		"older row, saved their page": {email: "older@x.test", hash: "h", prep: func(id int64) {
			row(nil, "user.create", id, nil)
			saved(id)
		}, want: true},
		"bound to SSO, saved their page": {email: "bound@x.test", hash: "", prep: func(id int64) {
			require.NoError(t, store.SetUserOIDCIdentity(ctx, id, "https://idp.example", "sub-2"))
			saved(id)
		}, want: true},
		"named with another address before": {email: "roles@x.test", hash: "h", prep: func(id int64) {
			row(nil, "user.roles_set", id, map[string]any{"target_name": "roles.old@x.test"})
			saved(id)
		}, want: true},
		"named only after they saved": {email: "late@x.test", hash: "h", prep: func(id int64) {
			saved(id)
			row(nil, "user.permissions_set", id, map[string]any{"target_name": "late@x.test"})
			saved(id)
		}, want: true},
		// Named, not marked: only their own provider signs them in.
		"no password here, saved their page": {email: "proxy@x.test", prep: saved, named: true},
		// Vouched for.
		"saved a language: named with this address before": {email: "lang@x.test", hash: "h", prep: func(id int64) {
			row(nil, "ai.user.permissions_set", id, map[string]any{"target_name": "Lang@x.test"})
			saved(id)
		}},
		"no password, never saved":       {email: "ldap@x.test"},
		"never saved their page":         {email: "quiet@x.test", hash: "h"},
		"still the one it was made with": {email: "same@x.test", hash: "h", prep: made("Same@x.test", saved)},
		"signed up and confirmed": {email: "signup4@x.test", hash: "h", prep: func(id int64) {
			row(&id, "auth.signup", id, map[string]any{"email": "signup4@x.test"})
			row(&id, "auth.signup_confirmed", id, map[string]any{"email": "signup4@x.test"})
			saved(id)
		}},
		"an administrator": {email: "boss@x.test", hash: "h", role: model.RoleAdmin, prep: made("chief@x.test", saved)},
		"a directory's": {email: "dir@x.test", hash: "h", prep: made("dir.old@x.test", saved, func(id int64) {
			require.NoError(t, store.SetUserDirectoryID(ctx, id, "ldap:u-1"))
		})},
		"an older build's bare name": {email: "alex", hash: "h", prep: saved},
	}
	ids := map[string]int64{}
	for name, c := range cases {
		role := c.role
		if role == "" {
			role = model.RoleUser
		}
		u, err := store.CreateUser(ctx, c.email, c.hash, role, "en", model.TimezoneUnset)
		require.NoError(t, err)
		ids[name] = u.ID
		if c.prep != nil {
			c.prep(u.ID)
		}
	}
	marked := func() map[string]bool {
		out := map[string]bool{}
		for name, id := range ids {
			u, err := store.GetUser(ctx, id)
			require.NoError(t, err)
			out[name] = u.EmailUnconfirmed
		}
		return out
	}

	// A fresh install has no mark, and nothing is looked for.
	require.NoError(t, authsetup.UpgradeEmailConfirmed(ctx, store, nil))
	for name, got := range marked() {
		assert.False(t, got, name)
	}

	put(t, store, map[string]string{"auth.email_confirmed.upgrade": "pending"})
	require.NoError(t, authsetup.UpgradeEmailConfirmed(ctx, store, nil))
	want := 0
	var named []any
	for name, got := range marked() {
		assert.Equal(t, cases[name].want, got, name)
		if cases[name].want {
			want++
		}
		if cases[name].named {
			named = append(named, float64(ids[name]))
		}
	}
	assert.Equal(t, "done", get(t, store, "auth.email_confirmed.upgrade"))
	rows, _, err := store.ListAuditPage(ctx, db.AuditQuery{Action: authsetup.AuditEmailUpgrade, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, want, rows[0].Entry.Metadata["count"])
	assert.ElementsMatch(t, named, rows[0].Entry.Metadata["check_user_ids"])

	// Once: what an administrator confirmed stays confirmed at the next start.
	id := ids["changed since it was made"]
	ok, err := store.ConfirmUserEmail(ctx, id, "changed@x.test")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, authsetup.UpgradeEmailConfirmed(ctx, store, nil))
	u, err := store.GetUser(ctx, id)
	require.NoError(t, err)
	assert.False(t, u.EmailUnconfirmed)
}

// More rows than one page of the audit log are all read.
func TestUpgradeEmailConfirmed_ReadsEveryPage(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	u, err := store.CreateUser(ctx, "now@x.test", "h", model.RoleUser, "en", model.TimezoneUnset)
	require.NoError(t, err)
	require.NoError(t, store.InsertAuditEntry(ctx, &model.AuditEntry{Action: "user.create", TargetID: strconv.FormatInt(u.ID, 10),
		Metadata: map[string]any{"target_name": "then@x.test"}}))
	for i := 0; i < 501; i++ {
		require.NoError(t, store.InsertAuditEntry(ctx, &model.AuditEntry{Action: "user.create", TargetID: strconv.Itoa(100000 + i),
			Metadata: map[string]any{"target_name": "n" + strconv.Itoa(i) + "@x.test"}}))
	}
	put(t, store, map[string]string{"auth.email_confirmed.upgrade": "pending"})
	require.NoError(t, authsetup.UpgradeEmailConfirmed(ctx, store, nil))
	u, err = store.GetUser(ctx, u.ID)
	require.NoError(t, err)
	assert.True(t, u.EmailUnconfirmed)
}

// failingLook is a store that breaks at one step of the look.
type failingLook struct {
	db.Store
	setting, audit, mark, done error
}

func (s *failingLook) GetSetting(ctx context.Context, key string) (string, error) {
	if s.setting != nil {
		return "", s.setting
	}
	return s.Store.GetSetting(ctx, key)
}

func (s *failingLook) FirstAuditRows(ctx context.Context, action string) (map[int64]int64, error) {
	if s.audit != nil {
		return nil, s.audit
	}
	return s.Store.FirstAuditRows(ctx, action)
}

func (s *failingLook) SetUserEmailUnconfirmed(ctx context.Context, id int64) error {
	if s.mark != nil {
		return s.mark
	}
	return s.Store.SetUserEmailUnconfirmed(ctx, id)
}

func (s *failingLook) UpsertSetting(ctx context.Context, key, value string) error {
	if s.done != nil {
		return s.done
	}
	return s.Store.UpsertSetting(ctx, key, value)
}

// A look that fails anywhere marks nobody, says so, and leaves first sign-ins
// by address closed; a later try finishes it, and does not take back what an
// administrator or a mailbox confirmed meanwhile.
func TestUpgradeEmailConfirmed_AFailedLookIsNotAFinishedOne(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	var ids []int64
	for _, email := range []string{"a@x.test", "b@x.test", "c@x.test"} {
		u, err := store.CreateUser(ctx, email, "h", model.RoleUser, "en", model.TimezoneUnset)
		require.NoError(t, err)
		ids = append(ids, u.ID)
		require.NoError(t, store.InsertAuditEntry(ctx, &model.AuditEntry{UserID: &u.ID, Action: "profile.update", TargetType: "profile"}))
	}
	unconfirmed := func() (out []bool) {
		for _, id := range ids {
			u, err := store.GetUser(ctx, id)
			require.NoError(t, err)
			out = append(out, u.EmailUnconfirmed)
		}
		return out
	}
	put(t, store, map[string]string{"auth.email_confirmed.upgrade": "pending"})
	broken := errors.New("no answer")
	for name, s := range map[string]*failingLook{
		"the setting": {Store: store, setting: broken}, "the audit log": {Store: store, audit: broken},
		"a mark": {Store: store, mark: broken}, "the end": {Store: store, done: broken},
	} {
		assert.ErrorIs(t, authsetup.UpgradeEmailConfirmed(ctx, s, nil), broken, name)
		assert.Equal(t, []bool{false, false, false}, unconfirmed(), name)
		assert.Equal(t, "pending", get(t, store, "auth.email_confirmed.upgrade"), name)
	}
	waiting, err := auth.AddressesUnsettled(ctx, store)
	require.NoError(t, err)
	assert.True(t, waiting)

	// Meanwhile an administrator confirms b, and c opens a mailed link.
	require.NoError(t, store.InsertAuditEntry(ctx, &model.AuditEntry{Action: "user.update", TargetType: "user",
		TargetID: strconv.FormatInt(ids[1], 10), Metadata: map[string]any{"email_confirmed": "b@x.test"}}))
	require.NoError(t, store.InsertAuditEntry(ctx, &model.AuditEntry{UserID: &ids[2], Action: "profile.email_confirm", TargetType: "profile",
		Metadata: map[string]any{"email_from": "old@x.test", "email_to": "c@x.test"}}))

	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	authsetup.RetryEmailConfirmed(tctx, store, nil, time.Millisecond)
	require.NoError(t, tctx.Err(), "the retry ended by finishing")
	assert.Equal(t, []bool{true, false, false}, unconfirmed())
	assert.Equal(t, "done", get(t, store, "auth.email_confirmed.upgrade"))

	// A server that stops ends the retries.
	put(t, store, map[string]string{"auth.email_confirmed.upgrade": "pending"})
	stopped, stop := context.WithCancel(ctx)
	stop()
	authsetup.RetryEmailConfirmed(stopped, store, nil, time.Hour)
	assert.Equal(t, "pending", get(t, store, "auth.email_confirmed.upgrade"))
}
