package plugintest

import (
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/pkg/pluginkit"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

func lookManifest(perms ...string) wire.Manifest {
	m := wire.Manifest{ManifestVersion: 1, Name: "folder-colors", Version: "1.0.0", Label: wire.Text{"en": "Folder colour"}}
	m.Permissions = perms
	return m
}

// The fake keeps the server's rules (wasmplugin/folder_looks.go), so an app
// that passes here does not fail on a real instance: the grant, a folder
// input only, writes from a job only, the team's appearance for editors, and
// the same colour, icon and SVG checks.
func TestFolderLook_TheHostsRules(t *testing.T) {
	h := NewHost(lookManifest())
	h.EnterJob()
	dir := h.AddInput(File{Name: "Projects", Dir: true}).Ref
	if _, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{Color: "#ff0000"}); !IsCode(err, wire.ErrPermissionDenied) {
		t.Fatalf("no grant: %v", err)
	}

	h = NewHost(lookManifest("folders:look", "files:read"))
	h.EnterJob()
	dir = h.AddInput(File{Name: "Projects", Dir: true}).Ref
	file := h.AddInput(File{Name: "a.txt", Data: []byte("x")}).Ref

	if _, err := h.FolderLookSet(file, pluginkit.FolderLookChange{Color: "#ff0000"}); !IsCode(err, wire.ErrInvalid) {
		t.Fatalf("a file: %v", err)
	}
	if _, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{Color: "red"}); !IsCode(err, wire.ErrInvalid) {
		t.Fatalf("a colour name: %v", err)
	}
	if _, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{Icon: "rocket"}); !IsCode(err, wire.ErrInvalid) {
		t.Fatalf("an unknown emblem: %v", err)
	}
	if _, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{SVG: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><script>alert(1)</script></svg>`}); !IsCode(err, wire.ErrInvalid) || !strings.Contains(err.Error(), "svg_element") {
		t.Fatalf("a script: %v", err)
	}
	if _, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{Scope: "everyone", Color: "#ff0000"}); !IsCode(err, wire.ErrInvalid) {
		t.Fatalf("an unknown scope: %v", err)
	}

	// Mine by default; the team's beside it.
	l, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{Color: "#00FF00", Icon: "star"})
	if err != nil || l.Color != "#00ff00" || l.Icon != "star" {
		t.Fatalf("mine: %+v %v", l, err)
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="6"/></svg>`
	l, err = h.FolderLookSet(dir, pluginkit.FolderLookChange{Scope: pluginkit.LookTeam, SVG: svg})
	if err != nil || !strings.HasPrefix(l.Icon, "svg:") {
		t.Fatalf("team: %+v %v", l, err)
	}
	got, err := h.FolderLookGet(dir)
	if err != nil || got.Mine == nil || got.Team == nil || !got.CanSetTeam {
		t.Fatalf("get: %+v %v", got, err)
	}
	// The uploaded picture is named again by its key.
	if _, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{Icon: l.Icon}); err != nil {
		t.Fatalf("the same picture again: %v", err)
	}

	// A screen reads, never writes.
	h.EnterScreen()
	if _, err := h.FolderLookGet(dir); err != nil {
		t.Fatalf("read from a screen: %v", err)
	}
	if _, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{Color: "#000000"}); !IsCode(err, wire.ErrPermissionDenied) {
		t.Fatalf("write from a screen: %v", err)
	}

	// A viewer: their own, yes; the team's, no.
	h.EnterJob()
	h.FolderViewer(true)
	if _, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{Scope: pluginkit.LookTeam, Color: "#000000"}); !IsCode(err, wire.ErrPermissionDenied) {
		t.Fatalf("a viewer's team write: %v", err)
	}
	if got, _ := h.FolderLookGet(dir); got.CanSetTeam {
		t.Fatal("a viewer is offered the team's")
	}
	// Back to default.
	if l, err := h.FolderLookSet(dir, pluginkit.FolderLookChange{}); err != nil || l != nil {
		t.Fatalf("clear: %+v %v", l, err)
	}
	if h.FolderLookOf(dir, pluginkit.LookMine) != nil || h.FolderLookOf(dir, pluginkit.LookTeam) == nil {
		t.Fatal("clearing one's own touched the team's")
	}
}
