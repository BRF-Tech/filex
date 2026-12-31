package handlers_test

// An open page keeps the list of apps it read once. When an administrator
// installs, switches or removes one, or changes which app opens a kind of
// file, its live socket says `apps.changed` and nothing else, and the page asks
// for its own list again. Through the real router and real sockets: the wiring
// in api.BuildRouter is under test.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func listenFrames(conn *websocket.Conn, kind string) *accessListener {
	l := &accessListener{frames: make(chan map[string]any, 16)}
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(data, &m) == nil && m["type"] == kind {
				select {
				case l.frames <- m:
				default:
				}
			}
		}
	}()
	return l
}

func TestAppsChanged_EveryOpenPageHearsThatTheAppsChanged(t *testing.T) {
	f := newAppFixture(t, nil)
	createUser(t, f.srv.URL, f.admin, "apps-u@test.local", "UserPass1!", model.RoleUser)
	uc := freshClient(t)
	testutil.LoginAs(t, f.srv, uc, "apps-u@test.local", "UserPass1!")
	ws := listenFrames(accessSocket(t, f.srv.URL, uc), "apps.changed")
	ws.settle()
	news := map[string]any{"type": "apps.changed", "scope": "all"}
	offered := func() bool {
		_, raw := doReq(t, uc, http.MethodGet, f.srv.URL+"/api/files/plugins/actions", nil)
		var ans struct {
			Actions []struct{ Key string } `json:"actions"`
		}
		require.NoError(t, json.Unmarshal(raw, &ans), string(raw))
		return len(ans.Actions) > 0
	}
	hears := func(what string, on bool) {
		t.Helper()
		assert.Equal(t, news, ws.next(5*time.Second), what)
		assert.Equal(t, on, offered(), "%s: the list asked for on hearing it", what)
		ws.settle()
	}
	require.False(t, offered())

	id := f.installEcho(t)
	hears("installed", true)
	app := fmt.Sprintf("/api/admin/app-plugins/%d", id)
	for _, on := range []bool{false, true} {
		st, body := f.jsonReq(t, http.MethodPatch, app, map[string]any{"enabled": on})
		require.Less(t, st, 300, "%v", body)
		hears(fmt.Sprintf("enabled: %v", on), on)
	}
	st, body := f.jsonReq(t, http.MethodDelete, "/api/admin/file-types/txt", nil)
	require.Equal(t, http.StatusOK, st, "%v", body)
	hears("default apps", true)
	st, body = f.jsonReq(t, http.MethodDelete, app, nil)
	require.Less(t, st, 300, "%v", body)
	hears("removed", false)
}

// Break: drop the tenant from the listener in api.BuildRouter and beta hears it.
func TestAppsChanged_ATenantsOwnSwitchIsNotToldToAnother(t *testing.T) {
	f := newAppFixture(t, func(c *config.Config) { c.MultiTenant = true })
	seedTenant(t, f.store, "acme", "admin@acme.test", false)
	seedTenant(t, f.store, "beta", "admin@beta.test", false)
	signIn := func(realm string) *http.Client {
		c := browser(f.srv.URL)
		testutil.LoginAsIn(t, f.srv, c, realm, "admin@"+realm+".test", "TenantAdmin!1")
		return c
	}
	acme, beta := signIn("acme"), signIn("beta")
	f.installEcho(t)
	aWS := listenFrames(accessSocket(t, f.srv.URL, acme), "apps.changed")
	bWS := listenFrames(accessSocket(t, f.srv.URL, beta), "apps.changed")
	aWS.settle()
	bWS.settle()

	st, raw := doReq(t, acme, http.MethodPut, f.srv.URL+"/api/admin/tenant/apps/echo/enabled", map[string]any{"enabled": false})
	require.Less(t, st, 300, string(raw))
	assert.NotNil(t, aWS.next(5*time.Second), "their own pages hear it")
	assert.Nil(t, bWS.next(time.Second), "another tenant does not")
}
