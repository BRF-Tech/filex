package wasmplugin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ⚠ Task #388: "Run on share links" keeps what the administrator approved -
// every share viewer and the kinds of file it opened then. Up to the first
// 0.63 candidates it was "1": an update whose viewer opened more (a new
// extension, a media type, a second viewer) handed visitors' files of every
// new kind to the app with nobody approving it. Now a version that opens
// more is off on links until it is turned on again for it; one that opens
// less stays on.
func TestShareLinks_AnUpdateThatOpensMoreIsOffUntilApprovedAgain(t *testing.T) {
	f := newShareFix(t)
	ctx := context.Background()
	viewer := func(ext []string, mime []string) wire.View {
		return wire.View{ID: "player", Placement: "viewer", UI: "index.html", Applies: wire.Applies{Kind: "file", Ext: ext, Mime: mime}}
	}
	f.app.Manifest.Views = []wire.View{viewer([]string{"mp4", "WebM"}, []string{"video/mp4"})}
	_, err := f.reg.PutShareLinks(ctx, 7, true)
	require.NoError(t, err)
	stored := f.reg.opts.Store.(*settingsStore).vals[shareLinksKey("video")]
	assert.True(t, strings.HasPrefix(stored, shareApprovalPrefix), "what was approved is stored: %q", stored)
	require.True(t, f.reg.shareLinksOnName(ctx, "video"))

	for why, views := range map[string][]wire.View{
		"another extension":  {viewer([]string{"mp4", "webm", "mkv"}, []string{"video/mp4"})},
		"another media type": {viewer([]string{"mp4", "webm"}, []string{"video/mp4", "video/*"})},
		"a second viewer": {viewer([]string{"mp4", "webm"}, []string{"video/mp4"}),
			{ID: "doc", Placement: "viewer", UI: "doc.html", Applies: wire.Applies{Kind: "file", Ext: []string{"pdf"}}}},
		"the viewer renamed": {{ID: "player2", Placement: "viewer", UI: "index.html", Applies: wire.Applies{Kind: "file", Ext: []string{"mp4"}}}},
	} {
		f.app.Manifest.Views = views
		assert.False(t, f.reg.shareLinksOnName(ctx, "video"), why)
		ans, err := f.reg.ShareLinks(ctx, 7)
		require.NoError(t, err)
		assert.False(t, ans.Enabled, "%s: the switch shows off", why)
	}

	for why, views := range map[string][]wire.View{
		"as approved, in another case and order": {viewer([]string{" WEBM", "mp4"}, []string{"VIDEO/MP4"})},
		"fewer extensions":                       {viewer([]string{"mp4"}, nil)},
		"nothing at all":                         {viewer(nil, nil)},
		"a viewer that needs a permission added": {viewer([]string{"mp4"}, nil),
			{ID: "private", Placement: "viewer", UI: "p.html", Requires: "watch", Applies: wire.Applies{Kind: "file", Ext: []string{"pdf"}}}},
	} {
		f.app.Manifest.Views = views
		assert.True(t, f.reg.shareLinksOnName(ctx, "video"), why)
	}

	// Turned on again for what it opens now, it is on for that.
	f.app.Manifest.Views = []wire.View{viewer([]string{"mp4", "mkv"}, nil)}
	require.False(t, f.reg.shareLinksOnName(ctx, "video"))
	_, err = f.reg.PutShareLinks(ctx, 7, true)
	require.NoError(t, err)
	assert.True(t, f.reg.shareLinksOnName(ctx, "video"))

	// What an earlier candidate stored, or anything that does not read, is
	// off.
	for _, v := range []string{"1", "true", "on:", "on:null", "on:{", "on:[]", ""} {
		f.reg.opts.Store.(*settingsStore).vals[shareLinksKey("video")] = v
		assert.False(t, f.reg.shareLinksOnName(ctx, "video"), "%q", v)
	}
}

// failingSettings is the settings table whose prefix delete fails.
type failingSettings struct {
	*settingsStore
}

func (s *failingSettings) DeleteSettingsWithPrefix(context.Context, string) error {
	return errors.New("database is locked")
}

// ⚠ Task #388: the setting is kept by the app's NAME. A removal that cannot
// clear it removes nothing - left behind, it turned an app installed again
// under that name on for visitors' files with nobody approving it; up to
// the first 0.63 candidates the error was dropped and the removal went on.
func TestRemove_KeepsTheAppWhenItsShareSwitchCannotBeCleared(t *testing.T) {
	f := newShareFix(t)
	ctx := context.Background()
	_, err := f.reg.PutShareLinks(ctx, 7, true)
	require.NoError(t, err)
	ss := f.reg.opts.Store.(*settingsStore)
	f.reg.opts.Store = &failingSettings{settingsStore: ss}

	err = f.reg.Remove(ctx, 7)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was removed")
	_, still := f.reg.ByName("video")
	assert.True(t, still, "the app is still installed")
	assert.NotEmpty(t, ss.vals[shareLinksKey("video")], "and its switch is where it was, for the next try")
}
