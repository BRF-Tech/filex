package auth

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func TestAccountByAddress(t *testing.T) {
	ctx := WithLoginHost(context.Background(), "files.example.test")
	_, store := dbtest.NewTestDB(t)
	acme := seedTenant(t, store, "acme", "acme.example.test")
	u, err := store.CreateUser(ctx, "bob@example.test", "", model.RoleUser, "en", model.TimezoneUnset)
	require.NoError(t, err)
	require.NoError(t, store.SetUserProvider(ctx, u.ID, acme, ""))
	u, err = store.GetUser(ctx, u.ID)
	require.NoError(t, err)
	m := AddressMatch{Driver: "ldap", Identifier: "alice"}
	assert.NoError(t, AccountByAddress(ctx, store, u, m), "an address somebody vouched for")
	assert.NoError(t, AccountByAddress(ctx, store, nil, m))

	dbtest.OwnAddress(t, store, u.ID, "alice@example.test")
	u, err = store.GetUser(ctx, u.ID)
	require.NoError(t, err)
	quiet := m
	quiet.Quiet = true
	assert.ErrorIs(t, AccountByAddress(ctx, store, u, quiet), ErrFirstLoginRefused)
	assert.Empty(t, adoptRows(t, store, AuditFirstLoginRefused))

	err = AccountByAddress(ctx, store, u, m)
	assert.ErrorIs(t, err, ErrFirstLoginRefused)
	assert.Equal(t, SSOReasonAddressUnconfirmed, SSOReason(err))
	assert.Equal(t, SSOReasonAddressUnconfirmed, SSOReason(RefusalToTell(err)))
	assert.ErrorIs(t, RefusalToTell(err), ErrUnauthorized)
	assert.Same(t, ErrUnauthorized, RefusedAfterPassword(false, err))
	rows := adoptRows(t, store, AuditFirstLoginRefused)
	require.Len(t, rows, 1)
	assert.Equal(t, strconv.FormatInt(u.ID, 10), rows[0].TargetID)
	require.NotNil(t, rows[0].TenantID, "the account's own administrator reads it")
	assert.Equal(t, acme, *rows[0].TenantID)
	assert.Equal(t, "files.example.test", rows[0].Metadata["host"])
}

// addressLookups are the store methods that find an account by its address.
var addressLookups = map[string]bool{"GetUserByEmail": true, "GetUserInTenantByEmail": true, "GetUserByProviderEmail": true}

// readsAnAddress are the functions that look an address up without giving the
// account at it to anybody, and why.
var readsAnAddress = map[string]string{
	"followEmail":    "ldap: is the directory's new address taken by another account",
	"ProviderLogin":  "which login name to ask the provider about; the password decides",
	"AccountOfLogin": "the setup test's account; its callers ask addressVouched",
}

// ⚠⚠ Every provider that finds an account by address asks whose it is
// (ClaimByAddress, or AccountByAddress when it keeps the bind itself). A
// provider added later is read too: a function here that looks an address up
// and does not ask fails.
func TestEveryAddressLookupAsksTheRule(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("drivers", "*", "*.go"))
	require.NoError(t, err)
	seen := 0
	for _, f := range append(files, "account_identity.go") {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		file, err := parser.ParseFile(token.NewFileSet(), f, src, 0)
		require.NoError(t, err)
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			names := map[string]bool{}
			looks := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					names[id.Name] = true
					looks = looks || addressLookups[id.Name]
				}
				return true
			})
			if !looks || readsAnAddress[fn.Name.Name] != "" {
				continue
			}
			seen++
			// Two drivers ask in a function of their own, which must ask.
			asks := names["ClaimByAddress"] || names["AccountByAddress"] ||
				(names["bindExisting"] && strings.Contains(string(src), "auth.AccountByAddress(")) ||
				(names["claim"] && strings.Contains(string(src), "auth.ClaimByAddress("))
			assert.True(t, asks, "%s: %s finds an account by its address and does not ask whose it is", f, fn.Name.Name)
		}
	}
	assert.GreaterOrEqual(t, seen, 4, "the scan found the lookups")
}

// An account taken over in a race is one found by its address too.
func TestAdoptAccount_TheRacesWinnerIsAskedAbout(t *testing.T) {
	ctx := context.Background()
	_, raw := dbtest.NewTestDB(t)
	bob, err := raw.CreateUser(ctx, "bob@example.test", "", model.RoleUser, "en", model.TimezoneUnset)
	require.NoError(t, err)
	dbtest.OwnAddress(t, raw, bob.ID, "alex@local")
	bob, err = raw.GetUser(ctx, bob.ID)
	require.NoError(t, err)
	store := &raceStore{Store: raw, winner: bob}
	_, err = raw.CreateUser(ctx, "alex", "", model.RoleUser, "en", model.TimezoneUnset)
	require.NoError(t, err)
	u, err := AdoptAccount(ctx, store, Adoption{Driver: "ldap", LoginName: "alex", Email: "alex@local"})
	assert.ErrorIs(t, err, ErrFirstLoginRefused)
	assert.Nil(t, u)
}

// The setup test's account is not made an administrator on an address nobody
// confirmed, in the platform's own tenant or in another.
func TestGrantAdmin_NotOnAnAddressNobodyConfirmed(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	acmeID := seedTenant(t, store, "acme", "acme.example.test")
	acme, err := store.GetProvider(ctx, acmeID)
	require.NoError(t, err)
	for _, tenant := range []*model.Provider{nil, acme} {
		email := "alice@main.test"
		u, err := store.CreateUser(ctx, "bob@main.test", "", model.RoleUser, "en", model.TimezoneUnset)
		require.NoError(t, err)
		if tenant != nil {
			email = "alice@acme.test"
			require.NoError(t, store.SetUserProvider(ctx, u.ID, tenant.ID, ""))
		}
		dbtest.OwnAddress(t, store, u.ID, email)
		person := SignInIdentity{Provider: "windows", Tenant: IdentityTenant(tenant), Subject: "S-1", Address: email}
		assert.ErrorIs(t, CheckAdminCandidate(ctx, store, person, tenant), ErrAddressUnconfirmed)
		_, err = GrantTenantAdmin(ctx, store, person, tenant)
		assert.ErrorIs(t, err, ErrAddressUnconfirmed)
		after, err := store.GetUser(ctx, u.ID)
		require.NoError(t, err)
		assert.Equal(t, model.RoleUser, after.Role)
	}
}

// The role goes to the person who signed in: somebody else who has the
// machine's name now, or the same address in another tenant, is not them.
func TestGrantAdmin_OnlyToThePersonWhoSignedIn(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	provider := func(slug string) *model.Provider {
		p, err := store.GetProvider(ctx, seedTenant(t, store, slug, slug+".example.test"))
		require.NoError(t, err)
		return p
	}
	acme, globex := provider("acme"), provider("globex")
	role := func(id int64) string {
		u, err := store.GetUser(ctx, id)
		require.NoError(t, err)
		return u.Role
	}
	person := func(tenant *model.Provider, subject, address string) SignInIdentity {
		return SignInIdentity{Provider: "pam", Tenant: IdentityTenant(tenant), Subject: subject, Address: address}
	}

	// alice's machine account was deleted, and another alice made.
	alice, err := store.CreateUser(ctx, "alice@local", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	BindNew(ctx, store, alice, person(nil, "uid:1001:alice", "alice@local"))
	again := person(nil, "uid:1044:alice", "alice@local")
	assert.ErrorIs(t, CheckAdminCandidate(ctx, store, again, nil), ErrOtherIdentity)
	_, err = GrantSuperAdmin(ctx, store, again)
	assert.ErrorIs(t, err, ErrOtherIdentity)
	assert.Equal(t, model.RoleUser, role(alice.ID))

	// She is found when her account has another address, also one nobody
	// confirmed, and whoever has the old address is left alone.
	dbtest.OwnAddress(t, store, alice.ID, "alice@example.test")
	other, err := store.CreateUser(ctx, "alice@local", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	changed, err := GrantSuperAdmin(ctx, store, person(nil, "uid:1001:alice", "alice@local"))
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, model.RoleAdmin, role(alice.ID))
	assert.Equal(t, model.RoleUser, role(other.ID))

	// One domain address in two tenants: bob is acme's.
	bob, err := store.CreateUser(ctx, "bob@corp.test", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	require.NoError(t, store.SetUserProvider(ctx, bob.ID, acme.ID, ""))
	BindNew(ctx, store, bob, person(acme, "uid:1002:bob", "bob@corp.test"))
	there := person(globex, "uid:1002:bob", "bob@corp.test")
	assert.ErrorIs(t, CheckAdminCandidate(ctx, store, there, globex), ErrOtherTenant)
	_, err = GrantTenantAdmin(ctx, store, there, globex)
	assert.ErrorIs(t, err, ErrOtherTenant)
	assert.Equal(t, model.RoleUser, role(bob.ID))
	require.NoError(t, store.UpdateUserEmail(ctx, bob.ID, "bob@example.test"))
	_, err = GrantTenantAdmin(ctx, store, there, globex)
	require.NoError(t, err)
	assert.Equal(t, model.RoleUser, role(bob.ID), "globex's bob got an account of his own")
	mine, err := AccountByIdentity(ctx, store, there)
	require.NoError(t, err)
	require.NotNil(t, mine, "and is bound to it")
	assert.Equal(t, model.RoleAdmin, mine.Role)
	require.NotNil(t, mine.ProviderID)
	assert.Equal(t, globex.ID, *mine.ProviderID)
}

// Until the upgrade has looked over the addresses of an older database, or
// when nobody can say whether it has, no account is given out by its address;
// one that is bound is not asked about.
func TestAccountByAddress_WaitsForTheUpgrade(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	told := 0
	SetAddressOwnerNotice(func(context.Context, *model.User) { told++ })
	t.Cleanup(func() { SetAddressOwnerNotice(nil) })
	alice, err := store.CreateUser(ctx, "alice@local", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	carol, err := store.CreateUser(ctx, "carol@local", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	sign := func(s personStore, subject, address string) (*model.User, error) {
		u, _, err := SignInPerson(ctx, s, PersonSignIn{Driver: "windows", Identifier: address,
			SignInIdentity: SignInIdentity{Provider: "windows", Subject: subject, Address: address}, Policy: FirstLoginPolicy{AutoCreate: true}})
		return u, err
	}
	_, err = sign(store, "S-1", "alice@local")
	require.NoError(t, err)

	require.NoError(t, store.UpsertSetting(ctx, AddressUpgradeSetting, "pending"))
	_, err = sign(store, "S-2", "carol@local")
	assert.Equal(t, SSOReasonAddressUnconfirmed, SSOReason(err))
	assert.Zero(t, told, "there is nothing for its owner to confirm")
	u, err := sign(store, "S-1", "alice@local")
	require.NoError(t, err)
	assert.Equal(t, alice.ID, u.ID)
	assert.ErrorIs(t, CheckAdminCandidate(ctx, store, SignInIdentity{Provider: "windows", Subject: "S-2", Address: "carol@local"}, nil), ErrAddressUnconfirmed)

	_, err = sign(&noSettings{store}, "S-2", "carol@local")
	require.ErrorIs(t, err, errNoSettings)
	assert.NotErrorIs(t, err, ErrFirstLoginRefused, "not decided, which is not a no")

	require.NoError(t, store.UpsertSetting(ctx, AddressUpgradeSetting, "done"))
	u, err = sign(store, "S-2", "carol@local")
	require.NoError(t, err)
	assert.Equal(t, carol.ID, u.ID)
}

var errNoSettings = errors.New("settings do not answer")

type noSettings struct{ db.Store }

func (*noSettings) GetSetting(context.Context, string) (string, error) { return "", errNoSettings }
