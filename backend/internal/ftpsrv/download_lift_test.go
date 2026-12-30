package ftpsrv_test

// RNFR/RNTO puts the source's bytes at another path. Where a role's part
// refuses files.download on the source, a rename to a path where the same
// caller could download them is refused (protoperm.TreeDownloadLifted); one
// that stays where download is refused goes through.

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
)

func TestFTP_RenameKeepsADownloadRule(t *testing.T) {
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

	conn := hz.mustLogin(t, "p@example.com", testPassword)
	t.Cleanup(func() { _ = conn.Quit() })
	root := hz.rootOf(t, st)

	if err := conn.Rename("/main/Locked/secret.txt", "/main/out.txt"); err == nil {
		t.Fatal("a rename out of Locked went through")
	}
	if err := conn.Rename("/main/Locked/inner", "/main/inner"); err == nil {
		t.Fatal("a folder renamed out of Locked went through")
	}
	if _, err := os.Stat(filepath.Join(root, "Locked", "secret.txt")); err != nil {
		t.Fatal("the file left Locked")
	}
	if _, err := os.Stat(filepath.Join(root, "out.txt")); !os.IsNotExist(err) {
		t.Fatal("the file landed outside Locked")
	}

	if err := conn.Rename("/main/Locked/secret.txt", "/main/Locked/secret-v2.txt"); err != nil {
		t.Fatalf("a rename inside Locked: %v", err)
	}
}

// A renamed folder is asked at every file's own place under its new name
// (protoperm.TreeLandingRefused).
func TestFTP_AFolderIsAskedWhereItsFilesLand(t *testing.T) {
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
	conn := hz.mustLogin(t, "p@example.com", testPassword)
	t.Cleanup(func() { _ = conn.Quit() })

	if err := conn.Rename("/main/box", "/main/crate"); err == nil {
		t.Fatal("a folder put a file where the role refuses one")
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "box", "Closed", "in.txt")); err != nil {
		t.Fatal("the folder left its place")
	}
	if err := conn.Rename("/main/box", "/main/chest"); err != nil {
		t.Fatalf("a name the role leaves alone: %v", err)
	}
}

// A folder is not renamed away with what may not leave its place, and RMD
// takes an empty one only.
func TestFTP_AFolderLeavesWithNothingThatMayNot(t *testing.T) {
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
	conn := hz.mustLogin(t, "p@example.com", testPassword)
	t.Cleanup(func() { _ = conn.Quit() })

	removed, renamed := conn.RemoveDir("/main/box"), conn.Rename("/main/box", "/main/crate")
	if renamed == nil || removed == nil {
		t.Errorf("rename: %v, rmdir: %v", renamed, removed)
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "box", "Closed", "in.txt")); err != nil {
		t.Fatal("the folder left its place")
	}
}
