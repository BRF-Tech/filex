package ftpsrv_test

// A question about storages the database does not answer: the protocol's own
// failure, never "there is no such file", and the same for a storage the
// caller may not see and for one that is not there.

import (
	"context"
	"regexp"
	"strings"
	"testing"

	goftp "github.com/jlaffaye/ftp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/ftpsrv"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// broken is the harness over a store that can stop answering.
func broken(t *testing.T) (*harness, *dbtest.BrokenStore) {
	t.Helper()
	var bs *dbtest.BrokenStore
	hz := newHarnessCfg(t, func(cfg *ftpsrv.Config) {
		bs = &dbtest.BrokenStore{Store: cfg.Store}
		cfg.Store, cfg.ACL = bs, acl.New(bs)
		cfg.Auth = protocolauth.New(bs, cfg.ACL, false)
	})
	return hz, bs
}

// hide leaves st with no grant for anybody.
func (hz *harness) hide(t *testing.T, st *model.Storage) {
	t.Helper()
	st.RBACEnabled = true
	require.NoError(t, hz.store.UpdateStorage(context.Background(), st))
}

// requestID is the number of the log line an internal error points at.
var requestID = regexp.MustCompile(`request id [0-9a-f]+`)

// unanswered: a failure that says neither "no such file" nor what the
// database said.
func unanswered(t *testing.T, err error, what string) {
	t.Helper()
	if !assert.Error(t, err, what) {
		return
	}
	assert.NotContains(t, err.Error(), "not exist", what)
	assert.NotContains(t, err.Error(), "database", what)
}

func TestFTP_AQuestionTheDatabaseDoesNotAnswerIsAFailure(t *testing.T) {
	hz, bs := broken(t)
	hz.user(t, "ftp@example.com")
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "a.txt", []byte("a"))

	bs.BreakAll("ListEnabledStorages")
	c := hz.mustLogin(t, "ftp@example.com", testPassword)
	_, err := c.List("/")
	unanswered(t, err, "the list of storages")

	bs.BreakAll("GetStorageByName")
	paths := map[string]func(p string) error{
		"size":   func(p string) error { _, err := c.FileSize(p); return err },
		"list":   func(p string) error { _, err := c.List(p); return err },
		"read":   func(p string) error { _, err := c.Retr(p); return err },
		"remove": func(p string) error { return c.Delete(p) },
		"mkdir":  func(p string) error { return c.MakeDir(p) },
		"rename": func(p string) error { return c.Rename(p, "/main/b.txt") },
	}
	for name, do := range paths {
		unanswered(t, do("/main/a.txt"), name)
	}
	bs.Break(nil)
	_, err = c.FileSize("/main/a.txt")
	require.NoError(t, err)
}

func TestFTP_AHiddenStorageIsNoOtherThanAMissingOne(t *testing.T) {
	hz, bs := broken(t)
	hz.user(t, "ftp@example.com")
	hz.storage(t, "main")
	hz.hide(t, hz.storage(t, "secret"))

	size := func(c *goftp.ServerConn, p string) string {
		_, err := c.FileSize(p)
		require.Error(t, err, p)
		return requestID.ReplaceAllString(strings.ReplaceAll(err.Error(), p, "PATH"), "ID")
	}
	warm := hz.mustLogin(t, "ftp@example.com", testPassword)
	assert.Equal(t, size(warm, "/none/x"), size(warm, "/secret/x"), "the grants answer")
	bs.BreakAll("ListFileGrantsByStorageUser")
	assert.Equal(t, size(warm, "/none/x"), size(warm, "/secret/x"), "they were read before, and do not answer now")
	cold := hz.mustLogin(t, "ftp@example.com", testPassword)
	assert.Equal(t, size(cold, "/none/x"), size(cold, "/secret/x"), "they do not answer")
	_, err := cold.FileSize("/none/x")
	unanswered(t, err, "a storage that is not there")
	_, err = cold.List("/")
	unanswered(t, err, "the list of storages")
}

// A login the database does not answer about ends the connection: 530 is what
// a client reads as a wrong password.
func TestFTP_ALoginTheDatabaseDoesNotAnswerIsNoWrongPassword(t *testing.T) {
	hz, bs := broken(t)
	hz.user(t, "ftp@example.com")
	bs.BreakAll("GetUserByEmail", "GetAPITokenByHash")
	_, err := hz.login(t, "ftp@example.com", testPassword)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "530")
	bs.Break(nil)
	hz.mustLogin(t, "ftp@example.com", testPassword)
	_, err = hz.login(t, "ftp@example.com", "wrong")
	assert.ErrorContains(t, err, "530")
}
