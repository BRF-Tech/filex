package wasmplugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── folder_look_get / folder_look_set (GitHub #157, task #424) ──────────
//
// A person's own appearance: anybody who sees the folder. The team's:
// EDITOR on the folder, asked at the call. Jobs only for a write, a folder
// only, a person behind the call, and an SVG judged by the allowlist.

func lookApp() *Installed {
	return &Installed{
		Row:      &model.AppPlugin{ID: 9, Name: "folder-colors"},
		Manifest: &Manifest{}, Grants: NewGrants([]Permission{PermFoldersLook}),
		logs: &logRing{}, compiled: &Compiled{},
	}
}

func lookCall(t *testing.T, h hostFnCall, s *Scope, req map[string]any) (map[string]any, error) {
	t.Helper()
	b, err := json.Marshal(req)
	require.NoError(t, err)
	out, err := h(context.Background(), s, b)
	if err != nil {
		return nil, err
	}
	m, _ := out.(map[string]any)
	return m, nil
}

type hostFnCall = func(ctx context.Context, s *Scope, in json.RawMessage) (any, error)

func lookMessage(err error) string {
	var he *hostError
	if errors.As(err, &he) {
		return he.Message
	}
	return ""
}

func TestFolderLook_TeamNeedsEditorAnOwnNeedsOnlySight(t *testing.T) {
	h := newBareHarness(t, nil)
	p := lookApp()
	h.secFolder(t, "Projects")
	viewer := secUser(t, h, "view@test.local", model.RoleViewer)
	editor := secUser(t, h, "ed@test.local", model.RoleUser)
	var told []string
	h.reg.OnFolderLook(func(storageID int64, rel string) { told = append(told, rel) })

	// A viewer: their own, yes; the team's, no.
	_, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, viewer, "Projects"), map[string]any{"ref": "in:0", "scope": "team", "color": "#ff0000"})
	require.Error(t, err)
	assert.Equal(t, wire.ErrPermissionDenied, secCode(err))
	out, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, viewer, "Projects"), map[string]any{"ref": "in:0", "scope": "mine", "color": "#00FF00", "icon": "star"})
	require.NoError(t, err)
	assert.Equal(t, "mine", out["scope"])
	got, err := lookCall(t, hfFolderLookGet, secJobScope(t, h, p, viewer, "Projects"), map[string]any{"ref": "in:0"})
	require.NoError(t, err)
	assert.Equal(t, false, got["can_set_team"])
	assert.Nil(t, got["team"])
	require.NotNil(t, got["mine"])
	assert.Equal(t, "#00ff00", got["mine"].(*lookAnswer).Color)
	assert.Equal(t, "star", got["mine"].(*lookAnswer).Icon)

	// An editor sets the team's; the viewer sees it as the team's, and
	// their own is still theirs.
	_, err = lookCall(t, hfFolderLookSet, secJobScope(t, h, p, editor, "Projects"), map[string]any{"ref": "in:0", "scope": "team", "color": "#0000ff"})
	require.NoError(t, err)
	got, err = lookCall(t, hfFolderLookGet, secJobScope(t, h, p, viewer, "Projects"), map[string]any{"ref": "in:0"})
	require.NoError(t, err)
	assert.Equal(t, "#0000ff", got["team"].(*lookAnswer).Color)
	assert.Equal(t, "#00ff00", got["mine"].(*lookAnswer).Color)
	got, err = lookCall(t, hfFolderLookGet, secJobScope(t, h, p, editor, "Projects"), map[string]any{"ref": "in:0"})
	require.NoError(t, err)
	assert.Equal(t, true, got["can_set_team"])
	assert.Nil(t, got["mine"], "the viewer's own is not the editor's")

	// Back to default: the viewer's own goes, the team's stays.
	out, err = lookCall(t, hfFolderLookSet, secJobScope(t, h, p, viewer, "Projects"), map[string]any{"ref": "in:0", "scope": "mine"})
	require.NoError(t, err)
	assert.Nil(t, out["look"])
	got, err = lookCall(t, hfFolderLookGet, secJobScope(t, h, p, viewer, "Projects"), map[string]any{"ref": "in:0"})
	require.NoError(t, err)
	assert.Nil(t, got["mine"])
	assert.NotNil(t, got["team"])

	assert.Equal(t, []string{"Projects", "Projects", "Projects"}, told, "every write is announced; the refused one is not")
}

func TestFolderLook_Refusals(t *testing.T) {
	h := newBareHarness(t, nil)
	p := lookApp()
	h.secFolder(t, "Projects")
	h.writeCatalogued(t, "notes.txt", "a file")
	editor := secUser(t, h, "ed@test.local", model.RoleUser)
	ctx := context.Background()

	t.Run("a screen may read, never write", func(t *testing.T) {
		s := secJobScope(t, h, p, editor, "Projects")
		s.writable = false
		_, err := lookCall(t, hfFolderLookGet, s, map[string]any{"ref": "in:0"})
		require.NoError(t, err)
		_, err = lookCall(t, hfFolderLookSet, s, map[string]any{"ref": "in:0", "color": "#ff0000"})
		require.Error(t, err)
		assert.Equal(t, wire.ErrPermissionDenied, secCode(err))
	})
	t.Run("nobody behind the call", func(t *testing.T) {
		_, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, &model.User{}, "Projects"), map[string]any{"ref": "in:0", "scope": "team", "color": "#ff0000"})
		require.Error(t, err)
		assert.Equal(t, wire.ErrPermissionDenied, secCode(err))
	})
	t.Run("a file has no appearance", func(t *testing.T) {
		_, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, editor, "notes.txt"), map[string]any{"ref": "in:0", "color": "#ff0000"})
		require.Error(t, err)
		assert.Equal(t, wire.ErrInvalid, secCode(err))
	})
	t.Run("a ref the call was not given", func(t *testing.T) {
		_, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, editor, "Projects"), map[string]any{"ref": "in:5", "color": "#ff0000"})
		require.Error(t, err)
		assert.Equal(t, wire.ErrNotFound, secCode(err))
	})
	t.Run("an unknown scope", func(t *testing.T) {
		_, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, editor, "Projects"), map[string]any{"ref": "in:0", "scope": "everyone", "color": "#ff0000"})
		require.Error(t, err)
		assert.Equal(t, wire.ErrInvalid, secCode(err))
	})
	t.Run("a colour that is not #rrggbb", func(t *testing.T) {
		_, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, editor, "Projects"), map[string]any{"ref": "in:0", "color": "red;background:url(x)"})
		require.Error(t, err)
		assert.Equal(t, wire.ErrInvalid, secCode(err))
		assert.True(t, strings.HasPrefix(lookMessage(err), "bad_color"))
	})
	t.Run("an SVG with a script, refused with its code", func(t *testing.T) {
		_, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, editor, "Projects"), map[string]any{"ref": "in:0", "scope": "team",
			"svg": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><script>alert(1)</script></svg>`})
		require.Error(t, err)
		assert.Equal(t, wire.ErrInvalid, secCode(err))
		assert.True(t, strings.HasPrefix(lookMessage(err), "svg_element"), lookMessage(err))
	})
	t.Run("an SVG over the limit", func(t *testing.T) {
		_, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, editor, "Projects"), map[string]any{"ref": "in:0",
			"svg": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><title>` + strings.Repeat("a", 17<<10) + `</title></svg>`})
		require.Error(t, err)
		assert.Equal(t, wire.ErrTooLarge, secCode(err))
	})

	rows, err := h.reg.opts.Store.FolderLooksOf(ctx, []int64{h.secNodeID(t, "Projects")}, editor.ID, nil)
	require.NoError(t, err)
	assert.Empty(t, rows, "nothing refused was kept")
}

// An uploaded SVG becomes the icon, kept under the tenant and served by its
// content address.
func TestFolderLook_AnUploadedSVGBecomesTheIcon(t *testing.T) {
	h := newBareHarness(t, nil)
	p := lookApp()
	h.secFolder(t, "Projects")
	editor := secUser(t, h, "ed@test.local", model.RoleUser)
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="6"/></svg>`
	out, err := lookCall(t, hfFolderLookSet, secJobScope(t, h, p, editor, "Projects"), map[string]any{"ref": "in:0", "scope": "team", "svg": svg})
	require.NoError(t, err)
	l := out["look"].(*lookAnswer)
	require.True(t, strings.HasPrefix(l.Icon, "svg:"), l.Icon)
	assert.Equal(t, "/api/folder-looks/icons/0/"+strings.TrimPrefix(l.Icon, "svg:")+".svg", l.IconURL)
	b, ok, err := h.reg.opts.Store.FolderLookIcon(context.Background(), 0, strings.TrimPrefix(l.Icon, "svg:"))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, svg, string(b))
}

func (h *harness) secNodeID(t *testing.T, rel string) int64 {
	t.Helper()
	n, err := h.reg.opts.Store.GetNodeByPath(context.Background(), h.st.ID, pathkey.Hash(h.st.ID, "/"+rel))
	require.NoError(t, err)
	return n.ID
}

// folders:look says, at install, both halves: the person's own for them only,
// the team's for everybody and only with edit permission; and that nothing is
// written to the folder.
func TestPermissionLabels_FoldersLookSaysOwnAndTeam(t *testing.T) {
	en := PermFoldersLook.Label("en")
	assert.Contains(t, en, "your own for you only")
	assert.Contains(t, en, "edit permission")
	assert.Contains(t, en, "Nothing is written to the folder")
	tr := PermFoldersLook.Label("tr")
	assert.Contains(t, tr, "yalnız size")
	assert.Contains(t, tr, "düzenleme izni")
	assert.Contains(t, tr, "hiçbir şey yazılmaz")
	assert.NotEqual(t, string(PermFoldersLook), en, "a label, not the key")
}
