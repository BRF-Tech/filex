package filesync

import (
	"reflect"
	"testing"

	"github.com/brf-tech/filex/backend/internal/homename"
)

// The accounts' own folders on this computer (GitHub #163): stored on the
// server under the account's uid, synced here under the owner's name. The
// server is never changed by it - no upload, no folder made, nothing deleted
// or renamed - on any pass.

const (
	uidA = "1a2b3c4d-0000-4000-8000-00000000000a"
	uidB = "5e6f7a8b-0000-4000-8000-00000000000b"
)

// homes names uidA and uidB under users/ of the rig's pair (docs://work).
func homes(a, b string) homename.Names {
	return homename.New("", "", map[string]string{
		"docs://work/users/" + uidA: a,
		"docs://work/users/" + uidB: b,
	})
}

// untouched fails the test when the server's content or its write counters
// moved since before.
func untouched(t *testing.T, r *rig, before serverState, uploads, mkdirs int) {
	t.Helper()
	if after := stateOf(r.srv); !reflect.DeepEqual(after, before) {
		t.Fatalf("the server changed:\nbefore %v\nafter  %v", before, after)
	}
	if r.srv.uploads != uploads || r.srv.mkdirs != mkdirs {
		t.Fatalf("the server was written to: %d uploads, %d folders made", r.srv.uploads-uploads, r.srv.mkdirs-mkdirs)
	}
}

func TestOwnFolders_ANewMirrorNamesThemAfterTheirOwners(t *testing.T) {
	for _, goos := range []string{"linux", "windows", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			r := newRig(t)
			r.engine.GOOS = goos
			r.engine.HomeNames = homes("Ali Veli", "Ayşe")
			r.writeRemote("users/"+uidA+"/a.txt", "a")
			r.writeRemote("users/"+uidB+"/b.txt", "b")
			before := stateOf(r.srv)
			res := r.run()
			if r.readLocal("users/Ali Veli/a.txt") != "a" || r.readLocal("users/Ayşe/b.txt") != "b" {
				t.Fatal("the own folders did not come down under their owners' names")
			}
			if r.localExists("users/"+uidA) || r.localExists("users/"+uidB) {
				t.Fatal("a uid folder was made here")
			}
			if len(res.Names) != 0 {
				t.Fatalf("an owner's name is not a name to report: %+v", res.Names)
			}
			untouched(t, r, before, 0, 0)
			if saved, _ := r.engine.Store.LoadNames("p1"); saved["users/"+uidA] != "users/Ali Veli" {
				t.Fatalf("the pairing kept is %v", saved)
			}
			// Again: nothing to do, nothing said.
			if res := r.run(); len(res.Names) != 0 {
				t.Fatalf("second pass reported %+v", res.Names)
			}
			untouched(t, r, before, 0, 0)

			// Changes go both ways, to and from the uid on the server.
			r.clock = r.clock.Add(1e12)
			r.writeLocal("users/Ali Veli/new.txt", "from here")
			r.writeRemote("users/"+uidB+"/b.txt", "b2")
			r.run()
			if got := string(r.srv.files["users/"+uidA+"/new.txt"]); got != "from here" {
				t.Fatalf("a file made here reached %q", got)
			}
			if r.readLocal("users/Ayşe/b.txt") != "b2" {
				t.Fatal("a change on the server did not reach the owner's folder here")
			}
			if r.srv.dirs["users/Ali Veli"] || r.srv.dirs["users/Ayşe"] {
				t.Fatal("a folder of an owner's name was made on the server")
			}
		})
	}
}

func TestOwnFolders_TwoOwnersOfOneNameAreMarked(t *testing.T) {
	r := newRig(t)
	r.engine.GOOS = "windows"
	r.engine.HomeNames = homes("Ali", "ali")
	r.writeRemote("users/"+uidA+"/a.txt", "a")
	r.writeRemote("users/"+uidB+"/b.txt", "b")
	before := stateOf(r.srv)
	r.run()
	if r.readLocal("users/Ali (1a2b3c4d)/a.txt") != "a" || r.readLocal("users/ali (5e6f7a8b)/b.txt") != "b" {
		t.Fatal("two owners of one name (one name on Windows) are not told apart")
	}
	untouched(t, r, before, 0, 0)
}

func TestOwnFolders_ARealFolderOfThatNameKeepsIt(t *testing.T) {
	r := newRig(t)
	r.engine.GOOS = "windows"
	r.engine.HomeNames = homes("Ali", "Ayşe")
	r.writeRemote("users/"+uidA+"/a.txt", "own")
	r.writeRemote("users/ALI/real.txt", "real")
	before := stateOf(r.srv)
	r.run()
	if r.readLocal("users/ALI/real.txt") != "real" || r.readLocal("users/Ali (1a2b3c4d)/a.txt") != "own" {
		t.Fatal("the real folder lost its name, or the own folder was merged into it")
	}
	if r.localExists("users/ALI/a.txt") {
		t.Fatal("the own folder's file landed in the real folder")
	}
	untouched(t, r, before, 0, 0)
}

// A name, once given, stays: the owner renamed, or a server that tells
// nothing any more (an older one, or a question that failed), renames
// nothing here and changes nothing there.
func TestOwnFolders_TheNameStaysWhenTheOwnersNameChanges(t *testing.T) {
	r := newRig(t)
	r.engine.HomeNames = homes("Ali", "Ayşe")
	r.writeRemote("users/"+uidA+"/a.txt", "a")
	r.run()
	before := stateOf(r.srv)
	for _, n := range []homename.Names{homes("Ali Veli", "Ayşe"), nil} {
		r.engine.HomeNames = n
		r.run()
		if r.readLocal("users/Ali/a.txt") != "a" || r.localExists("users/Ali Veli") || r.localExists("users/"+uidA) {
			t.Fatalf("with %v the folder here moved", n)
		}
		untouched(t, r, before, 0, 0)
	}
}

func TestOwnFolders_AServerThatTellsNothingKeepsTheUID(t *testing.T) {
	r := newRig(t)
	r.writeRemote("users/"+uidA+"/a.txt", "a")
	r.run()
	if r.readLocal("users/"+uidA+"/a.txt") != "a" {
		t.Fatal("with no names the folder is not under its uid")
	}
}

// A mirror made before 0.68.2 holds the folder under its uid: it stays so,
// and nothing is downloaded a second time or sent.
func TestOwnFolders_AnExistingMirrorKeepsItsUIDFolders(t *testing.T) {
	r := newRig(t)
	r.writeRemote("users/"+uidA+"/a.txt", "a")
	r.run()
	before := stateOf(r.srv)
	downloads := r.srv.downloads
	r.engine.HomeNames = homes("Ali", "Ayşe")
	r.writeRemote("users/"+uidB+"/b.txt", "b")
	before = stateOf(r.srv)
	r.run()
	if r.readLocal("users/"+uidA+"/a.txt") != "a" || r.localExists("users/Ali") {
		t.Fatal("the uid folder of an existing mirror was renamed or copied")
	}
	if r.readLocal("users/Ayşe/b.txt") != "b" {
		t.Fatal("an own folder new to the mirror did not take its owner's name")
	}
	if r.srv.downloads != downloads+1 {
		t.Fatalf("%d downloads, want only the new folder's file", r.srv.downloads-downloads)
	}
	untouched(t, r, before, 0, 0)
}

// A pair added again over its old mirror (or a kept folder taken in by its
// parent) finds the owner's folder already here: it is that folder, compared
// and not copied - no second folder on the server, nothing uploaded.
func TestOwnFolders_AFolderOfThatNameHereIsTheOwnFolder(t *testing.T) {
	r := newRig(t)
	r.engine.HomeNames = homes("Ali", "Ayşe")
	r.writeRemote("users/"+uidA+"/a.txt", "same")
	r.writeLocal("users/Ali/a.txt", "same")
	before := stateOf(r.srv)
	r.run()
	if r.localExists("users/Ali (1a2b3c4d)") || r.localExists("users/"+uidA) {
		t.Fatal("the folder here was not taken as the own folder")
	}
	untouched(t, r, before, 0, 0)
	if saved, _ := r.engine.Store.LoadNames("p1"); saved["users/"+uidA] != "users/Ali" {
		t.Fatalf("the pairing kept is %v", saved)
	}
}

// A server FILE of that name is a real item too: the own folder is marked.
func TestOwnFolders_ARealFileOfThatNameGivesTheMark(t *testing.T) {
	r := newRig(t)
	r.engine.HomeNames = homes("Ali", "Ayşe")
	r.writeRemote("users/"+uidA+"/a.txt", "a")
	r.writeRemote("users/Ali", "a file")
	r.run()
	if r.readLocal("users/Ali (1a2b3c4d)/a.txt") != "a" || r.readLocal("users/Ali") != "a file" {
		t.Fatal("the own folder did not take the marked name beside the file")
	}
}

// An own folder that appears while the mirror runs (a new account) and is
// first seen by a pass of one folder is named from its parent, the same.
func TestOwnFolders_ATargetedPassNamesItToo(t *testing.T) {
	r := newRig(t)
	r.engine.HomeNames = homes("Ali", "Ayşe")
	r.writeRemote("users/keep.txt", "k")
	r.run()
	r.writeRemote("users/"+uidA+"/a.txt", "a")
	before := stateOf(r.srv)
	r.runDirs("users/" + uidA)
	if r.readLocal("users/Ali/a.txt") != "a" || r.localExists("users/"+uidA) {
		t.Fatal("a targeted pass did not name the own folder")
	}
	r.writeRemote("users/"+uidA+"/later.txt", "l")
	before = stateOf(r.srv)
	r.runDirs("users/" + uidA)
	if r.readLocal("users/Ali/later.txt") != "l" || r.localExists("users/"+uidA) {
		t.Fatal("a targeted pass inside the own folder did not follow its name")
	}
	untouched(t, r, before, 0, 0)
}

// The pairing is on disk before the first file of the folder is fetched: a
// pass stopped after the ledger's checkpoint must not leave rows under the
// owner's name with no pairing to say whose they are (the next pass would read
// them as deleted on the server and fetch the folder again under another
// name).
func TestOwnFolders_ThePairingIsWrittenBeforeAnythingIsFetched(t *testing.T) {
	r := newRig(t)
	r.engine.HomeNames = homes("Ali", "Ayşe")
	r.writeRemote("users/"+uidA+"/a.txt", "a")
	var seen map[string]string
	r.srv.afterTransfer = func() {
		if seen == nil {
			seen, _ = r.engine.Store.LoadNames("p1")
		}
	}
	r.run()
	if seen["users/"+uidA] != "users/Ali" {
		t.Fatalf("at the first transfer the pairings on disk were %v", seen)
	}
}
