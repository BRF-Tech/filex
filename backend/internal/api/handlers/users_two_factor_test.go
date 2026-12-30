package handlers_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// twoFactorOf is the state of every account GET /api/admin/users lists.
func twoFactorOf(t *testing.T, client *http.Client, base string) map[string]string {
	t.Helper()
	resp, err := client.Get(base + "/api/admin/users")
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "%s", raw)
	var rows []struct {
		Email     string `json:"email"`
		TwoFactor string `json:"two_factor"`
	}
	require.NoError(t, json.Unmarshal(raw, &rows))
	out := map[string]string{}
	for _, r := range rows {
		out[r.Email] = r.TwoFactor
	}
	return out
}

func requireTwoFactor(t *testing.T, store db.Store, provider *int64, users ...int64) {
	t.Helper()
	ctx := context.Background()
	t.Cleanup(perm.Invalidate)
	r, err := store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Two-factor", Enabled: true, ProviderID: provider,
		Permissions: perm.Standard.Strings(), Settings: model.PermRuleSettings{Require2FA: true},
	})
	require.NoError(t, err)
	for _, id := range users {
		require.NoError(t, store.SetUserCustomRole(ctx, id, r.ID))
	}
	perm.Invalidate()
}

func TestUsersList_SaysTheTwoFactorState(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	ctx := context.Background()
	admin, pw := testutil.SeedAdmin(t, store)
	ids := map[string]int64{}
	for _, e := range []string{"off@x.test", "on@x.test", "must@x.test", "did@x.test", "sso@x.test"} {
		testutil.SeedRegularUser(t, store, e, "Whatever!1")
		u, err := store.GetUserByEmail(ctx, e)
		require.NoError(t, err)
		ids[e] = u.ID
	}
	turnTwoFactorOn(t, store, ids["on@x.test"])
	turnTwoFactorOn(t, store, ids["did@x.test"])
	require.NoError(t, store.SetUserOIDCIdentity(ctx, ids["sso@x.test"], "https://idp.example", "s-1"))
	requireTwoFactor(t, store, nil, ids["must@x.test"], ids["did@x.test"], ids["sso@x.test"])

	testutil.LoginAs(t, srv, client, admin, pw)
	assert.Equal(t, map[string]string{
		admin:         "off",
		"off@x.test":  "off",
		"on@x.test":   "on",
		"must@x.test": "required",
		"did@x.test":  "on",
		"sso@x.test":  "off", // its second step is the identity provider's
	}, twoFactorOf(t, client, srv.URL))

	status, one := doJSON(t, client, http.MethodGet, srv.URL+"/api/admin/users/"+strconv.FormatInt(ids["must@x.test"], 10), nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "required", one["two_factor"])

	// The page says what the sign-in does: the same answer as the gate.
	users, err := store.ListUsers(ctx)
	require.NoError(t, err)
	for _, u := range users {
		must, err := auth.MustEnrol(ctx, store, u)
		require.NoError(t, err)
		state, err := auth.TwoFactorState(ctx, store, u)
		require.NoError(t, err)
		assert.Equal(t, must, state == model.TwoFactorRequired, u.Email)
	}
}

// A tenant's administrator sees the state of their own people, and nobody
// else's; a role of another tenant requires nothing.
func TestUsersList_TwoFactorOfATenant(t *testing.T) {
	srv, client, store := multiTenantServer(t)
	mine, email, pw := seedTenant(t, store, "globex", "admin@globex.test", false)
	other, _, _ := seedTenant(t, store, "initech", "admin@initech.test", false)
	a := seedUserIn(t, store, mine, "a@globex.test")
	b := seedUserIn(t, store, mine, "b@globex.test")
	c := seedUserIn(t, store, other, "c@initech.test")
	requireTwoFactor(t, store, &mine, a)
	requireTwoFactor(t, store, &other, c)
	turnTwoFactorOn(t, store, b)

	testutil.LoginAs(t, srv, client, email, pw)
	assert.Equal(t, map[string]string{
		email:           "off",
		"a@globex.test": "required",
		"b@globex.test": "on",
	}, twoFactorOf(t, client, srv.URL))
}
