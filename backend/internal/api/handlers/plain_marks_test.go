package handlers_test

// A file that lies in an encrypted folder without being encrypted says so on
// its row (`plaintext: true`, internal/plainmark, #630), wherever the row is
// listed, and no listing opens a file to find out.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/plainmark"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/plainmarktest"
)

// countedReads is a storage that counts the files opened on it, and takes its
// time over each.
type countedReads struct {
	storage.Driver
	opened atomic.Int64
	wait   time.Duration
}

func (d *countedReads) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	d.opened.Add(1)
	time.Sleep(d.wait)
	return d.Driver.Read(ctx, p)
}

type plainRig struct {
	*twoStorageFixture
	drv     *countedReads
	marks   *plainmark.Checker
	folder  *model.Node
	changed chan string
}

func newPlainRig(t *testing.T) *plainRig {
	t.Helper()
	fx := newTwoStorageFixture(t)
	r := &plainRig{twoStorageFixture: fx, drv: &countedReads{Driver: fx.drvA}, changed: make(chan string, 100)}
	plainmarktest.Encrypt(t, fx.store, fx.stA.ID, fx.rootA, "kasa")
	require.NoError(t, fx.store.UpdateStorageSyncCursor(context.Background(), fx.stA.ID, time.Now(), ""))
	var err error
	r.folder, err = fx.store.GetNodeByPath(context.Background(), fx.stA.ID, pathkey.Hash(fx.stA.ID, "/kasa"))
	require.NoError(t, err)
	r.marks = plainmark.New(fx.store, func(int64) (storage.Driver, error) { return r.drv, nil }, 0)
	r.marks.OnChange(func(n *model.Node) { r.changed <- n.Name })
	fx.mh.PlainMarks = r.marks
	return r
}

func (r *plainRig) run(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.marks.Run(ctx, 2) }()
	t.Cleanup(func() { cancel(); <-done })
}

// file puts name into the encrypted folder past filex, and catalogues it.
func (r *plainRig) file(t *testing.T, name, content string) *model.Node {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.rootA, "kasa", name), []byte(content), 0o644))
	return plainmarktest.Row(t, r.store, r.stA.ID, &r.folder.ID, "kasa/"+name, model.NodeTypeFile, int64(len(content)))
}

// marked is the names a listing answer marks. Only `true` is ever sent.
func marked(t *testing.T, rec *httptest.ResponseRecorder) (names []string, rows int) {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Files []map[string]any `json:"files"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	for _, f := range body.Files {
		if v, ok := f["plaintext"]; ok {
			assert.Equal(t, true, v)
			names = append(names, fmt.Sprint(f["basename"]))
		}
	}
	return names, len(body.Files)
}

func (r *plainRig) index(t *testing.T, p string) []string {
	t.Helper()
	names, _ := marked(t, callList(t, r.mh, url.Values{"action": {"index"}, "path": {p}}))
	return names
}

func TestPlainMark_OnlyTheUnencryptedFileOfAnEncryptedFolder(t *testing.T) {
	r := newPlainRig(t)
	r.file(t, "plain.docx", "PK\x03\x04 readable")
	r.file(t, "cipher.docx", plainmarktest.Cipher)
	r.file(t, "single.pdf.fxe", "filexfxe\x01 its own key")
	r.file(t, "empty.txt", "")
	r.file(t, "AAAA.fxl.name", "the full encrypted name")
	require.NoError(t, os.WriteFile(filepath.Join(r.rootA, "open.txt"), []byte("no encrypted folder"), 0o644))
	plainmarktest.Row(t, r.store, r.stA.ID, nil, "open.txt", model.NodeTypeFile, 19)

	require.Empty(t, r.index(t, "alpha://kasa"), "nobody looked yet, and the listing does not wait")
	require.Zero(t, r.drv.opened.Load(), "the listing opened a file")
	r.run(t)
	for _, name := range []string{"plain.docx", "cipher.docx", "single.pdf.fxe", "empty.txt"} {
		plainmarktest.Wait(t, r.store, r.stA.ID, "kasa/"+name)
	}
	assert.ElementsMatch(t, []string{"plain.docx", "empty.txt"}, r.index(t, "alpha://kasa"))
	assert.Empty(t, r.index(t, "alpha://"), "a file outside carries nothing")

	opened := r.drv.opened.Load()
	r.index(t, "alpha://kasa")
	assert.Equal(t, opened, r.drv.opened.Load(), "what is known was looked at again")
	assert.EqualValues(t, 3, opened, "one look per file: the empty one and the name file need none")
	names := []string{<-r.changed, <-r.changed}
	assert.ElementsMatch(t, []string{"plain.docx", "empty.txt"}, names, "the folder is announced when a mark appears")
	assert.Empty(t, r.changed, "and not for ciphertext")
}

// The mark is about the content that was looked at: encrypted in place, the
// file loses it at once, before anybody looks again.
func TestPlainMark_GoesWithTheContentItWasFor(t *testing.T) {
	r := newPlainRig(t)
	n := r.file(t, "a.docx", "readable")
	r.index(t, "alpha://kasa")
	r.run(t)
	plainmarktest.Wait(t, r.store, r.stA.ID, "kasa/a.docx")
	require.Equal(t, []string{"a.docx"}, r.index(t, "alpha://kasa"))

	require.NoError(t, os.WriteFile(filepath.Join(r.rootA, "kasa", "a.docx"), []byte(plainmarktest.Cipher), 0o644))
	require.NoError(t, r.store.UpdateNodeMeta(context.Background(), n.ID, int64(len(plainmarktest.Cipher)), "", "", time.Now()))
	assert.Empty(t, r.index(t, "alpha://kasa"))
	assert.False(t, plainmarktest.Wait(t, r.store, r.stA.ID, "kasa/a.docx").Plain)
	assert.Empty(t, r.index(t, "alpha://kasa"))
}

// A write that leaves size and date as they were is looked at all the same.
func TestPlainMark_AWriteIsAlwaysLookedAt(t *testing.T) {
	r := newPlainRig(t)
	n := r.file(t, "a.docx", plainmarktest.Cipher)
	r.run(t)
	r.index(t, "alpha://kasa")
	require.False(t, plainmarktest.Wait(t, r.store, r.stA.ID, "kasa/a.docx").Plain)

	same := make([]byte, len(plainmarktest.Cipher))
	require.NoError(t, os.WriteFile(filepath.Join(r.rootA, "kasa", "a.docx"), same, 0o644))
	r.marks.OnWritten(context.Background(), r.stA.ID, n, "dav", true)
	select {
	case name := <-r.changed:
		require.Equal(t, "a.docx", name)
	case <-time.After(15 * time.Second):
		t.Fatal("the write was not looked at")
	}
	assert.Equal(t, []string{"a.docx"}, r.index(t, "alpha://kasa"))
}

// Search, Recent / Starred / tags and a file's own row say it too.
func TestPlainMark_OnRowsOutsideTheFolder(t *testing.T) {
	r := newPlainRig(t)
	n := r.file(t, "plain.docx", "readable")
	c := r.file(t, "cipher.docx", plainmarktest.Cipher)
	r.run(t)
	r.index(t, "alpha://kasa")
	plainmarktest.Wait(t, r.store, r.stA.ID, "kasa/plain.docx")
	plainmarktest.Wait(t, r.store, r.stA.ID, "kasa/cipher.docx")

	names, rows := marked(t, callList(t, r.mh, url.Values{"action": {"search"}, "path": {"alpha://"}, "filter": {"docx"}}))
	assert.Equal(t, 2, rows)
	assert.Equal(t, []string{"plain.docx"}, names, "search in the explorer")

	u, err := r.store.CreateUser(context.Background(), "a@example.com", "x", model.RoleAdmin, "en", "")
	require.NoError(t, err)
	as := func(req *http.Request) *http.Request { return req.WithContext(auth.WithUser(req.Context(), u)) }
	for _, node := range []*model.Node{n, c} {
		require.NoError(t, r.store.SetUserNodeMeta(context.Background(), u.ID, node.ID, "last_opened", strconv.FormatInt(time.Now().Unix(), 10)))
	}
	mh := handlers.NewMeta(r.store)
	mh.PlainMarks = r.marks
	rec := httptest.NewRecorder()
	mh.ListRecent(rec, as(httptest.NewRequest("GET", "/api/files/recent", nil)))
	assert.Equal(t, map[string]bool{"plain.docx": true, "cipher.docx": false}, plaintextByName(t, rec), "Recent")

	sh := handlers.NewSearch(nil, r.store)
	sh.PlainMarks = r.marks
	rec = httptest.NewRecorder()
	sh.Search(rec, as(httptest.NewRequest("GET", "/api/files/search?q=docx&storage_id="+strconv.FormatInt(r.stA.ID, 10), nil)))
	assert.Equal(t, map[string]bool{"plain.docx": true, "cipher.docx": false}, plaintextByName(t, rec), "search everywhere")
}

// The agent's rows say it beside `encrypted`: its list, one file, its search.
func TestPlainMark_OnTheAgentsRows(t *testing.T) {
	r := newPlainRig(t)
	r.file(t, "plain.docx", "readable")
	r.file(t, "cipher.docx", plainmarktest.Cipher)
	r.run(t)
	r.index(t, "alpha://kasa")
	plainmarktest.Wait(t, r.store, r.stA.ID, "kasa/plain.docx")
	plainmarktest.Wait(t, r.store, r.stA.ID, "kasa/cipher.docx")

	ai := handlers.NewAI(r.store, func(int64) (storage.Driver, error) { return r.drv, nil }, nil, "")
	ask := func(h http.HandlerFunc, query string) map[string]bool {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", "/api/ai/x?"+query, nil))
		return plaintextByName(t, rec)
	}
	both := map[string]bool{"plain.docx": false, "cipher.docx": false}
	assert.Equal(t, both, ask(ai.List, "path=alpha://kasa"), "not wired: nothing says it")

	ai.AttachPlainMarks(r.marks)
	both["plain.docx"] = true
	opened := r.drv.opened.Load()
	assert.Equal(t, both, ask(ai.List, "path=alpha://kasa"), "list")
	assert.Equal(t, both, ask(ai.Search, "path=alpha://&q=docx"), "search")
	assert.Equal(t, map[string]bool{"plain.docx": true}, ask(ai.Info, "path=alpha://kasa/plain.docx"), "info")
	assert.Equal(t, map[string]bool{"cipher.docx": false}, ask(ai.Info, "path=alpha://kasa/cipher.docx"), "info of ciphertext")
	assert.Equal(t, opened, r.drv.opened.Load(), "an answer opened a file")
}

// plaintextByName reads every object with a name in an answer, whatever the
// answer calls its list.
func plaintextByName(t *testing.T, rec *httptest.ResponseRecorder) map[string]bool {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	out := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if name, ok := x["name"].(string); ok && x["type"] == "file" {
				out[name] = x["plaintext"] == true
			}
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(body)
	return out
}

// Five thousand files nobody looked at, on a storage that takes 20 ms to open
// one: the listing answers without opening any.
func TestPlainMark_AListingOf5000FilesOpensNone(t *testing.T) {
	r := newPlainRig(t)
	r.drv.wait = 20 * time.Millisecond
	for i := range 5000 {
		name := fmt.Sprintf("f%04d.docx", i)
		plainmarktest.Row(t, r.store, r.stA.ID, &r.folder.ID, "kasa/"+name, model.NodeTypeFile, 100)
	}
	list := func() time.Duration {
		best := time.Hour
		for range 5 {
			at := time.Now()
			_, rows := marked(t, callList(t, r.mh, url.Values{"action": {"index"}, "path": {"alpha://kasa"}}))
			best = min(best, time.Since(at))
			require.Equal(t, 5000, rows)
		}
		return best
	}
	with := list()
	require.Zero(t, r.drv.opened.Load(), "the listing opened files")
	r.mh.PlainMarks = nil
	without := list()
	t.Logf("5000 files: %v with the marks, %v without", with, without)
	assert.Less(t, with, without*2+100*time.Millisecond)
}
