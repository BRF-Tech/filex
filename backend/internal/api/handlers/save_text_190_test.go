package handlers_test

// GitHub #190: the built-in text editor saved, the answer was 200, and the
// file was 0 bytes. The editor had sent `"content": ""` - an autosave that
// went off after the editor holding the text was gone - and nothing on the
// server could tell that from a person emptying the file. What the server
// does about its half:
//
//   - a body with no `content` (or `null`) is refused 400 MISSING_CONTENT; an
//     empty file is `"content": ""`, said outright, and still saves;
//   - the preview names the file it served (X-Filex-Version, `<size>:<ms>`),
//     every save answers the name of the file it left (`expect`), and a save
//     that sends one back is refused 412 when the file is not that any more -
//     an editor holding text older than the file does not write it over;
//   - the saves of one file run one at a time, so a version snapshot never
//     catches a file another save has half written.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// postSaveText sends a raw save-text body and returns the status and the
// decoded answer.
func (f *stagedFixture) postSaveText(t *testing.T, body string) (int, map[string]any) {
	t.Helper()
	resp, err := f.client.Post(f.srv.URL+"/api/files/save-text", "application/json", strings.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// saveTextExpect is a save with a precondition ("" for none).
func (f *stagedFixture) saveTextExpect(t *testing.T, path, content, expect string) (int, map[string]any) {
	t.Helper()
	body := map[string]any{"path": path, "content": content}
	if expect != "" {
		body["expect"] = expect
	}
	b, _ := json.Marshal(body)
	return f.postSaveText(t, string(b))
}

// previewVersion reads the file through the preview, as the editor does,
// and returns its bytes and the version the answer names.
func (f *stagedFixture) previewVersion(t *testing.T, path string) (string, string) {
	t.Helper()
	resp, err := f.client.Get(f.srv.URL + "/api/files/manager?action=preview&path=" + strings.ReplaceAll(path, "://", "%3A%2F%2F"))
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
	return string(raw), resp.Header.Get("X-Filex-Version")
}

// onDisk is the version of name as the storage has it: size and mtime in ms.
func (f *stagedFixture) onDisk(t *testing.T, name string) string {
	t.Helper()
	info, err := os.Stat(filepath.Join(f.rootDir, name))
	require.NoError(t, err)
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixMilli())
}

func (f *stagedFixture) fileText(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.rootDir, name))
	require.NoError(t, err)
	return string(b)
}

func TestSaveText190_ABodyWithoutContentIsRefusedAndWritesNothing(t *testing.T) {
	f := newStagedFixtureWith(t, withVersions)
	f.uploadStaged(t, "notes.txt", []byte("keep me"))

	for _, body := range []string{
		`{"path":"main://notes.txt"}`,
		`{"path":"main://notes.txt","content":null}`,
	} {
		code, out := f.postSaveText(t, body)
		assert.Equal(t, http.StatusBadRequest, code, "%s: %v", body, out)
		assert.Equal(t, "MISSING_CONTENT", out["code"], body)
	}
	// Content that is not text at all is not JSON this handler reads.
	code, out := f.postSaveText(t, `{"path":"main://notes.txt","content":5}`)
	assert.Equal(t, http.StatusBadRequest, code, "%v", out)

	assert.Equal(t, "keep me", f.fileText(t, "notes.txt"), "a refused save must not touch the bytes")
	assert.Empty(t, versionsOf(t, f, "notes.txt"), "nor keep a version of a write that did not happen")
}

func TestSaveText190_AnEmptyFileSaidOutrightIsStillSaved(t *testing.T) {
	f := newStagedFixtureWith(t, withVersions)
	f.uploadStaged(t, "notes.txt", []byte("keep me"))

	code, out := f.postSaveText(t, `{"path":"main://notes.txt","content":""}`)
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Equal(t, "", f.fileText(t, "notes.txt"), "a person who deleted every line may save that")
	assert.EqualValues(t, 0, out["size"])
	versions := versionsOf(t, f, "notes.txt")
	require.Len(t, versions, 1)
	assert.Equal(t, "keep me", readSnapshot(t, f, versions[0]), "and what was there is a version")
}

func TestSaveText190_TheAnswerNamesTheFileForTheNextSave(t *testing.T) {
	f := newStagedFixtureWith(t, withVersions)
	f.uploadStaged(t, "notes.txt", []byte("v1"))

	code, out := f.saveTextExpect(t, "main://notes.txt", "v2, longer", "")
	require.Equal(t, http.StatusOK, code, "%v", out)
	next, _ := out["expect"].(string)
	assert.Equal(t, f.onDisk(t, "notes.txt"), next, "the answer names the file as the save left it")

	code, out = f.saveTextExpect(t, "main://notes.txt", "v3, longer still", next)
	require.Equal(t, http.StatusOK, code, "the name a save answered is the one the next save holds: %v", out)
	assert.Equal(t, "v3, longer still", f.fileText(t, "notes.txt"))

	// A NEW file's save answers it too.
	code, out = f.saveTextExpect(t, "main://new.txt", "fresh", "none")
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Equal(t, f.onDisk(t, "new.txt"), out["expect"])
}

func TestSaveText190_AFileChangedSinceTheEditorReadItIsNotWrittenOver(t *testing.T) {
	f := newStagedFixtureWith(t, withVersions)
	f.uploadStaged(t, "notes.txt", []byte("as the editor read it"))

	text, read := f.previewVersion(t, "main://notes.txt")
	require.Equal(t, "as the editor read it", text)
	require.NotEmpty(t, read, "the preview names the version of the bytes it served")
	assert.Equal(t, f.onDisk(t, "notes.txt"), read)

	// Somebody else saves meanwhile (another person, another tab).
	code, out := f.saveTextExpect(t, "main://notes.txt", "changed elsewhere", "")
	require.Equal(t, http.StatusOK, code, "%v", out)
	before := len(versionsOf(t, f, "notes.txt"))

	// The editor that read the older file saves what it holds.
	code, out = f.saveTextExpect(t, "main://notes.txt", "the older text, edited", read)
	assert.Equal(t, http.StatusPreconditionFailed, code, "%v", out)
	assert.Equal(t, "PRECONDITION_FAILED", out["code"])
	assert.Equal(t, "changed elsewhere", f.fileText(t, "notes.txt"), "the newer file keeps its bytes")
	assert.Len(t, versionsOf(t, f, "notes.txt"), before, "and a refused save keeps no version")

	// Read again, and the save goes through.
	_, read = f.previewVersion(t, "main://notes.txt")
	code, out = f.saveTextExpect(t, "main://notes.txt", "merged by hand", read)
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Equal(t, "merged by hand", f.fileText(t, "notes.txt"))

	// `none` is a file that must not be there yet.
	code, _ = f.saveTextExpect(t, "main://notes.txt", "x", "none")
	assert.Equal(t, http.StatusPreconditionFailed, code)
	// A malformed precondition never turns into an unchecked write.
	code, _ = f.saveTextExpect(t, "main://notes.txt", "x", "not-a-version")
	assert.Equal(t, http.StatusPreconditionFailed, code)
	assert.Equal(t, "merged by hand", f.fileText(t, "notes.txt"))
}

// Saves of one file that overlap (a double Ctrl+S, two tabs) run one after
// the other: every version is a whole file one of them left, never a file
// another save had truncated, and the row says the size that is on disk.
func TestSaveText190_OverlappingSavesOfOneFileKeepWholeVersions(t *testing.T) {
	f := newStagedFixtureWith(t, withVersions)
	base := strings.Repeat("base ", 2000)
	f.uploadStaged(t, "busy.txt", []byte(base))

	const n = 8
	contents := make([]string, n)
	for i := range contents {
		contents[i] = strings.Repeat(string(rune('a'+i)), 64*1024+i)
	}
	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b, _ := json.Marshal(map[string]string{"path": "main://busy.txt", "content": contents[i]})
			resp, err := f.client.Post(f.srv.URL+"/api/files/save-text", "application/json", bytes.NewReader(b))
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			codes[i] = resp.StatusCode
		}(i)
	}
	wg.Wait()
	for i, c := range codes {
		require.Equal(t, http.StatusOK, c, "save %d", i)
	}

	whole := map[string]bool{base: true}
	for _, c := range contents {
		whole[c] = true
	}
	versions := versionsOf(t, f, "busy.txt")
	require.Len(t, versions, n, "one version per save")
	for _, v := range versions {
		got := readSnapshot(t, f, v)
		assert.True(t, whole[got], "version %d holds %d bytes that no save wrote whole", v.ID, len(got))
	}
	final := f.fileText(t, "busy.txt")
	assert.True(t, whole[final], "the file is one save's whole text")
	assert.EqualValues(t, len(final), f.nodeAt(t, "/busy.txt").Size, "and its row says so")
}
