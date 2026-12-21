package sftpsrv_test

// GitHub #197, task #541, the SFTP side: a save that writes the new copy under
// a temporary name and renames it over the document (rclone over SFTP, a
// Linux editor on an sshfs mount, every write-temp-then-rename tool).
//
// Measured before the fix: the rename overwrote the document's bytes and then
// dropped its row, so the document came back as a new file with no versions,
// and what it held before was gone - not a version, not in the trash.

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

func (hz *harness) versioned(t *testing.T) func(int64) (storage.Driver, error) {
	t.Helper()
	resolver := func(id int64) (storage.Driver, error) {
		st, err := hz.store.GetStorage(context.Background(), id)
		if err != nil {
			return nil, err
		}
		var cfg map[string]any
		if err := json.Unmarshal(st.ConfigJSON, &cfg); err != nil {
			return nil, err
		}
		drv := &local.Driver{}
		if err := drv.Init(context.Background(), cfg); err != nil {
			return nil, err
		}
		return drv, nil
	}
	vs := versioning.New(hz.store, resolver)
	writehook.ConfigureOverwriteGuard(vs.GuardOverwrite)
	writehook.ConfigureKeepAsVersion(vs.KeepAsVersion)
	t.Cleanup(func() {
		writehook.ConfigureOverwriteGuard(nil)
		writehook.ConfigureKeepAsVersion(nil)
	})
	return resolver
}

func (hz *harness) nodeAt(t *testing.T, st *model.Storage, rel string) *model.Node {
	t.Helper()
	n, _ := hz.store.GetNodeByPath(context.Background(), st.ID, pathkey.Hash(st.ID, "/"+rel))
	return n
}

func TestSaveByRenameOverTheDocumentKeepsIt(t *testing.T) {
	hz := newHarness(t)
	hz.user(t, "alice@example.com")
	st := hz.storage(t, "main")
	resolver := hz.versioned(t)
	cl := hz.mustDial(t, "alice@example.com", testPassword)

	put := func(p, body string) {
		t.Helper()
		f, err := cl.Create(p)
		if err != nil {
			t.Fatalf("create %s: %v", p, err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", p, err)
		}
	}
	put("/main/notlar.txt", "dün")
	doc := hz.nodeAt(t, st, "notlar.txt")
	if doc == nil {
		t.Fatal("the document has no row")
	}

	put("/main/notlar.txt.rclone-tmp", "bugün")
	if err := cl.PosixRename("/main/notlar.txt.rclone-tmp", "/main/notlar.txt"); err != nil {
		t.Fatalf("posix-rename: %v", err)
	}

	now := hz.nodeAt(t, st, "notlar.txt")
	if now == nil {
		t.Fatal("the document has no row after the save")
	}
	if now.ID != doc.ID {
		t.Errorf("the save gave the document a new row (%d, was %d): its versions, shares, comments, tags and star stayed on the old one", now.ID, doc.ID)
	}
	if hz.nodeAt(t, st, "notlar.txt.rclone-tmp") != nil {
		t.Error("the temporary name still has a row")
	}
	vs, err := hz.store.ListNodeVersions(context.Background(), doc.ID)
	if err != nil {
		t.Fatalf("versions: %v", err)
	}
	if len(vs) != 1 {
		t.Fatalf("the document has %d versions, want 1: what it held before the save is gone", len(vs))
	}
	drv, err := resolver(st.ID)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := drv.Read(context.Background(), vs[0].StorageKey)
	if err != nil {
		t.Fatalf("read the version: %v", err)
	}
	old, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(old) != "dün" {
		t.Errorf("the version holds %q, want the document's previous content", old)
	}
}
