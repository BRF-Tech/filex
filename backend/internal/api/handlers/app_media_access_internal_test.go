package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
)

// ⚠ Task #388 (L3): a person's stream address is credential-free and lives
// for hours. Up to the first 0.63 candidates its 30-second question was
// "may this account still read this file" alone: signing out, revoking the
// API token it was opened with, or the token's or the request's root not
// holding the file any more left it playing. MediaAccess asks what opened
// it again, every part of it.
func TestMediaAccess_TheStreamStandsWhileWhatOpenedItStands(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	uid := dbtest.SeedUserWithRole(t, store, "ada@test.local", "AdaPass!1", model.RoleUser)
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "main", Driver: "local", MountPath: "/main", Enabled: true,
		ConfigJSON: json.RawMessage(`{"root":"` + strings.ReplaceAll(t.TempDir(), `\`, `\\`) + `"}`),
	})
	require.NoError(t, err)
	access := MediaAccess(store, nil, false)
	ask := func(rel string, g wasmplugin.MediaGrant) bool {
		return access(ctx, wasmplugin.MediaAccessQuery{UserID: uid, StorageID: st.ID, Rel: rel, Grant: g})
	}

	assert.True(t, ask("films/a.mp4", wasmplugin.MediaGrant{}), "an account that may read the file")
	assert.False(t, access(ctx, wasmplugin.MediaAccessQuery{UserID: uid, StorageID: st.ID + 99, Rel: "films/a.mp4"}), "a storage that is gone")

	// The sign-in session it was opened with (read by its token, as the
	// request that opened it carried it).
	tok, err := authlocal.IssueSession(ctx, store, uid)
	require.NoError(t, err)
	u, err := store.GetUser(ctx, uid)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/files/plugins/ui/video/player/call", nil)
	req.Header.Set("Authorization", authlocal.BearerPrefix+tok)
	req = req.WithContext(auth.WithUser(req.Context(), u))
	g := mediaGrantOf(req, store)
	require.NotNil(t, g.Session, "a request signed in with a session binds the stream to it")
	assert.True(t, ask("films/a.mp4", g))
	require.NoError(t, store.DeleteSession(ctx, tok))
	assert.False(t, ask("films/a.mp4", g), "signed out: the stream ends")

	// A cookie of somebody else's sign-in is not the request's session.
	other := dbtest.SeedUserWithRole(t, store, "bob@test.local", "BobPass!1", model.RoleUser)
	otherTok, err := authlocal.IssueSession(ctx, store, other)
	require.NoError(t, err)
	req2 := httptest.NewRequest(http.MethodPost, "/x", nil)
	req2.AddCookie(&http.Cookie{Name: authlocal.SessionCookieName, Value: otherTok})
	req2 = req2.WithContext(auth.WithUser(req2.Context(), u))
	assert.Nil(t, mediaGrantOf(req2, store).Session)

	// The API token it was opened with: revoked or expired, the stream ends.
	at, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: uid, Label: "player", TokenHash: "hash-media-access", Scopes: "read"})
	require.NoError(t, err)
	req3 := httptest.NewRequest(http.MethodPost, "/x", nil)
	req3 = req3.WithContext(auth.WithToken(auth.WithUser(req3.Context(), u), at))
	tg := mediaGrantOf(req3, store)
	assert.Equal(t, at.ID, tg.TokenID)
	assert.True(t, ask("films/a.mp4", tg))
	require.NoError(t, store.DeleteAPIToken(ctx, at.ID))
	assert.False(t, ask("films/a.mp4", tg), "the token revoked")
	past := time.Now().Add(-time.Minute)
	old, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: uid, Label: "old", TokenHash: "hash-media-access-old", Scopes: "read", ExpiresAt: &past})
	require.NoError(t, err)
	assert.False(t, ask("films/a.mp4", wasmplugin.MediaGrant{TokenID: old.ID}), "the token expired")
	theirs, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: other, Label: "bob", TokenHash: "hash-media-access-bob", Scopes: "read"})
	require.NoError(t, err)
	assert.False(t, ask("films/a.mp4", wasmplugin.MediaGrant{TokenID: theirs.ID}), "somebody else's token")

	// A token's `root:` as the token says it now.
	rooted, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: uid, Label: "rooted", TokenHash: "hash-media-access-root", Scopes: "read,root:main://films"})
	require.NoError(t, err)
	assert.True(t, ask("films/a.mp4", wasmplugin.MediaGrant{TokenID: rooted.ID}))
	assert.False(t, ask("music/b.mp3", wasmplugin.MediaGrant{TokenID: rooted.ID}), "outside the token's root")

	// The request's root.
	assert.True(t, ask("films/a.mp4", wasmplugin.MediaGrant{Root: "main://films"}))
	assert.False(t, ask("music/b.mp3", wasmplugin.MediaGrant{Root: "main://films"}), "outside the request's root")
	assert.False(t, ask("films/a.mp4", wasmplugin.MediaGrant{Root: "other://films"}), "another storage's root")
	assert.False(t, ask("films/a.mp4", wasmplugin.MediaGrant{Root: "not a root"}), "a root that does not read")

	// An encrypted file: the server has no key to it, and no app door hands
	// it out.
	assert.False(t, ask("films/a.mp4.fxe", wasmplugin.MediaGrant{}))

	// The account that may no longer sign in.
	require.NoError(t, store.SetUserEnabled(ctx, uid, false))
	assert.False(t, ask("films/a.mp4", wasmplugin.MediaGrant{}), "a disabled account")

	assert.False(t, MediaAccess(nil, nil, false)(ctx, wasmplugin.MediaAccessQuery{UserID: uid, StorageID: st.ID, Rel: "films/a.mp4"}), "no store, no answer but no")
}
