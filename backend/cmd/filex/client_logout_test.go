package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountctl"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// noDrives: the test never asks the drives of the computer it runs on.
func noDrives(t *testing.T, drives ...mountctl.Mounted) {
	t.Helper()
	before := drivesOfThisComputer
	drivesOfThisComputer = func(context.Context) ([]mountctl.Mounted, error) { return drives, nil }
	t.Cleanup(func() { drivesOfThisComputer = before })
}

func logout(t *testing.T, cfgPath string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("FILEX_CLI_CONFIG", cfgPath)
	c := clientCmd()
	var out, errOut bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errOut)
	c.SetArgs(append([]string{"logout"}, args...))
	err = c.Execute()
	return out.String(), errOut.String(), err
}

func signedIn(t *testing.T, cfg cliclient.FileConfig) string {
	t.Helper()
	t.Setenv("FILEX_URL", "")
	t.Setenv("FILEX_TOKEN", "")
	p := filepath.Join(t.TempDir(), "cli.yaml")
	require.NoError(t, cliclient.SaveFileConfig(p, cfg))
	return p
}

func saved(t *testing.T, path string) cliclient.FileConfig {
	t.Helper()
	cfg, err := cliclient.LoadFileConfig(path)
	require.NoError(t, err)
	return cfg
}

// Against the server itself: the session is gone there, and the API key given
// beside it still works.
func TestClientLogout_EndsTheSessionOnTheServer(t *testing.T) {
	noDrives(t)
	srv, _, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	admin, err := store.GetUserByEmail(context.Background(), email)
	require.NoError(t, err)
	key := testutil.NewAPIToken(t, store, admin.ID, "read")

	t.Setenv("FILEX_TOKEN", "")
	cfgPath := filepath.Join(t.TempDir(), "cli.yaml")
	_, err = runLogin(t, cfgPath, pw, "--url", srv.URL, "--email", email)
	require.NoError(t, err)
	token := saved(t, cfgPath).Token
	_, err = store.GetSessionByToken(context.Background(), token)
	require.NoError(t, err)

	t.Setenv("FILEX_TOKEN", key)
	out, errOut, err := logout(t, cfgPath)
	require.NoError(t, err)
	assert.Contains(t, out, "Signed out of "+srv.URL)
	assert.Contains(t, errOut, "FILEX_TOKEN is set here and was not touched")
	assert.NotContains(t, out+errOut, key)
	assert.NotContains(t, out+errOut, token)

	assert.Equal(t, cliclient.FileConfig{URL: srv.URL}, saved(t, cfgPath))
	_, err = store.GetSessionByToken(context.Background(), token)
	assert.Error(t, err, "the session is gone on the server")
	api := cliclient.New(cliclient.Conn{URL: srv.URL, Token: key})
	_, err = api.List(context.Background(), "")
	assert.NoError(t, err, "the key still works")

	// Once more: nothing to do is not an error.
	out, _, err = logout(t, cfgPath)
	require.NoError(t, err)
	assert.Contains(t, out, "No session is saved in "+cfgPath)
}

// logoutFake answers the two requests of a logout.
type logoutFake struct {
	mu         sync.Mutex
	logout, me int // the statuses; a logout below 300 makes me 401 unless keeps
	keeps      bool
	ended      bool
	tokens     []string
}

func (f *logoutFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	status := f.me
	switch r.URL.Path {
	case "/api/auth/logout":
		if c, err := r.Cookie("filex_session"); err == nil {
			f.tokens = append(f.tokens, c.Value)
		}
		status = f.logout
		f.ended = status < 300 && !f.keeps
	case "/api/auth/me":
		if f.ended && f.me == http.StatusOK {
			status = http.StatusUnauthorized
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{}`))
}

func TestClientLogout_WhatTheServerKeepsIsSaid(t *testing.T) {
	noDrives(t)
	for name, f := range map[string]*logoutFake{
		"refuses":                {logout: 503, me: 200},
		"says yes and keeps it":  {logout: 200, me: 200, keeps: true},
		"cannot say if it ended": {logout: 200, me: 502},
	} {
		srv := httptest.NewServer(f)
		cfgPath := signedIn(t, cliclient.FileConfig{URL: srv.URL, Token: "sess-1", Realm: "acme", InsecureSkipTLSVerify: true})
		out, _, err := logout(t, cfgPath)
		srv.Close()
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "still open on "+srv.URL, name)
		assert.Contains(t, err.Error(), "removed from this computer", name)
		assert.NotContains(t, out, "Signed out", name)
		assert.Equal(t, cliclient.FileConfig{URL: srv.URL, Realm: "acme", InsecureSkipTLSVerify: true}, saved(t, cfgPath),
			"%s: the token goes, what belongs to the address stays", name)
	}
}

func TestClientLogout_ServerNotReachable(t *testing.T) {
	noDrives(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	gone := srv.URL
	srv.Close()
	cfgPath := signedIn(t, cliclient.FileConfig{URL: gone, Token: "sess-1"})

	out, _, err := logout(t, cfgPath, "--json")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sess-1")
	var got logoutResult
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.False(t, got.OK)
	assert.True(t, got.Session)
	assert.False(t, got.Revoked)
	assert.True(t, got.Removed)
	assert.Contains(t, got.Error, "still open on "+gone)
	assert.Empty(t, saved(t, cfgPath).Token)

	// A server that takes the request and never answers.
	before := logoutWithin
	logoutWithin = 200 * time.Millisecond
	t.Cleanup(func() { logoutWithin = before })
	stop := make(chan struct{})
	hangs := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	t.Cleanup(func() { close(stop); hangs.Close() })
	cfgPath = signedIn(t, cliclient.FileConfig{URL: hangs.URL, Token: "sess-1"})
	_, _, err = logout(t, cfgPath)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Empty(t, saved(t, cfgPath).Token)
}

// A session that had run out is as good as ended.
func TestClientLogout_ASessionThatHadEnded(t *testing.T) {
	noDrives(t)
	srv := httptest.NewServer(&logoutFake{logout: 401, me: 401})
	t.Cleanup(srv.Close)
	cfgPath := signedIn(t, cliclient.FileConfig{URL: srv.URL, Token: "sess-old"})
	_, _, err := logout(t, cfgPath)
	require.NoError(t, err)
	assert.Empty(t, saved(t, cfgPath).Token)
}

// Another address: nothing is sent there, and nothing changes.
func TestClientLogout_AnotherAddress(t *testing.T) {
	noDrives(t)
	f := &logoutFake{logout: 200, me: 200}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := cliclient.FileConfig{URL: "https://files.example.com", Token: "sess-1"}
	cfgPath := signedIn(t, cfg)
	_, _, err := logout(t, cfgPath, "--url", srv.URL)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "filex client logout --url https://files.example.com")
	assert.Empty(t, f.tokens)
	assert.Equal(t, cfg, saved(t, cfgPath))
}

// --token is a key somebody gave: neither sent nor ended.
func TestClientLogout_AGivenKeyIsLeftAlone(t *testing.T) {
	noDrives(t)
	f := &logoutFake{logout: 200, me: 200}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfgPath := signedIn(t, cliclient.FileConfig{URL: srv.URL, Token: "sess-1"})
	_, errOut, err := logout(t, cfgPath, "--token", "a-key")
	require.NoError(t, err)
	assert.Equal(t, []string{"sess-1"}, f.tokens)
	assert.Contains(t, errOut, "API key given with --token was not touched")
	assert.NotContains(t, errOut, "a-key")
}

func TestClientLogout_ADriveThatUsesTheSession(t *testing.T) {
	f := &logoutFake{logout: 200, me: 200}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := cliclient.FileConfig{URL: srv.URL, Token: "sess-1"}
	drive := func(at, server, session string) mountctl.Mounted {
		return mountctl.Mounted{Status: mountctl.Status{Info: mountctl.Info{Path: at, Where: at, Server: server, Session: session}}}
	}

	for name, c := range map[string]struct {
		drive mountctl.Mounted
		stops bool
	}{
		"this session":                {drive("/mnt/mine", srv.URL, mountctl.SessionMark("sess-1")), true},
		"an API key, the same server": {drive("/mnt/key", srv.URL, mountctl.SessionMark("a-key")), false},
		"an older filex, this server": {drive("/mnt/old", srv.URL, ""), true},
		"an older filex, another one": {drive("/mnt/other", "https://files.example.com", ""), false},
	} {
		t.Run(name, func(t *testing.T) {
			noDrives(t, c.drive)
			f.tokens, f.ended = nil, false
			cfgPath := signedIn(t, cfg)
			_, _, err := logout(t, cfgPath)
			if !c.stops {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), "nothing was signed out"), err.Error())
			assert.Contains(t, err.Error(), c.drive.Status.Where)
			assert.Contains(t, err.Error(), "--force")
			assert.Empty(t, f.tokens)
			assert.Equal(t, cfg, saved(t, cfgPath))

			_, _, err = logout(t, cfgPath, "--force")
			require.NoError(t, err)
			assert.Equal(t, []string{"sess-1"}, f.tokens)
			assert.Empty(t, saved(t, cfgPath).Token)
		})
	}
}

// A login made while the logout waited for the server is not thrown away.
func TestForgetSession_LeavesANewerSession(t *testing.T) {
	cfgPath := signedIn(t, cliclient.FileConfig{URL: "https://files.example.com", Token: "sess-2"})
	require.NoError(t, cliclient.ForgetSession(cfgPath, "sess-1"))
	assert.Equal(t, "sess-2", saved(t, cfgPath).Token)
	require.NoError(t, cliclient.ForgetSession(cfgPath, "sess-2"))
	assert.Empty(t, saved(t, cfgPath).Token)
	if fi, err := os.Stat(cfgPath); assert.NoError(t, err) && os.PathSeparator == '/' {
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	}
}
