package keychange_test

// A file from before its encrypted folder's key was replaced is not restored
// into it (GitHub #213): the restore said "done" and left a file that no
// password opened, over one that did.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e/keychange"
	"github.com/brf-tech/filex/backend/internal/e2e/keyfilewatch"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

const (
	keyOne      = `{"v":2,"salt":"c2FsdA==","iter":600000,"verify":"dmVy","fmk":"wrapped","fmk_pw":"cHc=","rk":{"salt":"cms=","blob":"YmxvYg=="}}`
	keyPassword = `{"v":2,"salt":"bmV3","iter":600000,"verify":"bmV3dg==","fmk":"wrapped","fmk_pw":"bmV3cA==","rk":{"salt":"cms=","blob":"YmxvYg=="}}`
	// A re-key writes the key file twice: with both keys, and without the old.
	keyHalfway = `{"v":3,"req":["rekey"],"salt":"cmVr","iter":600000,"verify":"cmVrdg==","fmk":"wrapped","fmk_pw":"cmVrcA==","rk":{"salt":"cms=","blob":"bmV3Yg=="},"rekey":{"from":{"salt":"c2FsdA=="}}}`
	keyTwo     = `{"v":2,"salt":"cmVr","iter":600000,"verify":"cmVrdg==","fmk":"wrapped","fmk_pw":"cmVrcA==","rk":{"salt":"cms=","blob":"bmV3Yg=="}}`
)

type world struct {
	t     *testing.T
	store db.Store
	drv   *local.Driver
	root  string
	st    *model.Storage
	sync  *protocolsync.Syncer
	vers  *versioning.Service
	trash *trash.Service
	watch *keyfilewatch.Watch
	admin *model.User
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	_, raw := dbtest.NewTestDB(t)
	w := &world{t: t, store: quotastore.New(history.New(raw)), drv: &local.Driver{}, root: t.TempDir()}
	require.NoError(t, w.drv.Init(ctx, map[string]any{"root": w.root}))
	cfg, err := json.Marshal(map[string]any{"root": w.root})
	require.NoError(t, err)
	w.st, err = w.store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/m", Enabled: true, ConfigJSON: cfg})
	require.NoError(t, err)
	resolve := func(int64) (storage.Driver, error) { return w.drv, nil }
	w.vers = versioning.New(w.store, resolve)
	w.trash = trash.New(w.store, resolve, nil)
	w.sync = protocolsync.New(w.store, nil, nil, "test").WithResolver(resolve)
	w.watch = &keyfilewatch.Watch{Audit: w.store, Versions: w.vers, Resolver: resolve}
	w.admin, err = w.store.GetUser(ctx, dbtest.SeedUserWithRole(t, w.store, "admin@example.com", "correct horse battery", "admin"))
	require.NoError(t, err)
	return w
}

func (w *world) node(p string) *model.Node {
	w.t.Helper()
	n, err := w.store.GetNodeByPath(context.Background(), w.st.ID, pathkey.Hash(w.st.ID, p))
	require.NoError(w.t, err, p)
	return n
}

// write saves a file the way every write door does: what it replaces is kept
// as a version, and a key file's rewrite is seen by the watch.
func (w *world) write(p, body string) {
	w.t.Helper()
	ctx := context.Background()
	replaced := false
	if n, err := w.store.GetNodeByPath(ctx, w.st.ID, pathkey.Hash(w.st.ID, p)); err == nil && n != nil {
		replaced = true
		_, err := w.vers.Snapshot(ctx, n.ID)
		require.NoError(w.t, err)
	}
	require.NoError(w.t, w.drv.Write(ctx, p, strings.NewReader(body), int64(len(body))))
	require.True(w.t, w.sync.Write(ctx, w.st, p, int64(len(body)), "application/octet-stream"))
	w.watch.OnWritten(ctx, w.st.ID, w.node(p), "test", replaced)
	time.Sleep(3 * time.Millisecond) // the journal counts milliseconds
}

func (w *world) body(p string) string {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.root, filepath.FromSlash(p)))
	require.NoError(w.t, err)
	return string(b)
}

// oldest restores the oldest version of p.
func (w *world) oldest(p string) error {
	w.t.Helper()
	n := w.node(p)
	vs, err := w.vers.List(context.Background(), n.ID)
	require.NoError(w.t, err)
	require.NotEmpty(w.t, vs)
	return w.vers.Restore(context.Background(), n.ID, vs[len(vs)-1].ID, true)
}

// remove puts p in the trash and answers its entry.
func (w *world) remove(p string) int64 {
	w.t.Helper()
	id := w.node(p).ID
	out, err := w.sync.Discard(context.Background(), w.st, w.drv, p)
	require.NoError(w.t, err)
	require.True(w.t, out.Trashed)
	time.Sleep(3 * time.Millisecond)
	return id
}

// rekey replaces the folder's key the way a browser does.
func (w *world) rekey(dir string, files ...string) {
	w.t.Helper()
	w.write(dir+"/.filex-e2e.json", keyHalfway)
	for _, f := range files {
		w.write(dir+"/"+f, sealedtest.File("rewrapped "+f, 40))
	}
	w.write(dir+"/.filex-e2e.json", keyTwo)
}

func TestRestore_NothingFromBeforeTheKeyWasReplaced(t *testing.T) {
	old, now := sealedtest.File("old", 40), sealedtest.File("now", 40)
	begin := func(t *testing.T) *world {
		w := newWorld(t)
		w.write("s/.filex-e2e.json", keyOne)
		w.write("s/a.bin", old)
		return w
	}

	t.Run("a version", func(t *testing.T) {
		w := begin(t)
		w.write("s/a.bin", now)
		w.rekey("s", "a.bin")
		live := w.body("s/a.bin")
		require.ErrorIs(t, w.oldest("s/a.bin"), keychange.ErrReplaced)
		assert.Equal(t, live, w.body("s/a.bin"), "the file is as it was")
	})

	// What the re-key itself put aside still has the old wrapping.
	t.Run("a version kept during the re-key", func(t *testing.T) {
		w := begin(t)
		w.rekey("s", "a.bin")
		require.ErrorIs(t, w.oldest("s/a.bin"), keychange.ErrReplaced)
	})

	t.Run("an entry of the trash", func(t *testing.T) {
		w := begin(t)
		id := w.remove("s/a.bin")
		w.rekey("s")
		require.ErrorIs(t, w.trash.Restore(context.Background(), id), keychange.ErrReplaced)
		n, err := w.store.GetNodeByPathIncludingDeleted(context.Background(), w.st.ID, pathkey.Hash(w.st.ID, "s/a.bin"))
		assert.True(t, err != nil || n == nil || n.DeletedAt != nil, "nothing came back")
		_, err = os.Stat(filepath.Join(w.root, "s/a.bin"))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("a folder inside it", func(t *testing.T) {
		w := begin(t)
		w.write("s/sub/b.bin", old)
		id := w.remove("s/sub")
		w.rekey("s")
		require.ErrorIs(t, w.trash.Restore(context.Background(), id), keychange.ErrReplaced)
	})

	// Written past filex: no audit row says what changed.
	t.Run("a key file that changed with nobody watching", func(t *testing.T) {
		w := begin(t)
		w.write("s/a.bin", now)
		w.watch.Audit, w.watch.Versions = nil, nil
		w.write("s/.filex-e2e.json", keyTwo)
		require.ErrorIs(t, w.oldest("s/a.bin"), keychange.ErrReplaced)
	})
}

func TestRestore_WhatStillOpensComesBack(t *testing.T) {
	old, now := sealedtest.File("old", 40), sealedtest.File("now", 40)
	ctx := context.Background()

	// Break: refuse on any write of the key file, as Rewind does.
	t.Run("after a new password over the same key", func(t *testing.T) {
		w := newWorld(t)
		w.write("s/.filex-e2e.json", keyOne)
		w.write("s/a.bin", old)
		w.write("s/b.bin", old)
		w.write("s/a.bin", now)
		id := w.remove("s/b.bin")
		w.write("s/.filex-e2e.json", keyPassword)
		require.NoError(t, w.oldest("s/a.bin"))
		assert.Equal(t, old, w.body("s/a.bin"))
		require.NoError(t, w.trash.Restore(ctx, id))
		assert.Equal(t, old, w.body("s/b.bin"))
	})

	t.Run("from after the re-key", func(t *testing.T) {
		w := newWorld(t)
		w.write("s/.filex-e2e.json", keyOne)
		w.write("s/a.bin", old)
		w.rekey("s")
		w.write("s/c.bin", now)
		id := w.remove("s/c.bin")
		require.NoError(t, w.trash.Restore(ctx, id))
		assert.Equal(t, now, w.body("s/c.bin"))
	})

	t.Run("the encrypted folder as a whole", func(t *testing.T) {
		w := newWorld(t)
		w.write("s/.filex-e2e.json", keyOne)
		w.write("s/a.bin", old)
		w.rekey("s")
		id := w.remove("s")
		require.NoError(t, w.trash.Restore(ctx, id))
		assert.Equal(t, keyTwo, w.body("s/.filex-e2e.json"))
	})

	t.Run("outside an encrypted folder", func(t *testing.T) {
		w := newWorld(t)
		w.write("p/a.txt", "one")
		w.write("p/a.txt", "two")
		require.NoError(t, w.oldest("p/a.txt"))
		assert.Equal(t, "one", w.body("p/a.txt"))
	})
}

// What a person and a program read: a sentence and a code, never a 500.
func TestRestore_TheRefusalIsSaid(t *testing.T) {
	w := newWorld(t)
	w.write("s/.filex-e2e.json", keyOne)
	w.write("s/a.bin", sealedtest.File("old", 40))
	w.write("s/b.bin", sealedtest.File("old b", 40))
	w.write("s/a.bin", sealedtest.File("now", 40))
	id := w.remove("s/b.bin")
	w.rekey("s", "a.bin")
	n := w.node("s/a.bin")
	vs, err := w.vers.List(context.Background(), n.ID)
	require.NoError(t, err)

	ask := func(h http.HandlerFunc, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h(rec, r.WithContext(auth.WithUser(r.Context(), w.admin)))
		out := map[string]any{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
		return rec.Code, out
	}
	trashH := handlers.NewTrash(w.trash, w.store)
	for name, got := range map[string]func() (int, map[string]any){
		"version": func() (int, map[string]any) {
			return ask(handlers.NewVersions(w.store, w.vers).Restore, fmt.Sprintf(`{"node_id":%d,"version_id":%d}`, n.ID, vs[len(vs)-1].ID))
		},
		"trash": func() (int, map[string]any) { return ask(trashH.Restore, fmt.Sprintf(`{"node_id":%d}`, id)) },
	} {
		code, out := got()
		assert.Equal(t, http.StatusConflict, code, "%s: %v", name, out)
		assert.Equal(t, "before_key_change", out["error"], name)
		assert.Equal(t, "E2E_KEY_REPLACED", out["code"], name)
		assert.Contains(t, out["message"], "before the key of the encrypted folder was replaced", name)
	}
	code, out := ask(trashH.Restore, fmt.Sprintf(`{"node_ids":[%d]}`, id))
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "key_replaced", out["reason_code"])
	assert.Contains(t, out["summary"], "before the key of its encrypted folder was replaced")
}

// A deleted encrypted folder is a row for the folder and one for each thing in
// it, its key file too, like any other folder (docs/TRASH-VERSIONING.md):
// restoring the folder brings all of it back.
func TestTrash_AnEncryptedFolderIsListedLikeAnyOther(t *testing.T) {
	w := newWorld(t)
	w.write("s/.filex-e2e.json", keyOne)
	w.write("s/a.bin", sealedtest.File("a", 40))
	w.write("p/plain.txt", "x")
	id := w.remove("s")
	w.remove("p")
	rows, _, err := w.trash.List(context.Background(), &w.st.ID, 50, 0)
	require.NoError(t, err)
	var paths []string
	for _, r := range rows {
		paths = append(paths, strings.Trim(r.Path, "/"))
	}
	assert.ElementsMatch(t, []string{"s", "s/.filex-e2e.json", "s/a.bin", "p", "p/plain.txt"}, paths)
	require.NoError(t, w.trash.Restore(context.Background(), id))
	assert.Equal(t, keyOne, w.body("s/.filex-e2e.json"))
}
