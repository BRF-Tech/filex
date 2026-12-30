//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountctl"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
)

const (
	mountChildEnv   = "FILEX_TEST_MOUNT_CHILD"
	mountControlEnv = "FILEX_TEST_MOUNT_CONTROL"
)

// TestMountChild is not a test: it is the `filex mount` of the test below.
func TestMountChild(t *testing.T) {
	at := os.Getenv(mountChildEnv)
	if at == "" {
		t.Skip("run by TestMountIsDetachedAfterACrash")
	}
	cmd := mountCmd()
	args := []string{"--remote", "docs://", "--via", "fuse", at}
	if os.Getenv(mountControlEnv) != "" {
		args = append(args, "--control")
	}
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "mount:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func needFuse(t *testing.T) {
	t.Helper()
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		if os.Getenv("FILEX_MOUNT_TEST") == "1" {
			t.Fatal(err)
		}
		t.Skip("no FUSE here")
	}
	_ = f.Close()
}

func mounted(t *testing.T, at string) bool {
	t.Helper()
	b, err := os.ReadFile("/proc/self/mountinfo")
	require.NoError(t, err)
	return strings.Contains(string(b), " "+at+" ")
}

// A killed `filex mount` leaves no folder that answers every program with
// "Transport endpoint is not connected". Before: it did, until somebody ran
// fusermount.
func TestMountIsDetachedAfterACrash(t *testing.T) {
	needFuse(t)
	r := mountrig.New(t, mountrig.Options{})
	r.Save("plan.txt", "a plan")
	for _, c := range []struct {
		name string
		sig  syscall.Signal
		// all: the process beside it is asked to stop as well, as systemd does
		// with what is left of a service whose main process died.
		all bool
	}{{"killed", syscall.SIGKILL, false}, {"killed in a service", syscall.SIGKILL, true}, {"stopped", syscall.SIGTERM, false}} {
		t.Run(c.name, func(t *testing.T) {
			at, log := t.TempDir(), &pvSyncBuffer{}
			child := exec.Command(os.Args[0], "-test.run=^TestMountChild$")
			child.Env = append(os.Environ(), mountChildEnv+"="+at, "FILEX_URL="+r.URL, "FILEX_TOKEN="+r.Token, "HOME="+t.TempDir())
			child.Stdout, child.Stderr = log, log
			require.NoError(t, child.Start())
			t.Cleanup(func() { _ = child.Process.Kill(); _ = exec.Command("fusermount3", "-u", "-z", at).Run() })
			require.Eventually(t, func() bool { return strings.Contains(log.String(), "mounted ") }, 30*time.Second, 50*time.Millisecond, "%s", log)
			b, err := os.ReadFile(filepath.Join(at, "plan.txt"))
			require.NoError(t, err)
			require.Equal(t, "a plan", string(b))
			out, _ := exec.Command("sh", "-c", fmt.Sprintf("cat /proc/[0-9]*/stat 2>/dev/null | awk '$4 == %d {print $1}'", child.Process.Pid)).Output()
			guards := strings.Fields(string(out))
			require.Len(t, guards, 1, "the process beside it")

			start := time.Now()
			if c.all {
				guard, err := strconv.Atoi(guards[0])
				require.NoError(t, err)
				// It ignores the signal once it runs, not while it starts.
				require.Eventually(t, func() bool {
					b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", guard))
					for _, l := range strings.Split(string(b), "\n") {
						if mask, ok := strings.CutPrefix(l, "SigIgn:"); ok {
							n, _ := strconv.ParseUint(strings.TrimSpace(mask), 16, 64)
							return n&(1<<(uint(syscall.SIGTERM)-1)) != 0
						}
					}
					return false
				}, 10*time.Second, 20*time.Millisecond, "a SIGTERM ends the process beside the drive")
				require.NoError(t, syscall.Kill(guard, syscall.SIGTERM))
			}
			require.NoError(t, child.Process.Signal(c.sig))
			_ = child.Wait()
			require.Eventually(t, func() bool { return !mounted(t, at) }, 20*time.Second, 50*time.Millisecond, "%s", log)
			t.Logf("detached after %v", time.Since(start).Round(10*time.Millisecond))
			_, err = os.ReadDir(at)
			require.NoError(t, err)
		})
	}
}

// A mount that is killed in the middle of an upload: what was written is still
// here, under the name it has, and goes to the server when somebody says so.
func TestMountRecover(t *testing.T) {
	needFuse(t)
	r := mountrig.New(t, mountrig.Options{})
	r.Save("plan.txt", "a plan")
	home, at, log := t.TempDir(), t.TempDir(), &pvSyncBuffer{}
	t.Setenv("HOME", home)
	t.Setenv("FILEX_URL", r.URL)
	t.Setenv("FILEX_TOKEN", r.Token)
	run := func(args ...string) (string, int) {
		var out bytes.Buffer
		cmd := mountCmd()
		cmd.SetArgs(args)
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), exitCode(err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestMountChild$")
	child.Env = append(os.Environ(), mountChildEnv+"="+at)
	child.Stdout, child.Stderr = log, log
	require.NoError(t, child.Start())
	t.Cleanup(func() { _ = child.Process.Kill(); _ = exec.Command("fusermount3", "-u", "-z", at).Run() })
	require.Eventually(t, func() bool { return strings.Contains(log.String(), "mounted ") }, 30*time.Second, 50*time.Millisecond, "%s", log)
	out, code := run("status")
	require.Equal(t, 0, code, out)
	require.Contains(t, out, "everything that was written is on the server")

	stuck := make(chan struct{})
	r.Hook(func(_ http.ResponseWriter, req *http.Request) bool {
		if req.URL.Query().Get("action") == "upload" {
			<-stuck
			panic(http.ErrAbortHandler)
		}
		return false
	})
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		// ⚠ Not os.WriteFile: the system empties the file first, as a save of
		// its own, and that is the upload that would be stuck.
		if f, err := os.OpenFile(filepath.Join(at, "plan.txt"), os.O_RDWR, 0); err == nil {
			_, _ = f.WriteString("a better plan")
			_ = f.Close()
		}
	}()
	require.Eventually(t, func() bool {
		out, code = run("status")
		return code == exitMountPending && strings.Contains(out, "is being uploaded")
	}, 20*time.Second, 100*time.Millisecond)
	begun := time.Now()
	out, code = run("status", "--wait", "--timeout", "1s", "--json")
	require.Equal(t, exitMountPending, code, out)
	require.GreaterOrEqual(t, time.Since(begun), time.Second)
	var all []mountctl.Status
	require.NoError(t, json.Unmarshal([]byte(out), &all))
	require.Len(t, all, 1)
	require.False(t, all[0].Settled)
	require.Len(t, all[0].Uploads, 1)
	require.Equal(t, "/plan.txt", all[0].Uploads[0].Path)

	require.NoError(t, child.Process.Kill())
	_ = child.Wait()
	close(stuck)
	r.Hook(nil)
	<-wrote
	require.Equal(t, "a plan", r.OnServer("plan.txt"))

	out, code = run("status")
	require.Equal(t, exitMountStuck, code, "no drive is there to say it: %s", out)
	require.Contains(t, out, "1 file(s)")

	out, code = run("recover", "--json")
	require.Equal(t, 0, code, out)
	var left []mountfs.LeftFile
	require.NoError(t, json.Unmarshal([]byte(out), &left))
	require.Len(t, left, 1)
	require.Equal(t, "docs://plan.txt", left[0].Remote)
	out, _ = run("recover")
	require.Contains(t, out, "docs://plan.txt")
	out, code = run("recover", left[0].ID[:8], "--upload")
	require.Equal(t, 0, code, out)
	require.Equal(t, "a better plan", r.OnServer("plan.txt"))
	out, _ = run("recover")
	require.Contains(t, out, "everything that was written is on the server")
}

// Signing out while the drive runs on the session: refused, and with --force
// what was not uploaded is still here after the next login.
func TestMountAndLogout(t *testing.T) {
	needFuse(t)
	r := mountrig.New(t, mountrig.Options{})
	r.Save("plan.txt", "a plan")
	at, log := t.TempDir(), &pvSyncBuffer{}
	t.Setenv("HOME", t.TempDir())
	cfg := signedIn(t, cliclient.FileConfig{URL: r.URL, Token: r.Token})
	t.Setenv("FILEX_CLI_CONFIG", cfg)
	run := func(args ...string) (string, int) {
		var out bytes.Buffer
		cmd := mountCmd()
		cmd.SetArgs(args)
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), exitCode(err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestMountChild$")
	child.Env = append(os.Environ(), mountChildEnv+"="+at)
	child.Stdout, child.Stderr = log, log
	require.NoError(t, child.Start())
	t.Cleanup(func() { _ = child.Process.Kill(); _ = exec.Command("fusermount3", "-u", "-z", at).Run() })
	require.Eventually(t, func() bool { return strings.Contains(log.String(), "mounted ") }, 30*time.Second, 50*time.Millisecond, "%s", log)
	f, err := os.OpenFile(filepath.Join(at, "plan.txt"), os.O_RDWR, 0)
	require.NoError(t, err)
	_, err = f.WriteString("a better plan")
	require.NoError(t, err)

	_, _, err = logout(t, cfg)
	require.ErrorContains(t, err, at)
	out, code := run("status")
	require.Equal(t, exitMountPending, code, out)
	_, _, err = logout(t, cfg, "--force")
	require.NoError(t, err)
	require.Error(t, f.Close(), "the program is told that it was not saved")
	// The system closes the file a moment after the program does, and the drive
	// tries once more then.
	require.Eventually(t, func() bool {
		out, code = run("status")
		return code == exitMountStuck
	}, 20*time.Second, 100*time.Millisecond)

	require.NoError(t, child.Process.Signal(syscall.SIGTERM))
	_ = child.Wait()
	require.Equal(t, "a plan", r.OnServer("plan.txt"))
	out, code = run("status")
	require.Equal(t, exitMountStuck, code, "it is still here: %s", out)
	out, code = run("recover")
	require.Equal(t, 0, code, "it is listed although nobody is signed in: %s", out)
	require.Contains(t, out, "plan.txt")

	require.NoError(t, cliclient.SaveFileConfig(cfg, cliclient.FileConfig{URL: r.URL, Token: r.SignIn()}))
	out, code = run("recover", "--json")
	require.Equal(t, 0, code, out)
	var left []mountfs.LeftFile
	require.NoError(t, json.Unmarshal([]byte(out), &left))
	require.Len(t, left, 1)
	require.Equal(t, "docs://plan.txt", left[0].Remote)
	out, code = run("recover", left[0].ID[:8], "--upload")
	require.Equal(t, 0, code, out)
	require.Equal(t, "a better plan", r.OnServer("plan.txt"))
}
