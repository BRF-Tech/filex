package notify_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// The notice that a device was let into an account is the person's warning, so
// their mute list and their digest do not reach it, and it leaves the server
// only for a webhook that names it.
func TestDeviceConnected_NothingMutesItAndOnlyANamedWebhookGetsIt(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	uid := dbtest.SeedUserWithRole(t, store, "me@example.com", "correct-horse-battery", "user")
	var mu sync.Mutex
	got := map[string]int{}
	hooks := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.URL.Path+" "+r.Header.Get("X-Filex-Event")]++
		mu.Unlock()
	}))
	defer hooks.Close()
	svc := notify.New(store, notify.Config{RetryBackoffs: []time.Duration{}})
	send := func() {
		t.Helper()
		_, err := svc.Send(ctx, notify.Event{
			Event: notify.EventDeviceConnected, Severity: notify.SeverityInfo, UserID: &uid,
			Meta:   map[string]any{"source": model.TokenSourceDesktop, "device": "Pixel 8"},
			Target: notify.SettingsTarget("devices"),
		})
		require.NoError(t, err)
	}
	setBellPrefs(t, svc, uid, true, `["device_connected","share.created"]`)
	require.NotContains(t, notify.DigestEvents(), string(notify.EventDeviceConnected), "a digest could hold it")

	_, err := store.CreateWebhookTarget(ctx, &model.WebhookTarget{Name: "everything", URL: hooks.URL + "/all", Enabled: true})
	require.NoError(t, err)
	send()
	svc.Wait()
	rows, _, err := svc.List(ctx, &uid, notify.MemberBell, false, 50, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1, "muted")
	require.Equal(t, model.TargetSettings, rows[0].Target.Kind)
	require.Equal(t, "devices", rows[0].Target.ID)
	require.Equal(t, notify.SkipUnnamed, rows[0].WebhookError)

	// The bell switched off: everything goes but this.
	_, err = svc.Send(ctx, notify.Event{Event: notify.EventFileInfected, Severity: notify.SeverityWarning, Title: "x", UserID: &uid})
	require.NoError(t, err)
	setBellPrefs(t, svc, uid, false, `["device_connected"]`)
	silenced := func(n int) {
		t.Helper()
		rows, total, err := svc.List(ctx, &uid, notify.MemberBell, true, 50, 0)
		require.NoError(t, err)
		require.Len(t, rows, n)
		require.EqualValues(t, n, total)
		for _, r := range rows {
			require.Equal(t, string(notify.EventDeviceConnected), r.Event)
		}
		keep := func(*model.Notification) bool { return true }
		rows, total, err = svc.ListVisible(ctx, uid, notify.MemberBell, false, 50, 0, keep, nil)
		require.NoError(t, err)
		require.Len(t, rows, n)
		require.EqualValues(t, n, total)
		unread, err := svc.UnreadCount(ctx, &uid, notify.MemberBell)
		require.NoError(t, err)
		require.EqualValues(t, n, unread)
	}
	silenced(1)

	_, err = store.CreateWebhookTarget(ctx, &model.WebhookTarget{Name: "sign-ins", URL: hooks.URL + "/named", Events: "device_connected", Enabled: true})
	require.NoError(t, err)
	send()
	// Wait, then Stop: Stop gives up the deliveries still on their way.
	svc.Wait()
	svc.Stop()
	require.Equal(t, map[string]int{"/all file.infected": 1, "/named device_connected": 1}, got)
	silenced(2)
}
