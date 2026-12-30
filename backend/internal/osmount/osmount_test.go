package osmount

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAFolderMadeForTheDriveGoesWithIt(t *testing.T) {
	at := filepath.Join(t.TempDir(), "a", "b")
	dir, done, err := Folder(at, DrivesHome, "docs")
	if err != nil || dir != at {
		t.Fatal(dir, err)
	}
	done()
	if _, err := os.Stat(at); !os.IsNotExist(err) {
		t.Error("it is still there")
	}

	// One with something in it, and one that was there before, stay.
	_, done, err = Folder(at, DrivesHome, "docs")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(at, "mine"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	done()
	if _, err := os.Stat(filepath.Join(at, "mine")); err != nil {
		t.Error(err)
	}
	own := t.TempDir()
	_, done, err = Folder(own, DrivesHome, "docs")
	if err != nil {
		t.Fatal(err)
	}
	done()
	if _, err := os.Stat(own); err != nil {
		t.Error("the person's own folder was removed")
	}
	if _, _, err := Folder(filepath.Join(at, "mine"), "", ""); err == nil {
		t.Error("a file is no place for a drive")
	}
}

func TestVolumeName(t *testing.T) {
	for in, want := range map[string]string{"Kasa": "Kasa", "a/b:c": "a_b_c", "": "filex", "..": "filex"} {
		if got := VolumeName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestTheFolderOfAnotherDriveIsNotTaken(t *testing.T) {
	at := filepath.Join(t.TempDir(), "docs")
	for _, want := range []string{at, at + " 2", at + " 3"} {
		got, err := freeFolder(at)
		if err != nil || got != want {
			t.Fatalf("%q, %v; want %q", got, err, want)
		}
		if err := os.MkdirAll(filepath.Join(got, "theirs"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheLoginOfADrive(t *testing.T) {
	for goos, asks := range map[string]bool{"darwin": true, "linux": true, "freebsd": true, "windows": false} {
		l, err := NewLogin(goos)
		if err != nil || (l != nil) != asks {
			t.Errorf("%s: %v, %v", goos, l, err)
		}
		args := webdavArgs(DAV{URL: "http://localhost:1/x/", Label: "Kasa/1", Login: l}, "/tmp/d")
		if want := []string{"-S", "-v", "Kasa_1", "http://localhost:1/x/", "/tmp/d"}; asks != (args[0] == "-i") || !slices.Equal(args[len(args)-5:], want) {
			t.Errorf("%s: %q", goos, args)
		}
	}
}
