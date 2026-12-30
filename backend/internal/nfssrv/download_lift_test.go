package nfssrv_test

// An NFS RENAME puts the source's bytes at another path. Where a role's part
// refuses files.download on the source, a rename to a path where the same
// caller could download them is refused with NFS3ERR_ACCES
// (protoperm.TreeDownloadLifted); one that stays where download is refused
// goes through.

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	nfsclient "github.com/willscott/go-nfs-client/nfs"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

func TestNFS_RenameKeepsADownloadRule(t *testing.T) {
	hz := newHarness(t)
	u := hz.user(t, "p@example.com")
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "Locked/secret.txt", []byte("kept"))
	hz.writeFile(t, st, "Locked/inner/deep.txt", []byte("kept too"))

	ctx := context.Background()
	rule, err := hz.store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Locked stays", Enabled: true,
		Permissions: perm.Standard.Strings(),
		Effects:     map[string]string{string(perm.FilesDownload): model.PermDeny},
		Conditions:  model.PermRuleConditions{StorageIDs: []int64{st.ID}, Paths: []string{"Locked"}},
	})
	if err != nil {
		t.Fatalf("role: %v", err)
	}
	if err := hz.store.SetUserCustomRole(ctx, u.ID, rule.ID); err != nil {
		t.Fatalf("give the role: %v", err)
	}
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)

	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))
	root := hz.rootOf(t, st)

	if err := target.Rename("/Locked/secret.txt", "/out.txt"); nfsStatus(err) != nfsclient.NFS3ErrAcces {
		t.Fatalf("a rename out of Locked: %v, want NFS3ERR_ACCES", err)
	}
	if err := target.Rename("/Locked/inner", "/inner"); nfsStatus(err) != nfsclient.NFS3ErrAcces {
		t.Fatalf("a folder renamed out of Locked: %v, want NFS3ERR_ACCES", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Locked", "secret.txt")); err != nil {
		t.Fatal("the file left Locked")
	}
	if _, err := os.Stat(filepath.Join(root, "out.txt")); !os.IsNotExist(err) {
		t.Fatal("the file landed outside Locked")
	}

	if err := target.Rename("/Locked/secret.txt", "/Locked/secret-v2.txt"); err != nil {
		t.Fatalf("a rename inside Locked: %v", err)
	}
}

// A renamed folder is asked at every file's own place under its new name
// (protoperm.TreeLandingRefused).
func TestNFS_AFolderIsAskedWhereItsFilesLand(t *testing.T) {
	hz := newHarness(t)
	u := hz.user(t, "p@example.com")
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "box/a.txt", []byte("a"))
	hz.writeFile(t, st, "box/Closed/in.txt", []byte("in"))
	ctx := context.Background()
	rule, err := hz.store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Shut there", Enabled: true,
		Permissions: perm.Standard.Strings(),
		Effects:     map[string]string{string(perm.FilesRename): model.PermDeny, string(perm.FilesMove): model.PermDeny},
		Conditions:  model.PermRuleConditions{StorageIDs: []int64{st.ID}, Paths: []string{"crate/Closed"}},
	})
	if err != nil {
		t.Fatalf("role: %v", err)
	}
	if err := hz.store.SetUserCustomRole(ctx, u.ID, rule.ID); err != nil {
		t.Fatalf("give the role: %v", err)
	}
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))

	if err := target.Rename("/box", "/crate"); err == nil {
		t.Fatal("a folder put a file where the role refuses one")
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "box", "Closed", "in.txt")); err != nil {
		t.Fatal("the folder left its place")
	}
	if err := target.Rename("/box", "/chest"); err != nil {
		t.Fatalf("a name the role leaves alone: %v", err)
	}
}

// A folder is not renamed away with what may not leave its place, and RMDIR
// takes an empty one only.
func TestNFS_AFolderLeavesWithNothingThatMayNot(t *testing.T) {
	hz := newHarness(t)
	u := hz.user(t, "p@example.com")
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "box/Closed/in.txt", []byte("in"))
	ctx := context.Background()
	rule, err := hz.store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Kept there", Enabled: true,
		Permissions: perm.Standard.Strings(),
		Effects:     map[string]string{string(perm.FilesRename): model.PermDeny, string(perm.FilesMove): model.PermDeny, string(perm.FilesDelete): model.PermDeny},
		Conditions:  model.PermRuleConditions{StorageIDs: []int64{st.ID}, Paths: []string{"box/Closed"}},
	})
	if err != nil {
		t.Fatalf("role: %v", err)
	}
	if err := hz.store.SetUserCustomRole(ctx, u.ID, rule.ID); err != nil {
		t.Fatalf("give the role: %v", err)
	}
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))

	removed, renamed := target.RmDir("/box"), target.Rename("/box", "/crate")
	if renamed == nil || removed == nil {
		t.Errorf("rename: %v, rmdir: %v", renamed, removed)
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "box", "Closed", "in.txt")); err != nil {
		t.Fatal("the folder left its place")
	}
}
