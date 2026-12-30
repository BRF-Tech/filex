package ftpsrv_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// Into an encrypted folder FTPS takes what is encrypted and nothing else, says
// why in the reply, and leaves what was there as it was.
func TestOnlyWhatIsEncryptedGoesIntoAnEncryptedFolder(t *testing.T) {
	hz := newHarness(t)
	hz.user(t, "ftp@example.com")
	read := encryptedMain(t, hz)
	c := hz.mustLogin(t, "ftp@example.com", testPassword)
	refused := func(what string, err error) {
		t.Helper()
		if replyCode(err) != 550 || !strings.Contains(err.Error(), "filex encrypt") {
			t.Errorf("%s: %v, want 550 and what to do", what, err)
		}
	}
	put := func(p, body string) error { return c.Stor("/main/"+p, strings.NewReader(body)) }
	big := strings.Repeat("readable ", 50_000)
	refused("a new file", put("kasa/yeni.docx", "PK\x03\x04 readable"))
	refused("a short one", put("kasa/yeni.docx", "abc"))
	refused("a large one", put("kasa/yeni.docx", big))
	refused("over a sealed file", put("kasa/rapor.docx", "PK\x03\x04 readable"))
	refused("nothing over a sealed file", put("kasa/rapor.docx", ""))
	if err := put("duz/tmp", "readable"); err != nil {
		t.Fatal(err)
	}
	refused("a rename over a sealed file", c.Rename("/main/duz/tmp", "/main/kasa/rapor.docx"))
	refused("a folder with readable files", c.Rename("/main/duz", "/main/kasa/duz"))
	refused("more of a readable file", c.Append("/main/kasa/eski.docx", strings.NewReader("more")))
	refused("a readable name", put("adlar/yeni.docx", sealedBytes))
	refused("a readable folder name", c.MakeDir("/main/adlar/yeni"))
	wantFiles(t, read, map[string]string{
		"kasa/rapor.docx": sealedBytes, "kasa/yeni.docx": "missing", "kasa/eski.docx": "readable before", "duz/a.txt": "a", "adlar/yeni.docx": "missing",
	})

	for p, body := range map[string]string{
		"kasa/yeni.docx": sealedBytes, "kasa/rapor.docx": otherSealed, "kasa/.filex-e2e.json": `{"v":2,"x":1}`,
		"kasa/buyuk.bin": sealedtest.File("big", 450_000), "adlar/" + hiddenName: sealedBytes, "duz/c.txt": "c",
	} {
		if err := put(p, body); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		wantFiles(t, read, map[string]string{p: body})
	}
	if err := c.Rename("/main/torba", "/main/kasa/torba"); err != nil {
		t.Error(err)
	}
}

// APPE, and STOR after REST: a client that knows nothing of the encryption does
// not change an encrypted file in part.
func TestAnEncryptedFileIsNotChangedInPart(t *testing.T) {
	hz := newHarness(t)
	hz.user(t, "ftp@example.com")
	read := encryptedMain(t, hz)
	c := hz.mustLogin(t, "ftp@example.com", testPassword)
	const p = "/main/kasa/rapor.docx"
	refused := func(what string, err error) {
		t.Helper()
		if replyCode(err) != 550 {
			t.Errorf("%s: %v, want 550", what, err)
		}
		wantFiles(t, read, map[string]string{"kasa/rapor.docx": sealedBytes, "kasa/yeni.bin": "missing"})
	}
	refused("APPE of a text", c.Append(p, strings.NewReader(sealedtest.Text)))
	refused("APPE of a few bytes", c.Append(p, strings.NewReader("x\n")))
	refused("REST at the end", c.StorFrom(p, strings.NewReader(sealedtest.Text), uint64(len(sealedBytes))))
	refused("REST in the middle", c.StorFrom(p, strings.NewReader(sealedtest.Text), 100))
	all, fresh := sealedtest.Changed(sealedBytes)
	for what, body := range all {
		refused(what, c.Stor(p, strings.NewReader(body)))
	}
	for what, body := range fresh {
		refused("a new file, "+what, c.Stor("/main/kasa/yeni.bin", strings.NewReader(body)))
	}
	if err := c.StorFrom(p, strings.NewReader(sealedBytes[100:]), 100); err != nil {
		t.Errorf("the rest of the same file: %v", err)
	}
	if err := c.Append("/main/duz/a.txt", strings.NewReader("b")); err != nil {
		t.Errorf("outside: %v", err)
	}
	wantFiles(t, read, map[string]string{"kasa/rapor.docx": sealedBytes, "duz/a.txt": "ab"})
}
