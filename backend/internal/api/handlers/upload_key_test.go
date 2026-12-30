package handlers_test

// The key an encrypted file was made with (`e2e_key`), compared with the
// folder's key file by both doors of an upload. See plaintext_doors.go.

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

func TestUploadKey(t *testing.T) {
	f := newStagedFixture(t)
	folder := filepath.Join(f.rootDir, "kasa")
	require.NoError(t, os.MkdirAll(folder, 0o755))
	keyFile := func(verify string, id *e2e.KeyID) {
		b, err := json.Marshal(map[string]any{"v": 2, "salt": "c2FsdA==", "verify": verify, "key_id": id})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(folder, ".filex-e2e.json"), b, 0o644))
	}
	content := []byte(sealedtest.File("one", 40))
	answer := func(resp *http.Response, err error) (int, map[string]any) {
		require.NoError(t, err)
		defer resp.Body.Close()
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	small := func(name, key string) (int, map[string]any) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		require.NoError(t, mw.WriteField("path", "main://kasa"))
		if key != "" {
			require.NoError(t, mw.WriteField("e2e_key", key))
		}
		part, err := mw.CreateFormFile("file[]", name)
		require.NoError(t, err)
		_, _ = part.Write(content)
		require.NoError(t, mw.Close())
		return answer(f.client.Post(f.srv.URL+"/api/files/manager?action=upload", mw.FormDataContentType(), &body))
	}
	inParts := func(name, key string) (int, map[string]any) {
		code, begun := f.begin(t, map[string]any{"path": "main://kasa", "name": name, "size": len(content), "chunk_size": 4096})
		require.Equal(t, http.StatusOK, code, "%v", begun)
		id, _ := begun["id"].(string)
		code, put := f.putChunk(t, id, 0, int64(len(content)), int64(len(content)), content)
		require.Equal(t, http.StatusOK, code, "%v", put)
		return answer(f.client.Post(f.srv.URL+"/api/files/upload/"+id+"/commit?e2e_key="+url.QueryEscape(key), "application/json", io.NopCloser(bytes.NewReader(nil))))
	}
	doors := map[string]func(name, key string) (int, map[string]any){"small": small, "in-parts": inParts}
	taken := map[string]int{"small": http.StatusOK, "in-parts": http.StatusAccepted}
	for door, send := range doors {
		keyFile("one", e2e.NewKeyID("folder-key", "one"))
		code, out := send(door+"-same.txt", "folder-key")
		require.Equal(t, taken[door], code, "%s: %v", door, out)

		code, out = send(door+"-other.txt", "the-key-before")
		require.Equal(t, http.StatusConflict, code, "%s: %v", door, out)
		require.Equal(t, "E2E_KEY_CHANGED", out["code"], door)
		require.NotEmpty(t, out["message"], door)
		require.NoFileExists(t, filepath.Join(folder, door+"-other.txt"))

		code, out = send(door+"-silent.txt", "")
		require.Equal(t, taken[door], code, "%s: a program from before says nothing: %v", door, out)

		keyFile("two", e2e.NewKeyID("folder-key", "one"))
		code, out = send(door+"-older.txt", "the-key-before")
		require.Equal(t, taken[door], code, "%s: an id a program from before carried along is nobody's: %v", door, out)
	}
}
