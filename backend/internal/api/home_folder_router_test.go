package api_test

// The New accounts setting's own folder through the server's own wiring
// (task #400): the router registers the file manager as the maker
// (auth.RegisterHomeFolderMaker), and an account a provider opens, or a
// sign-up through /api/auth/register, gets its folder ON THE STORAGE, made by
// Manager.EnsureFolder; GET /api/files/capabilities then names it
// (`home_folder`) for the explorer to show as "My folder". A storage that
// cannot make it leaves the sign-in open, the folder owed and the audit saying
// why.
//
// ⚠ The providers hold one wrapping of the store (identitystore) and the
// handlers another (tenantstore over it): the maker is found through
// db.Innermost. Keyed by the handlers' store alone, a provider's first sign-in
// would have found no maker and made no folder, with every catalogue-only
// test still green.
//
// RED PROOF (before this): the setting had no folder; nothing was made.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// homeFolderServer is a test server whose storages are real local folders,
// made by the server's own file manager.
func homeFolderServer(t *testing.T) (*httptest.Server, *http.Client, db.Store) {
	t.Helper()
	t.Cleanup(perm.Invalidate)
	return testutil.NewTestServerWith(t, func(*config.Config) {}, func(d *api.Deps) {
		st := d.Store
		d.StorageResolver = func(id int64) (storage.Driver, error) {
			row, err := st.GetStorage(context.Background(), id)
			if err != nil || row == nil {
				return nil, fmt.Errorf("unknown storage %d", id)
			}
			var cfg map[string]any
			if err := json.Unmarshal(row.ConfigJSON, &cfg); err != nil {
				return nil, err
			}
			drv := &local.Driver{}
			if err := drv.Init(context.Background(), cfg); err != nil {
				return nil, err
			}
			return drv, nil
		}
	})
}

// homeFolderStorage is an access-controlled local storage at root.
func homeFolderStorage(t *testing.T, store db.Store, name, root string) *model.Storage {
	t.Helper()
	cfg, err := json.Marshal(map[string]string{"root": root})
	require.NoError(t, err)
	st, err := store.CreateStorage(context.Background(), &model.Storage{
		Name: name, Driver: "local", MountPath: "/" + name, ConfigJSON: cfg,
		SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true, RBACEnabled: true,
	})
	require.NoError(t, err)
	return st
}

// homeFoldersIn switches the New accounts setting's own folder on, in
// <st>/People.
func homeFoldersIn(t *testing.T, store db.Store, st *model.Storage) {
	t.Helper()
	ctx := context.Background()
	sa, bad := auth.CleanStartingAccess(ctx, store, auth.StartingAccess{NewAccountAccess: auth.NewAccountAccess{
		Folder: &auth.NewAccountFolder{StorageID: st.ID, Parent: "People"},
	}})
	require.Nil(t, bad)
	require.NoError(t, auth.WriteStartingAccess(ctx, store, sa))
}

// openSignUp opens registration with no approval and no confirmation.
func openSignUp(t *testing.T, store db.Store) {
	t.Helper()
	for _, kv := range []struct {
		spec dbsetting.BoolSpec
		on   bool
	}{{auth.RegistrationSetting, true}, {auth.RegistrationApprovalSetting, false}, {auth.RegistrationVerifySetting, false}} {
		require.NoError(t, store.UpsertSetting(context.Background(), kv.spec.Key, dbsetting.FormatBool(kv.on)))
	}
}

const homeFolderPassword = "a-long-enough-password"

// signUp opens an account through POST /api/auth/register.
func signUp(t *testing.T, srv *httptest.Server, client *http.Client, store db.Store, email string) *model.User {
	t.Helper()
	resp, err := client.Post(srv.URL+"/api/auth/register", "application/json",
		strings.NewReader(`{"email":"`+email+`","password":"`+homeFolderPassword+`"}`))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	u, err := store.GetUserByEmail(context.Background(), email)
	require.NoError(t, err)
	return u
}

type homeFolderCaps struct {
	HomeFolder  string            `json:"home_folder"`
	HomeFolders map[string]string `json:"home_folders"`
}

// capsAs is GET /api/files/capabilities for a fresh session of email.
func capsAs(t *testing.T, srv *httptest.Server, email, password string) homeFolderCaps {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	c := &http.Client{Jar: jar}
	testutil.LoginAs(t, srv, c, email, password)
	resp, err := c.Get(srv.URL + "/api/files/capabilities")
	require.NoError(t, err)
	var caps homeFolderCaps
	testutil.ReadJSON(t, resp, &caps)
	_ = resp.Body.Close()
	return caps
}

func TestHomeFolder_MadeOnTheStorageByTheServersFileManager(t *testing.T) {
	ctx := context.Background()
	srv, client, store := homeFolderServer(t)
	// What the providers hold in internal/server.New.
	providers := store.(db.Unwrapper).Unwrap()

	mkStorage := func(name, root string) *model.Storage { return homeFolderStorage(t, store, name, root) }
	useFolderOn := func(st *model.Storage) { homeFoldersIn(t, store, st) }
	open := func(email string) *model.User {
		u, err := auth.ProvisionFirstLogin(ctx, providers, auth.FirstLogin{
			Driver: "ldap", Identifier: email, Email: email, Role: model.RoleUser,
			Policy: auth.FirstLoginPolicy{AutoCreate: true},
		})
		require.NoError(t, err, "the sign-in goes on")
		return u
	}

	root := t.TempDir()
	team := mkStorage("team", root)
	useFolderOn(team)
	u := open("ada@example.test")
	uid, err := store.EnsureUserUID(ctx, u.ID)
	require.NoError(t, err)
	fi, err := os.Stat(filepath.Join(root, "People", uid))
	require.NoError(t, err, "the folder is on the storage")
	assert.True(t, fi.IsDir())
	n := auth.HomeFolderOf(ctx, store, u.ID)
	require.NotNil(t, n)
	assert.Equal(t, "/People/"+uid, n.Path)
	gs, err := store.ListFileGrantsByStorageUser(ctx, team.ID, u.ID)
	require.NoError(t, err)
	require.Len(t, gs, 1)
	assert.Equal(t, "People/"+uid, gs[0].PathPrefix)
	assert.Equal(t, model.GrantOwner, gs[0].Level)

	// Open registration through the routes, then a password sign-in: the
	// explorer is told which folder is the person's own (capabilities
	// `home_folder`), to show it as "My folder".
	openSignUp(t, store)
	cem := signUp(t, srv, client, store, "cem@example.test")
	cemUID, err := store.EnsureUserUID(ctx, cem.ID)
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(root, "People", cemUID))
	require.NoError(t, err, "made by the sign-up")
	caps := capsAs(t, srv, "cem@example.test", homeFolderPassword)
	assert.Equal(t, "team://People/"+cemUID, caps.HomeFolder)
	assert.Empty(t, caps.HomeFolders, "nobody else's folder is told to a person who cannot see it")

	// A storage that cannot make it (its root is a file): the account opens,
	// the folder stays owed, the audit says why.
	file := filepath.Join(t.TempDir(), "not-a-folder")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	broken := mkStorage("broken", file)
	useFolderOn(broken)
	v := open("bea@example.test")
	assert.Nil(t, auth.HomeFolderOf(ctx, store, v.ID))
	due, err := store.UserHomeFolderDue(ctx, v.ID)
	require.NoError(t, err)
	assert.True(t, due)
	rows, err := store.ListAuditRecent(ctx, 50)
	require.NoError(t, err)
	var failed bool
	for _, r := range rows {
		failed = failed || (r.Action == auth.AuditActionHomeFolderFailed && r.TargetID == fmt.Sprint(v.ID))
	}
	assert.True(t, failed, "audited")
}

// Other people's own folders are named after their owners (capabilities
// `home_folders`), and only to a caller each folder appears to: an
// administrator, someone it (or something inside it) is shared with. Found
// by the link, never by a name; a deleted account's folder stays on the
// storage and is no longer named.
//
// RED PROOF (before this): capabilities carried no `home_folders`; an
// administrator saw every folder by its uid.
func TestHomeFolder_OthersFoldersAreNamedOnlyToWhoCanSeeThem(t *testing.T) {
	ctx := context.Background()
	srv, client, store := homeFolderServer(t)
	root := t.TempDir()
	team := homeFolderStorage(t, store, "team", root)
	homeFoldersIn(t, store, team)
	openSignUp(t, store)

	ada := signUp(t, srv, client, store, "ada@example.test")
	bob := signUp(t, srv, client, store, "bob@example.test")
	cem := signUp(t, srv, client, store, "cem@example.test")
	require.NoError(t, store.UpdateUserDisplayName(ctx, ada.ID, "Ada Lovelace"))
	wire := map[int64]string{}
	label := map[int64]string{}
	for _, u := range []*model.User{ada, bob, cem} {
		uid, err := store.EnsureUserUID(ctx, u.ID)
		require.NoError(t, err)
		wire[u.ID] = "team://People/" + uid
		fresh, err := store.GetUser(ctx, u.ID)
		require.NoError(t, err)
		label[u.ID] = fresh.Label()
	}
	require.Equal(t, "Ada Lovelace", label[ada.ID])

	adminEmail, adminPassword := testutil.SeedAdmin(t, store)
	caps := capsAs(t, srv, adminEmail, adminPassword)
	assert.Empty(t, caps.HomeFolder, "the administrator has no folder of its own")
	assert.Equal(t, map[string]string{wire[ada.ID]: "Ada Lovelace", wire[bob.ID]: label[bob.ID], wire[cem.ID]: label[cem.ID]},
		caps.HomeFolders, "an administrator reads every folder by its owner's name")

	caps = capsAs(t, srv, "bob@example.test", homeFolderPassword)
	assert.Equal(t, wire[bob.ID], caps.HomeFolder)
	assert.Empty(t, caps.HomeFolders, "nothing about a folder Bob cannot see, not even that it exists")

	// Shared with Bob: Ada's folder appears to him, by her name; Cem's still
	// does not.
	_, err := store.CreateFileGrant(ctx, &model.FileGrant{
		StorageID: team.ID, PathPrefix: strings.TrimPrefix(wire[ada.ID], "team://"), IsDir: true,
		UserID: bob.ID, Level: model.GrantViewer,
	})
	require.NoError(t, err)
	caps = capsAs(t, srv, "bob@example.test", homeFolderPassword)
	assert.Equal(t, map[string]string{wire[ada.ID]: "Ada Lovelace"}, caps.HomeFolders)

	// Something inside Bob's folder shared with Cem: the folder appears to
	// her on the way to it, by its owner's name.
	_, err = store.CreateFileGrant(ctx, &model.FileGrant{
		StorageID: team.ID, PathPrefix: strings.TrimPrefix(wire[bob.ID], "team://") + "/Reports", IsDir: true,
		UserID: cem.ID, Level: model.GrantViewer,
	})
	require.NoError(t, err)
	caps = capsAs(t, srv, "cem@example.test", homeFolderPassword)
	assert.Equal(t, map[string]string{wire[bob.ID]: label[bob.ID]}, caps.HomeFolders)

	// A deleted account: the folder stays where it is, and is no longer
	// named (the link went with the account).
	require.NoError(t, store.DeleteUser(ctx, ada.ID))
	_, err = os.Stat(filepath.Join(root, strings.TrimPrefix(wire[ada.ID], "team://")))
	require.NoError(t, err, "the folder outlives the account")
	caps = capsAs(t, srv, adminEmail, adminPassword)
	assert.NotContains(t, caps.HomeFolders, wire[ada.ID])
	assert.Equal(t, label[bob.ID], caps.HomeFolders[wire[bob.ID]])
}
