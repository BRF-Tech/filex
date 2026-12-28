//go:build !windows

package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// davAsk asks the running server, with a login or ("") without.
func davAsk(t *testing.T, method, url, user, password string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	require.NoError(t, err)
	if user != "" {
		req.SetBasicAuth(user, password)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res.StatusCode, string(b)
}

// Knowing the address is not enough to read the vault.
func TestVaultMount_AsksForALogin(t *testing.T) {
	m, _, clock, _ := newTestMount(t, newFakeVault(t, vaultFixtureDir))
	require.NoError(t, m.listen())
	defer m.stopServer()

	before := m.lastActivity
	clock.Add(time.Minute)
	for _, method := range []string{http.MethodGet, "PROPFIND", http.MethodPut, http.MethodDelete} {
		code, body := davAsk(t, method, m.url()+"not.txt", "", "")
		require.Equal(t, http.StatusUnauthorized, code, method)
		require.NotContains(t, body, "Kasadaki")
		code, _ = davAsk(t, method, m.url()+"not.txt", "filex", "wrong")
		require.Equal(t, http.StatusUnauthorized, code, method)
	}
	require.Equal(t, before, m.lastActivity, "a refused request does not keep the vault open")
}

func TestVaultMount_TheLoginFileOpensIt(t *testing.T) {
	m, _, _, _ := newTestMount(t, newFakeVault(t, vaultFixtureDir))
	require.NoError(t, m.listen())
	defer m.stopServer()

	var said bytes.Buffer
	require.NoError(t, m.sayLogin(&said))
	b, err := os.ReadFile(filepath.Join(m.spool, "login.txt"))
	require.NoError(t, err)
	login := strings.Fields(string(b))
	require.Len(t, login, 2)
	require.Contains(t, said.String(), m.spool)
	require.NotContains(t, said.String(), login[0])
	require.NotContains(t, said.String(), login[1])
	require.NotContains(t, m.url(), login[1])

	code, body := davAsk(t, http.MethodGet, m.url()+"not.txt", login[0], login[1])
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "Kasadaki")

	m.cleanup()
	require.NoFileExists(t, filepath.Join(m.spool, "login.txt"))
}

func TestMountWebdavArgs(t *testing.T) {
	require.Equal(t, []string{"-i", "-S", "-v", "Kasa_1", "http://127.0.0.1:1/x/", "/tmp/d"}, mountWebdavArgs("Kasa/1", "http://127.0.0.1:1/x/", "/tmp/d"))
	for goos, asks := range map[string]bool{"darwin": true, "linux": true, "freebsd": true, "windows": false} {
		l, err := newVaultLogin(goos)
		require.NoError(t, err)
		require.Equal(t, asks, l != nil, goos)
	}
}

// The real thing: this system's own WebDAV client. FILEX_LIVE_VAULT_MOUNT is
// the folder to mount at (Linux: davfs2, as root), or "auto".
func TestLiveVaultMount(t *testing.T) {
	at := os.Getenv("FILEX_LIVE_VAULT_MOUNT")
	if at == "" {
		t.Skip("FILEX_LIVE_VAULT_MOUNT is not set")
	}
	if at == "auto" {
		at = ""
	}
	m, _, _, _ := newTestMount(t, newFakeVault(t, vaultFixtureDir))
	require.NoError(t, m.listen())
	defer m.stopServer()
	osm, err := mountVaultOS(context.Background(), m.url(), m.login, at, "Kasa", io.Discard)
	require.NoError(t, err)
	defer func() { require.NoError(t, osm.unmount()) }()
	dir, _, _ := strings.Cut(osm.where, " (")
	b, err := os.ReadFile(filepath.Join(dir, "not.txt"))
	require.NoError(t, err)
	require.Contains(t, string(b), "Kasadaki")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "yeni.txt"), []byte("written"), 0o600))
	require.Eventually(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return len(m.ops) > 0
	}, 30*time.Second, 100*time.Millisecond, "the write reached the vault's mount")
}
