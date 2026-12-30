package cliclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A file whose content is shorter than it is on the server: the version's name
// and its precondition are the server's length, whatever a program is told.
func TestFileVersion_Stored(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_123)
	content := FileVersion{Size: 10, Stored: 123, ModTime: at, Exact: true, Content: "x"}
	file := FileVersion{Size: 123, ModTime: at, Exact: true, Content: "x"}
	if content.String() != "123:1700000000123" || content.Expect() != file.Expect() {
		t.Errorf("named %s, expects %s", content, content.Expect())
	}
	if !content.Same(file) || !content.SameBytes(file) {
		t.Error("the same version, told two ways")
	}
	if other := (FileVersion{Size: 10, ModTime: at, Exact: true}); content.Same(other) {
		t.Error("a file of 10 bytes is another one")
	}
	st := (&ListResult{}).stat(ListEntry{Type: "file", Size: 10, Stored: 123, LastModified: at.UnixMilli()})
	if st.Version().Expect() != file.Expect() {
		t.Errorf("a stat expects %s", st.Version().Expect())
	}
}

// What a listing says of encryption reaches the stats made of it.
func TestListStats_SaysWhatIsEncrypted(t *testing.T) {
	var answer map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		b, _ := json.Marshal(answer)
		_, _ = io.WriteString(w, string(b))
	}))
	defer srv.Close()
	c := New(Conn{URL: srv.URL})
	answer = map[string]any{"e2e_root": "docs://f", "files": []map[string]any{
		{"basename": "a.txt", "type": "file", "plaintext": true}, {"basename": "in", "type": "dir", "e2e": true}}}
	list, err := c.ListStats(context.Background(), "docs://f")
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	if a, in := list[0], list[1]; a.E2ERoot != "docs://f" || !a.Plaintext || a.E2E || !in.E2E || in.E2EUnknown {
		t.Errorf("%+v %+v", a, in)
	}
	answer = map[string]any{"e2e_unknown": true, "files": []map[string]any{{"basename": "a.txt", "type": "file"}}}
	st, err := c.StatPath(context.Background(), "docs://f/a.txt")
	if err != nil || !st.E2EUnknown || st.E2ERoot != "" {
		t.Errorf("%+v %v", st, err)
	}
}
