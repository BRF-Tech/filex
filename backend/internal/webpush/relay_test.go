package webpush

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const relayToken = "00fc13adff785122b4ad28809a3420982341241421348097878e577c991de8f0"

func relayDevice(t *testing.T) (*ecdh.PrivateKey, []byte, Subscription) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	auth := make([]byte, 16)
	_, err = rand.Read(auth)
	require.NoError(t, err)
	addr, err := APNsAddress(strings.ToUpper(relayToken), APNsSandbox)
	require.NoError(t, err)
	return priv, auth, Subscription{Endpoint: addr, P256dh: b64.EncodeToString(priv.PublicKey().Bytes()), Auth: b64.EncodeToString(auth)}
}

func TestRelay_WhatTheRelayReceives(t *testing.T) {
	priv, auth, sub := relayDevice(t)
	var got map[string]string
	var path, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.Path, r.URL.RawQuery
		body, _ := io.ReadAll(r.Body)
		got = nil
		_ = json.Unmarshal(body, &got)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	r, err := NewRelay(srv.URL + "/relay/")
	require.NoError(t, err)

	// The largest payload there is, and the notification Apple is handed
	// with it (the relay's envelope) stays within Apple's 4096 bytes.
	payload := bytes.Repeat([]byte("x"), APNsMaxPayload)
	_, err = r.Send(context.Background(), sub, payload, "filex-notification-7")
	require.NoError(t, err)
	require.Equal(t, "/relay/v1/push", path)
	require.Empty(t, query)
	require.NotContains(t, path+query, relayToken, "the device token is in the address")
	require.Equal(t, relayToken, got["device_token"], "in lower case")
	require.Equal(t, "sandbox", got["environment"])
	require.Equal(t, "filex-notification-7", got["collapse_id"])
	sealed, err := base64.RawURLEncoding.DecodeString(got["payload"])
	require.NoError(t, err)
	plain, err := Decrypt(sealed, priv, auth)
	require.NoError(t, err)
	require.Equal(t, payload, plain)
	toApple := `{"aps":{"alert":{"title":"filex"},"mutable-content":1,"sound":"default"},"p":"` + got["payload"] + `"}`
	require.LessOrEqual(t, len(toApple), 4096)

	_, err = r.Send(context.Background(), sub, append(payload, 'x'), "")
	require.ErrorIs(t, err, ErrTooLarge)
	_, err = r.Send(context.Background(), sub, []byte("{}"), strings.Repeat("c", 65))
	require.NoError(t, err)
	require.NotContains(t, got, "collapse_id", "Apple refuses a longer one")
	_, err = r.Send(context.Background(), Subscription{Endpoint: "https://fcm.googleapis.com/x", P256dh: sub.P256dh, Auth: sub.Auth}, []byte("{}"), "")
	require.ErrorIs(t, err, ErrDeviceToken)
}

func TestRelay_HowItsAnswerIsRead(t *testing.T) {
	_, _, sub := relayDevice(t)
	var status int
	var after, location string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if after != "" {
			w.Header().Set("Retry-After", after)
		}
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a redirect carried the device token somewhere else")
	}))
	defer other.Close()
	r, err := NewRelay(srv.URL)
	require.NoError(t, err)
	for _, c := range []struct {
		status int
		after  string
		gone   bool
		wait   time.Duration
	}{
		{status: 400},
		{status: 410, gone: true},
		{status: 413},
		{status: 429, after: "30", wait: 30 * time.Second},
		{status: 429, after: "0", wait: time.Second},
		{status: 429, after: "999999", wait: 15 * time.Minute},
		{status: 429, wait: time.Minute},
		{status: 502, after: "30"},
		{status: 503},
	} {
		status, after = c.status, c.after
		res, err := r.Send(context.Background(), sub, []byte("{}"), "")
		require.Error(t, err)
		require.Equal(t, Result{Status: c.status, Gone: c.gone, RetryAfter: c.wait}, res)
		require.NotContains(t, err.Error(), relayToken)
	}
	status, after, location = http.StatusTemporaryRedirect, "", other.URL
	_, err = r.Send(context.Background(), sub, []byte("{}"), "")
	require.Error(t, err)
}

func TestAPNsAddress_RefusesWhatIsNoDeviceToken(t *testing.T) {
	for _, c := range [][2]string{
		{relayToken, "staging"}, {relayToken, ""}, {"", APNsProduction}, {"abcd", APNsProduction},
		{relayToken[:63], APNsProduction}, {relayToken[:62] + "zz", APNsProduction},
		{relayToken + "/../x", APNsProduction}, {strings.Repeat("a", 202), APNsProduction},
	} {
		_, err := APNsAddress(c[0], c[1])
		require.ErrorIs(t, err, ErrDeviceToken, "%q", c)
	}
	require.Equal(t, "push.apple.com", ServiceOf("apns:production:"+relayToken))
}

func TestNewRelay_RefusesWhatIsNoAddress(t *testing.T) {
	for _, addr := range []string{"", "push.filex.sh", "ftp://x.example", "https://user:pw@x.example", "https://x.example/?t=1"} {
		_, err := NewRelay(addr)
		require.Error(t, err, addr)
		require.False(t, UsableRelay(addr))
	}
	require.True(t, UsableRelay("https://push.filex.sh"))
}

// The list a UnifiedPush endpoint is held to is the browsers' and the public
// distributors' - and the rest of the gate is the same.
func TestPolicy_WithUnifiedPushHosts(t *testing.T) {
	p := Policy{}.With(UnifiedPushHosts...)
	require.NoError(t, p.Check("https://ntfy.sh/upabc?up=1"))
	require.NoError(t, p.Check("https://updates.push.services.mozilla.com/wpush/v2/x"))
	for _, refused := range []string{
		"http://ntfy.sh/upabc", "https://ntfy.sh:8443/upabc", "https://ntfy.lan/upabc",
		"https://192.168.1.10/upabc", "https://ntfy.sh.example/x", "https://u:p@ntfy.sh/x",
	} {
		require.ErrorIs(t, p.Check(refused), ErrEndpoint, refused)
	}
	require.ErrorIs(t, Policy{}.Check("https://ntfy.sh/upabc"), ErrEndpoint, "a browser's list is as it was")
	require.NoError(t, Policy{Hosts: []string{"ntfy.example.org"}}.With(UnifiedPushHosts...).Check("https://ntfy.example.org/up1"))
	require.ErrorIs(t, Policy{Hosts: []string{"ntfy.example.org"}}.With(UnifiedPushHosts...).Check("https://fcm.googleapis.com/x"), ErrEndpoint)
}
