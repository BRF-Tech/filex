package handlers_test

// Checksums end to end (docs/UPLOADS.md → "Checksums"): what is recorded, and
// what is refused, on the doors a client uploads through.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// formUpload posts files (name → body) to the explorer's one-request upload,
// declaring hashes in the same order.
func (f *stagedFixture) formUpload(t *testing.T, names []string, bodies [][]byte, hashes []string) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	require.NoError(t, mw.WriteField("path", "main://"))
	for _, h := range hashes {
		require.NoError(t, mw.WriteField("hash[]", h))
	}
	for i, name := range names {
		part, err := mw.CreateFormFile("file[]", name)
		require.NoError(t, err)
		_, err = part.Write(bodies[i])
		require.NoError(t, err)
	}
	require.NoError(t, mw.Close())
	resp, err := f.client.Post(f.srv.URL+"/api/files/manager?action=upload", mw.FormDataContentType(), &buf)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func (f *stagedFixture) row(t *testing.T, rel string) *model.Node {
	t.Helper()
	n, err := f.store.GetNodeByPath(context.Background(), f.storage.ID, pathkey.Hash(f.storage.ID, rel))
	require.NoError(t, err)
	return n
}

func (f *stagedFixture) disk(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.rootDir, name))
	require.NoError(t, err)
	return string(b)
}

func declared(b string) string { return "sha256:" + sha256Hex([]byte(b)) }

func TestChecksum_OneRequestUpload(t *testing.T) {
	f := newStagedFixture(t)

	code, out := f.formUpload(t, []string{"a.txt"}, [][]byte{[]byte("one")}, nil)
	require.Equal(t, http.StatusOK, code, "%v", out)
	require.Equal(t, sha256Hex([]byte("one")), f.row(t, "a.txt").SHA256, "recorded without being declared")

	code, out = f.formUpload(t, []string{"a.txt"}, [][]byte{[]byte("two")}, []string{declared("two")})
	require.Equal(t, http.StatusOK, code, "%v", out)
	require.Equal(t, sha256Hex([]byte("two")), f.row(t, "a.txt").SHA256)

	// A batch with one damaged file: neither is written.
	code, out = f.formUpload(t, []string{"b.txt", "a.txt"}, [][]byte{[]byte("bee"), []byte("thrXe")},
		[]string{declared("bee"), declared("three")})
	require.Equal(t, http.StatusUnprocessableEntity, code, "%v", out)
	require.Equal(t, "CHECKSUM_MISMATCH", out["code"])
	require.Equal(t, "checksum_mismatch", out["error"])
	require.Contains(t, out["message"], "checksum")
	require.Equal(t, "two", f.disk(t, "a.txt"))
	require.NoFileExists(t, filepath.Join(f.rootDir, "b.txt"))
	require.Equal(t, sha256Hex([]byte("two")), f.row(t, "a.txt").SHA256)

	code, out = f.formUpload(t, []string{"a.txt"}, [][]byte{[]byte("x")}, []string{"sha256:nope"})
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, "CHECKSUM_INVALID", out["code"])
	require.Equal(t, "two", f.disk(t, "a.txt"))
}

// A part that arrives damaged is refused at once and takes no place; sent
// again it lands, and the file is whole.
func TestChecksum_AStagedPart(t *testing.T) {
	f := newStagedFixture(t)
	src := randomBytes(4096 + 10)
	total := int64(len(src))
	code, begun := f.begin(t, map[string]any{"path": "main://", "name": "p.bin", "size": total, "chunk_size": 4096})
	require.Equal(t, http.StatusOK, code)
	id := begun["id"].(string)

	put := func(start, end int64, body []byte, hash string) (int, map[string]any) {
		req, err := http.NewRequest(http.MethodPut, f.srv.URL+"/api/files/upload/"+id+"?hash="+url.QueryEscape(hash), bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, total))
		resp, err := f.client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		out := map[string]any{}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return resp.StatusCode, out
	}
	damaged := bytes.Clone(src[:4096])
	damaged[7] ^= 1
	sum := "sha256:" + sha256Hex(src[:4096])
	code, out := put(0, 4096, damaged, sum)
	require.Equal(t, http.StatusBadRequest, code, "%v", out)
	require.Equal(t, "CHECKSUM_MISMATCH", out["code"])
	_, st := f.status(t, id)
	require.EqualValues(t, 0, num(st["offset"]))

	code, out = put(0, 4096, src[:4096], sum)
	require.Equal(t, http.StatusOK, code, "%v", out)
	code, out = put(4096, total, src[4096:], "sha256:"+sha256Hex(src[4096:]))
	require.Equal(t, http.StatusOK, code, "%v", out)
	code, committed := f.commit(t, id)
	require.Equal(t, http.StatusAccepted, code, "%v", committed)
	require.Equal(t, "ok", f.waitForOp(t, num(committed["op_id"])))
	require.Equal(t, sha256Hex(src), f.row(t, "p.bin").SHA256)
	require.Equal(t, string(src), f.disk(t, "p.bin"))
}

func TestChecksum_AgentUpload(t *testing.T) {
	f := newStagedFixture(t)
	tok := testutil.NewAPIToken(t, f.store, f.userID, "read,write")
	up := func(content, hash string) (int, map[string]any) {
		resp := aiReq(t, f.client, http.MethodPost, f.srv.URL+"/api/ai/upload", tok,
			map[string]any{"path": "main://note.txt", "content": content, "hash": hash})
		defer resp.Body.Close()
		var out map[string]any
		testutil.ReadJSON(t, resp, &out)
		return resp.StatusCode, out
	}
	code, out := up("first", declared("first"))
	require.Equal(t, http.StatusOK, code, "%v", out)
	require.Equal(t, sha256Hex([]byte("first")), out["entry"].(map[string]any)["sha256"])

	code, out = up("second", declared("sec0nd"))
	require.Equal(t, http.StatusUnprocessableEntity, code, "%v", out)
	require.Equal(t, "CHECKSUM_MISMATCH", out["code"])
	require.Equal(t, "first", f.disk(t, "note.txt"))

	// An upload ticket: the refused transfer leaves the ticket good.
	info, code := mintTicket(t, f.client, f.srv.URL, tok, map[string]any{"path": "main://ticket.txt"})
	require.Equal(t, http.StatusOK, code)
	at := info["url"].(string)
	at = f.srv.URL + at[strings.Index(at, "/u/"):]
	for _, sent := range []struct {
		body string
		code int
	}{{"dam4ged", http.StatusUnprocessableEntity}, {"whole", http.StatusOK}} {
		resp := putNoAuth(t, f.client, at+"?hash="+url.QueryEscape(declared("whole")), sent.body)
		body := readBody(t, resp)
		require.Equal(t, sent.code, resp.StatusCode, "%v", body)
	}
	require.Equal(t, "whole", f.disk(t, "ticket.txt"))
}

// Files unpacked from an archive go through the same door as any other write.
func TestChecksum_ExtractedFiles(t *testing.T) {
	f := newStagedFixture(t)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("in.txt")
	require.NoError(t, err)
	_, err = w.Write([]byte("inside"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	code, out := f.formUpload(t, []string{"a.zip"}, [][]byte{buf.Bytes()}, nil)
	require.Equal(t, http.StatusOK, code, "%v", out)
	tok := testutil.NewAPIToken(t, f.store, f.userID, "read,write")
	resp := aiReq(t, f.client, http.MethodPost, f.srv.URL+"/api/ai/unzip", tok, map[string]any{"src": "main://a.zip", "dest": "main://out"})
	body := readBody(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode, "%v", body)
	require.Equal(t, sha256Hex([]byte("inside")), f.row(t, "out/in.txt").SHA256)
}

// A file changed on the disk behind filex shows no digest, and says why.
func TestChecksum_AFileChangedOutsideSaysOutdated(t *testing.T) {
	f := newStagedFixture(t)
	code, _ := f.formUpload(t, []string{"a.txt"}, [][]byte{[]byte("one")}, nil)
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, os.WriteFile(filepath.Join(f.rootDir, "a.txt"), []byte("changed"), 0o600))
	at := time.Now().Add(time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(filepath.Join(f.rootDir, "a.txt"), at, at))

	n := f.row(t, "a.txt")
	require.NoError(t, f.store.UpdateNodeMeta(context.Background(), n.ID, 7, "", n.Etag, at), "what a scan does")
	n = f.row(t, "a.txt")
	require.Empty(t, n.SHA256)
	require.Equal(t, model.DigestOutdated, n.SHA256State)

	code, out := doJSON(t, f.client, http.MethodGet, f.srv.URL+"/api/files/manager?action=index&path="+url.QueryEscape("main://"), nil)
	require.Equal(t, http.StatusOK, code)
	files, _ := out["files"].([]any)
	require.NotEmpty(t, files, "%v", out)
	entry := files[0].(map[string]any)
	require.Equal(t, "outdated", entry["sha256_state"], "%v", entry)
	require.NotContains(t, entry, "sha256")
}
