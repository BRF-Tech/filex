package handlers_test

// A changed password and the devices signed in to the account
// (auth.SignOutDevices): the person is asked, an administrator's reset does it
// always, and three things are never touched - the device that asks, the keys
// the person made by hand, and anybody else's.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

const changedPW = "Another-Passw0rd-1"

// deviceAccount is a person with two connected devices, a folder key the first
// one made for itself and a key made by hand.
type deviceAccount struct {
	browser        *http.Client
	uid            int64
	email          string
	phone, desk    string
	folder, byHand string
}

func newDeviceAccount(t *testing.T, base string, store db.Store, email string) *deviceAccount {
	t.Helper()
	a := &deviceAccount{email: email}
	a.browser, a.uid, _ = desktopSession(t, base, store, model.RoleUser, email)
	a.phone = pairLabelled(t, base, a.browser, "filex Android - Pixel 8")
	a.desk = pairLabelled(t, base, a.browser, "filex desktop - Windows")
	a.folder = mintWith(t, base, a.phone, `{"label":"Camera","scopes":"read,write","for_device":true}`)
	a.byHand = mintWith(t, base, a.desk, `{"label":"backup script","scopes":"read"}`)
	return a
}

// mintWith makes a key with POST /api/tokens, called with another key.
func mintWith(t *testing.T, base, token, body string) string {
	t.Helper()
	st, out := callWithToken(t, http.MethodPost, base+"/api/tokens", token, body)
	require.Equal(t, http.StatusCreated, st, out)
	var made struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &made))
	require.NotEmpty(t, made.Token)
	return made.Token
}

// opens is what a request with the key answers: 200 or 401.
func opens(t *testing.T, base, token string) int {
	t.Helper()
	st, _ := bearerCall(t, http.MethodGet, base+"/api/auth/me", token)
	return st
}

func TestPasswordChange_SignsTheDevicesOut(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	a := newDeviceAccount(t, srv.URL, store, "pw-devices@test.local")
	other := newDeviceAccount(t, srv.URL, store, "pw-other@test.local")
	elsewhere := signInAgain(t, srv.URL, a.email)
	for _, name := range []string{"laptop", "switched off"} {
		k, err := store.CreateSSHPublicKey(context.Background(), &model.SSHPublicKey{UserID: a.uid, Name: name, Fingerprint: "fp-" + name, PublicKey: "ssh-ed25519 " + name})
		require.NoError(t, err)
		if name == "switched off" {
			require.NoError(t, store.SetSSHPublicKeyDisabled(context.Background(), k.ID, true))
		}
	}

	st, out := browserCall(t, a.browser, http.MethodPost, srv.URL+"/api/auth/password",
		`{"current_password":"`+desktopPW+`","new_password":"`+changedPW+`","sign_out_devices":true}`)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.EqualValues(t, 2, out["devices_signed_out"], "the folder's key is not a device of its own")
	assert.EqualValues(t, 1, out["keys_left"])
	assert.EqualValues(t, 1, out["ssh_keys_left"], "said apart, and only the one that opens something")

	assert.Equal(t, http.StatusUnauthorized, opens(t, srv.URL, a.phone))
	assert.Equal(t, http.StatusUnauthorized, opens(t, srv.URL, a.desk))
	assert.Equal(t, http.StatusUnauthorized, opens(t, srv.URL, a.folder), "a kept folder goes on syncing with a key the phone made")
	assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.byHand), "a key made by hand is said, not ended")

	st, _ = browserCall(t, a.browser, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, http.StatusOK, st, "the browser that changed it stays signed in")
	st, _ = browserCall(t, elsewhere, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, http.StatusUnauthorized, st)

	for name, key := range map[string]string{"phone": other.phone, "desktop": other.desk, "folder": other.folder, "by hand": other.byHand} {
		assert.Equal(t, http.StatusOK, opens(t, srv.URL, key), "somebody else's %s", name)
	}
}

func TestPasswordChange_LeavesTheDevicesWhenNotAsked(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	for name, field := range map[string]string{"left out": "", "unticked": `,"sign_out_devices":false`} {
		t.Run(name, func(t *testing.T) {
			a := newDeviceAccount(t, srv.URL, store, "pw-keep-"+strconv.Itoa(len(field))+"@test.local")
			st, out := browserCall(t, a.browser, http.MethodPost, srv.URL+"/api/auth/password",
				`{"current_password":"`+desktopPW+`","new_password":"`+changedPW+`"`+field+`}`)
			require.Equal(t, http.StatusOK, st, "%v", out)
			assert.Equal(t, map[string]any{"ok": true}, out)
			for _, key := range []string{a.phone, a.desk, a.folder, a.byHand} {
				assert.Equal(t, http.StatusOK, opens(t, srv.URL, key))
			}
		})
	}
}

// One device ended by itself - "Disconnect" under Devices, "Sign out" in the app,
// an administrator removing its key - takes the keys that app made for the
// folders it keeps with it, and nothing else.
func TestDisconnect_TheFoldersKeysEndWithTheDevice(t *testing.T) {
	srv, admin, store := testutil.NewTestServer(t)
	email, password := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, admin, email, password)

	for i, way := range []struct {
		name string
		end  func(t *testing.T, a *deviceAccount, phone string) int
	}{
		{"disconnect", func(t *testing.T, a *deviceAccount, phone string) int {
			st, _ := browserCall(t, a.browser, http.MethodDelete, srv.URL+"/api/tokens/"+phone, "")
			return st
		}},
		{"sign out in the app", func(t *testing.T, a *deviceAccount, _ string) int {
			st, _ := bearerCall(t, http.MethodDelete, srv.URL+"/api/auth/token", a.phone)
			return st
		}},
		{"an administrator", func(t *testing.T, _ *deviceAccount, phone string) int {
			st, _ := browserCall(t, admin, http.MethodDelete, srv.URL+"/api/admin/ai-tokens/"+phone, "")
			return st
		}},
	} {
		t.Run(way.name, func(t *testing.T) {
			a := newDeviceAccount(t, srv.URL, store, "lost-phone-"+strconv.Itoa(i)+"@test.local")
			other := newDeviceAccount(t, srv.URL, store, "lost-other-"+strconv.Itoa(i)+"@test.local")
			deskFolder := mintWith(t, srv.URL, a.desk, `{"label":"Work","scopes":"read","for_device":true}`)
			phone := ""
			for _, k := range tokensOf(t, store, a.uid) {
				if k.Label == "filex Android - Pixel 8" {
					phone = strconv.FormatInt(k.ID, 10)
				}
			}
			require.NotEmpty(t, phone)
			require.Equal(t, http.StatusOK, way.end(t, a, phone))

			assert.Equal(t, http.StatusUnauthorized, opens(t, srv.URL, a.phone))
			assert.Equal(t, http.StatusUnauthorized, opens(t, srv.URL, a.folder), "a lost phone goes on syncing with it")
			for name, key := range map[string]string{
				"the other device": a.desk, "its folder": deskFolder, "the key made by hand": a.byHand,
				"somebody else's phone": other.phone, "and folder": other.folder,
			} {
				assert.Equal(t, http.StatusOK, opens(t, srv.URL, key), name)
			}
		})
	}
}

// A wrong old password changes nothing and signs nobody out.
func TestPasswordChange_ARefusalSignsNobodyOut(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	a := newDeviceAccount(t, srv.URL, store, "pw-wrong@test.local")
	st, _ := browserCall(t, a.browser, http.MethodPost, srv.URL+"/api/auth/password",
		`{"current_password":"not-it-at-all","new_password":"`+changedPW+`","sign_out_devices":true}`)
	assert.Equal(t, http.StatusUnauthorized, st)
	assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.phone))
	assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.folder))
}

// The device the password is changed on stays signed in, with the keys it made
// for itself; the other ones and every browser are out.
func TestPasswordChange_TheDeviceThatAsksStays(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	a := newDeviceAccount(t, srv.URL, store, "pw-own@test.local")
	st, out := callWithToken(t, http.MethodPost, srv.URL+"/api/auth/password", a.phone,
		`{"current_password":"`+desktopPW+`","new_password":"`+changedPW+`","sign_out_devices":true}`)
	require.Equal(t, http.StatusOK, st, out)
	assert.Contains(t, out, `"devices_signed_out":1`)
	assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.phone))
	assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.folder))
	assert.Equal(t, http.StatusUnauthorized, opens(t, srv.URL, a.desk))
	st, _ = browserCall(t, a.browser, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, http.StatusUnauthorized, st)
}

// `for_device` is believed only from a device's own key.
func TestTokenForDevice_OnlyFromADevice(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "for-device@test.local")
	st, out := browserCall(t, c, http.MethodPost, srv.URL+"/api/tokens", `{"label":"browser","scopes":"read","for_device":true}`)
	require.Equal(t, http.StatusCreated, st, "%v", out)
	plain, _ := seedScopedToken(t, store, uid, model.TokenKindUser, "read,write", "cli")
	mintWith(t, srv.URL, plain, `{"label":"from a key","scopes":"read","for_device":true}`)
	phone := pairLabelled(t, srv.URL, c, "phone")
	folder := mintWith(t, srv.URL, phone, `{"label":"folder","scopes":"read,write","for_device":true}`)
	mintWith(t, srv.URL, folder, `{"label":"from the folder","scopes":"read","for_device":true}`)

	var device int64
	made := map[string]int64{}
	for _, tok := range tokensOf(t, store, uid) {
		made[tok.Label] = tok.DeviceTokenID
		if tok.Source == model.TokenSourceDesktop {
			device = tok.ID
		}
	}
	require.NotZero(t, device)
	assert.Equal(t, map[string]int64{
		"browser": 0, "cli": 0, "from a key": 0, "phone": 0, "folder": device, "from the folder": device,
	}, made)
}

// A sign-in allowed before the password changed is not collected after it.
func TestDesktopPairing_EndsWithThePassword(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "pw-parked@test.local")
	verifier := "desktop-verifier-" + randToken(t)
	sum := sha256.Sum256([]byte(verifier))
	state := "state-" + randToken(t)
	st, parked := browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/desktop/complete",
		`{"state":"`+state+`","challenge":"`+base64.RawURLEncoding.EncodeToString(sum[:])+`","label":"filex desktop"}`)
	require.Equal(t, http.StatusOK, st, "%v", parked)
	st, out := browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/password",
		`{"current_password":"`+desktopPW+`","new_password":"`+changedPW+`","sign_out_devices":true}`)
	require.Equal(t, http.StatusOK, st, "%v", out)
	st, out = browserCall(t, &http.Client{}, http.MethodPost, srv.URL+"/api/auth/desktop/exchange",
		`{"state":"`+state+`","code":"`+parked["code"].(string)+`","verifier":"`+verifier+`"}`)
	assert.Equal(t, http.StatusForbidden, st, "%v", out)
	assert.Empty(t, tokensOf(t, store, uid))
}

// A password an administrator sets signs the account out everywhere, whether it
// is a reset or a value they chose; the one it already has does nothing.
func TestAdminPassword_SignsTheAccountOutEverywhere(t *testing.T) {
	srv, admin, store := testutil.NewTestServer(t)
	email, password := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, admin, email, password)

	for _, way := range []struct {
		name, method, path, body string
		out                      bool
	}{
		{"reset", http.MethodPost, "/reset-password", "", true},
		{"set", http.MethodPatch, "", `{"password":"` + changedPW + `"}`, true},
		{"the same again", http.MethodPatch, "", `{"password":"` + desktopPW + `"}`, false},
	} {
		t.Run(way.name, func(t *testing.T) {
			a := newDeviceAccount(t, srv.URL, store, "pw-admin-"+randToken(t)[:8]+"@test.local")
			other := newDeviceAccount(t, srv.URL, store, "pw-admin-"+randToken(t)[:8]+"@test.local")
			st, out := browserCall(t, admin, way.method,
				srv.URL+"/api/admin/users/"+strconv.FormatInt(a.uid, 10)+way.path, way.body)
			require.Equal(t, http.StatusOK, st, "%v", out)
			if way.name == "reset" {
				assert.EqualValues(t, 2, out["devices_signed_out"])
				assert.EqualValues(t, 1, out["keys_left"])
				assert.EqualValues(t, 0, out["ssh_keys_left"])
			}
			want := http.StatusOK
			if way.out {
				want = http.StatusUnauthorized
			}
			for _, key := range []string{a.phone, a.desk, a.folder} {
				assert.Equal(t, want, opens(t, srv.URL, key))
			}
			st, _ = browserCall(t, a.browser, http.MethodGet, srv.URL+"/api/auth/me", "")
			assert.Equal(t, want, st, "their browser")
			assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.byHand))
			assert.Equal(t, http.StatusOK, opens(t, srv.URL, other.phone))
		})
	}
	st, _ := browserCall(t, admin, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, http.StatusOK, st, "the administrator")

	// Their own password, on the same page: they stay where they are.
	me, err := store.GetUserByEmail(context.Background(), email)
	require.NoError(t, err)
	st, out := browserCall(t, admin, http.MethodPatch, srv.URL+"/api/admin/users/"+strconv.FormatInt(me.ID, 10),
		`{"password":"`+changedPW+`"}`)
	require.Equal(t, http.StatusOK, st, "%v", out)
	st, _ = browserCall(t, admin, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, http.StatusOK, st)
}
