package nfssrv_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Overwriting a file keeps a version only where the storage says so
// (`protocol_versions`, GitHub #213): off is how it always was.
func TestAnOverwriteKeepsAVersionWhereTheStorageSaysSo(t *testing.T) {
	var cfg nfssrv.Config
	hz := newHarnessCfg(t, func(c *nfssrv.Config) { cfg = *c })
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

// In an encrypted folder the refusal comes first: a write that is turned away
// leaves no version. Over NFS that is every write into an encrypted file
// (inpart.go), one ciphertext over another included.
func TestARefusedWriteLeavesNoVersion(t *testing.T) {
	var cfg nfssrv.Config
	hz := newHarnessCfg(t, func(c *nfssrv.Config) { cfg = *c })
	writehook.ConfigureOverwriteGuard(versioning.New(hz.store, cfg.Resolver).GuardOverwrite)
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })
	u := hz.user(t, "nfs@example.com")
	st := versionedStorage(t, hz, "on")
	hz.writeFile(t, st, "kasa/.filex-e2e.json", []byte(`{"v":2}`))
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "on"}))
	put := func(body string) error {
		nfssrv.ForgetSaves(hz.srv) // each write here is a save of its own
		return write(target, "/kasa/rapor.docx", body)
	}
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
	for what, body := range map[string]string{"a readable file": sealedtest.Text, "another encrypted one": otherSealed} {
		if err := put(body); err == nil {
			t.Errorf("%s was written into an encrypted one", what)
		}
	}
	if vs := versions(); len(vs) != 0 {
		t.Errorf("refused writes left %d versions", len(vs))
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
	u := hz.user(t, "nfs@example.com")
	export := map[string]string{}
	for _, name := range []string{"off", "on"} {
		versionedStorage(t, hz, name)
		export[name] = hz.export(t, u, protocolauth.IssueExportRequest{Storage: name})
	}
	return func(storage, body string) {
		t.Helper()
		nfssrv.ForgetSaves(hz.srv) // each write here is a save of its own
		target := hz.mustMount(t, export[storage])
		wr, err := target.OpenFile("/a.txt", 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := wr.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		if err := wr.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
