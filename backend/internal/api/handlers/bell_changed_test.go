package handlers_test

// A new notification says `bell.changed` on its person's live sockets, so the
// bell asks at once instead of at its next 15-second poll. Through the real
// router and a real socket: the wiring in api.BuildRouter is under test.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// listenBell collects the bell.changed frames a socket receives (one reader
// for the socket's life, as listenAccess).
func listenBell(conn *websocket.Conn) *accessListener {
	l := &accessListener{frames: make(chan map[string]any, 16)}
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(data, &m) == nil && m["type"] == "bell.changed" {
				select {
				case l.frames <- m:
				default:
				}
			}
		}
	}()
	return l
}

// Break: take SetBellNews out of api.BuildRouter and no frame comes; drop its
// tenant check and the last case is red.
func TestBellChanged_ReachesTheOpenSocket(t *testing.T) {
	send := func(t *testing.T, n notify.Service, uid *int64) {
		t.Helper()
		_, err := n.Send(context.Background(), notify.Event{
			Event: notify.EventAuthProviderDown, Severity: notify.SeverityWarning,
			Meta: map[string]any{"provider": "ldap", "reason": "x"}, UserID: uid,
		})
		require.NoError(t, err)
	}
	one := map[string]any{"type": "bell.changed"}
	all := map[string]any{"type": "bell.changed", "scope": "all"}

	for _, tenants := range []bool{false, true} {
		name := "one tenant"
		if tenants {
			name = "with tenants"
		}
		t.Run(name, func(t *testing.T) {
			var n notify.Service
			srv, admin, store := testutil.NewTestServerWith(t,
				func(c *config.Config) { c.MultiTenant = tenants },
				func(d *api.Deps) {
					n = notify.New(d.Store, notify.Config{RetryBackoffs: []time.Duration{}})
					d.Notify = n
				})
			t.Cleanup(n.Stop)
			email, pw := testutil.SeedAdmin(t, store)
			testutil.LoginAs(t, srv, admin, email, pw)
			me, err := store.GetUserByEmail(context.Background(), email)
			require.NoError(t, err)
			other, err := store.CreateUser(context.Background(), "bell-other@test.local", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			ws := listenBell(accessSocket(t, srv.URL, admin))
			ws.settle()

			send(t, n, &me.ID)
			assert.Equal(t, one, ws.next(5*time.Second), "the addressee hears it, and nothing about it")

			send(t, n, &other.ID)
			assert.Nil(t, ws.next(time.Second), "somebody else's notification is not told")

			send(t, n, nil)
			if tenants {
				assert.Nil(t, ws.next(time.Second), "a broadcast's timing is not told across tenants")
			} else {
				assert.Equal(t, all, ws.next(5*time.Second), "a broadcast is told to everybody")
			}
		})
	}
}
