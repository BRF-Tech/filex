package nfssrv_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nfsclient "github.com/willscott/go-nfs-client/nfs"

	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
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

// Into an encrypted folder an NFS mount writes what is encrypted and nothing
// else. A file is made empty and filled later there, so the empty one is let
// be, and goes away again when its content was refused; a file with content is
// not emptied.
func TestOnlyWhatIsEncryptedGoesIntoAnEncryptedFolder(t *testing.T) {
	t.Cleanup(nfssrv.SetPlaceholderStay(300 * time.Millisecond))
	hz := newHarness(t)
	u := hz.user(t, "nfs@example.com")
	read := encryptedMain(t, hz)
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))

	if err := write(target, "/kasa/yeni.docx", "PK\x03\x04 readable"); err == nil {
		t.Error("a readable file was written")
	}
	if got := read("kasa/yeni.docx"); got != "" {
		t.Errorf("right after the refusal the file is %q, want empty and still there for the writes under way", got)
	}
	until := time.Now().Add(10 * time.Second)
	for read("kasa/yeni.docx") != "missing" {
		if time.Now().After(until) {
			t.Fatal("the empty file of the refused write stays")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := write(target, "/kasa/rapor.docx", "PK\x03\x04 readable"); err == nil {
		t.Error("a readable file was written over a sealed one")
	}
	const denied = 13 // NFS3ERR_ACCES
	empty := nfsclient.Sattr3{Size: nfsclient.SetSize{SetIt: true, Size: 0}}
	if err := target.Setattr("/kasa/rapor.docx", empty); nfsStatus(err) != denied {
		t.Errorf("emptying a sealed file: %v, want NFS3ERR_ACCES", err)
	}
	if err := write(target, "/duz/tmp", "readable"); err != nil {
		t.Fatal(err)
	}
	if err := target.Rename("/duz/tmp", "/kasa/rapor.docx"); nfsStatus(err) != denied {
		t.Errorf("a readable file renamed over a sealed one: %v, want NFS3ERR_ACCES", err)
	}
	if err := target.Rename("/duz", "/kasa/duz"); nfsStatus(err) != denied {
		t.Errorf("a folder with readable files: %v, want NFS3ERR_ACCES", err)
	}
	if err := write(target, "/adlar/yeni.docx", sealedBytes); nfsStatus(err) != denied {
		t.Errorf("a readable name: %v, want NFS3ERR_ACCES", err)
	}
	if _, err := target.Mkdir("/adlar/yeni", 0o755); err == nil {
		t.Error("a readable folder name was made")
	}
	wantFiles(t, read, map[string]string{
		"kasa/rapor.docx": sealedBytes, "duz/a.txt": "a", "duz/tmp": "readable", "adlar/yeni.docx": "missing",
	})

	for p, body := range map[string]string{
		"kasa/yeni.docx": sealedBytes, "kasa/.filex-e2e.json": `{"v":2,"x":1}`,
		"adlar/" + hiddenName: sealedBytes, "duz/c.txt": "c",
	} {
		if err := write(target, "/"+p, body); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		wantFiles(t, read, map[string]string{p: body})
	}
	if err := target.Rename("/torba", "/kasa/torba"); err != nil {
		t.Error(err)
	}
	if err := target.Setattr("/duz/c.txt", empty); err != nil {
		t.Errorf("outside a file is emptied as ever: %v", err)
	}
	time.Sleep(600 * time.Millisecond)
	wantFiles(t, read, map[string]string{"kasa/yeni.docx": sealedBytes, "duz/c.txt": ""})
}
