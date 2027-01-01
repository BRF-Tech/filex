package handlers_test

// "Show recent files" (GitHub #227): one answer per account, the same for the
// browser and the desktop app.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
)

func TestRecentPref_OneAnswerForEverySurface(t *testing.T) {
	prefs, store, ada, bob := newPrefsFixture(t)
	h := handlers.NewRecentPref(store)
	put := func(u *model.User, body string) int {
		req := httptest.NewRequest(http.MethodPut, "/api/me/recent", strings.NewReader(body))
		rec := httptest.NewRecorder()
		if u != nil {
			req = req.WithContext(auth.WithUser(req.Context(), u))
		}
		h.Put(rec, req)
		return rec.Code
	}
	read := func(u *model.User, surface string) any {
		t.Helper()
		var body struct {
			Prefs map[string]any `json:"prefs"`
		}
		require.NoError(t, json.Unmarshal(prefsGet(t, prefs, u, surface).Body.Bytes(), &body))
		return body.Prefs["hideRecent"]
	}

	assert.Nil(t, read(ada, "web"), "shown until somebody turns it off")
	choicesOf(t, openWithAs(t, handlers.NewOpenWith(store), ada, "PUT", "/api/me/open-with/board", `{"handler":"builtin"}`))
	require.Equal(t, http.StatusOK, put(ada, `{"hidden":true}`))
	assert.Equal(t, "on", read(ada, "web"))
	assert.Equal(t, "on", read(ada, "desktop"))
	assert.Nil(t, read(bob, "web"), "nobody else's")
	assert.Equal(t, map[string]string{"board": "builtin"}, surfaceChoices(t, prefs, ada, "web"), "the account's other answers stay")

	// A page opened before it was turned on saves its theme.
	require.Equal(t, http.StatusOK, prefsPut(t, prefs, ada, "web", `{"prefs":{"theme":"dark"}}`).Code)
	assert.Equal(t, "on", read(ada, "web"))

	require.Equal(t, http.StatusOK, put(ada, `{"hidden":false}`))
	assert.Nil(t, read(ada, "web"))
	// And one with the old answer does not bring it back.
	require.Equal(t, http.StatusOK, prefsPut(t, prefs, ada, "web", `{"prefs":{"theme":"dark","hideRecent":"on"}}`).Code)
	assert.Nil(t, read(ada, "web"))
	stored, err := store.GetUserPrefs(context.Background(), ada.ID, "web")
	require.NoError(t, err)
	assert.NotContains(t, stored, "hideRecent")

	assert.Equal(t, http.StatusBadRequest, put(ada, `{}`))
	assert.Equal(t, http.StatusUnauthorized, put(nil, `{"hidden":true}`))
}
