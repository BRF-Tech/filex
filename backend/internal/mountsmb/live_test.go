package mountsmb

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
	"github.com/brf-tech/filex/backend/internal/mountvia"
)

// liveEnv, set to 1, lets this computer's own client connect drives: Windows
// and macOS through osmount, Linux through mount.cifs, which takes root. Never
// by itself: the person at this computer sees them.
const liveEnv = "FILEX_MOUNT_TEST_SMB"

// systems is Face with the client this computer has.
type systems struct{ Face }

func (systems) Attach(ctx context.Context, req mountvia.Request) (mountvia.Mount, error) {
	return attach(ctx, req, liveClient)
}

// TestLive_Scenarios is TestScenarios with the system's own client in the place
// of the tests', and the calls every program makes.
func TestLive_Scenarios(t *testing.T) {
	if os.Getenv(liveEnv) != "1" {
		t.Skipf("%s=1 connects real drives", liveEnv)
	}
	f := mounttest.Face{
		Attach: func(t *testing.T, r *mounttest.Rig, change func(*mountfs.Config)) mounttest.Disk {
			t.Helper()
			m, _, err := mountvia.Attach(context.Background(), mountvia.SMB, []mountvia.Face{systems{}},
				mountvia.Request{FS: r.FS(change), Label: "filex-test", Lang: "en", Say: func(n mountvia.Notice) { t.Log(n.Text) }})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := m.Unmount(); err != nil {
					t.Errorf("unmount %s: %v", m.Where(), err)
				}
			})
			if runtime.GOOS == "darwin" {
				return forgetful{mounttest.Folder(m.Path()), t}
			}
			if runtime.GOOS == "windows" {
				return insistent{mounttest.Folder(m.Path()), t}
			}
			return mounttest.Folder(m.Path())
		},
		CloseSays: true,
	}
	if runtime.GOOS == "windows" {
		f.CloseSays = false // CloseHandle has no word for it; FlushFileBuffers has
	}
	if runtime.GOOS == "linux" {
		// Its close(2) does not pass on what the server answered, and it reads
		// every open of a file through the first one that is open.
		f.CloseSays = false
		f.Differs = map[string]string{"AnOpenFileNeverMixesTwoVersions": "Linux reads a file through whichever open it has"}
	}
	if runtime.GOOS == "darwin" {
		// Measured with macOS 15: a later open gets an error until the first one
		// is closed. Never the old bytes, nor bytes of both.
		f.Differs = map[string]string{"AnOpenFileNeverMixesTwoVersions": "macOS reads a file through one handle for all of its opens"}
	}
	mounttest.Run(t, f, nil)
}

// forgetful is a folder of macOS, which for a moment goes on saying that a name
// is not there after it has seen it gone: between somebody else's two steps of
// putting a new file in a document's place.
type forgetful struct {
	mounttest.Folder
	t *testing.T
}

func (d forgetful) Open(name string, edit bool) (f mounttest.File, err error) {
	start := time.Now()
	for time.Since(start) < 10*time.Second {
		if f, err = d.Folder.Open(name, edit); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if took := time.Since(start); took > time.Second {
		d.t.Logf("%s was there after %s", name, took)
	}
	return f, err
}

// insistent is a folder of Windows, whose client now and then refuses to rename
// a file over another one, without asking the server, and does it when it is
// asked again. Measured on Windows 11 for ARM: 1.2 % of 768 saves on this drive
// and 1.1 % of 11670 in a folder that Windows itself shares.
type insistent struct {
	mounttest.Folder
	t *testing.T
}

func (d insistent) Rename(from, to string) error {
	err := d.Folder.Rename(from, to)
	for n := 1; n <= 5 && errors.Is(err, fs.ErrPermission); n++ {
		time.Sleep(20 * time.Millisecond)
		d.t.Logf("%s to %s, asked again after: %v", from, to, err)
		err = d.Folder.Rename(from, to)
	}
	return err
}
