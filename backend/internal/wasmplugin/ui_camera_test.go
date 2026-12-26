package wasmplugin

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── ui.camera (filex Roadmap #551) ────────────────────────────────────────
//
// An interface that needs pictures (a document scanner) asks filex, and filex
// opens the camera in a dialog of its own (core AppFrame, CameraModal). The
// interface is handed the pictures the person took and kept; it never holds
// the camera, so nothing in the policy its page is served under changes. All
// red before #551: the field and the permission did not exist.

func TestUICamera_IsDerivedReviewedAndOffUnlessAsked(t *testing.T) {
	m := mustParse(t, frameBlobManifest(t, map[string]any{"camera": true}))
	assert.Contains(t, m.Perms, PermUICamera)
	assert.False(t, m.NeedsModule(), "it belongs to the interface: an app that is only an interface may hold it")

	labels := map[string]string{}
	for _, lang := range []string{"en", "tr"} {
		for _, r := range PermissionRows(m, lang) {
			if Permission(r.ID) == PermUICamera {
				labels[lang] = r.Label
			}
		}
	}
	assert.Equal(t, "Its interface can ask for pictures from your camera - filex opens the camera itself, each time you allow it, and hands over only the pictures you take and keep", labels["en"])
	assert.Equal(t, "Arayüzü kameranızdan fotoğraf isteyebilir - kamerayı filex kendisi açar, her seferinde sizin izninizle, ve yalnızca çekip sakladığınız fotoğrafları verir", labels["tr"])

	plain := mustParse(t, uiManifest(t, nil))
	assert.NotContains(t, plain.Perms, PermUICamera, "off unless the manifest asks")
	off := mustParse(t, frameBlobManifest(t, map[string]any{"camera": false}))
	assert.NotContains(t, off.Perms, PermUICamera, "false is off")
	other := mustParse(t, frameBlobManifest(t, map[string]any{"download": true, "print": true}))
	assert.NotContains(t, other.Perms, PermUICamera, "no other field of the block brings it")

	_, err := ParseManifest(uiManifest(t, func(m map[string]any) {
		m["permissions"] = append(m["permissions"].([]any), "ui:camera")
	}))
	assert.Error(t, err, "ui:camera is derived from the ui block: never written into permissions")

	p, err := ParsePermission("ui:camera")
	assert.NoError(t, err, "a stored grant reads back")
	assert.Equal(t, PermUICamera, p)
}

// The camera grant opens nothing for the page itself: the same policy, and
// `camera=()` in its Permissions-Policy as for every other interface.
func TestUICamera_LeavesTheInterfacePolicyAlone(t *testing.T) {
	plain, with := NewGrants([]Permission{PermUI}), NewGrants([]Permission{PermUI, PermUICamera})
	base, baseAllow := UIPolicy(plain, frameBlobPkg)
	csp, allow := UIPolicy(with, frameBlobPkg)
	assert.Equal(t, base, csp)
	assert.Equal(t, baseAllow, allow)
	assert.Equal(t, uiPermissionsPolicyFor(plain), uiPermissionsPolicyFor(with))
	assert.Contains(t, uiPermissionsPolicyFor(with), "camera=()")
	assert.Contains(t, uiPermissionsPolicyFor(with), "microphone=()")
}

func TestUICamera_IsPartOfTheDescribedInterface(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	want := mustParse(t, uiManifest(t, func(m map[string]any) {
		m["ui"] = map[string]any{"bundle": map[string]any{"sha256": sum}, "camera": true}
	}))
	r := &Registry{}
	got := &wire.Manifest{UI: &wire.UISpec{Bundle: wire.UIBundle{SHA256: sum}}}
	assert.Error(t, r.checkDescribedUI(want, got), "the module does not ask for the camera")
	got.UI.Camera = true
	assert.NoError(t, r.checkDescribedUI(want, got))
}
