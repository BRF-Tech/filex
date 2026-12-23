package handlers_test

// A staged (resumable) upload pins its storage by id at Begin, under the
// tenant scope, and is driven for up to the staging TTL afterwards. Every
// later call asks the caller's tenant again: a storage the platform operator
// moved to another tenant mid-upload takes no more chunks and no commit.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mtStagedBegin(t *testing.T, f *mtFix, c *http.Client, dir, name string, size int64) string {
	t.Helper()
	buf, _ := json.Marshal(map[string]any{"path": dir, "name": name, "size": size})
	resp, err := c.Post(f.URL+"/api/files/upload/begin", "application/json", bytes.NewReader(buf))
	require.NoError(t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	require.Equal(t, http.StatusOK, resp.StatusCode, "begin: %v", out)
	id, _ := out["id"].(string)
	require.NotEmpty(t, id)
	return id
}

func mtStagedPut(t *testing.T, f *mtFix, c *http.Client, id string, body []byte) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, f.URL+"/api/files/upload/"+id, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(body)-1, len(body)))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func mtStagedCommit(t *testing.T, f *mtFix, c *http.Client, id string) (int, map[string]any) {
	t.Helper()
	resp, err := c.Post(f.URL+"/api/files/upload/"+id+"/commit", "application/json", nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestStagedUploadTenant_AStorageMovedMidUploadTakesNoMore(t *testing.T) {
	payload := []byte("alpha's staged bytes")
	size := int64(len(payload))

	t.Run("control: nothing moved, chunk and commit are taken", func(t *testing.T) {
		f := newMTFix(t, true)
		id := mtStagedBegin(t, f, f.A, "alpha://docs", "kept.bin", size)
		code, out := mtStagedPut(t, f, f.A, id, payload)
		require.Equal(t, http.StatusOK, code, "%v", out)
		code, out = mtStagedCommit(t, f, f.A, id)
		assert.Equal(t, http.StatusAccepted, code, "%v", out)
	})

	t.Run("moved before the chunk", func(t *testing.T) {
		f := newMTFix(t, true)
		ctx := context.Background()
		id := mtStagedBegin(t, f, f.A, "alpha://docs", "moved.bin", size)

		require.NoError(t, f.Store.UnlinkProviderStorage(ctx, f.ProvA, f.StA.ID))
		require.NoError(t, f.Store.LinkProviderStorage(ctx, f.ProvB, f.StA.ID))

		code, out := mtStagedPut(t, f, f.A, id, payload)
		assert.Equal(t, http.StatusNotFound, code, "a chunk for a storage that is bravo's now: %v", out)
		assert.Equal(t, "upload not found", out["error"])
		code, out = mtStagedCommit(t, f, f.A, id)
		assert.Equal(t, http.StatusNotFound, code, "%v", out)
	})

	t.Run("moved between the last chunk and the commit", func(t *testing.T) {
		f := newMTFix(t, true)
		ctx := context.Background()
		id := mtStagedBegin(t, f, f.A, "alpha://docs", "late.bin", size)
		code, out := mtStagedPut(t, f, f.A, id, payload)
		require.Equal(t, http.StatusOK, code, "%v", out)

		require.NoError(t, f.Store.UnlinkProviderStorage(ctx, f.ProvA, f.StA.ID))
		require.NoError(t, f.Store.LinkProviderStorage(ctx, f.ProvB, f.StA.ID))

		code, out = mtStagedCommit(t, f, f.A, id)
		assert.Equal(t, http.StatusNotFound, code, "a commit into a storage that is bravo's now: %v", out)
		assert.Equal(t, "upload not found", out["error"])
		assert.Empty(t, fileContent(t, f.RootA, "docs/late.bin"), "nothing written")
	})
}

// onRead runs `then` before the reader's first byte is handed over.
type onRead struct {
	io.Reader
	then func()
}

func (r *onRead) Read(p []byte) (int, error) {
	if r.then != nil {
		r.then()
		r.then = nil
	}
	return r.Reader.Read(p)
}

// The same upload in an operating system's own protocol asks the tenant at
// every step: the start, the offset, the rest of the file, the cancel.
func TestResumableUploadTenant_EveryStepAsksIt(t *testing.T) {
	const file = "alpha's own bytes"
	ask := func(t *testing.T, f *mtFix, c *http.Client, method, target string, body io.Reader, head ...string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, f.URL+target, body)
		require.NoError(t, err)
		for i := 0; i+1 < len(head); i += 2 {
			req.Header.Set(head[i], head[i+1])
		}
		resp, err := c.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp
	}
	at := func(dir, name string) string {
		return "/api/files/upload/resumable?" + url.Values{"path": {dir}, "name": {name}}.Encode()
	}
	begin := func(t *testing.T, f *mtFix, name string) string {
		t.Helper()
		resp := ask(t, f, f.A, http.MethodPost, at("alpha://docs", name), strings.NewReader(file[:5]),
			"Upload-Complete", "?0", "Upload-Length", strconv.Itoa(len(file)))
		require.Equal(t, http.StatusCreated, resp.StatusCode)
		return resp.Header.Get("Location")
	}
	move := func(t *testing.T, f *mtFix) {
		t.Helper()
		require.NoError(t, f.Store.UnlinkProviderStorage(context.Background(), f.ProvA, f.StA.ID))
		require.NoError(t, f.Store.LinkProviderStorage(context.Background(), f.ProvB, f.StA.ID))
	}
	rest := func(t *testing.T, f *mtFix, c *http.Client, loc string) int {
		return ask(t, f, c, http.MethodPatch, loc, strings.NewReader(file[5:]), "Upload-Offset", "5", "Upload-Complete", "?1").StatusCode
	}

	t.Run("control: its own tenant finishes it", func(t *testing.T) {
		f := newMTFix(t, true)
		loc := begin(t, f, "own.txt")
		require.Equal(t, http.StatusNoContent, ask(t, f, f.A, http.MethodHead, loc, nil).StatusCode)
		require.Equal(t, http.StatusCreated, rest(t, f, f.A, loc))
	})

	t.Run("another tenant neither starts one here nor drives one", func(t *testing.T) {
		f := newMTFix(t, true)
		require.Equal(t, http.StatusNotFound,
			ask(t, f, f.B, http.MethodPost, at("alpha://docs", "in.txt"), strings.NewReader(file), "Upload-Complete", "?1").StatusCode)
		assert.Empty(t, fileContent(t, f.RootA, "docs/in.txt"))

		loc := begin(t, f, "mine.txt")
		require.Equal(t, http.StatusNotFound, ask(t, f, f.B, http.MethodHead, loc, nil).StatusCode)
		require.Equal(t, http.StatusNotFound, rest(t, f, f.B, loc))
		require.Equal(t, http.StatusNotFound, ask(t, f, f.B, http.MethodDelete, loc, nil).StatusCode)
		require.Equal(t, http.StatusCreated, rest(t, f, f.A, loc), "and the owner's upload is as it was")
	})

	t.Run("a storage that is another tenant's now", func(t *testing.T) {
		f := newMTFix(t, true)
		loc := begin(t, f, "moved.txt")
		move(t, f)
		require.Equal(t, http.StatusNotFound, ask(t, f, f.A, http.MethodHead, loc, nil).StatusCode)
		require.Equal(t, http.StatusNotFound, rest(t, f, f.A, loc))
		require.Equal(t, http.StatusNotFound, ask(t, f, f.A, http.MethodDelete, loc, nil).StatusCode)
		require.Equal(t, http.StatusNotFound,
			ask(t, f, f.A, http.MethodPost, at("alpha://docs", "again.txt"), strings.NewReader(file), "Upload-Complete", "?1").StatusCode)
		assert.Empty(t, fileContent(t, f.RootA, "docs/moved.txt"))
		assert.Empty(t, fileContent(t, f.RootA, "docs/again.txt"))
	})

	t.Run("moved while the last bytes arrive", func(t *testing.T) {
		f := newMTFix(t, true)
		loc := begin(t, f, "late.txt")
		body := &onRead{Reader: strings.NewReader(file[5:]), then: func() {
			time.Sleep(300 * time.Millisecond) // the request is past its first check
			move(t, f)
		}}
		resp := ask(t, f, f.A, http.MethodPatch, loc, body, "Upload-Offset", "5", "Upload-Complete", "?1")
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
		assert.Empty(t, fileContent(t, f.RootA, "docs/late.txt"), "nothing written")
	})

	t.Run("suspended while the last bytes arrive", func(t *testing.T) {
		f := newMTFix(t, true)
		loc := begin(t, f, "shut.txt")
		body := &onRead{Reader: strings.NewReader(file[5:]), then: func() {
			time.Sleep(300 * time.Millisecond)
			p, err := f.Store.GetProvider(context.Background(), f.ProvA)
			require.NoError(t, err)
			p.Enabled = false
			require.NoError(t, f.Store.UpdateProvider(context.Background(), p))
		}}
		resp := ask(t, f, f.A, http.MethodPatch, loc, body, "Upload-Offset", "5", "Upload-Complete", "?1")
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
		assert.Empty(t, fileContent(t, f.RootA, "docs/shut.txt"), "nothing written")
	})
}
