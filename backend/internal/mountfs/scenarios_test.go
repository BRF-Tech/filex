//go:build linux || windows

package mountfs_test

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
	"github.com/brf-tech/filex/backend/internal/mountvia"
)

// Real mounts of one real server, used the way programs use them: os.Open,
// os.WriteFile, close. Nothing is faked but the second computer, which is a
// second mount on this one.
var driver = mounttest.Face{
	Attach: attach,
	// Windows asks the file system to close after CloseHandle has returned, and
	// throws the answer away.
	CloseSays: runtime.GOOS == "linux",
}

func attach(t *testing.T, r *mounttest.Rig, change func(*mountfs.Config)) mounttest.Disk {
	t.Helper()
	const env = "FILEX_MOUNT_TEST" // live_test.go
	must := os.Getenv(env) == "1"
	if !must && !hasDriver() {
		t.Skipf("no file system driver here (%s=1 makes this a failure)", env)
	}
	req := mountvia.Request{FS: r.FS(change), Debug: os.Getenv(env+"_DEBUG") == "1"}
	if runtime.GOOS != "windows" {
		req.Mountpoint = t.TempDir()
	}
	m, err := mountvia.Driver{}.Attach(context.Background(), req)
	if err != nil {
		if must {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	t.Cleanup(func() {
		var err error
		for range 50 {
			if err = m.Unmount(); err == nil {
				m.Wait()
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Errorf("unmount %s: %v", m.Where(), err)
	})
	return mounttest.Folder(m.Path())
}

// hasDriver: never by itself on Windows. A mount is a drive the person at this
// computer sees in Explorer.
func hasDriver() bool {
	if runtime.GOOS == "windows" {
		return false
	}
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	_, err3 := exec.LookPath("fusermount3")
	_, err2 := exec.LookPath("fusermount")
	return err3 == nil || err2 == nil
}

func replacing(name string) bool { return strings.Contains(name, "Replacing") }

// Two tests, because the first takes as long as all the others together and
// the lab runs them side by side (packaging/windows-lab/mount.yml).
func TestLive_ReplacingScenarios(t *testing.T) { mounttest.Run(t, driver, replacing) }

func TestLive_Scenarios(t *testing.T) {
	mounttest.Run(t, driver, func(name string) bool { return !replacing(name) })
}
