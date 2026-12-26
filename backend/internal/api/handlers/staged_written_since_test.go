package handlers_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// An upload that was accepted and has not reached the storage, and saves of
// the same file in between. The first save kept the upload's content as a
// version; the transfer then replaced the save's own content, and no version
// held it. A second save kept the upload's content once more, and what the
// first one had written was in no version. The history has each content once,
// in the order they were the file.
func TestStagedCommit_ASaveBeforeTheTransferIsKept(t *testing.T) {
	editor := func(t *testing.T, f *stagedFixture, body string) {
		require.Equal(t, http.StatusOK, f.saveText(t, "main://report.txt", body))
	}
	webdav := func(t *testing.T, f *stagedFixture, body string) {
		require.Less(t, f.davPut(t, "report.txt", body), 300)
	}
	type save = func(t *testing.T, f *stagedFixture, body string)
	for name, saves := range map[string][]save{
		"one save":                       {editor},
		"one save over WebDAV":           {webdav},
		"two saves":                      {editor, editor},
		"two saves over WebDAV":          {webdav, webdav},
		"the editor, then WebDAV, twice": {editor, webdav, editor, webdav},
	} {
		t.Run(name, func(t *testing.T) { savesBeforeTheTransfer(t, saves...) })
	}
}

func savesBeforeTheTransfer(t *testing.T, saves ...func(t *testing.T, f *stagedFixture, body string)) {
	hold := make(chan struct{})
	var armed atomic.Bool
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		withVersions(d)
		inner := d.StorageResolver
		d.StorageResolver = func(id int64) (storage.Driver, error) {
			stack := make([]byte, 16<<10)
			if armed.Load() && strings.Contains(string(stack[:runtime.Stack(stack, false)]), "CommitUpload") {
				<-hold
			}
			return inner(id)
		}
	})
	f.uploadStaged(t, "report.txt", []byte("ONE"))
	armed.Store(true)
	code, out := f.commitStagedRaw(t, "report.txt", []byte("TWO, UPLOADED"))
	require.Equal(t, http.StatusAccepted, code, "%v", out)
	want := []string{"ONE", "TWO, UPLOADED"}
	for i, save := range saves {
		body := fmt.Sprintf("SAVE NUMBER %d%s", i+1, strings.Repeat("!", i))
		save(t, f, body)
		want = append(want, body)
	}
	close(hold)
	require.Equal(t, "ok", f.waitForOp(t, num(out["op_id"])))

	assert.Equal(t, "TWO, UPLOADED", f.content(t, "report.txt"))
	versions := versionsOf(t, f, "report.txt") // newest first
	got := make([]string, len(versions))
	for i, v := range versions {
		got[len(got)-1-i] = readSnapshot(t, f, v)
	}
	assert.Equal(t, want, got)
}

// meeting makes two writes of report.txt meet: once armed, each waits for the
// other just before its bytes go down, or for a moment when it never comes.
type meeting struct {
	mu   sync.Mutex
	n    int
	both chan struct{}
}

type meetingDriver struct {
	storage.Driver
	storage.Deleter
	storage.Copier
	m *meeting
}

func (d meetingDriver) Write(ctx context.Context, rel string, r io.Reader, size int64) error {
	d.m.mu.Lock()
	both := d.m.both
	if both != nil && strings.Trim(rel, "/") == "report.txt" {
		if d.m.n++; d.m.n == 2 {
			close(both)
		}
	} else {
		both = nil
	}
	d.m.mu.Unlock()
	if both != nil {
		select {
		case <-both:
		case <-time.After(500 * time.Millisecond):
		}
	}
	return d.Driver.(storage.Writer).Write(ctx, rel, r, size)
}

// Two saves of one file at the same moment, by two surfaces. Between the
// version of what a write replaces and the write itself the other one could
// land: its content went under a version taken already, was replaced, and was
// in no version.
func TestSaveText_AndAWebDAVPutAtOnceLoseNoContent(t *testing.T) {
	m := &meeting{}
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		inner := d.StorageResolver
		d.StorageResolver = func(id int64) (storage.Driver, error) {
			in, err := inner(id)
			if err != nil {
				return nil, err
			}
			return meetingDriver{Driver: in, Deleter: in.(storage.Deleter), Copier: in.(storage.Copier), m: m}, nil
		}
		withVersions(d)
	})
	f.uploadStaged(t, "report.txt", []byte("first"))
	m.mu.Lock()
	m.both = make(chan struct{})
	m.mu.Unlock()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		assert.Equal(t, http.StatusOK, f.saveText(t, "main://report.txt", "second"))
	}()
	go func() {
		defer wg.Done()
		assert.Less(t, f.davPut(t, "report.txt", "third!"), 300)
	}()
	wg.Wait()
	got := []string{f.content(t, "report.txt")}
	for _, v := range versionsOf(t, f, "report.txt") {
		got = append(got, readSnapshot(t, f, v))
	}
	assert.ElementsMatch(t, []string{"first", "second", "third!"}, got)
}

func (f *stagedFixture) davPut(t *testing.T, name, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, f.srv.URL+"/dav/main/"+name, strings.NewReader(body))
	if !assert.NoError(t, err) {
		return 0
	}
	req.SetBasicAuth(f.adminEml, f.adminPw)
	resp, err := http.DefaultClient.Do(req)
	if !assert.NoError(t, err) {
		return 0
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// content is what the storage holds.
func (f *stagedFixture) content(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.rootDir, name))
	require.NoError(t, err)
	return string(b)
}

type refusingDriver struct {
	storage.Driver
	storage.Deleter
	storage.Copier
	storage.Mover
	refuse func() bool
}

func (d refusingDriver) Write(ctx context.Context, rel string, r io.Reader, size int64) error {
	if strings.Trim(rel, "/") == "report.txt" && d.refuse() {
		return errors.New("the storage takes nothing")
	}
	return d.Driver.(storage.Writer).Write(ctx, rel, r, size)
}

// The transfer of an upload fails after somebody else saved the file: the
// file is still there, as they saved it. Its bytes had been moved into the
// history before the write that failed.
func TestStagedCommit_AFailedTransferLeavesTheSaveBeforeIt(t *testing.T) {
	hold := make(chan struct{})
	var armed, refuse atomic.Bool
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		withVersions(d)
		inner := d.StorageResolver
		d.StorageResolver = func(id int64) (storage.Driver, error) {
			stack := make([]byte, 16<<10)
			if armed.Load() && strings.Contains(string(stack[:runtime.Stack(stack, false)]), "CommitUpload") {
				<-hold
			}
			in, err := inner(id)
			if err != nil {
				return nil, err
			}
			return refusingDriver{Driver: in, Deleter: in.(storage.Deleter), Copier: in.(storage.Copier), Mover: in.(storage.Mover), refuse: refuse.Load}, nil
		}
	})
	f.uploadStaged(t, "report.txt", []byte("ONE"))
	armed.Store(true)
	code, out := f.commitStagedRaw(t, "report.txt", []byte("TWO, UPLOADED"))
	require.Equal(t, http.StatusAccepted, code, "%v", out)
	require.Equal(t, http.StatusOK, f.saveText(t, "main://report.txt", "THREE, SAVED"))
	refuse.Store(true)
	close(hold)
	require.Equal(t, "failed", f.waitForOp(t, num(out["op_id"])))
	require.FileExists(t, filepath.Join(f.rootDir, "report.txt"), "the failed transfer took the file away")
	assert.Equal(t, "THREE, SAVED", f.content(t, "report.txt"))
}

// "Only over the version I saw" is asked again when the write that was running
// is over, on every door that takes the condition.
func TestExpect_IsAskedOnceTheOtherWriteIsOver(t *testing.T) {
	ctx := context.Background()
	for name, send := range map[string]func(t *testing.T, f *stagedFixture, expect string) func() int{
		"the text editor": func(t *testing.T, f *stagedFixture, expect string) func() int {
			body := `{"path":"main://report.txt","content":"mine","expect":"` + expect + `"}`
			return func() int { return f.post(t, "/api/files/save-text", "application/json", body) }
		},
		"an upload": func(t *testing.T, f *stagedFixture, expect string) func() int {
			var buf strings.Builder
			mw := multipart.NewWriter(&buf)
			require.NoError(t, mw.WriteField("path", "main://"))
			require.NoError(t, mw.WriteField("expect", expect))
			part, err := mw.CreateFormFile("file[]", "report.txt")
			require.NoError(t, err)
			_, _ = io.WriteString(part, "mine")
			require.NoError(t, mw.Close())
			return func() int {
				return f.post(t, "/api/files/manager?action=upload", mw.FormDataContentType(), buf.String())
			}
		},
		"an upload in parts": func(t *testing.T, f *stagedFixture, expect string) func() int {
			code, begun := f.begin(t, map[string]any{"path": "main://", "name": "report.txt", "size": 4})
			require.Equal(t, http.StatusOK, code, "%v", begun)
			id := begun["id"].(string)
			code, put := f.putChunk(t, id, 0, 4, 4, []byte("mine"))
			require.Equal(t, http.StatusOK, code, "%v", put)
			return func() int {
				return f.post(t, "/api/files/upload/"+id+"/commit?expect="+url.QueryEscape(expect), "application/json", "")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStagedFixtureWith(t, withVersions)
			f.uploadStaged(t, "report.txt", []byte("first"))
			n, err := f.store.GetNodeByPath(ctx, f.storage.ID, pathkey.Hash(f.storage.ID, "report.txt"))
			require.NoError(t, err)
			require.NotNil(t, n.BackendMtime)
			request := send(t, f, fmt.Sprintf("%d:%d", n.Size, n.BackendMtime.UnixMilli()))

			done, err := writehook.Turn(ctx, f.storage.ID, "report.txt")
			require.NoError(t, err)
			defer done()
			answered := make(chan int, 1)
			go func() { answered <- request() }()
			select {
			case code := <-answered:
				t.Fatalf("it did not wait for the write that was running: %d", code)
			case <-time.After(300 * time.Millisecond):
			}
			theirs := []byte("somebody else's")
			at := time.Now().Add(5 * time.Second)
			file := filepath.Join(f.rootDir, "report.txt")
			require.NoError(t, os.WriteFile(file, theirs, 0o644))
			require.NoError(t, os.Chtimes(file, at, at))
			require.NoError(t, f.store.UpdateNodeMeta(ctx, n.ID, int64(len(theirs)), n.Mime, "", at))
			done()
			assert.Equal(t, http.StatusPreconditionFailed, <-answered)
			assert.Equal(t, string(theirs), f.content(t, "report.txt"))
			assert.Empty(t, versionsOf(t, f, "report.txt"), "a version for a write that did not happen")
		})
	}
}

// An upload on its way to the storage is the file already: the content before
// it, which the storage still holds, answers no condition.
func TestExpect_NotTheContentAnUploadIsReplacing(t *testing.T) {
	ctx := context.Background()
	f := newStagedFixtureWith(t, withVersions)
	f.uploadStaged(t, "report.txt", []byte("first"))
	n, err := f.store.GetNodeByPath(ctx, f.storage.ID, pathkey.Hash(f.storage.ID, "report.txt"))
	require.NoError(t, err)
	before := fmt.Sprintf("%d:%d", n.Size, n.BackendMtime.UnixMilli())
	landed, err := writehook.Land(ctx, f.storage.ID, "report.txt")
	require.NoError(t, err)
	defer landed()
	code, out := f.commitStagedRaw(t, "report.txt", []byte("a new one"))
	require.Equal(t, http.StatusAccepted, code, "%v", out)

	code, begun := f.begin(t, map[string]any{"path": "main://", "name": "report.txt", "size": 4})
	require.Equal(t, http.StatusOK, code, "%v", begun)
	id := begun["id"].(string)
	code, put := f.putChunk(t, id, 0, 4, 4, []byte("mine"))
	require.Equal(t, http.StatusOK, code, "%v", put)
	assert.Equal(t, http.StatusPreconditionFailed,
		f.post(t, "/api/files/upload/"+id+"/commit?expect="+url.QueryEscape(before), "application/json", ""))
	landed()
	require.Equal(t, "ok", f.waitForOp(t, num(out["op_id"])))
}

func (f *stagedFixture) post(t *testing.T, at, contentType, body string) int {
	t.Helper()
	resp, err := f.client.Post(f.srv.URL+at, contentType, strings.NewReader(body))
	if !assert.NoError(t, err) {
		return 0
	}
	defer resp.Body.Close()
	return resp.StatusCode
}
