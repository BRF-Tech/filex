package handlers_test

// What a password or two-factor reset reaches beyond the next request: the
// sockets the ended sign-ins had open, the grants still in flight, and - when
// the administrator asks for it - everything else that opens the account.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// resets are the two an administrator makes, each with the body more adds to.
func resets(t *testing.T, base string, admin *http.Client, store db.Store) map[string]func(uid int64, more string) map[string]any {
	t.Helper()
	post := func(uid int64, what, body string) map[string]any {
		t.Helper()
		st, out := browserCall(t, admin, http.MethodPost, fmt.Sprintf("%s/api/admin/users/%d/%s", base, uid, what), body)
		require.Equal(t, http.StatusOK, st, "%v", out)
		return out
	}
	return map[string]func(int64, string) map[string]any{
		"password": func(uid int64, more string) map[string]any { return post(uid, "reset-password", `{"x":0`+more+`}`) },
		"two-factor": func(uid int64, more string) map[string]any {
			return post(uid, "reset-2fa", `{"current_password":"`+desktopPW+`"`+more+`}`)
		},
	}
}

func socketTicket(t *testing.T, base string, c *http.Client) string {
	t.Helper()
	st, out := browserCall(t, c, http.MethodPost, base+"/api/files/ws-ticket", "")
	require.Equal(t, http.StatusOK, st, "%v", out)
	return out["ticket"].(string)
}

// A socket ends with the sign-in it was opened with, whichever door it came
// by; a ticket not used yet opens nothing any more; a key that goes on working
// keeps its socket.
func TestReset_TheOpenSocketsEndWithTheSignIn(t *testing.T) {
	// Longer than the test waits: the reset itself closes them.
	restore := handlers.SetWSRecheckEvery(time.Minute)
	defer restore()
	srv, _, store := testutil.NewTestServer(t)
	admin, _, _ := desktopSession(t, srv.URL, store, model.RoleAdmin, "admin@sockets.test")
	for name, reset := range resets(t, srv.URL, admin, store) {
		t.Run(name, func(t *testing.T) {
			a := newDeviceAccount(t, srv.URL, store, name+"@sockets.test")
			other := newDeviceAccount(t, srv.URL, store, name+"-other@sockets.test")
			turnTwoFactorOn(t, store, a.uid)
			plain := &http.Client{}
			key := func(k string) http.Header { return http.Header{"X-Filex-Token": {k}} }
			ended := map[string]*websocket.Conn{
				"cookie":        openSocket(t, srv.URL, a.browser, nil, ""),
				"ticket":        openSocket(t, srv.URL, plain, nil, socketTicket(t, srv.URL, a.browser)),
				"desktop's key": openSocket(t, srv.URL, plain, key(a.desk), ""),
			}
			kept := map[string]*websocket.Conn{
				"a key made by hand": openSocket(t, srv.URL, plain, key(a.byHand), ""),
				"somebody else's":    openSocket(t, srv.URL, other.browser, nil, ""),
			}
			for door, conn := range ended {
				stillOpen(t, door, conn)
			}
			unused := socketTicket(t, srv.URL, a.browser)

			reset(a.uid, "")
			for door, conn := range ended {
				closedFor(t, door, conn, "signed_out")
			}
			for door, conn := range kept {
				stillOpen(t, door, conn)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/ws?ticket="+unused, nil)
			if err == nil {
				_ = conn.CloseNow()
			}
			assert.Error(t, err, "a ticket from before the reset opens a socket")
		})
	}
}

// Signing out closes the browser's own socket at once.
func TestSignOut_TheSocketEndsWithTheSession(t *testing.T) {
	restore := handlers.SetWSRecheckEvery(time.Hour)
	defer restore()
	srv, _, store := testutil.NewTestServer(t)
	me, _, _ := desktopSession(t, srv.URL, store, model.RoleUser, "leaves@sockets.test")
	conn := openSocket(t, srv.URL, me, nil, "")
	stillOpen(t, "a session that stands", conn)
	st, out := browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/logout", "")
	require.Less(t, st, 300, "%v", out)
	closedFor(t, "cookie", conn, "signed_out")
}

// A desktop sign-in allowed before the reset and collected after it.
func TestReset_AGrantInFlightMintsNothing(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	admin, _, _ := desktopSession(t, srv.URL, store, model.RoleAdmin, "admin@flight.test")
	for name, reset := range resets(t, srv.URL, admin, store) {
		t.Run(name, func(t *testing.T) {
			me, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, name+"@flight.test")
			turnTwoFactorOn(t, store, uid)
			verifier := "desktop-verifier-" + randToken(t)
			sum := sha256.Sum256([]byte(verifier))
			state := "state-" + randToken(t)
			st, out := browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/desktop/complete",
				`{"state":"`+state+`","challenge":"`+base64.RawURLEncoding.EncodeToString(sum[:])+`","label":"stolen"}`)
			require.Equal(t, http.StatusOK, st, "%v", out)

			reset(uid, "")
			resp, err := http.Post(srv.URL+"/api/auth/desktop/exchange", "application/json",
				strings.NewReader(`{"state":"`+state+`","code":"`+out["code"].(string)+`","verifier":"`+verifier+`"}`))
			require.NoError(t, err)
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			assert.Equal(t, http.StatusForbidden, resp.StatusCode, "%s", raw)
			keys, err := store.ListAPITokensByUser(context.Background(), uid)
			require.NoError(t, err)
			assert.Empty(t, keys)
		})
	}
}

// standing gives the account one of everything that opens it without a
// sign-in, a switched-off SSH key among them.
func standing(t *testing.T, store db.Store, uid int64) {
	t.Helper()
	ctx := context.Background()
	id := fmt.Sprint(uid)
	for _, src := range []string{model.TokenSourceConnect, model.TokenSourceMCPOAuth} {
		_, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: uid, Label: src, TokenHash: "h-" + src + id, Scopes: "read", Source: src})
		require.NoError(t, err)
	}
	for _, name := range []string{"laptop", "off"} {
		k, err := store.CreateSSHPublicKey(ctx, &model.SSHPublicKey{UserID: uid, Name: name, Fingerprint: "fp-" + name + id, PublicKey: "ssh-ed25519 " + name})
		require.NoError(t, err)
		if name == "off" {
			require.NoError(t, store.SetSSHPublicKeyDisabled(ctx, k.ID, true))
		}
	}
	_, err := store.CreateS3AccessKey(ctx, &model.S3AccessKey{UserID: uid, AccessKeyID: "AK" + id, SecretEnc: "x", Label: "rclone"})
	require.NoError(t, err)
	_, err = store.CreateNFSExport(ctx, &model.NFSExport{UserID: uid, Label: "nas", TokenHash: "nfs-" + id})
	require.NoError(t, err)
}

func credentialRows(t *testing.T, store db.Store, uid int64) (keys, ssh, s3, nfs int) {
	t.Helper()
	ctx := context.Background()
	k, err := store.ListAPITokensByUser(ctx, uid)
	require.NoError(t, err)
	h, err := store.ListSSHPublicKeys(ctx, uid)
	require.NoError(t, err)
	s, err := store.ListS3AccessKeys(ctx, uid)
	require.NoError(t, err)
	n, err := store.ListNFSExports(ctx, uid)
	require.NoError(t, err)
	return len(k), len(h), len(s), len(n)
}

func TestReset_EndAllAccess(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	admin, _, _ := desktopSession(t, srv.URL, store, model.RoleAdmin, "admin@all.test")
	action := map[string]string{"password": "user.password_reset", "two-factor": "user.two_factor_reset"}
	for name, reset := range resets(t, srv.URL, admin, store) {
		t.Run(name, func(t *testing.T) {
			a := newDeviceAccount(t, srv.URL, store, name+"@all.test")
			other := newDeviceAccount(t, srv.URL, store, name+"-other@all.test")
			standing(t, store, a.uid)
			standing(t, store, other.uid)
			watch, err := store.CreateAPIToken(context.Background(), &model.APIToken{UserID: a.uid, Label: "w", TokenHash: "w-" + name, Scopes: "watch:1", Source: model.TokenSourceWatch})
			require.NoError(t, err)
			turnTwoFactorOn(t, store, a.uid)
			counts := func() map[string]any {
				st, out := browserCall(t, admin, http.MethodGet, fmt.Sprintf("%s/api/admin/users/%d/standing-access", srv.URL, a.uid), "")
				require.Equal(t, http.StatusOK, st, "%v", out)
				return out
			}
			open := map[string]any{"keys": 3.0, "ssh_keys": 1.0, "s3_keys": 1.0, "nfs_exports": 1.0}
			assert.Equal(t, open, counts())

			// Not asked: they stay, and the answer says how many.
			out := reset(a.uid, "")
			assert.EqualValues(t, 3, out["keys_left"])
			assert.EqualValues(t, 1, out["ssh_keys_left"])
			assert.EqualValues(t, 1, out["s3_keys_left"])
			assert.EqualValues(t, 1, out["nfs_exports_left"])
			assert.NotContains(t, out, "access_ended")
			assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.byHand))
			assert.Equal(t, open, counts())

			turnTwoFactorOn(t, store, a.uid)
			out = reset(a.uid, `,"end_all_access":true`)
			// The switched-off SSH key counts too: it is gone.
			assert.Equal(t, map[string]any{"keys": 3.0, "ssh_keys": 2.0, "s3_keys": 1.0, "nfs_exports": 1.0}, out["access_ended"])
			for _, left := range []string{"keys_left", "ssh_keys_left", "s3_keys_left", "nfs_exports_left"} {
				assert.EqualValues(t, 0, out[left], left)
			}
			assert.Equal(t, http.StatusUnauthorized, opens(t, srv.URL, a.byHand))
			k, ssh, s3, nfs := credentialRows(t, store, a.uid)
			assert.Equal(t, []int{1, 0, 0, 0}, []int{k, ssh, s3, nfs}, "a switched-off key goes too; the storage's watch key stays")
			_, err = store.GetAPITokenByID(context.Background(), watch.ID)
			assert.NoError(t, err)

			k, ssh, s3, nfs = credentialRows(t, store, other.uid)
			assert.Equal(t, []int{6, 2, 1, 1}, []int{k, ssh, s3, nfs}, "somebody else's")

			rows, _, err := store.ListAuditFiltered(context.Background(), nil, action[name], nil, nil, 1, 0)
			require.NoError(t, err)
			require.NotEmpty(t, rows)
			meta, err := json.Marshal(rows[0].Entry.Metadata)
			require.NoError(t, err)
			assert.Contains(t, string(meta), `"access_ended":{`, "the audit row says it")
		})
	}
}

// The person's own change: the browser it is made in stays, the rest ends.
func TestPasswordChange_EndAllAccess(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	a := newDeviceAccount(t, srv.URL, store, "own@all.test")
	standing(t, store, a.uid)
	st, out := browserCall(t, a.browser, http.MethodPost, srv.URL+"/api/auth/password",
		`{"current_password":"`+desktopPW+`","new_password":"`+changedPW+`","end_all_access":true}`)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.EqualValues(t, 2, out["devices_signed_out"])
	k, ssh, s3, nfs := credentialRows(t, store, a.uid)
	assert.Equal(t, []int{0, 0, 0, 0}, []int{k, ssh, s3, nfs})
	st, _ = browserCall(t, a.browser, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, http.StatusOK, st)
}

// A tenant's administrator ends the access of that tenant's people and nobody
// else's, and is not told how much there is of it either.
func TestReset_EndAllAccessStaysInsideTheTenant(t *testing.T) {
	srv, client, store := multiTenantServer(t)
	mineID, email, pass := seedTenant(t, store, "globex", "admin@globex.test", false)
	theirsID, _, _ := seedTenant(t, store, "initech", "admin@initech.test", false)
	member := seedUserIn(t, store, mineID, "member@globex.test")
	stranger := seedUserIn(t, store, theirsID, "member@initech.test")
	for _, id := range []int64{member, stranger} {
		standing(t, store, id)
	}
	testutil.LoginAs(t, srv, client, email, pass)
	at := func(id int64, what string) string { return fmt.Sprintf("%s/api/admin/users/%d/%s", srv.URL, id, what) }
	all := map[string]any{"end_all_access": true}

	st, _ := doJSON(t, client, http.MethodGet, at(stranger, "standing-access"), nil)
	assert.Equal(t, http.StatusNotFound, st)
	st, _ = doJSON(t, client, http.MethodPost, at(stranger, "reset-password"), all)
	assert.Equal(t, http.StatusNotFound, st)
	k, ssh, s3, nfs := credentialRows(t, store, stranger)
	assert.Equal(t, []int{2, 2, 1, 1}, []int{k, ssh, s3, nfs})

	st, out := doJSON(t, client, http.MethodPost, at(member, "reset-password"), all)
	require.Equal(t, http.StatusOK, st, "%v", out)
	k, ssh, s3, nfs = credentialRows(t, store, member)
	assert.Equal(t, []int{0, 0, 0, 0}, []int{k, ssh, s3, nfs})
}

func TestResetPassword_ABodyThatIsNotOneChangesNothing(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	admin, _, _ := desktopSession(t, srv.URL, store, model.RoleAdmin, "admin@body.test")
	a := newDeviceAccount(t, srv.URL, store, "u@body.test")
	at := fmt.Sprintf("%s/api/admin/users/%d/reset-password", srv.URL, a.uid)
	st, _ := browserCall(t, admin, http.MethodPost, at, `{"end_all_access":"yes"}`)
	assert.Equal(t, http.StatusBadRequest, st)
	assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.phone))
	st, _ = browserCall(t, admin, http.MethodPost, at, "")
	assert.Equal(t, http.StatusOK, st, "no body is the plain reset")
}

// pushedTo records a browser that uid's notifications are pushed to, or a
// phone app's (key).
func pushedTo(t *testing.T, store db.Store, uid, key int64, label string) {
	t.Helper()
	_, err := store.SavePushSubscription(context.Background(), &model.PushSubscription{
		UserID: uid, TokenID: key, Kind: model.PushKindWeb, Endpoint: "https://push.test/" + label, EndpointHash: "h-" + label + fmt.Sprint(uid),
		P256dh: "p", Auth: "a", Label: label,
	})
	require.NoError(t, err)
}

func pushLabels(t *testing.T, store db.Store, uid int64) []string {
	t.Helper()
	subs, err := store.ListPushSubscriptions(context.Background(), uid)
	require.NoError(t, err)
	out := []string{}
	for _, s := range subs {
		out = append(out, s.Label)
	}
	return out
}

// A browser that is signed out is not sent the person's notifications any
// more, whatever the reset ends besides. A phone app that goes on working on a
// key made by hand keeps its own until that key goes.
func TestReset_TheBrowsersNotificationsEndWithTheSessions(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	admin, _, _ := desktopSession(t, srv.URL, store, model.RoleAdmin, "admin@pushes.test")
	for name, reset := range resets(t, srv.URL, admin, store) {
		t.Run(name, func(t *testing.T) {
			_, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, name+"@pushes.test")
			_, other, _ := desktopSession(t, srv.URL, store, model.RoleUser, name+"-other@pushes.test")
			turnTwoFactorOn(t, store, uid)
			key, err := store.CreateAPIToken(context.Background(), &model.APIToken{UserID: uid, Label: "phone", TokenHash: "h-phone-" + name, Scopes: "read"})
			require.NoError(t, err)
			pushedTo(t, store, uid, 0, "stolen laptop")
			pushedTo(t, store, uid, 0, "office")
			pushedTo(t, store, uid, key.ID, "phone app")
			pushedTo(t, store, other, 0, "somebody else")

			reset(uid, "")
			assert.Equal(t, []string{"phone app"}, pushLabels(t, store, uid))
			assert.Equal(t, []string{"somebody else"}, pushLabels(t, store, other))

			turnTwoFactorOn(t, store, uid)
			reset(uid, `,"end_all_access":true`)
			assert.Empty(t, pushLabels(t, store, uid))
		})
	}
}

// The person's own change, asked for more or not.
func TestPasswordChange_TheOtherBrowsersNotificationsEnd(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	for name, more := range map[string]string{"plain": "", "devices": `,"sign_out_devices":true`} {
		t.Run(name, func(t *testing.T) {
			me, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, name+"@ownpush.test")
			pushedTo(t, store, uid, 0, "stolen laptop")
			st, out := browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/password",
				`{"current_password":"`+desktopPW+`","new_password":"`+changedPW+`"`+more+`}`)
			require.Equal(t, http.StatusOK, st, "%v", out)
			assert.Empty(t, pushLabels(t, store, uid))
		})
	}
}

// Everything that went is counted and named in the audit row, with no secret:
// an S3 key and an NFS export that go with the key they were made from too.
func TestReset_TheAuditRowNamesWhatEnded(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	admin, _, _ := desktopSession(t, srv.URL, store, model.RoleAdmin, "admin@named.test")
	action := map[string]string{"password": "user.password_reset", "two-factor": "user.two_factor_reset"}
	ctx := context.Background()
	for name, reset := range resets(t, srv.URL, admin, store) {
		t.Run(name, func(t *testing.T) {
			_, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, name+"@named.test")
			key := func(label, source string) int64 {
				k, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: uid, Label: label, TokenHash: "hash-" + label + name, Scopes: "read", Source: source})
				require.NoError(t, err)
				return k.ID
			}
			from := func(label string, parent int64) (s3, nfs int64) {
				k, err := store.CreateS3AccessKey(ctx, &model.S3AccessKey{UserID: uid, AccessKeyID: "AKID-" + label + name, SecretEnc: "sealed-secret", Label: label, APITokenID: &parent})
				require.NoError(t, err)
				e, err := store.CreateNFSExport(ctx, &model.NFSExport{UserID: uid, Label: label, TokenHash: "hash-nfs-" + label + name, APITokenID: &parent})
				require.NoError(t, err)
				return k.ID, e.ID
			}
			row := func() (map[string]any, string) {
				rows, _, err := store.ListAuditFiltered(ctx, nil, action[name], nil, nil, 1, 0)
				require.NoError(t, err)
				require.NotEmpty(t, rows)
				raw, err := json.Marshal(rows[0].Entry.Metadata)
				require.NoError(t, err)
				var meta map[string]any
				require.NoError(t, json.Unmarshal(raw, &meta))
				return meta, string(raw)
			}
			named := func(kind string, id int64, label string) map[string]any {
				return map[string]any{"kind": kind, "id": float64(id), "label": label}
			}

			phone := key("Pixel 8", model.TokenSourceDesktop)
			phoneS3, phoneNFS := from("made by the phone", phone)
			backup := key("backup", "")
			backupS3, backupNFS := from("rclone", backup)
			pushedTo(t, store, uid, 0, "Chrome on Windows")
			browser, err := store.ListPushSubscriptions(ctx, uid)
			require.NoError(t, err)

			turnTwoFactorOn(t, store, uid)
			out := reset(uid, "")
			assert.EqualValues(t, 1, out["s3_keys_left"])
			meta, _ := row()
			assert.ElementsMatch(t, []any{
				named("device", phone, "Pixel 8"), named("s3_key", phoneS3, "made by the phone"), named("nfs_export", phoneNFS, "made by the phone"),
				named("browser_notifications", browser[0].ID, "Chrome on Windows"),
			}, meta["ended"])

			turnTwoFactorOn(t, store, uid)
			st, before := browserCall(t, admin, http.MethodGet, fmt.Sprintf("%s/api/admin/users/%d/standing-access", srv.URL, uid), "")
			require.Equal(t, http.StatusOK, st)
			out = reset(uid, `,"end_all_access":true`)
			assert.Equal(t, before, out["access_ended"], "what the dialog said would end")
			meta, raw := row()
			assert.Equal(t, before, meta["access_ended"])
			assert.ElementsMatch(t, []any{
				named("api_key", backup, "backup"), named("s3_key", backupS3, "rclone"), named("nfs_export", backupNFS, "rclone"),
			}, meta["ended"])
			for _, secret := range []string{"sealed-secret", "hash-", "AKID-"} {
				assert.NotContains(t, raw, secret)
			}
		})
	}
}
