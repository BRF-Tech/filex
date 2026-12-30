// Package winserver serves a folder over SFTP, FTP and WebDAV and reads a
// backslash in a path as a separator, as a server on Windows does. A test
// double: no Windows server was measured with it.
package winserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ftpserver "github.com/fclairamb/ftpserverlib"
	"github.com/pkg/sftp"
	"github.com/spf13/afero"
	"golang.org/x/crypto/ssh"
	"golang.org/x/net/webdav"
)

// Start serves root and answers the config a storage of driver ("sftp", "ftp",
// "webdav") reaches folder in it with.
func Start(t *testing.T, driver, root, folder string) map[string]any {
	t.Helper()
	f := wfs{Fs: afero.NewOsFs(), root: root}
	if driver == "webdav" {
		srv := httptest.NewServer(&webdav.Handler{FileSystem: dav{f}, LockSystem: webdav.NewMemLS()})
		t.Cleanup(srv.Close)
		return map[string]any{"url": srv.URL + "/", "user": "u", "password": "p", "root": "/" + folder}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"host": "127.0.0.1", "port": l.Addr().(*net.TCPAddr).Port, "user": "u", "password": "p", "root": "/" + folder}
	switch driver {
	case "ftp":
		srv := ftpserver.NewFtpServer(ftpd{f: f, l: l})
		if err := srv.Listen(); err != nil {
			t.Fatal(err)
		}
		go func() { _ = srv.Serve() }()
		t.Cleanup(func() { _ = srv.Stop() })
	case "sftp":
		cfg["insecure_skip_host_key"] = true
		serveSFTP(t, l, f)
	default:
		t.Fatalf("winserver: no %q server", driver)
	}
	return cfg
}

func serveSFTP(t *testing.T, l net.Listener, f afero.Fs) {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	c := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	c.AddHostKey(signer)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			n, err := l.Accept()
			if err != nil {
				return
			}
			go serveSSH(n, c, sh{f})
		}
	}()
}

func serveSSH(n net.Conn, c *ssh.ServerConfig, h sh) {
	defer n.Close()
	_, chans, reqs, err := ssh.NewServerConn(n, c)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, in, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range in {
				_ = r.Reply(r.Type == "subsystem", nil)
			}
		}()
		go func() {
			_ = sftp.NewRequestServer(ch, sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h}).Serve()
			_ = ch.Close()
		}()
	}
}

type wfs struct {
	afero.Fs
	root string
}

// at reads a path as Windows does: a backslash separates.
func (f wfs) at(p string) string {
	return filepath.Join(f.root, filepath.FromSlash(path.Clean("/"+strings.ReplaceAll(p, `\`, "/"))))
}

func (f wfs) Create(n string) (afero.File, error)    { return f.Fs.Create(f.at(n)) }
func (f wfs) Mkdir(n string, m os.FileMode) error    { return f.Fs.Mkdir(f.at(n), m) }
func (f wfs) MkdirAll(n string, m os.FileMode) error { return f.Fs.MkdirAll(f.at(n), m) }
func (f wfs) Open(n string) (afero.File, error)      { return f.Fs.Open(f.at(n)) }
func (f wfs) OpenFile(n string, g int, m os.FileMode) (afero.File, error) {
	return f.Fs.OpenFile(f.at(n), g, m)
}
func (f wfs) Remove(n string) error                  { return f.Fs.Remove(f.at(n)) }
func (f wfs) RemoveAll(n string) error               { return f.Fs.RemoveAll(f.at(n)) }
func (f wfs) Rename(a, b string) error               { return f.Fs.Rename(f.at(a), f.at(b)) }
func (f wfs) Stat(n string) (os.FileInfo, error)     { return f.Fs.Stat(f.at(n)) }
func (f wfs) Chmod(n string, m os.FileMode) error    { return f.Fs.Chmod(f.at(n), m) }
func (f wfs) Chtimes(n string, a, b time.Time) error { return f.Fs.Chtimes(f.at(n), a, b) }

type ftpd struct {
	f afero.Fs
	l net.Listener
}

func (d ftpd) GetSettings() (*ftpserver.Settings, error) {
	return &ftpserver.Settings{Listener: d.l, DefaultTransferType: ftpserver.TransferTypeBinary}, nil
}
func (d ftpd) ClientConnected(ftpserver.ClientContext) (string, error) { return "winserver", nil }
func (d ftpd) ClientDisconnected(ftpserver.ClientContext)              {}
func (d ftpd) AuthUser(_ ftpserver.ClientContext, _, _ string) (ftpserver.ClientDriver, error) {
	return d.f, nil
}
func (d ftpd) GetTLSConfig() (*tls.Config, error) { return nil, errors.New("no tls") }

type dav struct{ f afero.Fs }

func (d dav) Mkdir(_ context.Context, n string, m os.FileMode) error { return d.f.Mkdir(n, m) }
func (d dav) OpenFile(_ context.Context, n string, g int, m os.FileMode) (webdav.File, error) {
	return d.f.OpenFile(n, g, m)
}
func (d dav) RemoveAll(_ context.Context, n string) error           { return d.f.RemoveAll(n) }
func (d dav) Rename(_ context.Context, a, b string) error           { return d.f.Rename(a, b) }
func (d dav) Stat(_ context.Context, n string) (os.FileInfo, error) { return d.f.Stat(n) }

type sh struct{ f afero.Fs }

func (s sh) Fileread(r *sftp.Request) (io.ReaderAt, error) { return s.f.Open(r.Filepath) }
func (s sh) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	return s.f.OpenFile(r.Filepath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}
func (s sh) Filecmd(r *sftp.Request) error {
	switch r.Method {
	case "Rename", "PosixRename":
		return s.f.Rename(r.Filepath, r.Target)
	case "Rmdir", "Remove":
		return s.f.Remove(r.Filepath)
	case "Mkdir":
		return s.f.Mkdir(r.Filepath, 0o777)
	}
	return nil
}
func (s sh) PosixRename(r *sftp.Request) error { return s.f.Rename(r.Filepath, r.Target) }

type lst []os.FileInfo

func (l lst) ListAt(o []os.FileInfo, i int64) (int, error) {
	if i >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(o, l[i:])
	if n < len(o) {
		return n, io.EOF
	}
	return n, nil
}
func (s sh) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if r.Method == "List" {
		l, err := afero.ReadDir(s.f, r.Filepath)
		return lst(l), err
	}
	i, err := s.f.Stat(r.Filepath)
	if err != nil {
		return nil, err
	}
	return lst{i}, nil
}
