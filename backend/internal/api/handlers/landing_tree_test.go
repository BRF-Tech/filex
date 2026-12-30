package handlers_test

// A folder takes what is in it along (landing_rule.go): a delete, a move, a
// rename and a restore of a folder are asked at every path inside it, by the
// door and again by the job as its turn comes. And what somebody else puts
// there through a link - a file request, an app's page - is the link creator's
// own change.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// keepIn refuses the member p on paths.
func keepIn(t *testing.T, pf *permFix, p perm.Perm, paths ...string) {
	t.Helper()
	pf.memberRole(t, &model.PermissionRule{Name: "Keeps " + string(p),
		Conditions: model.PermRuleConditions{StorageIDs: []int64{pf.StA.ID}, Paths: paths},
		Effects:    map[string]string{string(p): model.PermDeny}})
}

// refusedAsk is a door's answer: it said no, and why.
func refusedAsk(t *testing.T, status int, body string) bool {
	t.Helper()
	return assert.Equal(t, http.StatusForbidden, status, body)
}

func mcpAsk(t *testing.T, pf *permFix, tok, tool string, args map[string]any) (int, string) {
	t.Helper()
	isErr, text, raw := parityTool(t, pf.URL, tok, tool, args)
	if isErr {
		return http.StatusForbidden, text
	}
	return http.StatusOK, text + string(raw)
}

func TestDelete_AsksEverythingInTheFolder(t *testing.T) {
	doors := map[string]func(t *testing.T, pf *permFix, rel string) (int, string){
		"manager": func(t *testing.T, pf *permFix, rel string) (int, string) {
			return deleteItem(t, pf, pf.memberTok, rel)
		},
		"queued": func(t *testing.T, pf *permFix, rel string) (int, string) {
			return fxPost(t, pf.URL+"/api/files/delete", pf.memberTok, map[string]any{"source": []string{"alpha://" + rel}})
		},
		"ops": func(t *testing.T, pf *permFix, rel string) (int, string) {
			return fxPost(t, pf.URL+"/api/files/ops", pf.memberTok, map[string]any{"kind": "delete", "storage_id": pf.StA.ID, "sources": []string{rel}})
		},
		"ai": func(t *testing.T, pf *permFix, rel string) (int, string) {
			return fxPost(t, pf.URL+"/api/ai/delete", pf.memberTok, map[string]any{"path": "alpha://" + rel})
		},
		"file_delete": func(t *testing.T, pf *permFix, rel string) (int, string) {
			return mcpAsk(t, pf, pf.memberTok, "file_delete", map[string]any{"path": "alpha://" + rel})
		},
	}
	for name, door := range doors {
		t.Run(name, func(t *testing.T) {
			pf := landingTree(t)
			for _, kept := range []string{"box/Closed", "**/in.txt"} {
				keepIn(t, pf, perm.FilesDelete, kept)
				status, body := door(t, pf, "box")
				refusedAsk(t, status, body)
				assert.FileExists(t, filepath.Join(pf.RootA, "box", "Closed", "in.txt"), kept)
				assert.FileExists(t, filepath.Join(pf.RootA, "box", "ok.txt"), kept)
			}
			// The rest of the folder, and a folder the role leaves alone.
			status, body := door(t, pf, "box/ok.txt")
			assert.Less(t, status, 300, body)
			status, body = door(t, pf, "Dest")
			assert.Less(t, status, 300, body)
		})
	}
}

// A batch one item of which is refused deletes nothing.
func TestDelete_ABatchIsAskedWhole(t *testing.T) {
	pf := landingTree(t)
	keepIn(t, pf, perm.FilesDelete, "box/Closed")
	status, body := fxMutate(t, pf.URL, pf.memberTok, "delete", map[string]any{"path": "alpha://",
		"items": []map[string]string{{"path": "alpha://Dest"}, {"path": "alpha://box"}}})
	refusedAsk(t, status, body)
	assert.DirExists(t, filepath.Join(pf.RootA, "Dest"))
}

func TestMoveAndRename_AskEverythingThatLeaves(t *testing.T) {
	doors := map[string]struct {
		p   perm.Perm
		ask func(t *testing.T, pf *permFix, tok string) (int, string)
	}{
		"queued move": {perm.FilesMove, func(t *testing.T, pf *permFix, tok string) (int, string) {
			return fxPost(t, pf.URL+"/api/files/move", tok, map[string]any{"source": []string{"alpha://box"}, "target": "alpha://Dest"})
		}},
		"manager move": {perm.FilesMove, func(t *testing.T, pf *permFix, tok string) (int, string) {
			return fxMutate(t, pf.URL, tok, "move", map[string]any{"path": "alpha://Dest", "items": []map[string]string{{"path": "alpha://box"}}})
		}},
		"file_move": {perm.FilesMove, func(t *testing.T, pf *permFix, tok string) (int, string) {
			return mcpAsk(t, pf, tok, "file_move", map[string]any{"src": "alpha://box", "dst": "alpha://Dest/box"})
		}},
		"rename": {perm.FilesRename, func(t *testing.T, pf *permFix, tok string) (int, string) {
			return fxMutate(t, pf.URL, tok, "rename", map[string]any{"path": "alpha://", "item": "alpha://box", "name": "crate"})
		}},
		"queued rename": {perm.FilesRename, func(t *testing.T, pf *permFix, tok string) (int, string) {
			return fxPost(t, pf.URL+"/api/files/manager?action=rename&queued=1", tok, map[string]any{"path": "alpha://", "item": "alpha://box", "name": "crate"})
		}},
		"file_move as a rename": {perm.FilesRename, func(t *testing.T, pf *permFix, tok string) (int, string) {
			return mcpAsk(t, pf, tok, "file_move", map[string]any{"src": "alpha://box", "dst": "alpha://crate"})
		}},
	}
	for name, door := range doors {
		t.Run(name, func(t *testing.T) {
			pf := landingTree(t)
			keepIn(t, pf, door.p, "box/Closed")
			status, body := door.ask(t, pf, pf.memberTok)
			refusedAsk(t, status, body)
			assert.FileExists(t, filepath.Join(pf.RootA, "box", "Closed", "in.txt"))
			keepIn(t, pf, door.p, "Elsewhere")
			status, body = door.ask(t, pf, pf.memberTok)
			assert.Less(t, status, 300, body)
		})
	}
	t.Run("bulk rename", func(t *testing.T) {
		pf := landingTree(t)
		keepIn(t, pf, perm.FilesRename, "box/Closed")
		a := rbPreview(t, pf.A, pf.URL, map[string]any{"items": rbItems("alpha://box"), "rule": map[string]any{"mode": "replace", "find": "box", "replace": "crate"}})
		assert.Equal(t, map[string]string{"box": "forbidden"}, a.problems())
	})
}

// The agent's copy and move, with a key and with one limited to a folder.
func TestAIDoors_CopyAndMoveAskEveryFile(t *testing.T) {
	const verbs = "read,write,delete,mcp"
	for _, c := range []struct{ name, scopes, src, dst, shut string }{
		{"key", verbs, "alpha://box", "alpha://Dest/box", "Dest/box/Closed"},
		{"limited key", verbs + ",root:alpha://box", "alpha://box/Closed", "alpha://box/New", "box/New/in.txt"},
	} {
		for _, tool := range []string{"file_copy", "file_move"} {
			t.Run(c.name+" "+tool, func(t *testing.T) {
				pf := landingTree(t)
				tok := testutil.NewAPIToken(t, pf.Store, pf.UserA, c.scopes)
				landingShut(t, pf, c.shut)
				status, body := mcpAsk(t, pf, tok, tool, map[string]any{"src": c.src, "dst": c.dst})
				refusedAsk(t, status, body)
				assert.NoDirExists(t, filepath.Join(pf.RootA, filepath.FromSlash(strings.TrimPrefix(c.dst, "alpha://"))))
				landingShut(t, pf, "Elsewhere")
				status, body = mcpAsk(t, pf, tok, tool, map[string]any{"src": c.src, "dst": c.dst})
				assert.Less(t, status, 300, body)
			})
		}
	}
	t.Run("a key limited to a folder deletes no more than its account", func(t *testing.T) {
		pf := landingTree(t)
		tok := testutil.NewAPIToken(t, pf.Store, pf.UserA, "read,write,delete,mcp,root:alpha://box")
		keepIn(t, pf, perm.FilesDelete, "box/Closed/in.txt")
		status, body := mcpAsk(t, pf, tok, "file_delete", map[string]any{"path": "Closed"})
		refusedAsk(t, status, body)
		assert.FileExists(t, filepath.Join(pf.RootA, "box", "Closed", "in.txt"))
	})
}

// trashed deletes rel as the administrator and answers its trash entry.
func trashed(t *testing.T, pf *permFix, rel string) int64 {
	t.Helper()
	n, err := pf.Store.GetNodeByPath(context.Background(), pf.StA.ID, pathkey.Hash(pf.StA.ID, "/"+rel))
	require.NoError(t, err)
	require.NotNil(t, n)
	status, body := deleteItem(t, pf, pf.adminTok, rel)
	require.Equal(t, http.StatusOK, status, body)
	return n.ID
}

func TestRestore_AsksEverythingInTheFolder(t *testing.T) {
	doors := map[string]func(t *testing.T, pf *permFix, id int64) (bool, string){
		"one": func(t *testing.T, pf *permFix, id int64) (bool, string) {
			status, body := fxPost(t, pf.URL+"/api/files/manager/restore", pf.memberTok, map[string]any{"node_id": id})
			return status < 300, body
		},
		"batch": func(t *testing.T, pf *permFix, id int64) (bool, string) {
			status, body := fxPost(t, pf.URL+"/api/files/manager/restore", pf.memberTok, map[string]any{"node_ids": []int64{id}})
			require.Equal(t, http.StatusOK, status, body)
			return decode(t, body)["done"] == float64(1), body
		},
		"queued": func(t *testing.T, pf *permFix, id int64) (bool, string) {
			status, body := fxPost(t, pf.URL+"/api/files/manager/restore?queued=1", pf.memberTok, map[string]any{"node_ids": []int64{id}})
			return status < 300, body
		},
		"trash_restore": func(t *testing.T, pf *permFix, id int64) (bool, string) {
			isErr, text, raw := parityTool(t, pf.URL, pf.memberTok, "trash_restore", map[string]any{"node_ids": []int64{id}})
			return !isErr, text + string(raw)
		},
	}
	for name, door := range doors {
		t.Run(name, func(t *testing.T) {
			for _, shut := range []string{"box/Closed", "box/Closed/in.txt"} {
				pf := landingTree(t)
				id := trashed(t, pf, "box")
				keepIn(t, pf, perm.FilesCreate, shut)
				ok, body := door(t, pf, id)
				assert.False(t, ok, "%s: %s", shut, body)
				assert.NoDirExists(t, filepath.Join(pf.RootA, "box"))
			}
			// A blocked type that was there comes back with its folder.
			pf := landingTree(t)
			fxUpload(t, pf.URL, pf.adminTok, "alpha://box", "tool.exe", "x")
			id := trashed(t, pf, "box")
			pf.ruleForMember(t, model.PermRuleSettings{BlockedExtensions: []string{"exe"}})
			ok, body := door(t, pf, id)
			assert.True(t, ok, body)
		})
	}
}

// treeJobID reads the job a door queued.
func treeJobID(t *testing.T, status int, body string) int64 {
	t.Helper()
	require.Equal(t, http.StatusAccepted, status, body)
	var got struct {
		Op  *ops.Op   `json:"op"`
		Ops []*ops.Op `json:"ops"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &got), body)
	if got.Op == nil {
		require.NotEmpty(t, got.Ops, body)
		got.Op = got.Ops[0]
	}
	return got.Op.ID
}

// A file put into the folder while its job waits, and a right taken away while
// it waits: the job asks again.
func TestQueue_AsksAgainAsTheJobRuns(t *testing.T) {
	jobs := map[string]struct {
		p    perm.Perm
		shut string
		ask  func(t *testing.T, pf *permFix) (int, string)
		// late puts a file where the member may not take it from, or to.
		late string
	}{
		"delete": {perm.FilesDelete, "box/Late", func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/files/delete", pf.memberTok, map[string]any{"source": []string{"alpha://box"}})
		}, "box/Late/x.txt"},
		"move": {perm.FilesMove, "box/Late", func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/files/move", pf.memberTok, map[string]any{"source": []string{"alpha://box"}, "target": "alpha://Dest"})
		}, "box/Late/x.txt"},
		"copy": {perm.FilesCreate, "Dest/box/Late", func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/files/copy", pf.memberTok, map[string]any{"source": []string{"alpha://box"}, "target": "alpha://Dest"})
		}, "box/Late/x.txt"},
		"copy of what may not be downloaded": {perm.FilesDownload, "box/Late", func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/files/copy", pf.memberTok, map[string]any{"source": []string{"alpha://box"}, "target": "alpha://Dest"})
		}, "box/Late/x.txt"},
		"rename": {perm.FilesRename, "box/Late", func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/files/manager?action=rename&queued=1", pf.memberTok, map[string]any{"path": "alpha://", "item": "alpha://box", "name": "crate"})
		}, "box/Late/x.txt"},
	}
	for name, j := range jobs {
		t.Run(name, func(t *testing.T) {
			pf := landingTree(t)
			keepIn(t, pf, j.p, j.shut)
			status, body := j.ask(t, pf)
			id := treeJobID(t, status, body)
			late := filepath.Join(pf.RootA, filepath.FromSlash(j.late))
			require.NoError(t, os.MkdirAll(filepath.Dir(late), 0o755))
			require.NoError(t, os.WriteFile(late, []byte("late"), 0o644))
			op := rbDrain(t, pf.Ops, id)
			assert.Equal(t, ops.StatusFailed, op.Status, op.Error)
			assert.FileExists(t, late)
			assert.NoDirExists(t, filepath.Join(pf.RootA, "Dest", "box"))
			assert.NoDirExists(t, filepath.Join(pf.RootA, "crate"))
			for lang, want := range map[string]string{"en": "was left as it is", "tr": "olduğu gibi bırakıldı"} {
				_, err := pf.SQL.Exec(`UPDATE users SET locale=? WHERE id=?`, lang, pf.UserA)
				require.NoError(t, err)
				status, body := fxReq(t, http.MethodGet, fmt.Sprintf("%s/api/files/ops/%d", pf.URL, id), pf.memberTok, nil, "")
				require.Equal(t, http.StatusOK, status, body)
				row := decode(t, body)
				assert.Equal(t, "job_item_denied", row["error_code"], body)
				assert.Contains(t, row["error_text"], want, lang)
				assert.Contains(t, row["error_text"], "box", lang)
			}
		})
	}

	t.Run("restore, the right taken away", func(t *testing.T) {
		pf := landingTree(t)
		entry := trashed(t, pf, "box")
		status, body := fxPost(t, pf.URL+"/api/files/manager/restore?queued=1", pf.memberTok, map[string]any{"node_ids": []int64{entry}})
		id := treeJobID(t, status, body)
		keepIn(t, pf, perm.FilesCreate, "box/Closed")
		op := rbDrain(t, pf.Ops, id)
		assert.Equal(t, ops.StatusFailed, op.Status, op.Error)
		assert.NoDirExists(t, filepath.Join(pf.RootA, "box"))
	})
	t.Run("bulk rename, the right taken away", func(t *testing.T) {
		pf := landingTree(t)
		member, err := pf.Store.GetUser(context.Background(), pf.UserA)
		require.NoError(t, err)
		op, err := pf.Ops.SubmitRenameBatch(auth.WithUser(context.Background(), member), pf.StA.ID, []ops.RenamePair{{From: "box", To: "crate"}, {From: "Dest", To: "Place"}})
		require.NoError(t, err)
		require.NotNil(t, op.ActorID, "the job runs for the member")
		keepIn(t, pf, perm.FilesRename, "box/Closed")
		done := rbDrain(t, pf.Ops, op.ID)
		assert.Equal(t, ops.StatusPartial, done.Status, done.Error)
		assert.DirExists(t, filepath.Join(pf.RootA, "box"))
		assert.DirExists(t, filepath.Join(pf.RootA, "Place"))
	})
	t.Run("nothing changed", func(t *testing.T) {
		for name, j := range jobs {
			pf := landingTree(t)
			keepIn(t, pf, j.p, j.shut)
			status, body := j.ask(t, pf)
			op := rbDrain(t, pf.Ops, treeJobID(t, status, body))
			assert.Equal(t, ops.StatusOK, op.Status, "%s: %s", name, op.Error)
		}
	})
}

func TestFileRequest_AsksWhatItsCreatorMayAdd(t *testing.T) {
	pf := landingTree(t)
	mint := func() (int, string) {
		return fxPost(t, pf.URL+"/api/files/share", pf.memberTok, map[string]any{"path": "alpha://Dest", "kind": "drop"})
	}
	status, body := mint()
	require.Less(t, status, 300, body)
	token := decode(t, body)["share"].(map[string]any)["token"].(string)
	status, body = anonDrop(t, pf.URL+"/d/"+token, "a.txt", "a")
	require.Equal(t, http.StatusOK, status, body)
	before, err := os.ReadDir(filepath.Join(pf.RootA, "Dest"))
	require.NoError(t, err)

	// The creator adds nothing to the folder: the request closes, and no new
	// one is made.
	keepIn(t, pf, perm.FilesCreate, "Dest")
	status, body = anonDrop(t, pf.URL+"/d/"+token, "b.txt", "b")
	assert.Equal(t, http.StatusNotFound, status, body)
	status, _ = anonStatus(t, pf.URL+"/d/"+token)
	assert.Equal(t, http.StatusNotFound, status)
	status, body = mint()
	refusedAsk(t, status, body)

	// Nor a file of a name it may not add there, whatever folder it lands in.
	keepIn(t, pf, perm.FilesCreate, "**/*.pdf")
	status, body = anonDrop(t, pf.URL+"/d/"+token, "b.pdf", "b")
	refusedAsk(t, status, body)
	assert.Contains(t, body, "file_not_allowed")
	assert.Contains(t, body, "does not take that file")
	after, err := os.ReadDir(filepath.Join(pf.RootA, "Dest"))
	require.NoError(t, err)
	assert.Len(t, after, len(before), "nothing was written")

	status, body = anonDrop(t, pf.URL+"/d/"+token, "c.txt", "c")
	assert.Equal(t, http.StatusOK, status, "the request is back with the right: %s", body)
}

// A page's job that writes a new version of its document is the link creator's
// change to it.
func TestPublicPageJob_ANewVersionAsksTheCreatorsRight(t *testing.T) {
	f := newAppFixture(t, nil)
	id := f.installEchoWith(t, func(m map[string]any) {
		for _, a := range m["actions"].([]any) {
			a.(map[string]any)["output"] = map[string]any{"mode": "version"}
		}
	})
	f.seedDoc(t, "docs/terms.txt")
	client, u, _ := f.loginRegular(t, "signer", "editor")
	token := f.openSigningLinkAs(t, client, id, "docs/terms.txt")
	status, raw := f.visitorSubmit(t, token, nil)
	require.Equal(t, http.StatusAccepted, status, string(raw))
	var queued struct {
		JobID string `json:"job_id"`
	}
	require.NoError(t, json.Unmarshal(raw, &queued))

	ctx := context.Background()
	rule, err := f.store.CreatePermissionRule(ctx, &model.PermissionRule{Name: "No changes", Enabled: true,
		Permissions: perm.Standard.Without(perm.FilesModify).Strings()})
	require.NoError(t, err)
	require.NoError(t, f.store.SetUserCustomRole(ctx, u.ID, rule.ID))
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)

	status, raw = f.visitorSubmit(t, token, nil)
	assert.Equal(t, http.StatusForbidden, status, string(raw))
	assert.Contains(t, string(raw), "no_access")
	refusalIsMute(t, raw, "main", "docs/terms.txt", "docs")

	// The one queued before the right went writes nothing either.
	job, err := f.store.GetAppPluginJob(ctx, queued.JobID)
	require.NoError(t, err)
	before, err := os.ReadFile(filepath.Join(f.root, "docs", "terms.txt"))
	require.NoError(t, err)
	require.NotNil(t, job.OpID)
	op := f.drain(t, *job.OpID)
	assert.Equal(t, "failed", op["status"], "%v", op)
	after, err := os.ReadFile(filepath.Join(f.root, "docs", "terms.txt"))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}
