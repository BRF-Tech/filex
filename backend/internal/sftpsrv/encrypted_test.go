package sftpsrv_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"

	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

var sealedBytes, otherSealed = sealedtest.File("one", 40), sealedtest.File("two", 40)

// encryptedMain is storage main with an encrypted folder (kasa), one whose
// names are encrypted too (adlar) and a readable one, none of them in the
// catalogue; read answers a file's bytes, "missing" for none.
func encryptedMain(t *testing.T, hz *harness) (read func(rel string) string) {
	t.Helper()
	st := hz.storage(t, "main")
	for rel, body := range map[string]string{
		"kasa/.filex-e2e.json": `{"v":2}`, "kasa/rapor.docx": sealedBytes, "kasa/eski.docx": "readable before",
		"adlar/.filex-e2e.json": `{"v":3,"req":["names"],"names":{"alg":"x"}}`,
		"duz/a.txt":             "a", "duz/b.txt": "b", "duz/sealed.bin": sealedBytes, "torba/x.bin": sealedBytes,
	} {
		hz.writeFile(t, st, rel, []byte(body))
	}
	root := hz.rootOf(t, st)
	return func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "missing"
		}
		return string(b)
	}
}

func wantFiles(t *testing.T, read func(string) string, want map[string]string) {
	t.Helper()
	for rel, body := range want {
		if got := read(rel); got != body {
			t.Errorf("%s = %q, want %q", rel, got, body)
		}
	}
}

var hiddenName = strings.Repeat("Ab3_", 10)

// Into an encrypted folder SFTP takes what is encrypted and nothing else, says
// why, and leaves what was there as it was.
func TestOnlyWhatIsEncryptedGoesIntoAnEncryptedFolder(t *testing.T) {
	hz := newHarness(t)
	hz.user(t, "sftp@example.com")
	read := encryptedMain(t, hz)
	cl := hz.mustDial(t, "sftp@example.com", testPassword)

	refused := func(what string, err error) {
		t.Helper()
		var st *sftp.StatusError
		if !errors.Is(err, os.ErrPermission) && (!errors.As(err, &st) || st.FxCode() != sftp.ErrSSHFxPermissionDenied) {
			t.Errorf("%s: %v, want permission denied", what, err)
			return
		}
		if errors.As(err, &st) && !strings.Contains(st.Error(), "filex encrypt") {
			t.Errorf("%s: %v does not say what to do", what, err)
		}
	}
	big := strings.Repeat("readable ", 50_000)
	refused("a new file", putFile(cl, "/main/kasa/yeni.docx", "PK\x03\x04 readable"))
	refused("a short one", putFile(cl, "/main/kasa/yeni.docx", "abc"))
	refused("an empty one", putFile(cl, "/main/kasa/yeni.docx", ""))
	refused("a large one", putFile(cl, "/main/kasa/yeni.docx", big))
	refused("over a sealed file", putFile(cl, "/main/kasa/rapor.docx", "PK\x03\x04 readable"))
	refused("nothing over a sealed file", putFile(cl, "/main/kasa/rapor.docx", ""))
	// A program that writes beside the file and renames over it.
	if err := putFile(cl, "/main/duz/tmp", "readable"); err != nil {
		t.Fatal(err)
	}
	refused("a rename over a sealed file", cl.PosixRename("/main/duz/tmp", "/main/kasa/rapor.docx"))
	refused("a folder with readable files", cl.Rename("/main/duz", "/main/kasa/duz"))
	refused("a readable name", putFile(cl, "/main/adlar/yeni.docx", sealedBytes))
	refused("a readable folder name", cl.Mkdir("/main/adlar/yeni"))
	wantFiles(t, read, map[string]string{
		"kasa/rapor.docx": sealedBytes, "kasa/yeni.docx": "missing", "duz/a.txt": "a", "duz/tmp": "readable", "adlar/yeni.docx": "missing",
	})

	for p, body := range map[string]string{
		"kasa/yeni.docx": sealedBytes, "kasa/rapor.docx": otherSealed, "kasa/.filex-e2e.json": `{"v":2,"x":1}`,
		"kasa/buyuk.bin": sealedtest.File("big", 450_000), "adlar/" + hiddenName: sealedBytes, "duz/c.txt": "c",
	} {
		if err := putFile(cl, "/main/"+p, body); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		wantFiles(t, read, map[string]string{p: body})
	}
	for _, mv := range [][2]string{{"torba", "kasa/torba"}, {"kasa/eski.docx", "kasa/eski2.docx"}, {"kasa/eski2.docx", "duz/eski.docx"}} {
		if err := cl.Rename("/main/"+mv[0], "/main/"+mv[1]); err != nil {
			t.Errorf("%v: %v", mv, err)
		}
	}
	if err := cl.Mkdir("/main/kasa/yeni klasör"); err != nil {
		t.Error(err)
	}
}

// Added to, written into, resumed: a client that knows nothing of the
// encryption does not change an encrypted file in part.
func TestAnEncryptedFileIsNotChangedInPart(t *testing.T) {
	hz := newHarness(t)
	hz.user(t, "sftp@example.com")
	read := encryptedMain(t, hz)
	cl := hz.mustDial(t, "sftp@example.com", testPassword)
	at := func(p string, flags int, off int64, body string) error {
		f, err := cl.OpenFile(p, flags)
		if err != nil {
			return err
		}
		_, err = f.WriteAt([]byte(body), off)
		return errors.Join(err, f.Close())
	}
	const p = "/main/kasa/rapor.docx"
	end := int64(len(sealedBytes))
	for what, err := range map[string]error{
		"append":            at(p, os.O_WRONLY|os.O_APPEND, 0, sealedtest.Text),
		"append at the end": at(p, os.O_WRONLY|os.O_CREATE, end, sealedtest.Text),
		"the middle":        at(p, os.O_RDWR, 100, sealedtest.Text),
		"a resume":          at(p, os.O_WRONLY, end-9, sealedBytes[end-9:]),
	} {
		if err == nil {
			t.Errorf("%s was taken", what)
		}
		wantFiles(t, read, map[string]string{"kasa/rapor.docx": sealedBytes})
	}
	all, fresh := sealedtest.Changed(sealedBytes)
	for what, body := range all {
		if err := putFile(cl, p, body); err == nil {
			t.Errorf("%s was taken", what)
		}
		wantFiles(t, read, map[string]string{"kasa/rapor.docx": sealedBytes})
	}
	for what, body := range fresh {
		if err := putFile(cl, "/main/kasa/yeni.bin", body); err == nil {
			t.Errorf("a new file, %s, was taken", what)
		}
		if err := putFile(cl, "/main/duz/yeni.bin", body); err != nil {
			t.Errorf("outside, %s: %v", what, err)
		}
		if err := cl.PosixRename("/main/duz/yeni.bin", p); err == nil {
			t.Errorf("a rename of %s was taken", what)
		}
		wantFiles(t, read, map[string]string{"kasa/rapor.docx": sealedBytes, "kasa/yeni.bin": "missing"})
	}
}
