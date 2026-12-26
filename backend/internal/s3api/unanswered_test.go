package s3api_test

// A question about storages the database does not answer: the protocol's own
// failure, never "there is no such file", and the same for a storage the
// caller may not see and for one that is not there.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/s3api"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// broken is the harness over a store that can stop answering.
func broken(t *testing.T) (*harness, *dbtest.BrokenStore) {
	t.Helper()
	var bs *dbtest.BrokenStore
	hz := newHarnessCfg(t, false, func(cfg *s3api.Config) {
		bs = &dbtest.BrokenStore{Store: cfg.Store}
		cfg.Store, cfg.ACL = bs, acl.New(bs)
		box := cfg.Auth.Secrets
		cfg.Auth = protocolauth.New(bs, cfg.ACL, false)
		cfg.Auth.Secrets = box
	})
	return hz, bs
}

// hide leaves st with no grant for anybody.
func (hz *harness) hide(t *testing.T, st *model.Storage) {
	t.Helper()
	st.RBACEnabled = true
	require.NoError(t, hz.store.UpdateStorage(context.Background(), st))
}

const s3Host = "https://s3.filex.test"

func TestS3_AQuestionTheDatabaseDoesNotAnswerIs500(t *testing.T) {
	hz, bs := broken(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "a.txt", []byte("a"))
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "rclone"})

	bs.BreakAll("ListEnabledStorages")
	rec := hz.do(t, key, http.MethodGet, s3Host+"/")
	assert.Equal(t, http.StatusInternalServerError, rec.Code, "the list of buckets")

	bs.BreakAll("GetStorageByName")
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/main?list-type=2"}, {http.MethodHead, "/main"}, {http.MethodPut, "/main"},
		{http.MethodGet, "/main/a.txt"}, {http.MethodHead, "/main/a.txt"}, {http.MethodDelete, "/main/a.txt"},
	} {
		rec := hz.do(t, key, c.method, s3Host+c.path)
		assert.Equal(t, http.StatusInternalServerError, rec.Code, "%s %s", c.method, c.path)
		assert.NotContains(t, rec.Body.String(), "database", "%s %s", c.method, c.path)
	}
	bs.Break(nil)
	rec = hz.do(t, key, http.MethodGet, s3Host+"/main/a.txt")
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestS3_AHiddenBucketIsNoOtherThanAMissingOne(t *testing.T) {
	hz, bs := broken(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	hz.storage(t, "main")
	hz.hide(t, hz.storage(t, "secret"))
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "rclone"})
	same := func(want int, when string) {
		t.Helper()
		for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPut} {
			none := hz.do(t, key, m, s3Host+"/nobody")
			hidden := hz.do(t, key, m, s3Host+"/secret")
			assert.Equal(t, none.Code, hidden.Code, "%s, %s", m, when)
			if m != http.MethodPut {
				assert.Equal(t, want, none.Code, "%s, %s", m, when)
			}
			if i := strings.Index(none.Body.String(), "<Message>"); i >= 0 {
				j := strings.Index(none.Body.String(), "</Message>")
				assert.Contains(t, hidden.Body.String(), none.Body.String()[i:j], "%s, %s", m, when)
			}
		}
	}
	same(http.StatusNotFound, "the grants answer")
	bs.BreakAll("ListFileGrantsByStorageUser")
	same(http.StatusInternalServerError, "they were read before, and do not answer now")
}

func TestS3_ABucketWhoseGrantsDoNotAnswerIsNotLeftOut(t *testing.T) {
	hz, bs := broken(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	hz.storage(t, "main")
	hz.hide(t, hz.storage(t, "secret"))
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "rclone"})
	bs.BreakAll("ListFileGrantsByStorageUser")
	rec := hz.do(t, key, http.MethodGet, s3Host+"/")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "main")
}

// The key of a signed chunked body is looked up a second time.
func TestS3_AChunkedBodyWhoseKeyIsNotAnsweredSaysNothingOfTheServer(t *testing.T) {
	hz, bs := broken(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "rclone"})
	bs.Break(func(m string, n int) bool { return m == "GetS3AccessKey" && n > 1 })
	req := signedBodyHash(t, key, http.MethodPut, s3Host+"/main/a.bin", []byte("0;chunk-signature=0\r\n\r\n"), "STREAMING-AWS4-HMAC-SHA256-PAYLOAD", hz.at)
	req.Header.Set("X-Amz-Decoded-Content-Length", "0")
	rec := recorderFor(hz, req)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "InternalError", errorCode(t, rec.Body.Bytes()))
	for _, said := range []string{"database", "protocolauth", "s3api"} {
		assert.NotContains(t, rec.Body.String(), said)
	}
}
