// Package plainmarktest holds a file server to what it leaves in an encrypted
// folder: a readable file is not stored, and ciphertext is not marked.
package plainmarktest

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/plainmark"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Folder is the encrypted folder Door makes at the storage's root.
const Folder = "Gizli"

// Cipher is a file as the explorer encrypts it, as far as the server can tell.
var Cipher = sealedtest.File("cipher", 40)

// Encrypt makes the folder rel of the local storage at root an encrypted one,
// on the disk and in the catalogue.
func Encrypt(t testing.TB, store db.Store, storageID int64, root, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, rel, e2e.MarkerName), []byte(`{"v":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := Row(t, store, storageID, nil, rel, model.NodeTypeDirectory, 0)
	Row(t, store, storageID, &dir.ID, path.Join(rel, e2e.MarkerName), model.NodeTypeFile, 7)
}

// Row catalogues rel.
func Row(t testing.TB, store db.Store, storageID int64, parent *int64, rel string, typ model.NodeType, size int64) *model.Node {
	t.Helper()
	n, err := store.CreateNode(context.Background(), &model.Node{
		StorageID: storageID, ParentID: parent, Name: path.Base(rel), Path: "/" + rel, StorageKey: "/" + rel,
		PathHash: pathkey.Hash(storageID, "/"+rel), Type: typ, Size: size,
		SeenAt: time.Now(), SyncState: model.SyncStateSynced,
	})
	if err != nil {
		t.Fatalf("row %s: %v", rel, err)
	}
	return n
}

// Door makes an encrypted folder on the local storage at root, sends three files
// with put - the server's own client - and fails unless the readable one is
// refused there and the encrypted one is stored and looked at, unmarked.
func Door(t *testing.T, store db.Store, storageID int64, root string, put func(rel, content string) error) {
	t.Helper()
	Encrypt(t, store, storageID, root, Folder)
	drv := &local.Driver{}
	if err := drv.Init(context.Background(), map[string]any{"root": root}); err != nil {
		t.Fatal(err)
	}
	c := plainmark.New(store, func(int64) (storage.Driver, error) { return drv, nil }, 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx, 1) }()
	writehook.ObserveWrites("e2e.plain-mark", c.OnWritten)
	t.Cleanup(func() {
		writehook.ObserveWrites("e2e.plain-mark", nil)
		cancel()
		<-done
	})

	files := []struct {
		name, content string
		plain         bool
	}{
		{"sent-as-is.docx", "PK\x03\x04 a document anybody can read", true},
		{"encrypted.docx", Cipher, false},
		{"beside.txt", "in no encrypted folder", false},
	}
	for _, f := range files {
		rel := path.Join(Folder, f.name)
		if f.name == "beside.txt" {
			rel = f.name
		}
		if err := put(rel, f.content); (err != nil) != f.plain {
			t.Fatalf("writing %s: %v", rel, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, Folder, files[0].name)); err == nil && len(b) > 0 {
		t.Errorf("%s is there, readable", files[0].name)
	}
	if Wait(t, store, storageID, path.Join(Folder, files[1].name)).Plain {
		t.Errorf("%s is marked as not encrypted", files[1].name)
	}
	n, err := store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, "/beside.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := store.NodeE2EHeads(ctx, []int64{n.ID}); len(h) != 0 {
		t.Errorf("a file outside the encrypted folder was judged: %v", h)
	}
}

// Wait returns what is kept for rel's content of now, once it was looked at.
func Wait(t testing.TB, store db.Store, storageID int64, rel string) db.E2EHead {
	t.Helper()
	ctx := context.Background()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		n, err := store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, "/"+rel))
		if err != nil || n == nil {
			continue
		}
		heads, err := store.NodeE2EHeads(ctx, []int64{n.ID})
		if err != nil {
			t.Fatal(err)
		}
		if h, ok := heads[n.ID]; ok && h.Fingerprint == n.ContentFingerprint() {
			return h
		}
	}
	t.Fatalf("%s was never looked at", rel)
	return db.E2EHead{}
}
