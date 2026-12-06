package acl

import (
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
)

// holdsUnder is the holds a protocol passes (confine.Root.Within, read here
// the POSIX way plus the backslash reading confine adds): the folder or below.
func holdsUnder(root string) func(string) bool {
	return func(rel string) bool {
		inside := func(c string) bool { return prefixContains(root, CleanRel(c)) }
		return inside(rel) && inside(strings.ReplaceAll(rel, `\`, "/"))
	}
}

// GitHub #151 (0.65): a Bounded set reaches its folder at the level the set
// gives there, shows the folders on the way to it and nothing beside them,
// and never answers more than the unbounded set.
func TestBoundedSetReachesItsFolderAndTheWayToIt(t *testing.T) {
	for name, s := range map[string]*Set{
		"admin":   mkSet(model.RoleAdmin, true),
		"rbacOff": mkSet(model.RoleUser, false),
		"grant":   mkSet(model.RoleUser, true, grant("games", "editor")),
	} {
		b := s.Bounded("games/saves", holdsUnder("games/saves"))
		t.Run(name, func(t *testing.T) {
			for _, rel := range []string{"games/saves", "games/saves/slot1.srm", "games/saves/a/b"} {
				if b.Effective(rel) != s.Effective(rel) || !b.CanSee(rel) {
					t.Fatalf("%s: inside the folder, Effective %v CanSee %v; want the set's %v", rel, b.Effective(rel), b.CanSee(rel), s.Effective(rel))
				}
				if !b.Can(rel+"/x", perm.FilesCreate) {
					t.Fatalf("%s: cannot create inside the folder", rel)
				}
			}
			for _, rel := range []string{"", "games", "/games/"} {
				if !b.CanSee(rel) {
					t.Fatalf("%q is on the way and not visible", rel)
				}
				if b.Effective(rel) != LevelNone || b.Can(rel+"/x", perm.FilesCreate) || b.AllowsAt(rel, perm.FilesDownload) {
					t.Fatalf("%q is on the way and reachable", rel)
				}
			}
			for _, rel := range []string{
				"secret.txt", "games/readme.txt", "games/other", "games/other/x.txt",
				"games/saves2", "gamesx", "games/saves/../other",
				`games/saves/..\other`, `games/saves/..\..\secret.txt`, `games\saves`,
			} {
				if b.CanSee(rel) || b.Effective(rel) != LevelNone || b.AllowsAt(rel, perm.FilesDownload) {
					t.Fatalf("%q is outside the folder and reachable (CanSee %v, Effective %v)", rel, b.CanSee(rel), b.Effective(rel))
				}
			}
			if !b.StorageVisible() {
				t.Fatal("the storage of the folder is not visible")
			}
		})
	}
}

// The folder is the credential's root: not deleted, renamed or moved.
func TestBoundedSetKeepsItsFolder(t *testing.T) {
	b := mkSet(model.RoleAdmin, false).Bounded("games/saves", holdsUnder("games/saves"))
	for _, p := range []perm.Perm{perm.FilesDelete, perm.FilesPurge, perm.FilesRename, perm.FilesMove} {
		if b.Can("games/saves", p) || b.AllowsAt("games/saves/", p) {
			t.Fatalf("%s allowed on the folder itself", p)
		}
		if !b.Can("games/saves/slot1.srm", p) {
			t.Fatalf("%s refused inside the folder", p)
		}
	}
	if !b.Can("games/saves", perm.FilesCreate) {
		t.Fatal("cannot create in the folder")
	}
}

// Narrows, never widens: a grant below the folder is all the account has
// there, and a folder the account cannot see makes the storage invisible.
func TestBoundedSetNeverWidens(t *testing.T) {
	s := mkSet(model.RoleUser, true, grant("games/saves/private", "viewer"))
	b := s.Bounded("games/saves", holdsUnder("games/saves"))
	if b.Effective("games/saves/slot1.srm") != LevelNone {
		t.Fatal("the bound gave access the grants did not")
	}
	if b.Effective("games/saves/private/p.srm") != LevelViewer || !b.CanSee("games/saves/private") {
		t.Fatal("the granted folder inside the bound is not reachable")
	}
	if !b.CanSee("games/saves") || !b.CanSee("games") {
		t.Fatal("the way to the granted folder is not visible")
	}
	roots, whole := b.ReadableRoots()
	if whole || len(roots) != 1 || roots[0].Rel != "games/saves/private" {
		t.Fatalf("readable roots = %v %v, want games/saves/private", roots, whole)
	}

	away := mkSet(model.RoleUser, true, grant("music", "editor")).Bounded("games/saves", holdsUnder("games/saves"))
	if away.StorageVisible() || away.CanSee("") || away.CanSee("games") || away.Effective("music") != LevelNone {
		t.Fatal("a bound folder the account cannot see showed the storage")
	}
	if roots, whole := away.ReadableRoots(); whole || len(roots) != 0 {
		t.Fatalf("readable roots = %v %v, want none: the grant is outside the bound", roots, whole)
	}
	// A grant above the folder reaches the folder, and only it.
	above := mkSet(model.RoleUser, true, grant("games", "editor")).Bounded("games/saves", holdsUnder("games/saves"))
	if roots, whole := above.ReadableRoots(); whole || len(roots) != 1 || roots[0].Rel != "games/saves" {
		t.Fatalf("readable roots = %v %v, want games/saves", roots, whole)
	}
}

// A bound with no holds is a folder on another storage: nothing here.
func TestBoundedSetOnAnotherStorageReachesNothing(t *testing.T) {
	b := mkSet(model.RoleAdmin, false).Bounded("", nil)
	if b.StorageVisible() || b.CanSee("") || b.CanSee("x") || b.Effective("") != LevelNone || b.Can("x", perm.FilesCreate) {
		t.Fatal("a set bound to another storage reached this one")
	}
	if roots, whole := b.ReadableRoots(); whole || len(roots) != 0 {
		t.Fatalf("readable roots = %v %v, want none", roots, whole)
	}
}

// A folder that is the readable whole of the bound: ReadableRoots says so.
func TestBoundedSetReadableRootsIsTheFolder(t *testing.T) {
	roots, whole := mkSet(model.RoleUser, false).Bounded("games/saves", holdsUnder("games/saves")).ReadableRoots()
	if whole || len(roots) != 1 || roots[0].Rel != "games/saves" {
		t.Fatalf("readable roots = %v %v, want games/saves", roots, whole)
	}
}
