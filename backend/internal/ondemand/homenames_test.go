package ondemand

import (
	"testing"

	"github.com/brf-tech/filex/backend/internal/homename"
)

// The accounts' own folders in File Explorer (GitHub #163): a placeholder
// made for one is named after its owner, its identity keeps the server's
// uid, and the server is never written to because of it.

const (
	uidA = "1a2b3c4d-0000-4000-8000-00000000000a"
	uidB = "5e6f7a8b-0000-4000-8000-00000000000b"
)

func homeNamesOf(a, b string) func() homename.Names {
	n := homename.New("mem://users/"+uidA, a, map[string]string{"mem://users/" + uidB: b})
	return func() homename.Names { return n }
}

func writes(g *rig) int {
	return g.r.count("upload") + g.r.count("mkdir") + g.r.count("move") + g.r.count("remove")
}

func TestOwnFoldersTakeTheirOwnersNames(t *testing.T) {
	g := newRig(t)
	g.p.HomeNames = homeNamesOf("Ali", "Ayşe")
	g.r.put("users/"+uidA+"/a.txt", "own")
	g.r.put("users/"+uidB+"/b.txt", "theirs")
	g.open("")
	g.open("users")
	eq(t, "names", names(t, g.path("users")), []string{"Ali", "Ayşe"})
	eq(t, "identity keeps the uid", g.identity("users/Ali").Name, uidA)
	g.open("users/Ali")
	eq(t, "reads the server's file", g.read("users/Ali/a.txt"), "own")
	g.tick(true)
	g.tick(true)
	eq(t, "no second placeholder", names(t, g.path("users")), []string{"Ali", "Ayşe"})
	eq(t, "nothing written to the server", writes(g), 0)
}

func TestOwnFoldersOfOneNameOrBesideARealItemAreMarked(t *testing.T) {
	g := newRig(t)
	g.p.HomeNames = homeNamesOf("Ali", "ali")
	g.r.put("users/"+uidA+"/a.txt", "a")
	g.r.put("users/"+uidB+"/b.txt", "b")
	g.r.put("users/Ali (5e6f7a8b)/x.txt", "real")
	g.open("")
	g.open("users")
	got := names(t, g.path("users"))
	eq(t, "names", got, []string{uidB, "Ali (1a2b3c4d)", "Ali (5e6f7a8b)"})
	eq(t, "the real folder is the real one", g.identity("users/Ali (5e6f7a8b)").Name, "Ali (5e6f7a8b)")
	eq(t, "nothing written to the server", writes(g), 0)
}

// A placeholder made before 0.68.2 under the uid stays: the next refresh
// makes no second one under the owner's name.
func TestAnOwnFolderAlreadyHereKeepsItsUID(t *testing.T) {
	g := newRig(t)
	g.r.put("users/"+uidA+"/a.txt", "a")
	g.open("")
	g.open("users")
	g.p.HomeNames = homeNamesOf("Ali", "Ayşe")
	g.r.put("users/"+uidB+"/b.txt", "b")
	g.tick(true)
	eq(t, "names", names(t, g.path("users")), []string{uidA, "Ayşe"})
	eq(t, "nothing written to the server", writes(g), 0)
}

// An owner renamed later renames nothing: the placeholder is found by the
// uid in its identity.
func TestAnOwnFolderKeepsItsNameWhenTheOwnersNameChanges(t *testing.T) {
	g := newRig(t)
	g.p.HomeNames = homeNamesOf("Ali", "Ayşe")
	g.r.put("users/"+uidA+"/a.txt", "a")
	g.open("")
	g.open("users")
	g.p.HomeNames = homeNamesOf("Ali Veli", "Ayşe")
	g.tick(true)
	g.p.HomeNames = nil
	g.tick(true)
	eq(t, "names", names(t, g.path("users")), []string{"Ali"})
	eq(t, "nothing written to the server", writes(g), 0)
}
