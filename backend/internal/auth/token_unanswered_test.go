package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// A key the database did not answer about is a 503 at every door that takes
// one. As a 401 it read as "this key is not valid", and an app signed the
// person out over a database that was restarting (task #638).
func TestAKeyTheDatabaseDoesNotAnswerAboutIs503(t *testing.T) {
	_, raw := dbtest.NewTestDB(t)
	store := &dbtest.BrokenStore{Store: raw}
	uid := dbtest.SeedUserWithRole(t, raw, "alice@acme.test", "pw-of-alice-1", model.RoleUser)
	const key = "a-key-of-alice"
	_, err := raw.CreateAPIToken(context.Background(), &model.APIToken{
		UserID: uid, Label: "phone", TokenHash: apitoken.HashToken(key), Scopes: "read",
	})
	require.NoError(t, err)

	before := auth.Enabled()
	auth.SetEnabled([]auth.Driver{apitoken.New(store)})
	t.Cleanup(func() { auth.SetEnabled(before) })

	doors := map[string]struct {
		door     func(http.Handler) http.Handler
		wrongKey int
	}{
		"keys only":                {auth.APITokenMiddleware(store), http.StatusUnauthorized},
		"key or session":           {auth.MiddlewareWithToken(store, true), http.StatusUnauthorized},
		"key or session, optional": {auth.MiddlewareWithToken(store, false), http.StatusOK},
		"drivers":                  {auth.Middleware(true), http.StatusUnauthorized},
	}
	for name, d := range doors {
		t.Run(name, func(t *testing.T) {
			ask := func(key string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, "/api/files/manager", nil)
				req.Header.Set("Authorization", "Bearer "+key)
				rec := httptest.NewRecorder()
				d.door(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusOK)
				})).ServeHTTP(rec, req)
				return rec
			}
			for _, question := range []string{"GetAPITokenByHash", "GetUser", "GetUserPermissionOverrides"} {
				store.BreakAll(question)
				rec := ask(key)
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code, question)
				assert.NotContains(t, rec.Body.String(), "locked", "the cause reached the client")
			}
			store.Break(nil)
			assert.Equal(t, http.StatusOK, ask(key).Code, "the key, once the database answers")
			assert.Equal(t, d.wrongKey, ask("no-such-key").Code, "a key that is not valid")
		})
	}
}
