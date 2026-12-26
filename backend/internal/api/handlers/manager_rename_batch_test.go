package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

// The bulk rename's three verbs, through the real router: what the preview
// says is what the job does, and every door a single rename answers at is
// asked of every item (vfRename).

type renameAnswer struct {
	Items []struct {
		Path, Name  string
		NewName     string `json:"new_name"`
		Changed     bool
		Problem     string
		ProblemText string `json:"problem_text"`
	}
	Changed, Problems int
	Plan              string
}

func rbItems(paths ...string) []map[string]string {
	out := []map[string]string{}
	for _, p := range paths {
		out = append(out, map[string]string{"path": p})
	}
	return out
}

func rbPost(t *testing.T, c *http.Client, base, action string, payload any) (int, string) {
	t.Helper()
	b, err := json.Marshal(payload)
	require.NoError(t, err)
	resp, err := c.Post(base+"/api/files/manager?action="+action, "application/json", bytes.NewReader(b))
	require.NoError(t, err)
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.String()
}

func rbPreview(t *testing.T, c *http.Client, base string, payload map[string]any) renameAnswer {
	t.Helper()
	status, body := rbPost(t, c, base, "rename-preview", payload)
	require.Equal(t, http.StatusOK, status, body)
	var a renameAnswer
	require.NoError(t, json.Unmarshal([]byte(body), &a), body)
	return a
}

func (a renameAnswer) problems() map[string]string {
	out := map[string]string{}
	for _, it := range a.Items {
		if it.Problem != "" {
			out[it.Name] = it.Problem
		}
	}
	return out
}

func rbOp(t *testing.T, status int, body string) int64 {
	t.Helper()
	require.Equal(t, http.StatusAccepted, status, body)
	var got struct {
		Op *ops.Op `json:"op"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &got), body)
	require.NotNil(t, got.Op, body)
	assert.Equal(t, ops.OpRenameBatch, got.Op.Kind)
	return got.Op.ID
}

func rbDrain(t *testing.T, svc *ops.Service, id int64) *ops.Op {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.Run(ctx)
	defer svc.Stop()
	start := time.Now()
	for {
		op, err := svc.Get(ctx, id)
		require.NoError(t, err)
		switch op.Status {
		case ops.StatusOK, ops.StatusFailed, ops.StatusPartial, ops.StatusCancelled:
			return op
		}
		require.True(t, time.Now().Before(start.Add(opswait.Budget)), "op %d: %s %s", id, op.Status, opswait.Waited(start))
		time.Sleep(10 * time.Millisecond)
	}
}

func rbRead(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(parts...))
	require.NoError(t, err)
	return string(b)
}

func TestRenameBatch_AHundredFiles_PreviewThenRenameThenUndo(t *testing.T) {
	f := newMTFix(t, true)
	var paths []string
	for i := 1; i <= 100; i++ {
		rel := fmt.Sprintf("Foto/IMG_%03d.jpg", i)
		f.seedFile(t, f.StA, f.RootA, rel, rel)
		paths = append(paths, "alpha://"+rel)
	}
	req := map[string]any{"items": rbItems(paths...), "rule": map[string]any{"mode": "number", "name": "Tatil", "start": 1}}
	a := rbPreview(t, f.A, f.URL, req)
	require.Equal(t, 100, a.Changed)
	require.Zero(t, a.Problems)
	assert.Equal(t, "Tatil 001.jpg", a.Items[0].NewName)
	assert.Equal(t, "Tatil 100.jpg", a.Items[99].NewName)
	assert.FileExists(t, filepath.Join(f.RootA, "Foto", "IMG_001.jpg"), "the preview renamed something")

	req["plan"] = a.Plan
	status, body := rbPost(t, f.A, f.URL, "rename-batch", req)
	id := rbOp(t, status, body)
	op := rbDrain(t, f.Ops, id)
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	assert.Equal(t, 100, op.Total, "one job for all of them")
	assert.Equal(t, "Foto/IMG_042.jpg", rbRead(t, f.RootA, "Foto", "Tatil 042.jpg"))
	list, err := f.Ops.List(context.Background(), "")
	require.NoError(t, err)
	assert.Len(t, list, 1)

	// Only the person who made it undoes it: not a member of another tenant,
	// not an administrator of the same one.
	for who, c := range map[string]*http.Client{"another tenant": f.B, "the tenant's administrator": f.AdminA, "the platform": f.Super} {
		status, body := rbPost(t, c, f.URL, "rename-undo", map[string]any{"op": id})
		assert.Equal(t, http.StatusNotFound, status, "%s: %s", who, body)
	}
	status, body = rbPost(t, f.A, f.URL, "rename-undo", map[string]any{"op": id})
	op = rbDrain(t, f.Ops, rbOp(t, status, body))
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	for i := 1; i <= 100; i++ {
		rel := fmt.Sprintf("IMG_%03d.jpg", i)
		assert.Equal(t, "Foto/"+rel, rbRead(t, f.RootA, "Foto", rel))
	}
	// Twice is once: the names it would put back are gone.
	status, body = rbPost(t, f.A, f.URL, "rename-undo", map[string]any{"op": id})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "rename_undo_blocked")
}

// 1, 2, 3 numbered from 2: every new name but the last is another item's.
func TestRenameBatch_NamesThatAreEachOthers(t *testing.T) {
	f := newMTFix(t, true)
	for _, n := range []string{"1", "2", "3"} {
		f.seedFile(t, f.StA, f.RootA, n+".txt", n)
	}
	req := map[string]any{"items": rbItems("alpha://1.txt", "alpha://2.txt", "alpha://3.txt"), "rule": map[string]any{"mode": "number", "start": 2, "digits": 1}}
	a := rbPreview(t, f.A, f.URL, req)
	require.Zero(t, a.Problems, "%+v", a)
	req["plan"] = a.Plan
	status, body := rbPost(t, f.A, f.URL, "rename-batch", req)
	op := rbDrain(t, f.Ops, rbOp(t, status, body))
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	for to, was := range map[string]string{"2": "1", "3": "2", "4": "3"} {
		assert.Equal(t, was, rbRead(t, f.RootA, to+".txt"))
	}
}

// An item that gives its name up frees that name, not one spelled in another
// case that somebody else's file has.
func TestRenameBatch_ANameInAnotherCaseIsAnotherFile(t *testing.T) {
	f := newMTFix(t, true)
	for _, n := range []string{"z.txt", "N 001.txt", "n 001.txt"} {
		f.seedFile(t, f.StA, f.RootA, n, n)
	}
	a := rbPreview(t, f.A, f.URL, map[string]any{
		"items": rbItems("alpha://z.txt", "alpha://N 001.txt"),
		"rule":  map[string]any{"mode": "number", "name": "n", "start": 1, "digits": 3},
	})
	assert.Equal(t, map[string]string{"z.txt": "taken"}, a.problems())
}

// What cannot be done is said per item, in the reader's language, and stops
// the whole rename.
func TestRenameBatch_ConflictsAreShownAndStopIt(t *testing.T) {
	f := newMTFix(t, true)
	for _, n := range []string{"rapor A.txt", "rapor B.txt", "A.txt", "x1.txt", "x2.txt", "ok.txt"} {
		f.seedFile(t, f.StA, f.RootA, n, n)
	}
	req := map[string]any{
		"items": rbItems("alpha://rapor A.txt", "alpha://rapor B.txt", "alpha://ok.txt", "alpha://gone.txt"),
		"rule":  map[string]any{"mode": "replace", "find": "rapor ", "replace": ""},
	}
	a := rbPreview(t, f.A, f.URL, req)
	assert.Equal(t, map[string]string{"rapor A.txt": "taken", "gone.txt": "missing"}, a.problems())
	assert.Contains(t, a.Items[0].ProblemText, "A.txt")
	assert.Equal(t, "B.txt", a.Items[1].NewName)
	assert.False(t, a.Items[2].Changed)

	req["plan"] = a.Plan
	status, body := rbPost(t, f.A, f.URL, "rename-batch", req)
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "rename_conflicts")
	assert.FileExists(t, filepath.Join(f.RootA, "rapor B.txt"))

	dup := rbPreview(t, f.A, f.URL, map[string]any{
		"items": rbItems("alpha://x1.txt", "alpha://x2.txt"),
		"rule":  map[string]any{"mode": "replace", "find": "x1", "replace": "x2"},
	})
	// x2 does not change, so it still holds its name.
	assert.Equal(t, map[string]string{"x1.txt": "taken"}, dup.problems())

	f.seedFile(t, f.StA, f.RootA, "Dir/n-a.txt", "1")
	f.seedFile(t, f.StA, f.RootA, "Dir/na.txt", "2")
	f.seedFile(t, f.StA, f.RootA, "Dir/--na.txt", "3")
	dup = rbPreview(t, f.A, f.URL, map[string]any{
		"items": rbItems("alpha://Dir/n-a.txt", "alpha://Dir/--na.txt"),
		"rule":  map[string]any{"mode": "replace", "find": "-"},
	})
	assert.Equal(t, map[string]string{"n-a.txt": "duplicate", "--na.txt": "duplicate"}, dup.problems())
}

// The rename is of the preview the person saw, or it is not made.
func TestRenameBatch_AStalePlanIsRefused(t *testing.T) {
	f := newMTFix(t, true)
	f.seedFile(t, f.StA, f.RootA, "a.txt", "a")
	req := map[string]any{"items": rbItems("alpha://a.txt"), "rule": map[string]any{"mode": "number", "name": "N"}}
	for _, plan := range []string{"", strings.Repeat("0", 32)} {
		req["plan"] = plan
		status, body := rbPost(t, f.A, f.URL, "rename-batch", req)
		assert.Equal(t, http.StatusConflict, status, body)
		assert.Contains(t, body, "rename_plan_changed")
	}
	assert.FileExists(t, filepath.Join(f.RootA, "a.txt"))
}

// A tenant's member reaches another tenant's storage by none of the verbs, and
// the preview tells nothing of it.
func TestRenameBatch_AnotherTenantsStorageIsUnknown(t *testing.T) {
	f := newMTFix(t, true)
	f.seedFile(t, f.StB, f.RootB, "gizli.txt", "b")
	f.seedFile(t, f.StA, f.RootA, "a.txt", "a")
	req := map[string]any{"items": rbItems("bravo://gizli.txt"), "rule": map[string]any{"mode": "number", "name": "N"}}
	for _, action := range []string{"rename-preview", "rename-batch"} {
		status, body := rbPost(t, f.A, f.URL, action, req)
		assert.Equal(t, http.StatusNotFound, status, "%s: %s", action, body)
	}
	// Nor beside an item of their own.
	req["items"] = rbItems("alpha://a.txt", "bravo://gizli.txt")
	status, body := rbPost(t, f.A, f.URL, "rename-preview", req)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "rename_storages")
	assert.FileExists(t, filepath.Join(f.RootB, "gizli.txt"))
}

// The permission is asked of every item, and an item the caller may not
// rename tells nothing about itself: its date would be in the new name.
func TestRenameBatch_PermissionPerItem(t *testing.T) {
	pf := newPermFix(t)
	for _, n := range []string{"Open/a.txt", "Shut/b.txt"} {
		pf.seedFile(t, pf.StA, pf.RootA, n, n)
	}
	pf.memberRole(t, &model.PermissionRule{Name: "Shut stays",
		Conditions: model.PermRuleConditions{StorageIDs: []int64{pf.StA.ID}, Paths: []string{"Shut"}},
		Effects:    map[string]string{"files.rename": model.PermDeny}})
	req := map[string]any{"items": rbItems("alpha://Open/a.txt", "alpha://Shut/b.txt", "alpha://Shut/not-there.txt"),
		"rule": map[string]any{"mode": "date", "date": "today", "position": "before", "format": "iso"}}
	status, body := fxMutate(t, pf.URL, pf.memberTok, "rename-preview", req)
	require.Equal(t, http.StatusOK, status, body)
	var a renameAnswer
	require.NoError(t, json.Unmarshal([]byte(body), &a))
	assert.Equal(t, map[string]string{"b.txt": "permission_denied", "not-there.txt": "permission_denied"}, a.problems(), body)
	assert.NotEmpty(t, a.Items[1].ProblemText)
	assert.Equal(t, "b.txt", a.Items[1].NewName)

	req["plan"] = a.Plan
	status, body = fxMutate(t, pf.URL, pf.memberTok, "rename-batch", req)
	assert.Equal(t, http.StatusConflict, status, body)

	// The right was there when it was renamed and is not when it is undone.
	req["items"] = rbItems("alpha://Open/a.txt")
	status, body = fxMutate(t, pf.URL, pf.memberTok, "rename-preview", req)
	require.Equal(t, http.StatusOK, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &a))
	req["plan"] = a.Plan
	status, body = fxMutate(t, pf.URL, pf.memberTok, "rename-batch", req)
	id := rbOp(t, status, body)
	require.Equal(t, ops.StatusOK, rbDrain(t, pf.Ops, id).Status)
	pf.override(t, map[string]string{"files.rename": model.PermDeny})
	status, body = fxMutate(t, pf.URL, pf.memberTok, "rename-undo", map[string]any{"op": id})
	assert.Equal(t, http.StatusConflict, status, body)

	// A read-only token looks and does not touch.
	reader := issueToken(t, pf.Store, pf.UserA, "read", nil)
	for _, action := range []string{"rename-batch", "rename-undo"} {
		status, body = fxMutate(t, pf.URL, reader, action, req)
		assert.Equal(t, http.StatusForbidden, status, "%s: %s", action, body)
	}
}

// The names filex keeps, a name no door takes, and a name that would make the
// file an encrypted one.
func TestRenameBatch_NamesNoRenameGives(t *testing.T) {
	f := newMTFix(t, true)
	f.seedFile(t, f.StA, f.RootA, "a.txt", "a")
	f.seedFile(t, f.StA, f.RootA, "kasa/.filex-e2e.json", "{}")
	f.seedFile(t, f.StA, f.RootA, "kasa/c2lmcmU.txt", "x")
	for to, want := range map[string]string{
		"b/c.txt": "name_not_allowed", "a.txt.fxe": "encrypts", ".filex-trash": "reserved_name", "..": "name_not_allowed",
	} {
		a := rbPreview(t, f.A, f.URL, map[string]any{"items": rbItems("alpha://a.txt"),
			"rule": map[string]any{"mode": "replace", "find": "a.txt", "replace": to, "extension": true}})
		assert.Equal(t, map[string]string{"a.txt": want}, a.problems(), to)
		assert.NotEmpty(t, a.Items[0].ProblemText, to)
	}
	a := rbPreview(t, f.A, f.URL, map[string]any{"items": rbItems("alpha://kasa/c2lmcmU.txt"), "rule": map[string]any{"mode": "number", "name": "N"}})
	assert.Equal(t, map[string]string{"c2lmcmU.txt": "encrypted"}, a.problems())
}

// No name left is said as that, for each of them, not as two items with one
// name.
func TestRenameBatch_NoNameLeft(t *testing.T) {
	f := newMTFix(t, true)
	for _, n := range []string{"foto.jpg", "foto.png"} {
		f.seedFile(t, f.StA, f.RootA, "Dir/"+n, n)
	}
	a := rbPreview(t, f.A, f.URL, map[string]any{"items": rbItems("alpha://Dir/foto.jpg", "alpha://Dir/foto.png"),
		"rule": map[string]any{"mode": "replace", "find": "foto"}})
	assert.Equal(t, map[string]string{"foto.jpg": "blank", "foto.png": "blank"}, a.problems())
	assert.NotEmpty(t, a.Items[0].ProblemText)
}

// A name built longer than any storage holds is refused, and only its
// beginning is sent back.
func TestRenameBatch_ANameThatGrewTooLong(t *testing.T) {
	f := newMTFix(t, true)
	name := strings.Repeat("a", 100) + ".txt"
	f.seedFile(t, f.StA, f.RootA, name, "a")
	a := rbPreview(t, f.A, f.URL, map[string]any{"items": rbItems("alpha://" + name),
		"rule": map[string]any{"mode": "replace", "find": "a", "replace": strings.Repeat("b", 255)}})
	assert.Equal(t, map[string]string{name: "name_too_long"}, a.problems())
	assert.Less(t, len(a.Items[0].NewName), 300)
}

// Undo is of the items that were renamed: another file put at one of the names
// since keeps it.
func TestRenameBatch_UndoLeavesAnotherFileAlone(t *testing.T) {
	f := newMTFix(t, true)
	for _, n := range []string{"a.txt", "b.txt"} {
		f.seedFile(t, f.StA, f.RootA, n, n)
	}
	req := map[string]any{"items": rbItems("alpha://a.txt", "alpha://b.txt"), "rule": map[string]any{"mode": "number", "name": "N", "start": 1}}
	req["plan"] = rbPreview(t, f.A, f.URL, req).Plan
	status, body := rbPost(t, f.A, f.URL, "rename-batch", req)
	id := rbOp(t, status, body)
	op := rbDrain(t, f.Ops, id)
	require.Equal(t, ops.StatusOK, op.Status, op.Error)

	ctx := context.Background()
	was, err := f.Store.GetNodeByPath(ctx, f.StA.ID, pathkey.Hash(f.StA.ID, "/N 001.txt"))
	require.NoError(t, err)
	require.NoError(t, f.Store.SoftDeleteNode(ctx, was.ID))
	f.seedFile(t, f.StA, f.RootA, "N 001.txt", "another")

	status, body = rbPost(t, f.A, f.URL, "rename-undo", map[string]any{"op": id})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, `"replaced"`)
	assert.Equal(t, "another", rbRead(t, f.RootA, "N 001.txt"))
	assert.Equal(t, "b.txt", rbRead(t, f.RootA, "N 002.txt"), "nothing of it was undone")
}

func TestRenameBatch_AFolderAndSomethingInIt(t *testing.T) {
	f := newMTFix(t, true)
	f.seedFile(t, f.StA, f.RootA, "Dir/a.txt", "a")
	a := rbPreview(t, f.A, f.URL, map[string]any{"items": rbItems("alpha://Dir", "alpha://Dir/a.txt"), "rule": map[string]any{"mode": "number", "name": "N", "start": 1}})
	assert.Equal(t, map[string]string{"a.txt": "nested"}, a.problems())
	assert.Equal(t, "N 001", a.Items[0].NewName, "a folder has no extension to keep")
}

func TestRenameBatch_RefusesARuleItCannotRead(t *testing.T) {
	f := newMTFix(t, true)
	f.seedFile(t, f.StA, f.RootA, "a.txt", "a")
	for _, rule := range []map[string]any{{}, {"mode": "replace"}, {"mode": "number", "digits": 99},
		{"mode": "replace", "find": "a", "replace": strings.Repeat("ö", 256)}, {"mode": "number", "name": strings.Repeat("n", 256)}} {
		status, body := rbPost(t, f.A, f.URL, "rename-preview", map[string]any{"items": rbItems("alpha://a.txt"), "rule": rule})
		assert.Equal(t, http.StatusBadRequest, status, body)
		assert.Contains(t, body, "rename_rule")
	}
	status, body := rbPost(t, f.A, f.URL, "rename-preview", map[string]any{
		"items": rbItems("alpha://a.txt"), "rule": map[string]any{"mode": "number"}, "tz": strings.Repeat("z", 4_097_000)})
	assert.Equal(t, http.StatusRequestEntityTooLarge, status, "a body no list of names needs")
	many := make([]string, ops.MaxRenameBatch+1)
	for i := range many {
		many[i] = fmt.Sprintf("alpha://%d", i)
	}
	status, body = rbPost(t, f.A, f.URL, "rename-preview", map[string]any{"items": rbItems(many...), "rule": map[string]any{"mode": "number"}})
	assert.Equal(t, http.StatusRequestEntityTooLarge, status, body)
}
