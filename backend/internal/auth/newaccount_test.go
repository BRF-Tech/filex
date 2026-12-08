package auth

// What an account filex opens by itself starts with (task #400, GitHub
// discussion #148): the New accounts setting, given in ONE place
// (StartNewAccount) that every provider's first sign-in reaches through
// ProvisionFirstLogin.
//
// RED PROOF (before task #400): ProvisionFirstLogin opened the bare account -
// the built-in User role, no group, no access - so on a storage with per-item
// access control on (every new storage since 0.63) the newcomer's first page
// said "Nothing has been shared with you yet". TestProvisionFirstLogin_
// GivesWhatNewAccountsStartWith failed on every assertion after the open.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func startingStorage(t *testing.T, store db.Store, name string, rbac bool) *model.Storage {
	t.Helper()
	st, err := store.CreateStorage(context.Background(), &model.Storage{
		Name: name, Driver: "local", MountPath: "/" + name,
		ConfigJSON: json.RawMessage(`{"root":"/tmp/` + name + `"}`), SyncMode: model.SyncModePoll,
		SyncIntervalS: 900, Enabled: true, RBACEnabled: rbac,
	})
	require.NoError(t, err)
	return st
}

func saveStarting(t *testing.T, store db.Store, sa StartingAccess) {
	t.Helper()
	clean, bad := CleanStartingAccess(context.Background(), store, sa)
	require.Nil(t, bad)
	require.NoError(t, WriteStartingAccess(context.Background(), store, clean))
}

func firstLogin(t *testing.T, store db.Store, email, role string, groups []string) *model.User {
	t.Helper()
	u, err := ProvisionFirstLogin(context.Background(), store, FirstLogin{
		Driver: "ldap", Identifier: email, Email: email, Role: role,
		Groups: groups, Policy: FirstLoginPolicy{AutoCreate: true},
	})
	require.NoError(t, err)
	return u
}

func TestProvisionFirstLogin_GivesWhatNewAccountsStartWith(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	team, err := store.CreateGroup(ctx, &model.Group{Name: "Team"})
	require.NoError(t, err)
	docs := startingStorage(t, store, "docs", true)
	saveStarting(t, store, StartingAccess{Role: model.RoleUser, NewAccountAccess: NewAccountAccess{
		Groups: []int64{team.ID},
		Access: []NewAccountGrant{{StorageID: docs.ID, Path: "/Projects//2026/", Level: model.GrantEditor}},
	}})

	u := firstLogin(t, store, "ada@x.test", model.RoleUser, nil)
	assert.Equal(t, model.RoleUser, u.Role)
	ms, err := store.ListGroupMembers(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, ms, 1)
	assert.Equal(t, u.ID, ms[0].UserID)
	assert.Equal(t, model.GroupSourceManual, ms[0].Source, "a directory's sync never takes it out")
	gs, err := store.ListFileGrantsByStorageUser(ctx, docs.ID, u.ID)
	require.NoError(t, err)
	require.Len(t, gs, 1)
	assert.Equal(t, "Projects/2026", gs[0].PathPrefix, "the folder is stored cleaned")
	assert.Equal(t, model.GrantEditor, gs[0].Level)
	assert.True(t, gs[0].IsDir)
}

func TestProvisionFirstLogin_ViewerRoleHoldsViewerGrantsOnly(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	docs := startingStorage(t, store, "docs", true)
	saveStarting(t, store, StartingAccess{Role: model.RoleViewer, NewAccountAccess: NewAccountAccess{
		Access: []NewAccountGrant{{StorageID: docs.ID, Path: "", Level: model.GrantOwner}},
	}})

	u := firstLogin(t, store, "ada@x.test", model.RoleUser, nil)
	assert.Equal(t, model.RoleViewer, u.Role)
	gs, err := store.ListFileGrantsByStorageUser(ctx, docs.ID, u.ID)
	require.NoError(t, err)
	require.Len(t, gs, 1)
	assert.Equal(t, model.GrantViewer, gs[0].Level, "a viewer account holds viewer grants only, as the Grants API allows")
	assert.Equal(t, "", gs[0].PathPrefix, "the whole storage")
}

// ⚠ The precedence docs/RBAC.md states: an administrator keeps
// Administrator; a role the SSO groups name wins over the setting's; the
// setting's role is for the rest.
func TestStartNewAccount_RolePrecedence(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	auditors, err := store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Auditors", Enabled: true, Permissions: perm.ReadOnly.With(perm.AdminAudit).Strings(),
		Targets: []model.PermRuleTarget{{Kind: model.PermTargetSSOGroup, Value: "audit"}},
	})
	require.NoError(t, err)
	writers, err := store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Writers", Enabled: true, Permissions: perm.Standard.Strings(),
	})
	require.NoError(t, err)
	saveStarting(t, store, StartingAccess{Role: "custom:" + itoa(writers.ID)})

	viaSSO := firstLogin(t, store, "sso@x.test", model.RoleUser, []string{"staff", "audit"})
	held, err := store.GetUserCustomRole(ctx, viaSSO.ID)
	require.NoError(t, err)
	assert.Equal(t, auditors.ID, held, "the SSO groups' starting role wins over the setting's")
	assert.Equal(t, model.RoleViewer, viaSSO.Role)

	plain := firstLogin(t, store, "plain@x.test", model.RoleUser, []string{"staff"})
	held, err = store.GetUserCustomRole(ctx, plain.ID)
	require.NoError(t, err)
	assert.Equal(t, writers.ID, held, "no group names a role: the setting's role")

	admin := firstLogin(t, store, "boss@x.test", model.RoleAdmin, []string{"audit"})
	held, err = store.GetUserCustomRole(ctx, admin.ID)
	require.NoError(t, err)
	assert.Zero(t, held, "an administrator is bound by no role")
	assert.Equal(t, model.RoleAdmin, admin.Role)
}

// What can no longer be given is left out, and the account still opens.
func TestStartNewAccount_LeavesOutWhatItCannotGive(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	admins, err := store.CreateGroup(ctx, &model.Group{Name: "Admins", GivesAdmin: true})
	require.NoError(t, err)
	synced, err := store.CreateGroup(ctx, &model.Group{Name: "Engineering"})
	require.NoError(t, err)
	require.NoError(t, store.SetGroupDirectory(ctx, synced.ID, "ldap:eng", "Engineering", ""))
	open := startingStorage(t, store, "open", false)
	// Written as a hand-edited row would be: CleanStartingAccess refuses
	// every one of these.
	raw, err := json.Marshal(NewAccountAccess{
		Groups: []int64{admins.ID, synced.ID, 9999},
		Access: []NewAccountGrant{{StorageID: open.ID, Level: model.GrantEditor}, {StorageID: 9999, Level: model.GrantEditor}},
	})
	require.NoError(t, err)
	require.NoError(t, store.UpsertSetting(ctx, NewAccountAccessKey, string(raw)))
	require.NoError(t, store.UpsertSetting(ctx, NewAccountRoleSetting.Key, "custom:9999"))

	u := firstLogin(t, store, "ada@x.test", model.RoleUser, nil)
	assert.Equal(t, model.RoleUser, u.Role, "a missing role leaves the built-in one")
	assert.False(t, u.IsAdmin(), "a group that gives Administrator is never joined by a new account")
	ms, err := store.ListGroupMembers(ctx, admins.ID)
	require.NoError(t, err)
	assert.Empty(t, ms)
	ms, err = store.ListGroupMembers(ctx, synced.ID)
	require.NoError(t, err)
	assert.Empty(t, ms, "a directory's group keeps the members its sync decides")
	gs, err := store.ListFileGrantsByStorageUser(ctx, open.ID, u.ID)
	require.NoError(t, err)
	assert.Empty(t, gs, "a storage with access control off needs no grant")
}

// On a multi-tenant install a tenant's account joins only its tenant's
// groups and reaches only its tenant's storages.
func TestStartNewAccount_StaysInTheTenant(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	acme, err := store.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true, Host: "acme.example.test"})
	require.NoError(t, err)
	everyone, err := store.CreateGroup(ctx, &model.Group{Name: "Everyone"})
	require.NoError(t, err)
	acmeG, err := store.CreateGroup(ctx, &model.Group{Name: "Acme staff", ProviderID: &acme.ID})
	require.NoError(t, err)
	platform := startingStorage(t, store, "platform", true)
	acmeS := startingStorage(t, store, "acme", true)
	require.NoError(t, store.LinkProviderStorage(ctx, acme.ID, acmeS.ID))
	saveStarting(t, store, StartingAccess{NewAccountAccess: NewAccountAccess{
		Groups: []int64{everyone.ID, acmeG.ID},
		Access: []NewAccountGrant{{StorageID: platform.ID, Level: model.GrantViewer}, {StorageID: acmeS.ID, Level: model.GrantViewer}},
	}})

	u, err := ProvisionFirstLogin(WithLoginHost(ctx, "acme.example.test"), store, FirstLogin{
		Driver: "ldap", Identifier: "ada", Email: "ada@acme.test", Role: model.RoleUser,
		Policy: FirstLoginPolicy{AutoCreate: true}, Homing: TenantHoming{MultiTenant: true},
	})
	require.NoError(t, err)
	require.NotNil(t, u.ProviderID)
	require.Equal(t, acme.ID, *u.ProviderID)

	in := func(g int64) bool {
		ms, err := store.ListGroupMembers(ctx, g)
		require.NoError(t, err)
		return len(ms) == 1 && ms[0].UserID == u.ID
	}
	assert.True(t, in(acmeG.ID), "the tenant's own group")
	assert.False(t, in(everyone.ID), "an install-wide group takes a tenant's people only by hand")
	gs, err := store.ListFileGrantsByStorageUser(ctx, acmeS.ID, u.ID)
	require.NoError(t, err)
	assert.Len(t, gs, 1, "the tenant's own storage")
	gs, err = store.ListFileGrantsByStorageUser(ctx, platform.ID, u.ID)
	require.NoError(t, err)
	assert.Empty(t, gs, "a storage the tenant does not reach")
}

func TestCleanStartingAccess_RefusesWhatCannotBeHeld(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	admins, err := store.CreateGroup(ctx, &model.Group{Name: "Admins", GivesAdmin: true})
	require.NoError(t, err)
	team, err := store.CreateGroup(ctx, &model.Group{Name: "Team"})
	require.NoError(t, err)
	// A group a directory sync keeps, and one whose directory group is gone
	// but that nobody has kept as a filex group yet: neither is offered.
	synced, err := store.CreateGroup(ctx, &model.Group{Name: "Engineering"})
	require.NoError(t, err)
	require.NoError(t, store.SetGroupDirectory(ctx, synced.ID, "ldap:eng", "Engineering", ""))
	gone, err := store.CreateGroup(ctx, &model.Group{Name: "Old team"})
	require.NoError(t, err)
	require.NoError(t, store.SetGroupDirectory(ctx, gone.ID, "ldap:old", "Old team", model.GroupDirectoryRemoved))
	on := startingStorage(t, store, "on", true)
	off := startingStorage(t, store, "off", false)

	for _, tc := range []struct {
		name  string
		in    StartingAccess
		field string
		index int
		code  string
	}{
		{"unknown role", StartingAccess{Role: "custom:9999"}, "role", 0, "unknown_role"},
		{"not a role", StartingAccess{Role: "admin"}, "role", 0, "unknown_role"},
		{"unknown group", StartingAccess{NewAccountAccess: NewAccountAccess{Groups: []int64{team.ID, 9999}}}, "groups", 1, "unknown_group"},
		{"admin group", StartingAccess{NewAccountAccess: NewAccountAccess{Groups: []int64{admins.ID}}}, "groups", 0, "admin_group"},
		{"directory group", StartingAccess{NewAccountAccess: NewAccountAccess{Groups: []int64{team.ID, synced.ID}}}, "groups", 1, "directory_group"},
		{"directory group gone", StartingAccess{NewAccountAccess: NewAccountAccess{Groups: []int64{gone.ID}}}, "groups", 0, "directory_group"},
		{"unknown storage", StartingAccess{NewAccountAccess: NewAccountAccess{Access: []NewAccountGrant{{StorageID: 9999, Level: "viewer"}}}}, "access", 0, "unknown_storage"},
		{"access control off", StartingAccess{NewAccountAccess: NewAccountAccess{Access: []NewAccountGrant{{StorageID: off.ID, Level: "viewer"}}}}, "access", 0, "rbac_off"},
		{"bad level", StartingAccess{NewAccountAccess: NewAccountAccess{Access: []NewAccountGrant{{StorageID: on.ID, Level: "admin"}}}}, "access", 0, "bad_level"},
		{"outside the storage", StartingAccess{NewAccountAccess: NewAccountAccess{Access: []NewAccountGrant{{StorageID: on.ID, Path: "a/../../b", Level: "viewer"}}}}, "access", 0, "bad_path"},
		{"own folder: unknown storage", StartingAccess{NewAccountAccess: NewAccountAccess{Folder: &NewAccountFolder{StorageID: 9999}}}, "folder", 0, "unknown_storage"},
		{"own folder: access control off", StartingAccess{NewAccountAccess: NewAccountAccess{Folder: &NewAccountFolder{StorageID: off.ID, Parent: "People"}}}, "folder", 0, "rbac_off"},
		{"own folder: outside the storage", StartingAccess{NewAccountAccess: NewAccountAccess{Folder: &NewAccountFolder{StorageID: on.ID, Parent: "../People"}}}, "folder", 0, "bad_path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, bad := CleanStartingAccess(ctx, store, tc.in)
			require.NotNil(t, bad)
			assert.Equal(t, tc.field, bad.Field)
			assert.Equal(t, tc.index, bad.Index)
			assert.Equal(t, tc.code, bad.Code)
		})
	}

	clean, bad := CleanStartingAccess(ctx, store, StartingAccess{Role: " Viewer ", NewAccountAccess: NewAccountAccess{
		Groups: []int64{team.ID, team.ID},
		Access: []NewAccountGrant{{StorageID: on.ID, Path: "/x/", Level: "editor"}, {StorageID: on.ID, Path: "x", Level: "owner"}},
	}})
	require.Nil(t, bad)
	assert.Equal(t, model.RoleViewer, clean.Role)
	assert.Equal(t, []int64{team.ID}, clean.Groups, "a group once")
	assert.Equal(t, []NewAccountGrant{{StorageID: on.ID, Path: "x", Level: "editor"}}, clean.Access, "a folder once, cleaned")
	assert.Nil(t, clean.Folder, "no own folder unless chosen")

	clean, bad = CleanStartingAccess(ctx, store, StartingAccess{NewAccountAccess: NewAccountAccess{
		Folder: &NewAccountFolder{StorageID: on.ID, Parent: "/Home//People/"},
	}})
	require.Nil(t, bad)
	assert.Equal(t, &NewAccountFolder{StorageID: on.ID, Parent: "Home/People"}, clean.Folder, "the parent stored cleaned")

	clean, bad = CleanStartingAccess(ctx, store, StartingAccess{})
	require.Nil(t, bad)
	assert.Equal(t, model.RoleUser, clean.Role, "nothing chosen is the built-in Standard user")
}

func TestSeedNewAccountSettings(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	t.Setenv("FILEX_REGISTRATION", "true")
	off, on := false, true
	SeedNewAccountSettings(ctx, store, &off, &off, &on, "viewer", "")
	assert.True(t, RegistrationSetting.Resolve(ctx, store), "the variable wins over config.yaml")
	assert.False(t, RegistrationApprovalSetting.Resolve(ctx, store), "config.yaml seeds what the environment does not say")
	assert.True(t, RegistrationVerifySetting.Resolve(ctx, store))
	assert.Equal(t, model.RoleViewer, NewAccountRoleSetting.Resolve(ctx, store))

	require.NoError(t, store.UpsertSetting(ctx, RegistrationApprovalSetting.Key, "true"))
	SeedNewAccountSettings(ctx, store, &off, &off, &on, "user", "")
	assert.True(t, RegistrationApprovalSetting.Resolve(ctx, store), "a stored row wins from then on")
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
