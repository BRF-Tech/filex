package sftpsrv_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/sftpsrv"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Overwriting a file keeps a version only where the storage says so
// (`protocol_versions`, GitHub #213): off is how it always was.
func TestAnOverwriteKeepsAVersionWhereTheStorageSaysSo(t *testing.T) {
	var cfg sftpsrv.Config
	hz := newHarnessCfg(t, func(c *sftpsrv.Config) { cfg = *c })
	writehook.ConfigureOverwriteGuard(versioning.New(hz.store, cfg.Resolver).GuardOverwrite)
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })
	write := protocolWriter(t, hz)

	for _, name := range []string{"off", "on"} {
		st, err := hz.store.GetStorageByName(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		write(name, "one")
		write(name, "two")
		n, err := hz.store.GetNodeByPath(context.Background(), st.ID, pathkey.Hash(st.ID, "/a.txt"))
		if err != nil {
			t.Fatal(err)
		}
		vs, err := hz.store.ListNodeVersions(context.Background(), n.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]int{"off": 0, "on": 1}[name]
		if len(vs) != want {
			t.Fatalf("%s: %d versions, want %d", name, len(vs), want)
		}
		if want == 1 {
			if vs[0].Size != 3 {
				t.Errorf("the version holds %d bytes, want the 3 of the content that was replaced", vs[0].Size)
			}
		}
	}
}

// In an encrypted folder the refusal comes first: a readable file that is
// turned away leaves no version, one ciphertext over another does.
func TestAnEncryptedFolderKeepsVersionsOfWhatWasReallyReplaced(t *testing.T) {
	var cfg sftpsrv.Config
	hz := newHarnessCfg(t, func(c *sftpsrv.Config) { cfg = *c })
	writehook.ConfigureOverwriteGuard(versioning.New(hz.store, cfg.Resolver).GuardOverwrite)
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })
	hz.user(t, "sftp@example.com")
	st := versionedStorage(t, hz, "on")
	hz.writeFile(t, st, "kasa/.filex-e2e.json", []byte(`{"v":2}`))
	cl := hz.mustDial(t, "sftp@example.com", testPassword)
	put := func(body string) error { return putFile(cl, "/on/kasa/rapor.docx", body) }
	versions := func() []*model.NodeVersion {
		t.Helper()
		n, err := hz.store.GetNodeByPath(context.Background(), st.ID, pathkey.Hash(st.ID, "/kasa/rapor.docx"))
		if err != nil {
			t.Fatal(err)
		}
		vs, err := hz.store.ListNodeVersions(context.Background(), n.ID)
		if err != nil {
			t.Fatal(err)
		}
		return vs
	}
	if err := put(sealedBytes); err != nil {
		t.Fatal(err)
	}
	if err := put(sealedtest.Text); err == nil {
		t.Error("a readable file was written over a sealed one")
	}
	if vs := versions(); len(vs) != 0 {
		t.Errorf("a refused write left %d versions", len(vs))
	}
	if err := put(otherSealed); err != nil {
		t.Fatal(err)
	}
	if vs := versions(); len(vs) != 1 || vs[0].Size != int64(len(sealedBytes)) {
		t.Errorf("versions after one encrypted file replaced another: %+v, want the first one's %d bytes", vs, len(sealedBytes))
	}
}

// versionedStorage makes a storage with the switch on or off.
func versionedStorage(t *testing.T, hz *harness, name string) *model.Storage {
	t.Helper()
	st := hz.storage(t, name)
	if name != "on" {
		return st
	}
	st.ConfigJSON = json.RawMessage(`{"path":` + strconv.Quote(filepath.ToSlash(hz.rootOf(t, st))) + `,"protocol_versions":true}`)
	if err := hz.store.UpdateStorage(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	return st
}

func protocolWriter(t *testing.T, hz *harness) func(storage, body string) {
	t.Helper()
	hz.user(t, "sftp@example.com")
	versionedStorage(t, hz, "off")
	versionedStorage(t, hz, "on")
	cl := hz.mustDial(t, "sftp@example.com", testPassword)
	return func(storage, body string) {
		t.Helper()
		w, err := cl.Create("/" + storage + "/a.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
