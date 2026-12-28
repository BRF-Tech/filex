package filesync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/syspath"
)

// The key file of an encrypted folder (#641): the one file whose loss makes
// every other one worthless, so a sync neither deletes nor replaces it on a
// guess.

const kasaKey = "Kasa/" + syspath.E2EKeyFile

func keyRig(t *testing.T) *rig {
	r := newRig(t)
	r.writeRemote(kasaKey, "key 1")
	r.writeRemote("Kasa/a.bin", "sealed a")
	r.writeRemote("Kasa/sub/b.bin", "sealed b")
	r.run()
	require.Equal(t, "key 1", r.readLocal(kasaKey))
	return r
}

func (r *rig) removeLocal(rel string) {
	r.t.Helper()
	require.NoError(r.t, os.RemoveAll(filepath.Join(r.dir, filepath.FromSlash(rel))))
}

func TestAKeyFileDeletedHereComesBack(t *testing.T) {
	for name, pass := range map[string]func(r *rig){
		"full":     func(r *rig) { r.run() },
		"targeted": func(r *rig) { r.runDirs("Kasa") },
	} {
		t.Run(name, func(t *testing.T) {
			r := keyRig(t)
			r.removeLocal(kasaKey)
			pass(r)
			require.Equal(t, "key 1", string(r.srv.files[kasaKey]), "the server lost the folder's key")
			require.Equal(t, "key 1", r.readLocal(kasaKey))
		})
	}
}

// The key of a folder deleted here goes with the folder, in one step: never
// before a file it opens.
func TestAFolderDeletedHereTakesItsKeyAlong(t *testing.T) {
	r := keyRig(t)
	r.removeLocal("Kasa")
	r.srv.fail["Kasa/a.bin"] = errors.New("423 locked")
	r.srv.fail["Kasa"] = errors.New("423 locked")
	r.run()
	require.Contains(t, r.srv.files, "Kasa/a.bin")
	require.Contains(t, r.srv.files, kasaKey, "a sealed file is left on the server without its key")
	r.run()
	require.Empty(t, r.srv.files)
	require.False(t, r.localExists("Kasa"))
	require.Zero(t, r.run().Planned)
}

// Deleted on the server while a file in it was edited here: what is kept is
// kept with its key.
func TestAFolderKeptForAnEditKeepsItsKey(t *testing.T) {
	r := keyRig(t)
	r.srv.files, r.srv.mod, r.srv.dirs = map[string][]byte{}, map[string]int64{}, map[string]bool{"": true}
	r.writeLocal("Kasa/a.bin", "sealed a, edited")
	r.run()
	require.Equal(t, "key 1", r.readLocal(kasaKey))
	require.Equal(t, "key 1", string(r.srv.files[kasaKey]))
	require.Equal(t, "sealed a, edited", string(r.srv.files["Kasa/a.bin"]))
}

// Decrypted in place on the server: no key there, none here.
func TestAKeyFileGoneFromTheServerGoesHere(t *testing.T) {
	r := keyRig(t)
	delete(r.srv.files, kasaKey)
	r.writeRemote("Kasa/a.bin", "plain a")
	r.run()
	require.False(t, r.localExists(kasaKey))
	require.Equal(t, "plain a", r.readLocal("Kasa/a.bin"))
}

// ⚠⚠ "Could not tell" is not "deleted".
func TestAKeyFileNobodyCouldDescribeIsLeftAlone(t *testing.T) {
	for name, why := range map[string]error{"refused": errors.New("403 no download"), "unknown": ErrUntold} {
		t.Run(name, func(t *testing.T) {
			r := keyRig(t)
			r.srv.untold = map[string]error{kasaKey: why}
			for _, res := range []Result{r.run(), r.runDirs("Kasa")} {
				require.Zero(t, res.Planned)
				require.Equal(t, name == "refused", len(res.Errors) == 1 && strings.Contains(res.Errors[0], "403"), "%v", res.Errors)
			}
			require.Equal(t, "key 1", r.readLocal(kasaKey))
			r.srv.untold = nil
			require.Zero(t, r.run().Planned, "its row was kept")
			r.writeRemote(kasaKey, "key 2, a new password")
			r.run()
			require.Equal(t, "key 2, a new password", r.readLocal(kasaKey))
		})
	}
}

// Two different keys: nobody's is written over, on either side.
func TestTwoKeyFilesThatDifferAreBothLeftAlone(t *testing.T) {
	r := newRig(t)
	r.writeRemote(kasaKey, "key 2, a new password")
	r.writeRemote("Kasa/a.bin", "sealed a")
	r.writeLocal(kasaKey, "key 1")
	for range 2 {
		res, err := r.engine.Run(context.Background())
		require.NoError(t, err)
		require.Len(t, res.Errors, 1)
		require.Contains(t, res.Errors[0], "not the one on the server")
	}
	require.Equal(t, "key 1", r.readLocal(kasaKey))
	require.Equal(t, "key 2, a new password", string(r.srv.files[kasaKey]))
	require.Len(t, r.srv.files, 2, "no third key file")
	require.Equal(t, "sealed a", r.readLocal("Kasa/a.bin"), "the rest of the folder syncs")

	r.removeLocal(kasaKey)
	r.run()
	require.Equal(t, "key 2, a new password", r.readLocal(kasaKey))
}
