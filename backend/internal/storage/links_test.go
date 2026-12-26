package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two storages at one place are one text, however each was written down; two
// places are two.
func TestPlace(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	same := func(driver, a, b string, want bool) {
		t.Helper()
		if got := Place(driver, []byte(a)) == Place(driver, []byte(b)); got != want {
			t.Errorf("%s: %s and %s: same = %v, want %v (%q, %q)", driver, a, b, got, want, Place(driver, []byte(a)), Place(driver, []byte(b)))
		}
	}
	same("local", `{"path":"`+dir+`"}`, `{"root":"`+dir+`/x/../"}`, true)
	same("local", `{"path":"`+dir+`"}`, `{"path":"`+dir+`/x"}`, false)
	same("s3", `{"endpoint":"https://S3.example.com","bucket":"b","prefix":"files/","access_key":"1"}`,
		`{"endpoint":"https://s3.example.com:443/","bucket":"b","prefix":"/files","access_key":"2"}`, true)
	same("s3", `{"bucket":"b","prefix":"files"}`, `{"bucket":"c","prefix":"files"}`, false)
	same("s3", `{"bucket":"b","prefix":"files"}`, `{"bucket":"b","prefix":"files2"}`, false)
	same("sftp", `{"host":"NAS","root":"/a/","user":"x"}`, `{"host":"nas","port":22,"remote_path":"a","user":"y"}`, true)
	same("sftp", `{"host":"nas","root":"/a"}`, `{"host":"nas","port":2222,"root":"/a"}`, false)
	same("smb", `{"host":"nas","share":"Files","root":"A"}`, `{"host":"NAS","share":"files","root":"\\a"}`, true)
	same("webdav", `{"url":"https://dav.example.com/dav","root":"a"}`, `{"url":"https://dav.example.com/","root":"dav/a"}`, true)
	same("other", `{"x":1,"y":2}`, `{"y":2,"x":1}`, true)

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.FromSlash(dir), link); err != nil {
		t.Skipf("this host cannot create symlinks: %v", err)
	}
	same("local", `{"path":"`+dir+`"}`, `{"path":"`+filepath.ToSlash(link)+`"}`, true)
	if at := Place("local", []byte(`{"path":"`+dir+`/in"}`)); !strings.HasPrefix(at, Place("local", []byte(`{"path":"`+dir+`"}`))+"/") {
		t.Errorf("a place inside another does not begin with it: %q", at)
	}
	// ⚠ Red on the code before: only a path that is there had its links
	// followed, so a folder not made yet was in another place than its parent.
	same("local", `{"path":"`+dir+`/new/deep"}`, `{"path":"`+filepath.ToSlash(link)+`/new/deep"}`, true)
}
