package auth

// The storage quota a new account starts with (GitHub #152, filex Roadmap
// #419): one value for every new account in Admin → Settings → New accounts,
// a value of its own for any role (the role's wins), 0 for unlimited - given
// by StartNewAccount to every account a provider opens and to a sign-up, and
// never to an account that exists already.
//
// RED PROOF (before #419): every new account was made with quota_bytes 0
// (unlimited) and nothing could change that but an administrator, account by
// account; StartingAccess had no Quota, NewAccountAccess no RoleQuotas, and
// TestStartNewAccount_GivesTheStartingQuota found 0 where it wants 5 GB.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

const (
	gb5 = int64(5_000_000_000)
	gb2 = int64(2_000_000_000)
	gb1 = int64(1_000_000_000)
)

func quotaOf(t *testing.T, store db.Store, userID int64) int64 {
	t.Helper()
	_, limit, err := store.GetUserUsage(context.Background(), userID)
	require.NoError(t, err)
	return limit
}

func TestStartNewAccount_GivesTheStartingQuota(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	saveStarting(t, store, StartingAccess{Quota: gb5})

	u := firstLogin(t, store, "ada@x.test", model.RoleUser, nil)
	assert.Equal(t, gb5, u.QuotaBytes, "the account StartNewAccount answers carries it")
	assert.Equal(t, gb5, quotaOf(t, store, u.ID), "and it is stored: uploads are held to it")
}

// ⚠ The rule (QuotaFor): a role's own value wins over the one for every new
// account; the role is the one the account starts with - an administrator's,
// the custom role its SSO groups or the setting give it, else its built-in
// role.
func TestStartNewAccount_TheRolesQuotaWinsOverTheGeneralOne(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	auditors, err := store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Auditors", Enabled: true, Permissions: perm.ReadOnly.Strings(),
		Targets: []model.PermRuleTarget{{Kind: model.PermTargetSSOGroup, Value: "audit"}},
	})
	require.NoError(t, err)
	saveStarting(t, store, StartingAccess{
		Role:  model.RoleViewer,
		Quota: gb5,
		NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{
			{Role: model.RoleViewer, QuotaBytes: gb1},
			{Role: "custom:" + itoa(auditors.ID), QuotaBytes: gb2},
			{Role: model.RoleAdmin, QuotaBytes: 0},
		}},
	})

	viewer := firstLogin(t, store, "viewer@x.test", model.RoleUser, nil)
	require.Equal(t, model.RoleViewer, viewer.Role)
	assert.Equal(t, gb1, quotaOf(t, store, viewer.ID), "the Viewer's own value, not the general one")

	audit := firstLogin(t, store, "audit@x.test", model.RoleUser, []string{"audit"})
	held, err := store.GetUserCustomRole(ctx, audit.ID)
	require.NoError(t, err)
	require.Equal(t, auditors.ID, held)
	assert.Equal(t, gb2, quotaOf(t, store, audit.ID), "the custom role its SSO groups give it picks the quota")

	boss := firstLogin(t, store, "boss@x.test", model.RoleAdmin, nil)
	assert.Zero(t, quotaOf(t, store, boss.ID), "an administrator's own value: unlimited, chosen")

	// A role with no value of its own: the one for every new account.
	saveStarting(t, store, StartingAccess{
		Quota:            gb5,
		NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{{Role: model.RoleViewer, QuotaBytes: gb1}}},
	})
	plain := firstLogin(t, store, "plain@x.test", model.RoleUser, nil)
	require.Equal(t, model.RoleUser, plain.Role)
	assert.Equal(t, gb5, quotaOf(t, store, plain.ID))
}

// "Unlimited" is a choice that can be made, and it is 0 - for every new
// account, and for one role while the others have a limit.
func TestStartNewAccount_UnlimitedIsZero(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)

	saveStarting(t, store, StartingAccess{Quota: 0})
	u := firstLogin(t, store, "free@x.test", model.RoleUser, nil)
	assert.Zero(t, quotaOf(t, store, u.ID))
	assert.Equal(t, "0", mustSetting(t, store, NewAccountQuotaSetting.Key), "unlimited is stored as 0")

	saveStarting(t, store, StartingAccess{
		Quota:            gb5,
		NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{{Role: model.RoleUser, QuotaBytes: 0}}},
	})
	u = firstLogin(t, store, "free2@x.test", model.RoleUser, nil)
	assert.Zero(t, quotaOf(t, store, u.ID), "the Standard user's own value, unlimited, wins over 5 GB")
}

// Saving the setting changes no account that exists: the quota is where a
// new account STARTS.
func TestStartNewAccount_ExistingAccountsKeepTheirQuota(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	unlimited, err := store.CreateUser(ctx, "old@x.test", "", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	limited, err := store.CreateUser(ctx, "old2@x.test", "", model.RoleViewer, "en", "UTC")
	require.NoError(t, err)
	require.NoError(t, store.SetUserQuota(ctx, limited.ID, 3_000_000_000))

	saveStarting(t, store, StartingAccess{
		Quota:            gb5,
		NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{{Role: model.RoleViewer, QuotaBytes: gb1}}},
	})
	firstLogin(t, store, "new@x.test", model.RoleUser, nil)

	assert.Zero(t, quotaOf(t, store, unlimited.ID), "an existing unlimited account stays unlimited")
	assert.Equal(t, int64(3_000_000_000), quotaOf(t, store, limited.ID), "an existing limit stays as it was")
}

func TestCleanStartingAccess_RefusesAQuotaItCannotHold(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	writers, err := store.CreatePermissionRule(ctx, &model.PermissionRule{Name: "Writers", Enabled: true, Permissions: perm.Standard.Strings()})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		in    StartingAccess
		field string
		index int
		code  string
	}{
		{"a negative quota", StartingAccess{Quota: -1}, "quota", 0, "bad_quota"},
		{"a role that is none", StartingAccess{NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{{Role: "boss", QuotaBytes: gb1}}}}, "role_quotas", 0, "unknown_role"},
		{"a custom role that does not exist", StartingAccess{NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{
			{Role: model.RoleViewer, QuotaBytes: gb1}, {Role: "custom:99999", QuotaBytes: gb1},
		}}}, "role_quotas", 1, "unknown_role"},
		{"a role twice", StartingAccess{NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{
			{Role: model.RoleUser, QuotaBytes: gb1}, {Role: "", QuotaBytes: gb2},
		}}}, "role_quotas", 1, "duplicate_role"},
		{"a negative role quota", StartingAccess{NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{{Role: model.RoleAdmin, QuotaBytes: -5}}}}, "role_quotas", 0, "bad_quota"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, bad := CleanStartingAccess(ctx, store, tc.in)
			require.NotNil(t, bad)
			assert.Equal(t, tc.field, bad.Field)
			assert.Equal(t, tc.index, bad.Index)
			assert.Equal(t, tc.code, bad.Code)
		})
	}

	clean, bad := CleanStartingAccess(ctx, store, StartingAccess{
		Quota: gb5,
		NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{
			{Role: " Viewer ", QuotaBytes: gb1}, {Role: "custom:" + itoa(writers.ID), QuotaBytes: 0}, {Role: "admin", QuotaBytes: gb2},
		}},
	})
	require.Nil(t, bad)
	assert.Equal(t, gb5, clean.Quota)
	assert.Equal(t, []NewAccountRoleQuota{
		{Role: model.RoleViewer, QuotaBytes: gb1}, {Role: "custom:" + itoa(writers.ID), QuotaBytes: 0}, {Role: model.RoleAdmin, QuotaBytes: gb2},
	}, clean.RoleQuotas, "roles canonical, values kept")
}

func TestQuotaFor_TheRolesValueElseTheGeneralOne(t *testing.T) {
	sa := StartingAccess{Quota: gb5, NewAccountAccess: NewAccountAccess{RoleQuotas: []NewAccountRoleQuota{
		{Role: model.RoleViewer, QuotaBytes: gb1}, {Role: "custom:7", QuotaBytes: 0},
	}}}
	assert.Equal(t, gb1, sa.QuotaFor("viewer"))
	assert.Equal(t, gb1, sa.QuotaFor(" VIEWER "))
	assert.Zero(t, sa.QuotaFor("custom:7"), "a role's unlimited is a value of its own")
	assert.Equal(t, gb5, sa.QuotaFor("custom:8"))
	assert.Equal(t, gb5, sa.QuotaFor(""), `"" is the Standard user, who has no value of its own here`)
	assert.Equal(t, gb5, sa.QuotaFor(model.RoleAdmin))
}

func TestParseQuota(t *testing.T) {
	for in, want := range map[string]int64{
		"":            0,
		"0":           0,
		"unlimited":   0,
		" Unlimited ": 0,
		"10737418240": 10737418240,
		"10GB":        10_000_000_000,
		"10 gb":       10_000_000_000,
		"1.5GB":       1_500_000_000,
		"512MiB":      512 << 20,
		"2TiB":        2 << 40,
		"750M":        750_000_000,
		"100b":        100,
	} {
		got, err := ParseQuota(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"-1", "-2GB", "ten", "10XB", "1.5", "GB", "99999999999TB"} {
		_, err := ParseQuota(in)
		assert.Error(t, err, in)
	}
}

// FILEX_NEW_ACCOUNT_QUOTA and `auth.new_account_quota` seed the setting once,
// in bytes; the stored row wins from then on.
func TestSeedNewAccountSettings_Quota(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	t.Setenv("FILEX_NEW_ACCOUNT_QUOTA", "10GB")
	SeedNewAccountSettings(ctx, store, nil, nil, nil, "", "2GB")
	assert.Equal(t, "10000000000", mustSetting(t, store, NewAccountQuotaSetting.Key), "the variable wins over config.yaml, stored in bytes")
	assert.Equal(t, int64(10_000_000_000), StartingQuota(ctx, store, model.RoleUser))

	_, store = dbtest.NewTestDB(t)
	t.Setenv("FILEX_NEW_ACCOUNT_QUOTA", "")
	SeedNewAccountSettings(ctx, store, nil, nil, nil, "", "2GB")
	assert.Equal(t, gb2, StartingQuota(ctx, store, model.RoleUser), "config.yaml seeds what the environment does not say")

	require.NoError(t, store.UpsertSetting(ctx, NewAccountQuotaSetting.Key, "0"))
	t.Setenv("FILEX_NEW_ACCOUNT_QUOTA", "7GB")
	SeedNewAccountSettings(ctx, store, nil, nil, nil, "", "")
	assert.Zero(t, StartingQuota(ctx, store, model.RoleUser), "a stored row wins from then on")

	_, store = dbtest.NewTestDB(t)
	t.Setenv("FILEX_NEW_ACCOUNT_QUOTA", "lots")
	SeedNewAccountSettings(ctx, store, nil, nil, nil, "", "")
	assert.Zero(t, StartingQuota(ctx, store, model.RoleUser), "an unreadable seed is ignored: unlimited, the default")
}

func mustSetting(t *testing.T, store db.Store, key string) string {
	t.Helper()
	v, err := store.GetSetting(context.Background(), key)
	require.NoError(t, err)
	return v
}
