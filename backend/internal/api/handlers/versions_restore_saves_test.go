package handlers_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	localdrv "github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// GitHub #202: the restore dialogs offered to keep the current content first,
// and with the overwrite guard on it was kept whatever the box said. The list
// says which of the two holds.
func TestVersions_ListSaysWhetherARestoreKeepsTheCurrentContent(t *testing.T) {
	f := newVZFixture(t)
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })
	user := f.asRole(t, model.RoleUser, "editor@test.local")
	list := func() any {
		status, body := doJSON(t, user, http.MethodGet,
			f.srv.URL+"/api/files/versions?node_id="+xtItoa(f.node.ID), nil)
		require.Equal(t, http.StatusOK, status, "%v", body)
		return body["restore_saves_current"]
	}
	restore := func(keep bool) {
		status, body := doJSON(t, user, http.MethodPost, f.srv.URL+"/api/files/versions/restore",
			map[string]any{"node_id": f.node.ID, "version_id": f.version, "snapshot_current": keep})
		require.Equal(t, http.StatusOK, status, "%v", body)
	}

	require.Equal(t, true, list())
	before := f.versionCount(t)
	restore(false)
	require.Equal(t, before+1, f.versionCount(t), "the list said it is kept, and it was not")

	// The guard off (FILEX_VERSIONS_ON_OVERWRITE=0): the caller's word counts.
	writehook.ConfigureOverwriteGuard(nil)
	require.Equal(t, false, list())
	restore(false)
	require.Equal(t, before+1, f.versionCount(t))
	restore(true)
	require.Equal(t, before+2, f.versionCount(t))
}

// GitHub #201: the text editor asks the same rule as every write door - an
// empty save followed at once by content is no version - and a restore does
// not: what it replaces is kept, as its dialog says, even when the file was
// emptied a moment ago.
func TestVersions_AFileEmptiedAMomentAgo(t *testing.T) {
	f := newVZFixture(t)
	user := f.asRole(t, model.RoleUser, "editor@test.local")
	save := func(content string) {
		status, body := doJSON(t, user, http.MethodPost, f.srv.URL+"/api/files/save-text",
			map[string]any{"path": "main://contract.txt", "content": content})
		require.Equal(t, http.StatusOK, status, "%v", body)
	}
	before := f.versionCount(t)
	save("")
	require.Equal(t, before+1, f.versionCount(t), "the content was not kept")
	save("again")
	require.Equal(t, before+1, f.versionCount(t), "the empty state in between was kept")

	save("")
	require.Equal(t, before+2, f.versionCount(t))
	status, body := doJSON(t, user, http.MethodPost, f.srv.URL+"/api/files/versions/restore",
		map[string]any{"node_id": f.node.ID, "version_id": f.version})
	require.Equal(t, http.StatusOK, status, "%v", body)
	require.Equal(t, before+3, f.versionCount(t), "the restore did not keep what it replaced")
}

// FILEX_VERSIONS_FAIL_OPEN=1: a version that cannot be taken lets the write
// through, so the server cannot promise that the current content is kept. The
// list must not say so, and the caller's word counts, once.
func TestVersions_AGuardThatFailsOpenPromisesNothing(t *testing.T) {
	broken := false
	f := newVZFixtureWith(t, func(c *config.Config) { c.VersionsFailOpen = true }, func(d *api.Deps) {
		inner := d.StorageResolver
		d.Versions = versioning.New(d.Store, func(id int64) (storage.Driver, error) {
			drv, err := inner(id)
			if err != nil {
				return nil, err
			}
			return &fullHistoryDisk{Driver: drv.(*localdrv.Driver), full: &broken}, nil
		})
	})
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })
	user := f.asRole(t, model.RoleUser, "editor@test.local")
	status, body := doJSON(t, user, http.MethodGet, f.srv.URL+"/api/files/versions?node_id="+xtItoa(f.node.ID), nil)
	require.Equal(t, http.StatusOK, status, "%v", body)
	require.Equal(t, false, body["restore_saves_current"])

	// While versions can be taken, one is, asked for or not.
	before := f.versionCount(t)
	status, body = f.restore(t, user, f.version, true)
	require.Equal(t, http.StatusOK, status, "%v", body)
	require.Equal(t, before+1, f.versionCount(t), "asked for and by the guard: the same bytes twice")
	status, body = f.restore(t, user, f.versions(t)[0].ID, false)
	require.Equal(t, http.StatusOK, status, "%v", body)
	require.Equal(t, before+2, f.versionCount(t))
	require.Equal(t, vzLive, f.liveBytes(t))

	// When none can be: somebody who asked for one is told, and nothing is
	// replaced; without the wish the write goes through, as the setting says.
	broken = true
	status, body = f.restore(t, user, f.version, true)
	require.Equal(t, http.StatusServiceUnavailable, status, "%v", body)
	require.Equal(t, "SNAPSHOT_FAILED", body["code"], "%v", body)
	require.Equal(t, vzLive, f.liveBytes(t))
	status, body = f.restore(t, user, f.version, false)
	require.Equal(t, http.StatusOK, status, "%v", body)
	require.Equal(t, vzOld, f.liveBytes(t))
}

// fullHistoryDisk takes no version while full is set, and every other write.
type fullHistoryDisk struct {
	*localdrv.Driver
	full *bool
}

func (d *fullHistoryDisk) Copy(ctx context.Context, src, dst string) error {
	if *d.full && strings.Contains(dst, ".versions/") {
		return errors.New("no space left on device")
	}
	return d.Driver.Copy(ctx, src, dst)
}
