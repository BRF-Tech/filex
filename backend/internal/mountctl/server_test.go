package mountctl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
)

const password = "the password of accounts"

var bg = context.Background()

// drive is docs:// mounted at a place that is not there, with its channel.
type drive struct {
	*Drive
	srv      *Server
	at       string
	addr     string
	detached chan struct{}
}

func mountDocs(t *testing.T, r *mounttest.Rig) *drive {
	t.Helper()
	home(t, "u")
	d := &drive{Drive: &Drive{}, srv: NewServer(), at: "/mnt/docs", detached: make(chan struct{})}
	if runtime.GOOS == "windows" {
		d.at = `Q:\`
	}
	d.FS = r.FS(func(cfg *mountfs.Config) {
		d.Folders = mountunlock.Of(cfg, false)
		cfg.Notice = d.srv.Notice
	})
	d.Folders.Mounted(d.FS)
	d.Info = Info{Path: d.at, Where: strings.TrimSuffix(d.at, `\`), Via: "dav", Remote: "docs://", PID: os.Getpid()}
	d.Detach = func() error { close(d.detached); return nil }
	var err error
	d.addr, err = d.srv.Serve(d.Drive)
	require.NoError(t, err)
	t.Cleanup(func() { d.srv.Close(); d.Folders.Close() })
	return d
}

func (d *drive) dials(t *testing.T) *Client {
	t.Helper()
	c, err := Dial(bg, d.addr)
	require.NoError(t, err)
	t.Cleanup(c.Close)
	return c
}

func rig(t *testing.T, names bool) *mounttest.Rig {
	t.Helper()
	t.Setenv("FILEX_MOUNT_TEST_E2E", "")
	r := mounttest.NewRig(t, true)
	made, err := e2edecrypt.CreateFolder(password, e2edecrypt.CreateOptions{EncryptNames: names})
	require.NoError(t, err)
	r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
	r.Save("plain.txt", "not a secret")
	return r
}

func next(t *testing.T, c *Client, event string) Event {
	t.Helper()
	for {
		select {
		case e, ok := <-c.Events():
			require.True(t, ok, "the channel ended")
			if e.Event == event {
				return e
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no %s came", event)
		}
	}
}

func code(t *testing.T, err error) string {
	t.Helper()
	var e *Error
	require.ErrorAs(t, err, &e)
	return e.Code
}

func TestTheChannel(t *testing.T) {
	for _, names := range []bool{false, true} {
		t.Run(fmt.Sprintf("names=%v", names), func(t *testing.T) {
			d := mountDocs(t, rig(t, names))
			c := d.dials(t)

			_, err := d.FS.ReadDir(bg, "/")
			require.NoError(t, err)
			st, err := c.Status(bg)
			require.NoError(t, err)
			require.Equal(t, Protocol, st.Protocol)
			require.Equal(t, d.addr, st.Control)
			require.Equal(t, []Folder{{Folder: mountunlock.Folder{Root: "docs://accounts", State: mountunlock.Locked}, Path: "/accounts", File: filepath.Join(d.at, "accounts")}}, st.Folders)

			// What was said before anybody listened is said to the first who does.
			_, err = d.FS.CreateFile(bg, "/accounts/a.docx", os.O_RDWR)
			require.Error(t, err)
			require.NoError(t, c.Watch(bg))
			n := next(t, c, EventNotice)
			require.Equal(t, mountfs.NoticeLocked, n.Kind)
			require.Equal(t, "docs://accounts", n.Folder)
			require.Equal(t, []mountfs.NoticeAction{mountfs.ActionUnlock}, n.Actions)
			require.Equal(t, filepath.Join(d.at, "accounts"), n.File)
			require.NotEmpty(t, n.Text)

			_, err = c.Unlock(bg, "docs://accounts", "not it", "")
			require.Equal(t, CodeWrongPassword, code(t, err))
			_, err = c.Unlock(bg, "docs://accounts", "", "AAAA-BBBB")
			require.Equal(t, CodeWrongRecoveryKey, code(t, err))
			_, err = c.Unlock(bg, "docs://accounts", "", "")
			require.Equal(t, CodeWrongPassword, code(t, err))
			_, err = c.Unlock(bg, "docs://", password, "")
			require.Equal(t, CodeNotEncrypted, code(t, err))
			u, err := c.Unlock(bg, "docs://accounts", password, "")
			require.NoError(t, err)
			require.Equal(t, Unlocked{Root: "docs://accounts"}, u)
			next(t, c, EventChanged)

			h, err := d.FS.CreateFile(bg, "/accounts/a.docx", os.O_RDWR)
			require.NoError(t, err)
			_, err = h.WriteAt(bg, []byte("a secret"), 0)
			require.NoError(t, err)
			_, err = c.Lock(bg, "docs://accounts")
			require.Equal(t, CodeBusy, code(t, err))
			var busy *Error
			require.ErrorAs(t, c.Unmount(bg, false), &busy)
			require.Equal(t, CodeBusy, busy.Code)
			require.Equal(t, []string{"/accounts/a.docx"}, busy.Paths)
			require.NoError(t, h.Close(bg))

			p, err := c.Resolve(bg, filepath.Join(d.at, "accounts", "a.docx"))
			require.NoError(t, err)
			stored := p.Stored
			p.Stored = ""
			require.Equal(t, Place{Remote: "docs://accounts/a.docx", Path: "/accounts/a.docx", Encrypted: true, Root: "docs://accounts", State: mountunlock.Unlocked}, p)
			require.Equal(t, !names, stored == "docs://accounts/a.docx", "%s", stored)
			require.True(t, strings.HasPrefix(stored, "docs://accounts/"), "%s", stored)
			p, err = c.Resolve(bg, filepath.Join(d.at, "plain.txt"))
			require.NoError(t, err)
			require.Equal(t, Place{Remote: "docs://plain.txt", Stored: "docs://plain.txt", Path: "/plain.txt"}, p)
			p, err = c.Resolve(bg, d.at)
			require.NoError(t, err)
			require.True(t, p.Dir)
			_, err = c.Resolve(bg, filepath.Join(d.at, "nothing.txt"))
			require.Equal(t, CodeNotFound, code(t, err))
			_, err = c.Resolve(bg, filepath.Join(filepath.Dir(os.Args[0]), "x"))
			require.Equal(t, CodeOutside, code(t, err))

			// A file in the folder names it well enough.
			u, err = c.Lock(bg, "docs://accounts/a.docx")
			require.NoError(t, err)
			require.Equal(t, "docs://accounts", u.Root)
			_, err = c.Lock(bg, "docs://accounts")
			require.Equal(t, CodeNotEncrypted, code(t, err))
			_, err = d.FS.OpenFile(bg, "/accounts/a.docx", os.O_RDONLY)
			require.Error(t, err)

			require.NoError(t, c.Unmount(bg, false))
			<-d.detached
		})
	}
}

// Windows tells the drive of a close a moment after the program's own: somebody
// who saves and detaches at once is not told that the document is open.
func TestUnmountRightAfterASave(t *testing.T) {
	d := mountDocs(t, rig(t, false))
	c := d.dials(t)
	h, err := d.FS.CreateFile(bg, "/just-saved.docx", os.O_RDWR)
	require.NoError(t, err)
	_, err = h.WriteAt(bg, []byte("saved"), 0)
	require.NoError(t, err)
	closed := make(chan error, 1)
	time.AfterFunc(400*time.Millisecond, func() { closed <- h.Close(bg) })
	require.NoError(t, c.Unmount(bg, false))
	<-d.detached
	require.NoError(t, <-closed)
}

func TestDrives(t *testing.T) {
	d := mountDocs(t, rig(t, false))
	all, err := Drives(bg)
	require.NoError(t, err)
	var mine []Mounted
	for _, m := range all {
		defer m.Close()
		if m.Status.Control == d.addr {
			mine = append(mine, m)
		}
	}
	require.Len(t, mine, 1)
	require.True(t, mine[0].Status.On(d.at))
	require.True(t, mine[0].Status.On(filepath.Join(d.at, "accounts")))
	require.False(t, mine[0].Status.On(filepath.Dir(os.Args[0])))

	d.srv.Close()
	_, err = mine[0].Client.Status(bg)
	require.ErrorIs(t, err, ErrGone)
}

// A line that is no request ends the connection, and is not repeated: it can
// have a password in it.
func TestABrokenRequest(t *testing.T) {
	d := mountDocs(t, rig(t, false))
	c, err := dial(bg, d.addr)
	require.NoError(t, err)
	defer c.Close()
	_, err = c.Write([]byte(`{"id":1,"op":"unlock","password":"hunter2","folder":7}` + "\n"))
	require.NoError(t, err)
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var got map[string]any
	require.NoError(t, json.NewDecoder(c).Decode(&got))
	require.Equal(t, false, got["ok"])
	require.NotContains(t, fmt.Sprint(got), "hunter2")
	_, err = c.Read(make([]byte, 1))
	require.Error(t, err)

	cl := d.dials(t)
	require.Equal(t, CodeUnknown, code(t, cl.ask(bg, Request{Op: "dance"}, nil)))
}

// What is on its way is told while it is, and what an earlier mount left is
// decided about through the channel.
func TestTheChannel_Uploads(t *testing.T) {
	r := rig(t, false)
	d := mountDocs(t, r)
	c := d.dials(t)
	st, err := c.Status(bg)
	require.NoError(t, err)
	require.True(t, st.Settled)
	require.NoError(t, c.Watch(bg))

	fail := func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Query().Get("action") == "upload" {
			panic(http.ErrAbortHandler)
		}
		return false
	}
	r.Hook(fail)
	f, err := d.FS.CreateFile(bg, "/plan.txt", os.O_RDWR)
	require.NoError(t, err)
	_, err = f.WriteAt(bg, []byte("a plan"), 0)
	require.NoError(t, err)
	e := next(t, c, EventUploads)
	if len(e.Uploads) == 1 && e.Uploads[0].Size == 0 {
		// On a slow machine the file is told of as it was made, before the write.
		e = next(t, c, EventUploads)
	}
	require.Equal(t, []mountfs.Upload{{Path: "/plan.txt", State: mountfs.UploadOpen, Size: 6}}, e.Uploads)
	require.EqualValues(t, 6, e.Pending)
	st, err = c.Status(bg)
	require.NoError(t, err)
	require.False(t, st.Settled)
	require.EqualValues(t, 6, st.Pending)

	require.Error(t, f.Close(bg))
	// The notice comes as the save fails and the end of the upload with the next
	// look, a second apart at most: either may be first.
	var n, end Event
	for n.Event == "" || end.Event == "" {
		select {
		case e, ok := <-c.Events():
			require.True(t, ok, "the channel ended")
			switch {
			case e.Event == EventNotice:
				n = e
			case e.Event == EventUploads && len(e.Uploads) == 0:
				end = e
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("notice %q, end of the upload %q", n.Event, end.Event)
		}
	}
	require.Equal(t, mountfs.NoticeKept, n.Kind)
	require.Equal(t, []mountfs.NoticeAction{mountfs.ActionRecover}, n.Actions)
	st, err = c.Status(bg)
	require.NoError(t, err)
	require.False(t, st.Settled)
	require.Equal(t, 1, st.Left)
	over, err := c.Transfers(bg)
	require.NoError(t, err)
	require.Len(t, over, 1)
	require.Equal(t, "/plan.txt", over[0].Path)
	require.Equal(t, mountfs.TransferFailed, over[0].State)
	require.EqualValues(t, 6, over[0].Size)
	r.Hook(nil)

	left, err := c.Left(bg, true)
	require.NoError(t, err)
	require.Len(t, left, 1)
	require.Equal(t, "/plan.txt", left[0].Path)
	_, err = c.Recover(bg, mountfs.Recovery{ID: "none", Action: mountfs.RecoverUpload})
	require.Equal(t, mountfs.RecoverNone, code(t, err))
	done, err := c.Recover(bg, mountfs.Recovery{ID: left[0].ID, Action: mountfs.RecoverUpload})
	require.NoError(t, err)
	require.Equal(t, "docs://plan.txt", done.Remote)
	next(t, c, EventChanged)
	require.Equal(t, "a plan", r.OnServer("plan.txt"))
	st, err = c.Status(bg)
	require.NoError(t, err)
	require.True(t, st.Settled)
	latest := func() string {
		over, err := c.Transfers(bg)
		require.NoError(t, err)
		return over[0].Path + " " + string(over[0].State)
	}
	require.Equal(t, "/plan.txt uploaded", latest())
	next(t, c, EventChanged) // the upload, as the next look finds it

	// Saved between two looks: whoever watches is told all the same.
	f, err = d.FS.CreateFile(bg, "/small.txt", os.O_RDWR)
	require.NoError(t, err)
	_, err = f.WriteAt(bg, []byte("small"), 0)
	require.NoError(t, err)
	require.NoError(t, f.Close(bg))
	require.Equal(t, "/small.txt uploaded", latest())
	next(t, c, EventChanged)
}
