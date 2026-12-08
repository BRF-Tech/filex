package wasmplugin

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
)

// Task #425: an app's per-file records go where their file goes. Up to
// 0.65.1 a record stayed on the path the file had when it was written: a
// renamed file vanished from the app's state_list (which named the path it
// had left), and a new file made under the old name answered state_get with
// the old one's records - and counted as a file the app keeps state on, so
// the app's jobs could name it by path (handedPath) without ever being handed
// it.

// moveOnDisk renames a file in the harness storage, bytes and records, the
// way every surface's rename ends (protocolsync.MoveRows).
func (h *harness) moveOnDisk(t *testing.T, from, to string) {
	t.Helper()
	require.NoError(t, os.Rename(filepath.Join(h.root, filepath.FromSlash(from)), filepath.Join(h.root, filepath.FromSlash(to))))
	protocolsync.New(h.reg.opts.Store, nil, nil, "test").MoveRows(context.Background(), h.st, from, to)
}

func (h *harness) runs(t *testing.T, p *Installed, rel string) string {
	t.Helper()
	v, ok, err := h.store.GetAppPluginState(context.Background(), p.Row.ID, h.st.ID, pathkey.Hash(h.st.ID, "/"+rel), "runs")
	require.NoError(t, err)
	if !ok {
		return "(none)"
	}
	return v
}

func TestState_FollowsARenamedFileAndANewFileUnderTheOldNameHasNone(t *testing.T) {
	h := newHarness(t, nil)
	p := h.install(t)
	h.seedRunsOn(t, p, "docs/a.txt")
	h.writeFile(t, "docs/b.txt", "b")

	h.moveOnDisk(t, "docs/a.txt", "docs/renamed.txt")

	msg := h.runJobWith(t, p, "listing", []string{"docs/b.txt"}, map[string]any{}).Message
	assert.Contains(t, msg, "main://docs/renamed.txt=1", "state_list names the file where it is now")
	assert.NotContains(t, msg, "main://docs/a.txt=", "and not the path it left")

	// A new file under the old name starts with nothing: `upper` counts
	// from 1 again, and the moved file keeps its own count.
	h.seedRunsOn(t, p, "docs/a.txt")
	assert.Equal(t, "1", h.runs(t, p, "docs/a.txt"), "the new file did not inherit the renamed one's counter")
	assert.Equal(t, "1", h.runs(t, p, "docs/renamed.txt"))
}

// A stale record made a path one the app keeps state on, and such a path the
// app may name in a job it was not handed (handedPath: a lock, an unlock, a
// notice). The probe is the unlock by path: on a file the app may name and
// nobody locked it answers ok, on any other path permission_denied (a lock
// would also ask for the person's editor right, and this job has nobody).
func TestState_AStaleRecordNoLongerLetsTheAppNameANewFileByPath(t *testing.T) {
	h := newHarness(t, nil)
	p := h.install(t)
	h.seedRunsOn(t, p, "docs/a.txt")
	h.writeFile(t, "docs/b.txt", "b")

	h.moveOnDisk(t, "docs/a.txt", "docs/renamed.txt")
	h.writeFile(t, "docs/a.txt", "someone else's document")

	msg := h.runJobWith(t, p, "listing", []string{"docs/b.txt"}, map[string]any{"unlock": "main://docs/a.txt"}).Message
	assert.Contains(t, msg, "unlock=permission_denied", "a new file under the old name is not one the app keeps state on: %s", msg)
	msg = h.runJobWith(t, p, "listing", []string{"docs/b.txt"}, map[string]any{"unlock": "main://docs/renamed.txt"}).Message
	assert.Contains(t, msg, "unlock=ok", "the renamed file still is: %s", msg)
}

// A record in the trash went there with its item. With no catalogue row to say
// the item is deleted (the harness writes straight to disk), the listing's
// join keeps it; the host leaves it out.
func TestStateList_LeavesOutWhatWentIntoTheTrash(t *testing.T) {
	h := newHarness(t, nil)
	p := h.install(t)
	h.seedRunsOn(t, p, "docs/a.txt", "docs/kept.txt")
	h.writeFile(t, "docs/b.txt", "b")

	const key = ".filex-trash/1700000000-aa11__a.txt"
	require.NoError(t, os.MkdirAll(filepath.Join(h.root, ".filex-trash"), 0o755))
	require.NoError(t, os.Rename(filepath.Join(h.root, "docs", "a.txt"), filepath.Join(h.root, filepath.FromSlash(key))))
	protocolsync.New(h.reg.opts.Store, nil, nil, "test").TrashRows(context.Background(), h.st, "docs/a.txt", key)
	require.Equal(t, "1", h.runs(t, p, key), "kept on the trash key, for the restore")

	msg := h.runJobWith(t, p, "listing", []string{"docs/b.txt"}, map[string]any{}).Message
	assert.Contains(t, msg, "main://docs/kept.txt=1")
	assert.NotContains(t, msg, "a.txt", "neither the path it left nor its trash key: %s", msg)
	assert.NotContains(t, msg, ".filex-trash")
}
