package mountdav

import (
	"context"
	"os"
	"runtime"
	"slices"
	"testing"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
	"github.com/brf-tech/filex/backend/internal/mountvia"
)

// liveEnv, set to 1, has the system connect the drives: `net use`,
// mount_webdav. Never by itself: the person at this computer sees them.
const liveEnv = "FILEX_MOUNT_TEST_DAV"

// TestLive_Scenarios is TestScenarios with the system's own client in the place
// of the imitated one, and the calls every program makes.
func TestLive_Scenarios(t *testing.T) {
	if os.Getenv(liveEnv) != "1" {
		t.Skipf("%s=1 connects real drives", liveEnv)
	}
	if runtime.GOOS == "linux" {
		// Measured with gvfs 1.57: its folder refuses to open a file for reading
		// and writing ("operation not supported"), which most of the list does.
		t.Skip("GNOME's folder of a network drive cannot change a file in place")
	}
	f := face(false)
	f.Attach = func(t *testing.T, r *mounttest.Rig, change func(*mountfs.Config)) mounttest.Disk {
		t.Helper()
		m, _, err := mountvia.Attach(context.Background(), mountvia.DAV, []mountvia.Face{Face{SpoolDir: t.TempDir()}},
			mountvia.Request{FS: r.FS(change), Label: "filex-test", Lang: "en", Debug: os.Getenv(liveEnv+"_DEBUG") == "1", Say: func(n mountvia.Notice) { t.Log(n.Text) }})
		must(t, err)
		t.Cleanup(func() {
			if err := m.Unmount(); err != nil {
				t.Errorf("unmount %s: %v", m.Where(), err)
			}
		})
		if m.Path() == "" {
			t.Fatalf("no folder to open files in: %s", m.Where())
		}
		return mounttest.Folder(m.Path())
	}
	if runtime.GOOS == "windows" {
		f.Differs["ALargeDocumentSavedAgainAndAgain"] = "Windows opens no file over 50 MB over WebDAV"
		// Measured (filex-windows-lab run 52392536811): 58 and 59 seconds, with
		// the drives of 0.75.2 as well. What is saved from an older version is
		// saved beside the newer one (TestLive_NothingIsLostToTheCache).
		for _, name := range []string{
			"ReadsWhatAnotherComputerSaved", "AnEditKeepsWhatAnotherComputerSaved", "TwoEditsAtOnceKeepBoth",
			"AnOpenFileNeverMixesTwoVersions", "ReplacingSavesInTurnMakeNoCopies",
			"ASaveRightAfterAnotherPersonsIsWholeOrRefused",
		} {
			f.Differs[name] = "Windows' WebDAV client reads a file it has read from its own copy for a minute"
		}
		f.Differs["ADocumentEditedElsewhereOpensForReading"] = "Windows sent no LOCK at all for a program that lets others write to the file it edits (run 52393240585)"
	}
	mounttest.Run(t, f, nil)
}

// Windows changes the copy it has, which may be older than what somebody else
// saved. Both are on the server afterwards.
func TestLive_NothingIsLostToTheCache(t *testing.T) {
	if os.Getenv(liveEnv) != "1" || runtime.GOOS != "windows" {
		t.Skipf("%s=1 connects real drives, and this is about Windows", liveEnv)
	}
	r := mounttest.NewRig(t, true)
	r.Save("plan.txt", "one")
	m, _, err := mountvia.Attach(context.Background(), mountvia.DAV, []mountvia.Face{Face{SpoolDir: t.TempDir()}},
		mountvia.Request{FS: r.FS(nil), Label: "filex-test", Lang: "en", Say: func(n mountvia.Notice) { t.Log(n.Text) }})
	must(t, err)
	defer func() { must(t, m.Unmount()) }()
	d := mounttest.Folder(m.Path())
	for _, turn := range []string{"a", "b", "c"} {
		_, err := d.Read("plan.txt")
		must(t, err)
		r.Save("plan.txt", "theirs "+turn)
		f, err := d.Open("plan.txt", true)
		must(t, err)
		must(t, f.Truncate(0))
		_, err = f.WriteAt([]byte("mine "+turn), 0)
		must(t, err)
		must(t, f.Close())
		eventually(t, "both of turn "+turn, func() bool {
			var all []string
			for _, n := range r.Names() {
				all = append(all, r.OnServer(n))
			}
			return slices.Contains(all, "theirs "+turn) && slices.Contains(all, "mine "+turn)
		})
	}
}
