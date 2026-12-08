package handlers_test

// "Show folder as root" (chroot, PR #156 / GitHub #155) through the real
// router: the flag is kept on the key and listed back, and a chroot with no
// folder to be the root is refused with its own code and the reader's
// sentence.
//
// RED PROOF (PR #156 as submitted): the refusal was ErrWidensParent wrapped -
// 400 {"error":"protocolauth: an access key may narrow its parent's scope,
// never widen it: a chroot needs a prefix"} - English in every language, no
// `message`, and a sentence about a parent token the form never had.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func TestS3KeyChrootWithoutAFolderIsItsOwnRefusalInTheReadersLanguage(t *testing.T) {
	srv, client, store := newKeyServer(t)
	const pw = "KeyPass!1"
	seedUser(t, store, "chroot-en@example.com", pw)
	testutil.LoginAs(t, srv, client, "chroot-en@example.com", pw)

	hash, err := authlocal.HashPassword(pw)
	require.NoError(t, err)
	_, err = store.CreateUser(context.Background(), "chroot-tr@example.com", hash, model.RoleUser, "tr", "UTC")
	require.NoError(t, err)
	trClient := jarClient(t)
	testutil.LoginAs(t, srv, trClient, "chroot-tr@example.com", pw)

	for _, req := range []map[string]any{
		{"label": "app", "bucket": "main", "chroot": true},                // a bucket, no folder
		{"label": "app", "bucket": "main", "prefix": "/", "chroot": true}, // a folder that is only a slash
		{"label": "app", "chroot": true},                                  // neither
	} {
		code, body := postJSON(t, client, srv.URL+"/api/auth/s3-keys", req)
		require.Equal(t, http.StatusBadRequest, code, "%v: %v", req, body)
		assert.Equal(t, "s3_key_chroot_needs_folder", body["error"], "%v", req)
		en, _ := body["message"].(string)
		assert.NotEmpty(t, en, "%v: the panel prints `message`", req)
		assert.NotContains(t, strings.ToLower(en), "widen", "%v: nothing was widened", req)
		assert.NotContains(t, en, "protocolauth", "%v: a Go error chain is not a sentence", req)

		code, body = postJSON(t, trClient, srv.URL+"/api/auth/s3-keys", req)
		require.Equal(t, http.StatusBadRequest, code, "%v: %v", req, body)
		assert.Equal(t, "s3_key_chroot_needs_folder", body["error"])
		tr, _ := body["message"].(string)
		assert.NotEmpty(t, tr)
		assert.NotEqual(t, en, tr, "a Turkish account reads the Turkish sentence")
	}

	keys := listKeys(t, client, srv.URL)
	assert.Empty(t, keys, "a refused chroot left a key behind")
}

func TestS3KeyChrootIsKeptOnTheKeyAndListedBack(t *testing.T) {
	srv, client, store := newKeyServer(t)
	const pw = "KeyPass!1"
	seedUser(t, store, "chroot-list@example.com", pw)
	testutil.LoginAs(t, srv, client, "chroot-list@example.com", pw)

	code, body := postJSON(t, client, srv.URL+"/api/auth/s3-keys", map[string]any{
		"label": "rooted", "bucket": "main", "prefix": "apps/rating", "chroot": true,
	})
	require.Equal(t, http.StatusCreated, code, "%v", body)
	key, _ := body["key"].(map[string]any)
	require.NotNil(t, key, "%v", body)
	assert.Equal(t, true, key["chroot"], "the created key says it is rooted")

	code, body = postJSON(t, client, srv.URL+"/api/auth/s3-keys", map[string]any{
		"label": "filter", "bucket": "main", "prefix": "apps/rating",
	})
	require.Equal(t, http.StatusCreated, code, "%v", body)

	got := map[string]any{}
	for _, k := range listKeys(t, client, srv.URL) {
		got[k["label"].(string)] = k["chroot"]
	}
	assert.Equal(t, true, got["rooted"], "the listing carries the flag the panel marks the row with")
	assert.Nil(t, got["filter"], "a filter key carries no chroot field (omitempty), as before")
}

// listKeys is GET /api/auth/s3-keys' `keys`.
func listKeys(t *testing.T, c *http.Client, base string) []map[string]any {
	t.Helper()
	code, body := getJSON(t, c, base+"/api/auth/s3-keys")
	require.Equal(t, http.StatusOK, code, "%v", body)
	raw, _ := body["keys"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
