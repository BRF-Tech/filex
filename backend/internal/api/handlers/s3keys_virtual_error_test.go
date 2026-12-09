package handlers_test

// A virtual bucket name the key form cannot take (PR #162 / GitHub #161,
// task #430) is refused the way a chroot without a folder is: 400 with the
// code s3_key_virtual_bucket_invalid and the server's sentence in the
// reader's language, never a Go error chain.
//
// RED PROOF (PR #162 as submitted): 400 {"error":"protocolauth: invalid
// virtual bucket name: ..."} - English in every language, no `message` for
// the panel to print, and `AGP` / `my.app` were not refused at all (201).

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func TestS3KeyVirtualBucketRefusalIsACodeInTheReadersLanguage(t *testing.T) {
	srv, client, store := newKeyServer(t)
	const pw = "KeyPass!1"
	seedUser(t, store, "virtual-en@example.com", pw)
	testutil.LoginAs(t, srv, client, "virtual-en@example.com", pw)

	hash, err := authlocal.HashPassword(pw)
	require.NoError(t, err)
	_, err = store.CreateUser(context.Background(), "virtual-tr@example.com", hash, model.RoleUser, "tr", "UTC")
	require.NoError(t, err)
	trClient := jarClient(t)
	testutil.LoginAs(t, srv, trClient, "virtual-tr@example.com", pw)

	for _, req := range []map[string]any{
		{"label": "app", "virtual_bucket": "agp"},                      // no bucket to stand for
		{"label": "app", "bucket": "main", "virtual_bucket": "main"},   // the bucket's own name
		{"label": "app", "bucket": "main", "virtual_bucket": "a/b"},    // a slash
		{"label": "app", "bucket": "main", "virtual_bucket": "AGP"},    // upper case
		{"label": "app", "bucket": "main", "virtual_bucket": "my.app"}, // two host labels
	} {
		code, body := postJSON(t, client, srv.URL+"/api/auth/s3-keys", req)
		require.Equal(t, http.StatusBadRequest, code, "%v: %v", req, body)
		assert.Equal(t, "s3_key_virtual_bucket_invalid", body["error"], "%v", req)
		en, _ := body["message"].(string)
		assert.NotEmpty(t, en, "%v: the panel prints `message`", req)
		assert.NotContains(t, en, "protocolauth", "%v: a Go error chain is not a sentence", req)

		code, body = postJSON(t, trClient, srv.URL+"/api/auth/s3-keys", req)
		require.Equal(t, http.StatusBadRequest, code, "%v: %v", req, body)
		assert.Equal(t, "s3_key_virtual_bucket_invalid", body["error"])
		tr, _ := body["message"].(string)
		assert.NotEmpty(t, tr)
		assert.NotEqual(t, en, tr, "a Turkish account reads the Turkish sentence")
	}

	assert.Empty(t, listKeys(t, client, srv.URL), "a refused name left a key behind")
}
