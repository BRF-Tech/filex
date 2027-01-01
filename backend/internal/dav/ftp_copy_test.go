package dav

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ftpserver "github.com/fclairamb/ftpserverlib"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/ftp"
)

// ftpDisk is an FTP server over one folder.
type ftpDisk struct {
	l  net.Listener
	fs afero.Fs
}

func (d *ftpDisk) GetSettings() (*ftpserver.Settings, error) {
	return &ftpserver.Settings{Listener: d.l}, nil
}
func (d *ftpDisk) ClientConnected(ftpserver.ClientContext) (string, error) { return "ready", nil }
func (d *ftpDisk) ClientDisconnected(ftpserver.ClientContext)              {}
func (d *ftpDisk) AuthUser(ftpserver.ClientContext, string, string) (ftpserver.ClientDriver, error) {
	return d.fs, nil
}
func (d *ftpDisk) GetTLSConfig() (*tls.Config, error) { return nil, errors.New("no TLS here") }

// A COPY reads and writes the same storage at once. Over FTP it waited for
// its own download, and the storage with it (task #685).
func TestCopyOnAnFTPStorage(t *testing.T) {
	at := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(at, "files/sub"), 0o755))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := ftpserver.NewFtpServer(&ftpDisk{l: l, fs: afero.NewBasePathFs(afero.NewOsFs(), at)})
	require.NoError(t, srv.Listen())
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Stop() })

	ha := newHarness(t)
	cfg, err := json.Marshal(map[string]any{"host": "127.0.0.1", "port": l.Addr().(*net.TCPAddr).Port, "user": "u", "password": "p", "root": "/files"})
	require.NoError(t, err)
	_, err = ha.store.CreateStorage(t.Context(), &model.Storage{Name: "ftp", Driver: "ftp", ConfigJSON: cfg, Enabled: true})
	require.NoError(t, err)

	do := func(method, name, body string, hdr map[string]string) int {
		t.Helper()
		got := make(chan int, 1)
		go func() {
			resp := ha.req(t, method, "/dav/ftp/"+name, ha.adminEmail, ha.adminPass, body, hdr)
			_ = resp.Body.Close()
			got <- resp.StatusCode
		}()
		select {
		case code := <-got:
			return code
		case <-time.After(30 * time.Second):
			t.Fatalf("%s %s: no answer", method, name)
			return 0
		}
	}
	text := strings.Repeat("the same words ", 100_000)
	require.Equal(t, http.StatusCreated, do(http.MethodPut, "a.txt", text, nil))
	require.Equal(t, http.StatusCreated, do("COPY", "a.txt", "", map[string]string{"Destination": "/dav/ftp/sub/b.txt"}))
	require.Equal(t, http.StatusCreated, do("COPY", "sub", "", map[string]string{"Destination": "/dav/ftp/sub2", "Depth": "infinity"}))
	require.Equal(t, http.StatusCreated, do("MOVE", "a.txt", "", map[string]string{"Destination": "/dav/ftp/c.txt"}))
	require.Equal(t, http.StatusNoContent, do(http.MethodDelete, "sub", "", nil))
	for _, name := range []string{"c.txt", "sub2/b.txt"} {
		b, err := os.ReadFile(filepath.Join(at, "files", name))
		require.NoError(t, err)
		require.Equal(t, len(text), len(b), name)
	}
}
