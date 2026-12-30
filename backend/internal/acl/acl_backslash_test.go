package acl

import (
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
)

// A folder given to somebody is not left through a backslash, and a name in it
// that holds one is theirs.
func TestSet_ABackslashLeavesNoFolder(t *testing.T) {
	s := mkSet(model.RoleUser, true, grant("alice", model.GrantEditor))
	for _, rel := range []string{`alice/..\bob`, `alice/x\..\..\bob`, `alice\..\bob`, `alice/..\..\bob/f.txt`} {
		if got := s.Effective(rel); got != LevelNone {
			t.Errorf("%q: %v", rel, got)
		}
		if s.CanSee(rel) {
			t.Errorf("%q is seen", rel)
		}
	}
	for _, rel := range []string{"alice", `alice/a\b.txt`, `alice/a\b..c.txt`, "alice/x/../f.txt"} {
		if got := s.Effective(rel); got != LevelEditor {
			t.Errorf("%q: %v", rel, got)
		}
	}
	if got := s.Bounded("alice/in", func(rel string) bool { return prefixContains("alice/in", CleanRel(rel)) }).Effective(`alice/in/..\out`); got != LevelNone {
		t.Errorf("a bound set: %v", got)
	}
}

// Where a rule names a folder, both readings of a path are asked about.
func TestSet_ABackslashPassesNoRuleBy(t *testing.T) {
	s := lockSet(model.RoleAdmin, "docs/a.pdf")
	for _, rel := range []string{"docs/a.pdf", `docs\a.pdf`} {
		if s.Lock(rel) == nil || s.LockWithin(rel) == nil {
			t.Errorf("%q is not locked", rel)
		}
	}
	if s.LockWithin(`docs\b.pdf`) != nil {
		t.Error("another file is locked")
	}
}
