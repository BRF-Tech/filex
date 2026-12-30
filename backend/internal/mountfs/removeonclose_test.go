package mountfs

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// The program was told that the file is gone, and the server never heard of it.
func TestRemoveOnClose_SaysWhatIsStillThere(t *testing.T) {
	r := newRig(t)
	r.save("a.txt", "a")
	r.save("b.txt", "b")
	var heard told
	f := r.fs(heard.to)

	r.Hook(func(_ http.ResponseWriter, req *http.Request) bool {
		if req.Method == http.MethodPost {
			panic(http.ErrAbortHandler) // the connection is cut
		}
		return false
	})
	for _, name := range []string{"/a.txt", "/b.txt"} {
		if err := f.RemoveOnClose(context.Background(), name); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if n := heard.all(); len(n) != 1 || !strings.Contains(n[0], "/a.txt was not deleted") {
		t.Errorf("the person was told %q", n)
	}

	r.Hook(nil)
	if err := f.RemoveOnClose(context.Background(), "/a.txt"); err != nil {
		t.Error(err)
	}
	if n := heard.all(); len(n) != 1 {
		t.Errorf("told of a file that is gone: %q", n)
	}
}
