package handlers_test

// The virtual_bucket field of the access-key API: the endpoint must carry it
// to the issuing rule, hand the minted name back, and answer a bad one with
// the 400 the form can present — not a 500 the person cannot read.

import (
	"net/http"
	"testing"

	"github.com/brf-tech/filex/backend/internal/testutil"
)

func TestS3KeyVirtualBucketRoundTripsTheAPI(t *testing.T) {
	srv, client, store := newKeyServer(t)
	const pw = "KeyPass!1"
	seedUser(t, store, "vb@example.com", pw)
	testutil.LoginAs(t, srv, client, "vb@example.com", pw)

	code, body := postJSON(t, client, srv.URL+"/api/auth/s3-keys", map[string]any{
		"label": "agp", "bucket": "apps", "prefix": "agp", "chroot": true, "virtual_bucket": "agp",
	})
	if code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, body)
	}
	key, _ := body["key"].(map[string]any)
	if key["virtual_bucket"] != "agp" {
		t.Errorf("minted key carries virtual_bucket = %v, want agp", key["virtual_bucket"])
	}
	if key["bucket"] != "apps" || key["prefix"] != "agp" {
		t.Errorf("backing = %v/%v, want apps/agp — the rename must not eat the backing", key["bucket"], key["prefix"])
	}
}

func TestS3KeyInvalidVirtualBucketIs400Not500(t *testing.T) {
	srv, client, store := newKeyServer(t)
	const pw = "KeyPass!1"
	seedUser(t, store, "vb400@example.com", pw)
	testutil.LoginAs(t, srv, client, "vb400@example.com", pw)

	for name, req := range map[string]map[string]any{
		"without a backing bucket":  {"virtual_bucket": "agp"},
		"the backing bucket itself": {"bucket": "apps", "virtual_bucket": "apps"},
		"a slash":                   {"bucket": "apps", "virtual_bucket": "a/b"},
	} {
		code, body := postJSON(t, client, srv.URL+"/api/auth/s3-keys", req)
		if code != http.StatusBadRequest {
			t.Errorf("%s: create = %d, want 400 (%v)", name, code, body)
		}
	}
}
