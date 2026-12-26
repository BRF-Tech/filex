package nfssrv_test

// A question about storages the database does not answer: the protocol's own
// failure, never "there is no such file", and the same for a storage the
// caller may not see and for one that is not there.

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// broken is the harness over a store that can stop answering.
func broken(t *testing.T) (*harness, *dbtest.BrokenStore) {
	t.Helper()
	var bs *dbtest.BrokenStore
	hz := newHarnessCfg(t, func(cfg *nfssrv.Config) {
		bs = &dbtest.BrokenStore{Store: cfg.Store}
		cfg.Store, cfg.ACL = bs, acl.New(bs)
		cfg.Auth = protocolauth.New(bs, cfg.ACL, false)
		cfg.Auth.Confine = protocolauth.ConfineHonor
	})
	return hz, bs
}

// hide leaves st with no grant for anybody.
func (hz *harness) hide(t *testing.T, st *model.Storage) {
	t.Helper()
	st.RBACEnabled = true
	require.NoError(t, hz.store.UpdateStorage(context.Background(), st))
}

// unanswered: a failure, and not NFS3ERR_NOENT, which a sync tool on the
// mount reads as deleted.
func unanswered(t *testing.T, err error, what string) {
	t.Helper()
	if assert.Error(t, err, what) {
		assert.False(t, errors.Is(err, os.ErrNotExist), "%s: %v", what, err)
	}
}

func TestNFS_AQuestionTheDatabaseDoesNotAnswerIsAFailure(t *testing.T) {
	hz, bs := broken(t)
	u := hz.user(t, "nfs@example.com")
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "a.txt", []byte("a"))
	path := hz.export(t, u, protocolauth.IssueExportRequest{Label: "player"})
	c := hz.mustMount(t, path)
	_, fh, err := c.Lookup("/main/a.txt", false)
	require.NoError(t, err)

	bs.BreakAll("ListEnabledStorages", "GetStorageByName")
	_, err = c.ReadDirPlus("/")
	unanswered(t, err, "the list of storages")
	_, _, err = c.Lookup("/main/a.txt", false)
	unanswered(t, err, "a file by its path")
	_, _, err = c.Lookup("/main", false)
	unanswered(t, err, "a storage")
	_, err = c.GetAttr(fh)
	unanswered(t, err, "a file by its handle")

	bs.Break(nil)
	_, err = c.GetAttr(fh)
	require.NoError(t, err)
}

func TestNFS_AHiddenStorageIsNoOtherThanAMissingOne(t *testing.T) {
	hz, bs := broken(t)
	u := hz.user(t, "nfs@example.com")
	hz.storage(t, "main")
	hz.hide(t, hz.storage(t, "secret"))
	path := hz.export(t, u, protocolauth.IssueExportRequest{Label: "player"})
	c := hz.mustMount(t, path)
	look := func(p string) error {
		_, _, err := c.Lookup(p, false)
		require.Error(t, err, p)
		return err
	}
	assert.Equal(t, look("/none"), look("/secret"), "the grants answer")
	assert.ErrorIs(t, look("/secret"), os.ErrNotExist)
	bs.BreakAll("ListFileGrantsByStorageUser")
	assert.Equal(t, look("/none"), look("/secret"), "they were read before, and do not answer now")
}

func TestNFS_AStorageWhoseGrantsDoNotAnswerIsNotLeftOut(t *testing.T) {
	hz, bs := broken(t)
	u := hz.user(t, "nfs@example.com")
	hz.storage(t, "main")
	path := hz.export(t, u, protocolauth.IssueExportRequest{Label: "player"})
	c := hz.mustMount(t, path)
	hz.hide(t, hz.storage(t, "secret")) // the mount has not read its grants
	bs.BreakAll("ListFileGrantsByStorageUser")
	_, err := c.ReadDirPlus("/")
	unanswered(t, err, "the list of storages")
	_, _, err = c.Lookup("/secret", false)
	unanswered(t, err, "a storage")
}

func TestNFS_AMountTheDatabaseDoesNotAnswerIsAServerFault(t *testing.T) {
	hz, bs := broken(t)
	u := hz.user(t, "nfs@example.com")
	path := hz.export(t, u, protocolauth.IssueExportRequest{Label: "player"})
	bs.BreakAll("GetNFSExport")
	_, broke := hz.mountOnce(t, path)
	require.Error(t, broke)
	bs.Break(nil)
	_, refused := hz.mountOnce(t, "/x/unknown")
	require.Error(t, refused)
	assert.NotEqual(t, refused.Error(), broke.Error(), "the same answer as an export that is gone")
	hz.mustMount(t, path)
}
