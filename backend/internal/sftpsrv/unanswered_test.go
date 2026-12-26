package sftpsrv_test

// A question about storages the database does not answer: the protocol's own
// failure, never "there is no such file", and the same for a storage the
// caller may not see and for one that is not there.

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/sftpsrv"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// broken is the harness over a store that can stop answering.
func broken(t *testing.T) (*harness, *dbtest.BrokenStore) {
	t.Helper()
	var bs *dbtest.BrokenStore
	hz := newHarnessCfg(t, func(cfg *sftpsrv.Config) {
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

// unanswered: a failure that says neither "no such file" nor what the
// database said.
func unanswered(t *testing.T, err error, what string) {
	t.Helper()
	if !assert.Error(t, err, what) {
		return
	}
	assert.False(t, errors.Is(err, os.ErrNotExist), "%s: %v", what, err)
	assert.False(t, errors.Is(err, os.ErrPermission), "%s: %v", what, err)
	assert.NotContains(t, err.Error(), "database", what)
}

func TestSFTP_AQuestionTheDatabaseDoesNotAnswerIsAFailure(t *testing.T) {
	hz, bs := broken(t)
	hz.user(t, "sftp@example.com")
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "a.txt", []byte("a"))

	bs.BreakAll("ListEnabledStorages")
	c := hz.mustDial(t, "sftp@example.com", testPassword)
	_, err := c.ReadDir("/")
	unanswered(t, err, "the list of storages")

	bs.BreakAll("GetStorageByName")
	paths := map[string]func(p string) error{
		"stat":   func(p string) error { _, err := c.Stat(p); return err },
		"list":   func(p string) error { _, err := c.ReadDir(p); return err },
		"read":   func(p string) error { _, err := c.Open(p); return err },
		"write":  func(p string) error { _, err := c.OpenFile(p, os.O_WRONLY|os.O_CREATE); return err },
		"remove": func(p string) error { return c.Remove(p) },
		"mkdir":  func(p string) error { return c.Mkdir(p) },
		"rename": func(p string) error { return c.Rename(p, "/main/b.txt") },
	}
	for name, do := range paths {
		unanswered(t, do("/main/a.txt"), name)
	}
	bs.Break(nil)
	_, err = c.Stat("/main/a.txt")
	require.NoError(t, err)
}

func TestSFTP_AHiddenStorageIsNoOtherThanAMissingOne(t *testing.T) {
	hz, bs := broken(t)
	hz.user(t, "sftp@example.com")
	hz.storage(t, "main")
	hz.hide(t, hz.storage(t, "secret"))

	stat := func(c *sftp.Client, p string) string {
		_, err := c.Stat(p)
		require.Error(t, err, p)
		return err.Error()
	}
	warm := hz.mustDial(t, "sftp@example.com", testPassword)
	assert.Equal(t, stat(warm, "/none/x"), stat(warm, "/secret/x"), "the grants answer")
	bs.BreakAll("ListFileGrantsByStorageUser")
	assert.Equal(t, stat(warm, "/none/x"), stat(warm, "/secret/x"), "they were read before, and do not answer now")
	cold := hz.mustDial(t, "sftp@example.com", testPassword)
	assert.Equal(t, stat(cold, "/none/x"), stat(cold, "/secret/x"), "they do not answer")
	_, err := cold.Stat("/none/x")
	unanswered(t, err, "a storage that is not there")
	_, err = cold.ReadDir("/")
	unanswered(t, err, "the list of storages")
}

// A login the database does not answer about ends the connection: "permission
// denied" is what a client reads as a wrong password. And it does not get the
// address banned.
func TestSFTP_ALoginTheDatabaseDoesNotAnswerIsNoWrongPassword(t *testing.T) {
	hz, bs := broken(t)
	hz.user(t, "sftp@example.com")
	bs.BreakAll("GetUserByEmail", "GetAPITokenByHash")
	for range 25 {
		_, err := hz.dial(t, "sftp@example.com", testPassword)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "unable to authenticate")
	}
	bs.Break(nil)
	hz.mustDial(t, "sftp@example.com", testPassword)
	_, err := hz.dial(t, "sftp@example.com", "wrong")
	assert.ErrorContains(t, err, "unable to authenticate")
}
