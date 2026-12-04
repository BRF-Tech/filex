package handlers_test

// Admin → Settings → New accounts (task #400): the switches of open
// registration and what a new account starts with, the warning when that is
// no storage at all, and the same summary on Admin → Identity providers.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/tenant"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

type newAccountsAnswer struct {
	Registration struct {
		Enabled     bool `json:"enabled"`
		Approval    bool `json:"approval"`
		VerifyEmail bool `json:"verify_email"`
	} `json:"registration"`
	MailReady     bool                   `json:"mail_ready"`
	PasswordLogin bool                   `json:"password_login"`
	Role          string                 `json:"role"`
	Groups        []int64                `json:"groups"`
	Access        []auth.NewAccountGrant `json:"access"`
	Folder        *auth.NewAccountFolder `json:"folder"`
	Summary       struct {
		Role struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
			Name  string `json:"name"`
		} `json:"role"`
		Groups []struct {
			Name string `json:"name"`
		} `json:"groups"`
		Access []struct {
			StorageName string `json:"storage_name"`
			Path        string `json:"path"`
			Level       string `json:"level"`
		} `json:"access"`
		Folder *struct {
			StorageName string `json:"storage_name"`
			Parent      string `json:"parent"`
		} `json:"folder"`
		RBACStorages int  `json:"rbac_storages"`
		Warn         bool `json:"warn"`
	} `json:"summary"`
}

func callNewAccounts(t *testing.T, h *handlers.NewAccounts, method, body string, ctx context.Context) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/admin/new-accounts", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Accept-Language", "tr")
	rec := httptest.NewRecorder()
	if method == http.MethodGet {
		h.Get(rec, req)
	} else {
		h.Put(rec, req)
	}
	return rec
}

func TestNewAccounts_SavesAndSummarizes(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	reg := handlers.NewRegistration(store)
	h := handlers.NewNewAccounts(store, reg)
	team, err := store.CreateGroup(ctx, &model.Group{Name: "Team"})
	require.NoError(t, err)
	admins, err := store.CreateGroup(ctx, &model.Group{Name: "Admins", GivesAdmin: true})
	require.NoError(t, err)
	synced, err := store.CreateGroup(ctx, &model.Group{Name: "Engineering"})
	require.NoError(t, err)
	require.NoError(t, store.SetGroupDirectory(ctx, synced.ID, "ldap:eng", "Engineering", ""))
	docs := seedStorageFor(t, store, 1, "docs")
	docs.RBACEnabled = true
	require.NoError(t, store.UpdateStorage(ctx, docs))

	var got newAccountsAnswer
	rec := callNewAccounts(t, h, http.MethodGet, "", ctx)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.False(t, got.Registration.Enabled, "sign-up is off by default")
	assert.True(t, got.Registration.Approval, "approval is on by default")
	assert.True(t, got.Registration.VerifyEmail, "verification is on by default")
	assert.Equal(t, "", got.Role, "the built-in Standard user")
	assert.Equal(t, "builtin", got.Summary.Role.Kind)
	assert.Equal(t, 1, got.Summary.RBACStorages)
	assert.True(t, got.Summary.Warn, "nothing chosen while a storage has access control on: a new account starts with no storage")

	rec = callNewAccounts(t, h, http.MethodPut, `{"groups":[`+itoa64(admins.ID)+`]}`, ctx)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	var refusal struct {
		Field, Code, Message string
		Index                *int
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refusal))
	assert.Equal(t, "groups", refusal.Field)
	assert.Equal(t, "admin_group", refusal.Code)
	require.NotNil(t, refusal.Index)
	assert.Equal(t, "Bu grup üyelerini yönetici yapar: yeni bir hesap bu grupla başlayamaz.", refusal.Message, "in the reader's language")

	// A group a directory sync keeps is not offered on the page, and the API
	// refuses it the same way: its members are the directory's to decide.
	rec = callNewAccounts(t, h, http.MethodPut, `{"groups":[`+itoa64(team.ID)+`,`+itoa64(synced.ID)+`]}`, ctx)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	refusal.Index = nil
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refusal))
	assert.Equal(t, "groups", refusal.Field)
	assert.Equal(t, "directory_group", refusal.Code)
	require.NotNil(t, refusal.Index)
	assert.Equal(t, 1, *refusal.Index, "the row the page marks")
	assert.Equal(t, "Bu grup bir dizinden geliyor ve üyelerini dizin senkronu belirler: yeni bir hesap bu grupla başlayamaz.", refusal.Message)
	rec = callNewAccounts(t, h, http.MethodGet, "", ctx)
	got = newAccountsAnswer{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Empty(t, got.Groups, "a refused choice saves nothing")

	rec = callNewAccounts(t, h, http.MethodPut, `{"registration":{"enabled":true,"approval":false,"verify_email":true},"role":"viewer",`+
		`"groups":[`+itoa64(team.ID)+`],"access":[{"storage_id":`+itoa64(docs.ID)+`,"path":"/Shared/","level":"editor"}]}`, ctx)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = newAccountsAnswer{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.True(t, got.Registration.Enabled)
	assert.False(t, got.Registration.Approval)
	assert.Equal(t, "viewer", got.Role)
	assert.Equal(t, []int64{team.ID}, got.Groups)
	assert.Equal(t, []auth.NewAccountGrant{{StorageID: docs.ID, Path: "Shared", Level: "editor"}}, got.Access)
	assert.False(t, got.Summary.Warn)
	require.Len(t, got.Summary.Groups, 1)
	assert.Equal(t, "Team", got.Summary.Groups[0].Name)
	require.Len(t, got.Summary.Access, 1)
	assert.Equal(t, "docs", got.Summary.Access[0].StorageName)
	assert.True(t, auth.RegistrationSetting.Resolve(ctx, store), "the switch is the setting the sign-up reads")

	// A part left out of the body keeps what is stored.
	rec = callNewAccounts(t, h, http.MethodPut, `{"role":""}`, ctx)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = newAccountsAnswer{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "", got.Role)
	assert.Equal(t, []int64{team.ID}, got.Groups)
	assert.True(t, got.Registration.Enabled)

	t.Run("own folder", func(t *testing.T) {
		off := seedStorageFor(t, store, 1, "open")
		rec := callNewAccounts(t, h, http.MethodPut, `{"folder":{"storage_id":`+itoa64(off.ID)+`,"parent":"People"}}`, ctx)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		var refusal struct {
			Field, Code, Message string
			Index                *int
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refusal))
		assert.Equal(t, "folder", refusal.Field)
		assert.Equal(t, "rbac_off", refusal.Code, "a storage every account reaches holds nobody's own folder")
		assert.Nil(t, refusal.Index)
		assert.Contains(t, refusal.Message, "Erişim denetimi açık bir depo seçin")

		// Only the own folder: no group, no access, and no warning.
		rec = callNewAccounts(t, h, http.MethodPut, `{"groups":[],"access":[],"folder":{"storage_id":`+itoa64(docs.ID)+`,"parent":"/People//"}}`, ctx)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		got := newAccountsAnswer{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.Equal(t, &auth.NewAccountFolder{StorageID: docs.ID, Parent: "People"}, got.Folder)
		require.NotNil(t, got.Summary.Folder)
		assert.Equal(t, "docs", got.Summary.Folder.StorageName)
		assert.Equal(t, "People", got.Summary.Folder.Parent)
		assert.False(t, got.Summary.Warn, "a folder of its own is a storage the account reaches")

		// Left out: kept. null: switched off, and the warning is back.
		rec = callNewAccounts(t, h, http.MethodPut, `{"role":""}`, ctx)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		got = newAccountsAnswer{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.NotNil(t, got.Folder)
		rec = callNewAccounts(t, h, http.MethodPut, `{"folder":null}`, ctx)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		got = newAccountsAnswer{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.Nil(t, got.Folder)
		assert.Nil(t, got.Summary.Folder)
		assert.True(t, got.Summary.Warn)
	})

	// A stored group a new account can no longer start in (a hand-edited row,
	// a group a directory took over since) is not in the summary: the account
	// would not join it.
	raw, err := json.Marshal(auth.NewAccountAccess{Groups: []int64{team.ID, synced.ID, admins.ID}, Access: []auth.NewAccountGrant{}})
	require.NoError(t, err)
	require.NoError(t, store.UpsertSetting(ctx, auth.NewAccountAccessKey, string(raw)))
	rec = callNewAccounts(t, h, http.MethodGet, "", ctx)
	got = newAccountsAnswer{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.Summary.Groups, 1)
	assert.Equal(t, "Team", got.Summary.Groups[0].Name)
}

func TestNewAccounts_TheInstallsSettingOnly(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	h := handlers.NewNewAccounts(store, handlers.NewRegistration(store))
	ctx := tenant.WithScope(context.Background(), &tenant.Scope{ProviderID: 7})
	rec := callNewAccounts(t, h, http.MethodGet, "", ctx)
	assert.Equal(t, http.StatusForbidden, rec.Code, "a tenant's administrator does not set the install's new accounts")
	rec = callNewAccounts(t, h, http.MethodPut, `{"role":"viewer"}`, ctx)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// The routes: the capabilities say whether the sign-in page offers sign-up,
// the sign-up answers 403 while it is closed, and Identity providers carries
// the same summary as the card (routes.go wires all three to one Registration).
func TestNewAccounts_ThroughTheRoutes(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	ctx := context.Background()
	open := func() bool {
		resp, err := client.Get(srv.URL + "/api/capabilities")
		require.NoError(t, err)
		var body struct {
			Registration struct {
				Open bool `json:"open"`
			} `json:"registration"`
		}
		testutil.ReadJSON(t, resp, &body)
		return body.Registration.Open
	}
	register := func() int {
		resp, err := client.Post(srv.URL+"/api/auth/register", "application/json",
			strings.NewReader(`{"email":"someone@example.com","password":"long enough pw"}`))
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}

	assert.False(t, open(), "closed by default")
	assert.Equal(t, http.StatusForbidden, register())
	require.NoError(t, store.UpsertSetting(ctx, auth.RegistrationSetting.Key, "true"))
	assert.True(t, open())
	assert.Equal(t, http.StatusOK, register())

	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	resp, err := client.Get(srv.URL + "/api/admin/auth-providers")
	require.NoError(t, err)
	var providers struct {
		NewAccounts *struct {
			Role struct {
				Kind string `json:"kind"`
			} `json:"role"`
		} `json:"new_accounts"`
	}
	testutil.ReadJSON(t, resp, &providers)
	require.NotNil(t, providers.NewAccounts, "Identity providers says what a new account starts with")
	assert.Equal(t, "builtin", providers.NewAccounts.Role.Kind)

	resp, err = client.Get(srv.URL + "/api/admin/new-accounts")
	require.NoError(t, err)
	var got newAccountsAnswer
	testutil.ReadJSON(t, resp, &got)
	assert.True(t, got.Registration.Enabled)
	assert.True(t, got.PasswordLogin)
}
