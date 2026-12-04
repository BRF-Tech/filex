package acl

import (
	"reflect"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
)

// ReadableRoots is what a figure about "the part of this drive you can open"
// counts (GET /api/files/quota/storages, GitHub #149): the whole storage when
// Effective reaches viewer at its root, else the granted paths Effective
// lets the caller read, each place once.
func TestReadableRoots(t *testing.T) {
	file := func(prefix, level string) *model.FileGrant {
		g := grant(prefix, level)
		g.IsDir = false
		return g
	}
	cases := []struct {
		name  string
		set   *Set
		roots []Root
		whole bool
	}{
		{name: "an administrator opens the whole storage", set: mkSet(model.RoleAdmin, true), whole: true},
		{name: "RBAC off: the whole storage", set: mkSet(model.RoleUser, false), whole: true},
		{name: "RBAC off, a viewer account: still the whole storage", set: mkSet(model.RoleViewer, false), whole: true},
		{name: "a grant on the root is the whole storage", set: mkSet(model.RoleUser, true, grant("", model.GrantViewer)), whole: true},
		{name: "a grant on the root, spelled /", set: mkSet(model.RoleUser, true, grant("/", model.GrantViewer), grant("a", model.GrantOwner)), whole: true},
		{name: "no grant: nothing", set: mkSet(model.RoleUser, true), roots: nil},
		{
			name:  "one folder",
			set:   mkSet(model.RoleUser, true, grant("/alfa/", model.GrantViewer)),
			roots: []Root{{Rel: "alfa", IsDir: true}},
		},
		{
			name: "a folder inside a granted folder, and the same folder twice (a person's grant and a group's), are that folder once",
			set: mkSet(model.RoleUser, true,
				grant("alfa/sub", model.GrantEditor),
				grant("alfa", model.GrantViewer),
				grant("alfa", model.GrantOwner),
				file("alfa/sub/x.txt", model.GrantOwner)),
			roots: []Root{{Rel: "alfa", IsDir: true}},
		},
		{
			name: "a sibling that only starts with the name is another place, and a file granted alone is a root",
			set: mkSet(model.RoleUser, true,
				grant("alfa", model.GrantViewer),
				grant("alfa-eski", model.GrantViewer),
				file("beta/rapor.pdf", model.GrantViewer)),
			roots: []Root{{Rel: "alfa", IsDir: true}, {Rel: "alfa-eski", IsDir: true}, {Rel: "beta/rapor.pdf", IsDir: false}},
		},
		{
			name:  "a viewer account holding an editor grant still reads there",
			set:   mkSet(model.RoleViewer, true, grant("alfa", model.GrantEditor)),
			roots: []Root{{Rel: "alfa", IsDir: true}},
		},
		{
			name:  "an account role with no ceiling reads nothing, whatever it was granted",
			set:   mkSet("weird", true, grant("alfa", model.GrantOwner)),
			roots: nil,
		},
		{
			name:  "RBAC off and an account role with no ceiling: nothing either",
			set:   mkSet("weird", false),
			roots: nil,
		},
		{
			name: "somebody else's drafts are nobody else's, whatever the grant says",
			set: mkSet(model.RoleUser, true,
				grant(".filex-drafts/9", model.GrantOwner),
				grant("alfa", model.GrantViewer)),
			roots: []Root{{Rel: "alfa", IsDir: true}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			roots, whole := c.set.ReadableRoots()
			if whole != c.whole {
				t.Fatalf("whole = %v, want %v", whole, c.whole)
			}
			if whole && roots != nil {
				t.Fatalf("whole, and roots %v as well", roots)
			}
			if !reflect.DeepEqual(roots, c.roots) {
				t.Fatalf("roots = %#v, want %#v", roots, c.roots)
			}
			// Every root is a place the listing shows the contents of.
			for _, r := range roots {
				if c.set.Effective(r.Rel) < LevelViewer {
					t.Errorf("%q is a root, and Effective does not let the caller read it", r.Rel)
				}
			}
		})
	}

	var none *Set
	if roots, whole := none.ReadableRoots(); roots != nil || whole {
		t.Errorf("a nil set reads nothing: %v, %v", roots, whole)
	}
	if roots, whole := (&Set{storage: &model.Storage{ID: 7}}).ReadableRoots(); roots != nil || whole {
		t.Errorf("a set with no user reads nothing: %v, %v", roots, whole)
	}
}
