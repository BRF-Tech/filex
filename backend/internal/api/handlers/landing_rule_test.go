package handlers_test

// What a door writes into a folder is asked at the path it lands at, file by
// file (landing_rule.go): the members of an archive, the files below a copied,
// moved or renamed folder, and an app's result. Each answers the way an upload
// to that very path does.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
)

// landingMembers is the archive every case below extracts over
// alpha://report.txt: one member of each kind the role answers differently.
var landingMembers = [][2]string{
	{"new.txt", "new"},
	{"report.txt", "replaced"},
	{"Closed/in.txt", "closed"},
	{"Open/ok.txt", "ok"},
	{"Open/tool.exe", "blocked"},
}

// landingRole lets the member add files and not change them, keeps Closed shut
// for new ones and blocks .exe.
func landingRole(t *testing.T, pf *permFix, closed ...string) {
	t.Helper()
	pf.memberRole(t, &model.PermissionRule{
		Name:        "Adds only",
		Permissions: perm.Standard.Without(perm.FilesModify).Strings(),
		Conditions:  model.PermRuleConditions{StorageIDs: []int64{pf.StA.ID}, Paths: closed},
		Effects:     map[string]string{"files.create": model.PermDeny},
		Settings:    model.PermRuleSettings{BlockedExtensions: []string{"exe"}},
	})
}

func landingZip(t *testing.T, members [][2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, m := range members {
		w, err := zw.Create(m[0])
		require.NoError(t, err)
		_, err = w.Write([]byte(m[1]))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func landingTar(t *testing.T, members [][2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, m := range members {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: m[0], Mode: 0o644, Size: int64(len(m[1])), ModTime: time.Now()}))
		_, err := tw.Write([]byte(m[1]))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	return buf.Bytes()
}

func need7zz(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("7zz")
	if err != nil {
		t.Skip("7-Zip is not installed")
	}
	return bin
}

// landing7z packs the members with 7-Zip under name; pw encrypts it.
func landing7z(t *testing.T, name, pw string, members [][2]string) []byte {
	t.Helper()
	bin, src := need7zz(t), t.TempDir()
	for _, m := range members {
		p := filepath.Join(src, filepath.FromSlash(m[0]))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(m[1]), 0o644))
	}
	out := filepath.Join(t.TempDir(), name)
	args := []string{"a", "-bso0", "-r"}
	if pw != "" {
		args = append(args, "-p"+pw)
	}
	cmd := exec.Command(bin, append(args, out, ".")...)
	cmd.Dir = src
	said, err := cmd.CombinedOutput()
	require.NoError(t, err, string(said))
	raw, err := os.ReadFile(out)
	require.NoError(t, err)
	return raw
}

func putArchive(t *testing.T, pf *permFix, name string, raw []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(pf.RootA, name), raw, 0o644))
}

// extractOp asks the explorer's extraction as tok and waits for its job.
func extractOp(t *testing.T, pf *permFix, tok string, req map[string]any) *ops.Op {
	t.Helper()
	status, body := fxPost(t, pf.URL+"/api/files/archive/extract", tok, req)
	require.Equal(t, http.StatusAccepted, status, body)
	var got struct {
		Op *ops.Op `json:"op"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &got), body)
	require.NotNil(t, got.Op, body)
	return rbDrain(t, pf.Ops, got.Op.ID)
}

func assertLanded(t *testing.T, pf *permFix, rel, want string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(pf.RootA, filepath.FromSlash(rel)))
	if assert.NoError(t, err, rel) {
		assert.Equal(t, want, string(raw), rel)
	}
}

// assertLandingRule: the three members the role refuses are not written, the
// two it allows are.
func assertLandingRule(t *testing.T, pf *permFix) {
	t.Helper()
	assertLanded(t, pf, "report.txt", "quarterly numbers")
	assert.NoFileExists(t, filepath.Join(pf.RootA, "Closed", "in.txt"), "a folder the role keeps shut")
	assert.NoFileExists(t, filepath.Join(pf.RootA, "Open", "tool.exe"), "a blocked file type")
	assertLanded(t, pf, "new.txt", "new")
	assertLanded(t, pf, "Open/ok.txt", "ok")
}

func TestArchiveExtract_AsksEveryMemberWhereItLands(t *testing.T) {
	kinds := []struct {
		name, password string
		make           func(t *testing.T) []byte
	}{
		{"pack.zip", "", func(t *testing.T) []byte { return landingZip(t, landingMembers) }},
		{"pack.tar", "", func(t *testing.T) []byte { need7zz(t); return landingTar(t, landingMembers) }},
		{"pack.7z", "", func(t *testing.T) []byte { return landing7z(t, "pack.7z", "", landingMembers) }},
		{"locked.zip", "Pack-pass-1", func(t *testing.T) []byte { return landing7z(t, "locked.zip", "Pack-pass-1", landingMembers) }},
		{"locked.7z", "Pack-pass-1", func(t *testing.T) []byte { return landing7z(t, "locked.7z", "Pack-pass-1", landingMembers) }},
	}
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			pf := newPermFix(t)
			putArchive(t, pf, k.name, k.make(t))
			landingRole(t, pf, "Closed")
			req := map[string]any{"path": "alpha://" + k.name, "dest": "alpha://"}
			if k.password != "" {
				req["password"] = k.password
			}
			op := extractOp(t, pf, pf.memberTok, req)
			assertLandingRule(t, pf)
			assert.Equal(t, ops.StatusPartial, op.Status, op.Error)
			assert.GreaterOrEqual(t, op.Skipped, 3, op.Error)

			// The row says why, in its reader's language.
			for lang, want := range map[string]string{"en": "your account may not write", "tr": "yazma izni olmadığı için"} {
				_, err := pf.SQL.Exec(`UPDATE users SET locale=? WHERE id=?`, lang, pf.UserA)
				require.NoError(t, err)
				req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/files/ops/%d", pf.URL, op.ID), nil)
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+pf.memberTok)
				resp, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				var row map[string]any
				require.NoError(t, json.NewDecoder(resp.Body).Decode(&row))
				resp.Body.Close()
				assert.Equal(t, "archive_skipped_role", row["error_code"], "%v", row)
				assert.Contains(t, row["error_text"], want, lang)
				assert.Contains(t, row["error_text"], "report.txt", lang)
			}
		})
	}
}

// The agent's doors: /api/ai/unzip, and MCP file_unzip and archive_extract.
func TestAIUnzip_AsksEveryMemberWhereItLands(t *testing.T) {
	doors := map[string]func(t *testing.T, pf *permFix) string{
		"rest": func(t *testing.T, pf *permFix) string {
			status, body := fxPost(t, pf.URL+"/api/ai/unzip", pf.memberTok, map[string]any{"src": "alpha://pack.zip", "dest": "alpha://"})
			require.Equal(t, http.StatusOK, status, body)
			return body
		},
		"file_unzip": func(t *testing.T, pf *permFix) string {
			isErr, text, raw := parityTool(t, pf.URL, pf.memberTok, "file_unzip", map[string]any{"src": "alpha://pack.zip", "dest_dir": "alpha://"})
			require.False(t, isErr, text)
			return text + string(raw)
		},
	}
	for name, door := range doors {
		t.Run(name, func(t *testing.T) {
			pf := newPermFix(t)
			putArchive(t, pf, "pack.zip", landingZip(t, landingMembers))
			landingRole(t, pf, "Closed")
			said := door(t, pf)
			assertLandingRule(t, pf)
			assert.Contains(t, said, "no_permission")
			assert.Contains(t, said, "blocked_file_type")
		})
	}
	t.Run("archive_extract", func(t *testing.T) {
		pf := newPermFix(t)
		putArchive(t, pf, "pack.zip", landingZip(t, landingMembers))
		landingRole(t, pf, "Closed")
		isErr, text, _ := parityTool(t, pf.URL, pf.memberTok, "archive_extract", map[string]any{"path": "alpha://pack.zip", "dest": "alpha://"})
		require.False(t, isErr, text)
		list, err := pf.Ops.List(context.Background(), "")
		require.NoError(t, err)
		require.NotEmpty(t, list)
		op := rbDrain(t, pf.Ops, list[0].ID)
		assert.Equal(t, ops.StatusPartial, op.Status, op.Error)
		assertLandingRule(t, pf)
	})
}

// The standard role extracts as it always did: over a file that is there and
// into any folder.
func TestArchiveExtract_StandardRoleLosesNothing(t *testing.T) {
	pf := newPermFix(t)
	putArchive(t, pf, "pack.zip", landingZip(t, landingMembers))
	op := extractOp(t, pf, pf.memberTok, map[string]any{"path": "alpha://pack.zip", "dest": "alpha://"})
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	for _, m := range landingMembers {
		assertLanded(t, pf, m[0], m[1])
	}
	status, body := fxPost(t, pf.URL+"/api/ai/unzip", pf.memberTok, map[string]any{"src": "alpha://pack.zip", "dest": "alpha://ai"})
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, `"skipped":[]`)
	assertLanded(t, pf, "ai/Open/tool.exe", "blocked")
}

// An account that may change files and not add them gets the ones that are
// there, and a folder that is there is not a refusal.
func TestArchiveExtract_ModifyWithoutCreate(t *testing.T) {
	pf := newPermFix(t)
	require.NoError(t, os.MkdirAll(filepath.Join(pf.RootA, "In", "Sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pf.RootA, "In", "Sub", "a.txt"), []byte("old"), 0o644))
	putArchive(t, pf, "pack.zip", landingZip(t, [][2]string{{"Sub/", ""}, {"Sub/a.txt", "a2"}, {"Sub/b.txt", "b"}, {"Made/", ""}}))
	pf.memberRole(t, &model.PermissionRule{Name: "Changes only below Sub",
		Conditions: model.PermRuleConditions{StorageIDs: []int64{pf.StA.ID}, Paths: []string{"In/Sub", "In/Made"}},
		Effects:    map[string]string{"files.create": model.PermDeny}})
	op := extractOp(t, pf, pf.memberTok, map[string]any{"path": "alpha://pack.zip", "dest": "alpha://In"})
	assert.Equal(t, ops.StatusPartial, op.Status, op.Error)
	assert.Equal(t, 2, op.Skipped, op.Error)
	assertLanded(t, pf, "In/Sub/a.txt", "a2")
	assert.NoFileExists(t, filepath.Join(pf.RootA, "In", "Sub", "b.txt"))
	assert.NoDirExists(t, filepath.Join(pf.RootA, "In", "Made"))
}

// landingTree is alpha://box with a file of each kind, and alpha://Dest.
func landingTree(t *testing.T) *permFix {
	t.Helper()
	pf := newPermFix(t)
	for _, dir := range []string{"box", "Dest"} {
		status, body := fxMutate(t, pf.URL, pf.adminTok, "newfolder", map[string]any{"path": "alpha://", "name": dir})
		require.Equal(t, http.StatusOK, status, body)
	}
	status, body := fxMutate(t, pf.URL, pf.adminTok, "newfolder", map[string]any{"path": "alpha://box", "name": "Closed"})
	require.Equal(t, http.StatusOK, status, body)
	fxUpload(t, pf.URL, pf.adminTok, "alpha://box/Closed", "in.txt", "closed")
	fxUpload(t, pf.URL, pf.adminTok, "alpha://box", "ok.txt", "ok")
	return pf
}

// landingShut refuses the member every way of putting a file into paths.
func landingShut(t *testing.T, pf *permFix, paths ...string) {
	t.Helper()
	pf.memberRole(t, &model.PermissionRule{Name: "Shut there",
		Conditions: model.PermRuleConditions{StorageIDs: []int64{pf.StA.ID}, Paths: paths},
		Effects:    map[string]string{"files.create": model.PermDeny, "files.move": model.PermDeny, "files.rename": model.PermDeny}})
}

func TestCopyAndMove_AskEveryFileWhereItLands(t *testing.T) {
	src := map[string]any{"source": []string{"alpha://box"}, "target": "alpha://Dest"}
	doors := map[string]func(t *testing.T, pf *permFix) (int, string){
		"copy": func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/files/copy", pf.memberTok, src)
		},
		"ops copy": func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/files/ops", pf.memberTok, map[string]any{"kind": "copy", "storage_id": pf.StA.ID, "sources": []string{"box"}, "dest": "Dest/"})
		},
		"queued move": func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/files/move", pf.memberTok, src)
		},
		"manager move": func(t *testing.T, pf *permFix) (int, string) {
			return fxMutate(t, pf.URL, pf.memberTok, "move", map[string]any{"path": "alpha://Dest", "items": []map[string]string{{"path": "alpha://box"}}})
		},
		"ai copy": func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/ai/copy", pf.memberTok, map[string]any{"src": "alpha://box", "dst": "alpha://Dest/box"})
		},
		"ai move": func(t *testing.T, pf *permFix) (int, string) {
			return fxPost(t, pf.URL+"/api/ai/move", pf.memberTok, map[string]any{"src": "alpha://box", "dst": "alpha://Dest/box"})
		},
	}
	for name, door := range doors {
		t.Run(name, func(t *testing.T) {
			for _, shut := range []string{"Dest/box/Closed", "Dest/box"} {
				pf := landingTree(t)
				landingShut(t, pf, shut)
				status, body := door(t, pf)
				assert.Equal(t, http.StatusForbidden, status, "%s: %s", shut, body)
			}
			// A rule that holds at the source already keeps nothing from
			// moving, and the standard role is asked nothing new.
			pf := landingTree(t)
			landingShut(t, pf, "Elsewhere")
			status, body := door(t, pf)
			assert.Less(t, status, 300, body)
		})
	}
}

func TestCopy_ABlockedTypeDoesNotTravel(t *testing.T) {
	pf := landingTree(t)
	fxUpload(t, pf.URL, pf.adminTok, "alpha://box", "tool.exe", "x")
	pf.ruleForMember(t, model.PermRuleSettings{BlockedExtensions: []string{"exe"}})
	for _, src := range []string{"alpha://box", "alpha://box/tool.exe"} {
		status, body := fxPost(t, pf.URL+"/api/files/copy", pf.memberTok, map[string]any{"source": []string{src}, "target": "alpha://Dest"})
		assert.Equal(t, http.StatusForbidden, status, "%s: %s", src, body)
		assert.Contains(t, body, "blocked_file_type", src)
	}
	// Moving the folder adds no file of that type.
	status, body := fxPost(t, pf.URL+"/api/files/move", pf.memberTok, map[string]any{"source": []string{"alpha://box"}, "target": "alpha://Dest"})
	assert.Less(t, status, 300, body)
}

func TestRename_AsksEveryFileWhereItLands(t *testing.T) {
	pf := landingTree(t)
	landingShut(t, pf, "crate/Closed")
	status, body := fxMutate(t, pf.URL, pf.memberTok, "rename", map[string]any{"path": "alpha://", "item": "alpha://box", "name": "crate"})
	assert.Equal(t, http.StatusForbidden, status, body)
	assert.DirExists(t, filepath.Join(pf.RootA, "box"))

	a := rbPreview(t, pf.A, pf.URL, map[string]any{"items": rbItems("alpha://box"), "rule": map[string]any{"mode": "replace", "find": "box", "replace": "crate"}})
	assert.Equal(t, map[string]string{"box": "forbidden"}, a.problems())

	status, body = fxMutate(t, pf.URL, pf.memberTok, "rename", map[string]any{"path": "alpha://", "item": "alpha://box", "name": "chest"})
	assert.Equal(t, http.StatusOK, status, body)
}

// An app names its own result; the person it runs for must be let write it.
func TestAppOutput_AsksWhereItLands(t *testing.T) {
	role := func(t *testing.T, f *appFixture, u *model.User, r *model.PermissionRule) {
		t.Helper()
		ctx := context.Background()
		r.Name, r.Enabled = "Apps", true
		created, err := f.store.CreatePermissionRule(ctx, r)
		require.NoError(t, err)
		require.NoError(t, f.store.SetUserCustomRole(ctx, u.ID, created.ID))
		perm.Invalidate()
		t.Cleanup(perm.Invalidate)
	}
	body := map[string]any{"paths": []string{"main://docs/a.txt"}}

	t.Run("new file", func(t *testing.T) {
		f := newAppFixture(t, nil)
		f.installEcho(t)
		f.writeFile(t, "docs/a.txt", "hello")
		c, u, _ := f.loginRegular(t, "appout", "editor")
		role(t, f, u, &model.PermissionRule{Permissions: perm.Standard.Strings(),
			Conditions: model.PermRuleConditions{StorageIDs: []int64{f.st.ID}, Paths: []string{"docs/a-upper.txt"}},
			Effects:    map[string]string{"files.create": model.PermDeny}})
		op := f.runAndDrain(t, c, "upper", body)
		assert.Equal(t, "failed", op["status"], "%v", op)
		assert.Equal(t, "app_output_denied", op["error_code"], "%v", op)
		assert.Contains(t, fmt.Sprint(op["error_text"]), "a-upper.txt", "%v", op)
		assert.NoFileExists(t, filepath.Join(f.root, "docs", "a-upper.txt"))
	})
	t.Run("new version", func(t *testing.T) {
		f := newAppFixture(t, nil)
		f.installEchoWith(t, func(m map[string]any) {
			for _, a := range m["actions"].([]any) {
				if act := a.(map[string]any); act["id"] == "upper" {
					act["output"] = map[string]any{"mode": "version"}
				}
			}
		})
		f.writeFile(t, "docs/a.txt", "hello")
		c, u, _ := f.loginRegular(t, "appver", "editor")
		role(t, f, u, &model.PermissionRule{Permissions: perm.Standard.Without(perm.FilesModify).Strings()})
		status, raw := doReq(t, c, http.MethodPost, f.srv.URL+"/api/files/plugins/actions/echo/upper/run", body)
		assert.Equal(t, http.StatusForbidden, status, string(raw))
	})
	t.Run("standard role", func(t *testing.T) {
		f := newAppFixture(t, nil)
		f.installEcho(t)
		f.writeFile(t, "docs/a.txt", "hello")
		c, _, _ := f.loginRegular(t, "appstd", "editor")
		op := f.runAndDrain(t, c, "upper", body)
		assert.Equal(t, "ok", op["status"], "%v", op)
	})
}

// The set is loaded once for an extraction, not once per member. With
// FILEX_LANDING_TIMING it prints how long 10,000 members take.
func TestArchiveExtract_ManyMembers(t *testing.T) {
	n := 300
	if os.Getenv("FILEX_LANDING_TIMING") != "" {
		n = 10_000
	}
	members := make([][2]string, 0, n)
	for i := range n {
		members = append(members, [2]string{fmt.Sprintf("d%03d/f%05d.txt", i%100, i), "x"})
	}
	raw := landingZip(t, members)
	for _, who := range []string{"standard", "role"} {
		pf := newPermFix(t)
		putArchive(t, pf, "many.zip", raw)
		if who == "role" {
			landingRole(t, pf, "Closed")
		}
		start := time.Now()
		op := extractOp(t, pf, pf.memberTok, map[string]any{"path": "alpha://many.zip", "dest": "alpha://queued"})
		queued := time.Since(start)
		require.Equal(t, ops.StatusOK, op.Status, op.Error)
		start = time.Now()
		status, body := fxPost(t, pf.URL+"/api/ai/unzip", pf.memberTok, map[string]any{"src": "alpha://many.zip", "dest": "alpha://agent"})
		require.Equal(t, http.StatusOK, status, body)
		t.Logf("TIMING %s members=%d queued=%s agent=%s", who, n, queued.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
		assert.Contains(t, body, fmt.Sprintf(`"extracted":%d`, n))
	}
}
