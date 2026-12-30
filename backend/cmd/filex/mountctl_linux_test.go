//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/e2eview"
	"github.com/brf-tech/filex/backend/internal/mountctl"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
)

// A drive as the desktop app starts it, and a terminal beside it.
func TestMountControl(t *testing.T) {
	needFuse(t)
	r := mountrig.New(t, mountrig.Options{})
	r.Put("plan.txt", []byte("a plan"))
	made, err := e2edecrypt.CreateFolder("the password", e2edecrypt.CreateOptions{})
	require.NoError(t, err)
	r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
	view := e2eview.New(r.Client(), e2eview.Config{TempDir: t.TempDir()})
	defer view.Close()
	_, err = view.Unlock(t.Context(), "docs://accounts", e2eview.Secret{Password: "the password"})
	require.NoError(t, err)
	dir, err := cliclient.ParseRemotePath("docs://accounts")
	require.NoError(t, err)
	_, err = view.UploadContent(t.Context(), strings.NewReader("a secret"), 8, dir, "a.txt", "")
	require.NoError(t, err)

	home, at := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	events, log := &pvSyncBuffer{}, &pvSyncBuffer{}
	child := exec.Command(os.Args[0], "-test.run=^TestMountChild$")
	child.Env = append(os.Environ(), mountChildEnv+"="+at, mountControlEnv+"=1", "FILEX_URL="+r.URL, "FILEX_TOKEN="+r.Token)
	child.Stdout, child.Stderr = events, log
	stdin, err := child.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, child.Start())
	t.Cleanup(func() { _ = child.Process.Kill(); _ = exec.Command("fusermount3", "-u", "-z", at).Run() })
	has := func(what string) func() bool {
		return func() bool { return strings.Contains(events.String(), `"event":"`+what+`"`) }
	}
	require.Eventually(t, has("mounted"), 30*time.Second, 50*time.Millisecond, "%s", log)
	var ev mountEvent
	require.NoError(t, json.Unmarshal([]byte(strings.SplitN(events.String(), "\n", 2)[0]), &ev), "%s", events)
	require.Equal(t, at, ev.Path)
	require.Equal(t, "fuse", ev.Via)
	require.NotEmpty(t, ev.Control)

	run := func(in string, args ...string) (string, error) {
		var out bytes.Buffer
		cmd := mountCmd()
		cmd.SetArgs(args)
		cmd.SetIn(strings.NewReader(in))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), err
	}
	secret := filepath.Join(at, "accounts", "a.txt")
	_, err = os.ReadFile(secret)
	require.ErrorIs(t, err, os.ErrPermission)
	out, err := run("", "status")
	require.NoError(t, err)
	require.Contains(t, out, at)
	require.Contains(t, out, "docs://accounts")
	require.Contains(t, out, "locked")

	// `filex client logout` finds this drive when it runs on the saved session,
	// and does not sign out under it.
	session := cliclient.FileConfig{URL: r.URL, Token: r.Token}
	cfgPath := signedIn(t, session)
	_, _, err = logout(t, cfgPath)
	require.ErrorContains(t, err, "nothing was signed out")
	require.ErrorContains(t, err, at)
	require.Equal(t, session, saved(t, cfgPath))

	_, err = run("another\n", "unlock", "docs://accounts", "--password-stdin")
	var exit *exitError
	require.True(t, errors.As(err, &exit), "%v", err)
	require.Equal(t, exitDecryptWrongSecret, exit.code)
	out, err = run("the password\n", "unlock", filepath.Join(at, "accounts"), "--password-stdin")
	require.NoError(t, err)
	require.Contains(t, out, "unlocked docs://accounts")
	b, err := os.ReadFile(secret)
	require.NoError(t, err)
	require.Equal(t, "a secret", string(b))

	f, err := os.OpenFile(secret, os.O_RDWR, 0)
	require.NoError(t, err)
	_, err = run("", "lock", "docs://accounts")
	require.ErrorContains(t, err, "a.txt", "it is open for writing")
	require.NoError(t, f.Close())
	// The system says that a file is closed a moment after close() has returned.
	require.Eventually(t, func() bool {
		_, err = run("", "lock", at, "docs://accounts")
		return err == nil
	}, 10*time.Second, 50*time.Millisecond, "the folder cannot be locked")
	_, err = os.ReadFile(secret)
	require.ErrorIs(t, err, os.ErrPermission)

	out, err = run("", "status", "--json")
	require.NoError(t, err)
	var all []mountctl.Status
	require.NoError(t, json.Unmarshal([]byte(out), &all))
	require.Len(t, all, 1)
	require.NotContains(t, log.String()+events.String(), "the password")

	// Whoever started it is gone.
	require.NoError(t, stdin.Close())
	require.Eventually(t, has("unmounted"), 30*time.Second, 50*time.Millisecond, "%s", log)
	require.NoError(t, child.Wait())
	require.False(t, mounted(t, at))
	out, err = run("", "status")
	require.NoError(t, err)
	require.Contains(t, out, "no drive is mounted")
}
