package s3api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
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

// Into an encrypted folder the S3 endpoint takes what is encrypted and nothing
// else: AccessDenied with the reason, what was there left as it was, and a
// multipart upload refused at its first part.
func TestOnlyWhatIsEncryptedGoesIntoAnEncryptedFolder(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	read := encryptedMain(t, hz)
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const at = "https://s3.filex.test/main/"
	refused := func(what string, code int, body string) {
		t.Helper()
		if code != http.StatusForbidden || !strings.Contains(body, "AccessDenied") || !strings.Contains(body, "filex encrypt") {
			t.Errorf("%s = %d %s", what, code, body)
		}
	}
	for _, c := range [][2]string{
		{"kasa/yeni.docx", "PK\x03\x04 readable"}, {"kasa/yeni.docx", "abc"}, {"kasa/yeni.docx", ""},
		{"kasa/rapor.docx", "PK\x03\x04 readable"}, {"kasa/rapor.docx", ""},
		{"adlar/yeni.docx", sealedBytes}, {"adlar/yeni/" + hiddenName, sealedBytes}, {"adlar/yeni/", ""},
	} {
		rec := hz.put(t, key, at+c[0], []byte(c[1]))
		refused("PUT "+c[0], rec.Code, rec.Body.String())
	}
	rec := hz.copy(t, key, at+"kasa/rapor.docx", "/main/duz/a.txt")
	refused("a copy over a sealed file", rec.Code, rec.Body.String())
	id := initiate(t, hz, key, at+"kasa/parca.bin")
	rec = uploadPart(t, hz, key, at+"kasa/parca.bin", id, 1, []byte("readable part"))
	refused("part 1", rec.Code, rec.Body.String())
	wantFiles(t, read, map[string]string{
		"kasa/rapor.docx": sealedBytes, "kasa/yeni.docx": "missing", "kasa/parca.bin": "missing", "adlar/yeni.docx": "missing",
	})

	for p, body := range map[string]string{
		"kasa/yeni.docx": sealedBytes, "kasa/rapor.docx": otherSealed, "kasa/.filex-e2e.json": `{"v":2,"x":1}`,
		"adlar/" + hiddenName: sealedBytes, "duz/c.txt": "c",
	} {
		if rec := hz.put(t, key, at+p, []byte(body)); rec.Code != http.StatusOK {
			t.Errorf("PUT %s = %d %s", p, rec.Code, rec.Body.String())
		}
		wantFiles(t, read, map[string]string{p: body})
	}
	if rec := hz.copy(t, key, at+"kasa/kopya.bin", "/main/duz/sealed.bin"); rec.Code != http.StatusOK {
		t.Errorf("copy = %d %s", rec.Code, rec.Body.String())
	}
	whole := sealedtest.File("parts", 5<<20)
	part, end := whole[:5<<20], whole[5<<20:]
	tags := map[int]string{}
	for n, body := range map[int]string{1: part, 2: end} {
		rec := uploadPart(t, hz, key, at+"kasa/parca.bin", id, n, []byte(body))
		if rec.Code != http.StatusOK {
			t.Fatalf("part %d = %d %s", n, rec.Code, rec.Body.String())
		}
		tags[n] = rec.Header().Get("ETag")
	}
	if rec := complete(t, hz, key, at+"kasa/parca.bin", id, tags); rec.Code != http.StatusOK {
		t.Fatalf("complete = %d %s", rec.Code, rec.Body.String())
	}
	wantFiles(t, read, map[string]string{"kasa/parca.bin": whole})
}

// The folder was encrypted while the parts were being sent: completion judges
// the object it puts together.
func TestAnUploadCompletedIntoAFolderEncryptedMeanwhile(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "acik/a.txt", []byte("a"))
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const at = "https://s3.filex.test/main/acik/parca.bin"
	id := initiate(t, hz, key, at)
	rec := uploadPart(t, hz, key, at, id, 1, []byte("readable part"))
	if rec.Code != http.StatusOK {
		t.Fatalf("part = %d %s", rec.Code, rec.Body.String())
	}
	hz.writeFile(t, st, "acik/.filex-e2e.json", []byte(`{"v":2}`))
	done := complete(t, hz, key, at, id, map[int]string{1: rec.Header().Get("ETag")})
	if done.Code != http.StatusForbidden {
		t.Errorf("complete = %d %s", done.Code, done.Body.String())
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "acik", "parca.bin")); err == nil {
		t.Error("the readable object was put together in the encrypted folder")
	}
}

// S3 has no partial write, but a client sends whole objects made by programs
// that know nothing of the encryption: by PUT, in parts, and by copy.
func TestAnEncryptedObjectThatWasChanged(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	read := encryptedMain(t, hz)
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const at = "https://s3.filex.test/main/"
	refused := func(what string, code int) {
		t.Helper()
		if code != http.StatusForbidden {
			t.Errorf("%s = %d", what, code)
		}
		wantFiles(t, read, map[string]string{"kasa/rapor.docx": sealedBytes, "kasa/yeni.bin": "missing"})
	}
	all, fresh := sealedtest.Changed(sealedBytes)
	for what, body := range all {
		refused(what, hz.put(t, key, at+"kasa/rapor.docx", []byte(body)).Code)
	}
	for what, body := range fresh {
		refused("a new object, "+what, hz.put(t, key, at+"kasa/yeni.bin", []byte(body)).Code)
		if rec := hz.put(t, key, at+"duz/yeni.bin", []byte(body)); rec.Code != http.StatusOK {
			t.Errorf("outside, %s = %d", what, rec.Code)
		}
		refused("a copy, "+what, hz.copy(t, key, at+"kasa/yeni.bin", "/main/duz/yeni.bin").Code)
	}
	whole := sealedtest.File("parts", 5<<20)
	middle := whole[:3<<20] + sealedtest.Text + whole[3<<20:]
	for what, parts := range map[string][2]string{
		"text as the last part":   {whole[:5<<20], whole[5<<20:] + sealedtest.Text},
		"text in the middle of 1": {middle[:5<<20+50], middle[5<<20+50:]},
	} {
		id := initiate(t, hz, key, at+"kasa/yeni.bin")
		tags := map[int]string{}
		for n, body := range parts {
			rec := uploadPart(t, hz, key, at+"kasa/yeni.bin", id, n+1, []byte(body))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s, part %d = %d %s", what, n+1, rec.Code, rec.Body.String())
			}
			tags[n+1] = rec.Header().Get("ETag")
		}
		refused(what, complete(t, hz, key, at+"kasa/yeni.bin", id, tags).Code)
	}
}
