package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/pkg/pluginkit"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/plugintest"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// plugintest's fake filex keeps the host's own rules for folder looks (the
// grant, folder inputs only, writes from a job only, the team's look for
// editors, the color and emblem checks): a flow that passes here is one a
// real filex accepts.
func harness() *plugintest.Harness {
	return plugintest.NewFor(manifest, func(h *plugintest.Host) *pluginkit.Plugin { return plugin(h) })
}

func folder(name string) plugintest.File { return plugintest.File{Name: name, Dir: true} }

// The dialog offers who sees it, filex's colors and its emblems, and Apply
// writes the person's own look on every selected folder.
func TestApply_SetsTheLookOnEveryFolder(t *testing.T) {
	h := harness()
	refs := h.Select(folder("Clients"), folder("Invoices"))
	s, err := h.Open(viewLook)
	require.NoError(t, err)
	plugintest.CheckSurface(t, h.Manifest(), s)

	s, err = h.Press(viewLook, s, buttonApply, map[string]any{"color": "#22C55E", "icon": "briefcase"})
	require.NoError(t, err)
	require.NotNil(t, s.Job, "Apply queues the job")
	out, err := h.Queue(s)
	require.NoError(t, err)
	plugintest.CheckJobResult(t, h.Manifest(), out)
	require.True(t, out.OK, "%+v", out)
	for _, r := range refs {
		l := h.Host.FolderLookOf(r.Ref, pluginkit.LookMine)
		require.NotNil(t, l, r.Name)
		assert.Equal(t, "#22c55e", l.Color, r.Name)
		assert.Equal(t, "briefcase", l.Icon, r.Name)
		assert.Nil(t, h.Host.FolderLookOf(r.Ref, pluginkit.LookTeam), "the team's look was not asked for")
	}
}

// The team's look, for a person who may edit the folder.
func TestApply_TheTeamsLook(t *testing.T) {
	h := harness()
	refs := h.Select(folder("Projects"))
	s, err := h.Open(viewLook)
	require.NoError(t, err)
	s, err = h.Press(viewLook, s, buttonApply, map[string]any{"scope": pluginkit.LookTeam, "color": "#3b82f6", "icon": "star"})
	require.NoError(t, err)
	out, err := h.Queue(s)
	require.NoError(t, err)
	require.True(t, out.OK, "%+v", out)
	l := h.Host.FolderLookOf(refs[0].Ref, pluginkit.LookTeam)
	require.NotNil(t, l)
	assert.Equal(t, "#3b82f6", l.Color)
	assert.Equal(t, "star", l.Icon)
}

// A job checks its params itself: anybody allowed to run the action can
// send it any.
func TestApply_RefusesWhatFilexWouldRefuse(t *testing.T) {
	for name, params := range map[string]map[string]any{
		"a color that is not one": {"color": "green"},
		"an emblem filex lacks":   {"icon": "unicorn"},
		"a third kind of look":    {"scope": "everyone", "color": "#ef4444"},
	} {
		t.Run(name, func(t *testing.T) {
			h := harness()
			h.Select(folder("A"))
			out, err := h.Queue(&wire.Surface{Job: &wire.JobRequest{ActionID: actionLook, Params: params}})
			require.NoError(t, err)
			assert.False(t, out.OK)
		})
	}
}

// The manifest the module describes is the file an administrator installs.
func TestManifest_IsFilexAppJSON(t *testing.T) {
	raw, err := os.ReadFile("filex-app.json")
	require.NoError(t, err)
	var onDisk wire.Manifest
	require.NoError(t, json.Unmarshal(raw, &onDisk))
	a, _ := json.Marshal(onDisk)
	b, _ := json.Marshal(manifest)
	assert.JSONEq(t, string(a), string(b))
}
