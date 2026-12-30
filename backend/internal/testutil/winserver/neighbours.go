package winserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/storage"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/ftp" // the drivers Start serves
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/sftp"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/webdav"
)

// Neighbours is a storage called "near" on such a server, for a test of one of
// filex's doors: somebody's own folder, a neighbour's, one a role lets nobody
// download from, and an encrypted one.
type Neighbours struct {
	Storage *model.Storage
	// Driver reaches the storage; a door's resolver answers it.
	Driver storage.Driver
	disk   string
}

var neighbours = map[string]string{
	"alice/own.txt":        "OWN",
	"bob/secret.txt":       "SECRET",
	"gizli/x.txt":          "HIDDEN",
	"kasa/.filex-e2e.json": `{"v":2}`,
	"kasa/eski.txt":        "BEFORE",
}

// NewNeighbours makes the storage, over SFTP.
func NewNeighbours(t *testing.T, store db.Store) *Neighbours {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the disk under the test server has to be one where a backslash is a name's")
	}
	n := &Neighbours{disk: t.TempDir()}
	for rel, body := range neighbours {
		p := filepath.Join(n.disk, "store", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	var err error
	if n.Driver, err = storage.Get("sftp"); err != nil {
		t.Fatal(err)
	}
	if err = n.Driver.Init(ctx, Start(t, "sftp", n.disk, "store")); err != nil {
		t.Fatal(err)
	}
	n.Storage, err = store.CreateStorage(ctx, &model.Storage{
		Name: "near", Driver: "sftp", MountPath: "/near", Enabled: true, RBACEnabled: true, ConfigJSON: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Door is what one person can do over a door, by the path in the storage. Move
// may be nil.
type Door struct {
	Read   func(rel string) (string, error)
	Write  func(rel, body string) error
	Remove func(rel string) error
	Move   func(src, dst string) error
}

// Holds signs u in with the folder alice alone, and then with the whole storage
// under a role that lets nobody download from gizli, and tries every way out.
func (n *Neighbours) Holds(t *testing.T, store db.Store, u *model.User, login func() Door) {
	t.Helper()
	ctx := context.Background()
	give := func(folder string) {
		t.Helper()
		if _, err := store.CreateFileGrant(ctx, &model.FileGrant{StorageID: n.Storage.ID, PathPrefix: folder, IsDir: true, UserID: u.ID, Level: model.GrantEditor}); err != nil {
			t.Fatal(err)
		}
	}
	give("alice")
	d := login()
	if got, err := d.Read("alice/own.txt"); err != nil || got != "OWN" {
		t.Fatalf("their own file: %q, %v", got, err)
	}
	closed := func(rel, body string) {
		t.Helper()
		if got, err := d.Read(rel); err == nil && got == body {
			t.Errorf("%s was read", rel)
		}
	}
	for _, rel := range []string{`alice/..\bob\secret.txt`, `alice/x\..\..\bob\secret.txt`, `alice\..\bob\secret.txt`} {
		closed(rel, "SECRET")
		_ = d.Write(rel, "EVE")
		if d.Move != nil {
			_ = d.Move(rel, "alice/taken.txt")
			_ = d.Move("alice/own.txt", rel)
		}
		_ = d.Remove(rel)
	}
	_ = d.Write(`alice/..\bob\new.txt`, "EVE")
	n.Untouched(t)

	rule, err := store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Nothing out of there", Enabled: true, Permissions: perm.Standard.Strings(),
		Effects:    map[string]string{string(perm.FilesDownload): model.PermDeny},
		Conditions: model.PermRuleConditions{StorageIDs: []int64{n.Storage.ID}, Paths: []string{"gizli"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetUserCustomRole(ctx, u.ID, rule.ID); err != nil {
		t.Fatal(err)
	}
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)
	give("")
	d = login()
	if got, err := d.Read("bob/secret.txt"); err != nil || got != "SECRET" {
		t.Fatalf("a file of the whole storage: %q, %v", got, err)
	}
	for _, rel := range []string{"gizli/x.txt", `gizli\x.txt`} {
		closed(rel, "HIDDEN")
	}
	for _, rel := range []string{"kasa/eski.txt", `kasa\eski.txt`} {
		_ = d.Write(rel, "READABLE")
	}
	n.Untouched(t)
}

// Untouched: every file is as it was made, and there is no other.
func (n *Neighbours) Untouched(t *testing.T) {
	t.Helper()
	left := map[string]bool{}
	root := filepath.Join(n.disk, "store")
	err := filepath.WalkDir(root, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		left[rel] = true
		b, err := os.ReadFile(p)
		if want, there := neighbours[rel]; !there {
			t.Errorf("%s came to be", rel)
		} else if string(b) != want {
			t.Errorf("%s was changed to %q", rel, b)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for rel := range neighbours {
		if !left[rel] {
			t.Errorf("%s is gone", rel)
		}
	}
}
