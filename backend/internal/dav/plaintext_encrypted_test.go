package dav

// Inside an end-to-end encrypted folder WebDAV takes what is encrypted and
// nothing else (the maintainer's decision, task #632): a file written there as
// it is lay readable among files that are not. Before a byte is sent where the
// request already says so - the LOCK and the empty PUT a program on Windows
// opens a file with - and by the first bytes of the content everywhere else.

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2e"
)

const sealedBytes = "filexe2e\x01ciphertext"

// encryptedDrive is depo with an encrypted folder the catalogue has not met,
// holding a sealed file and one written there in the clear before.
func encryptedDrive(t *testing.T) (*winDrive, func(rel string) string) {
	t.Helper()
	d := newWinDrive(t)
	for rel, body := range map[string]string{
		"Gizli/.filex-e2e.json": `{"v":2}`, "Gizli/alt/sealed.docx": sealedBytes, "Gizli/left.docx": oldReport,
		"Baska/.filex-e2e.json": `{"v":2}`, "plain/a.txt": "a", "plain/b.txt": "b", "sealed/a.bin": sealedBytes, "sealed/sub/b.bin": sealedBytes, "one.fxe": "filexfxe\x01",
	} {
		p := filepath.Join(d.root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	return d, func(rel string) string {
		b, err := os.ReadFile(filepath.Join(d.root, filepath.FromSlash(rel)))
		if err != nil {
			return "missing"
		}
		return string(b)
	}
}

func TestPlaintextIntoAnEncryptedFolderIsRefused(t *testing.T) {
	d, at := encryptedDrive(t)
	to := func(rel string) map[string]string {
		return map[string]string{"Destination": "/dav/depo/" + rel, "Overwrite": "T"}
	}
	for _, c := range []struct {
		method, rel, body string
		hdr               map[string]string
	}{
		{"LOCK", "Gizli/new.docx", lockBody, nil},
		{"LOCK", "Gizli/left.docx", lockBody, nil},
		{http.MethodPut, "Gizli/new.docx", "", nil},
		{http.MethodPut, "Gizli/new.docx", newReport, nil},
		{http.MethodPut, "Gizli/alt/sealed.docx", newReport, nil},
		{http.MethodPut, "Gizli/alt/sealed.docx", "", nil},
		{http.MethodPut, "Gizli/left.docx", newReport, nil},
		{http.MethodPut, "Gizli/fake.fxe", newReport, nil},
		{"MOVE", "report.docx", "", to("Gizli/report.docx")},
		{"MOVE", "report.docx", "", to("Gizli/left.docx")},
		{"COPY", "report.docx", "", to("Gizli/alt/sealed.docx")},
		{"MOVE", "plain", "", to("Gizli/plain")},
		{"COPY", "plain", "", to("Gizli/plain")},
		{"MOVE", "Gizli/left.docx", "", to("Baska/left.docx")},
	} {
		status, text := d.ask(c.method, c.rel, c.body, c.hdr)
		assert.Equal(t, http.StatusForbidden, status, "%s %s %v: %s", c.method, c.rel, c.hdr, text)
		assert.Contains(t, text, "encrypted", "%s %s: the refusal says why", c.method, c.rel)
	}
	assert.Equal(t, sealedBytes, at("Gizli/alt/sealed.docx"))
	assert.Equal(t, oldReport, at("Gizli/left.docx"))
	assert.Equal(t, "missing", at("Gizli/new.docx"))
	assert.Equal(t, "missing", at("Gizli/fake.fxe"))
	d.unharmed("moved in")
	assert.Equal(t, "a", at("plain/a.txt"))
}

// A PUT that announces no length is judged by its first bytes all the same.
func TestPlaintextIntoAnEncryptedFolder_Chunked(t *testing.T) {
	d, at := encryptedDrive(t)
	for body, want := range map[string]int{newReport: http.StatusForbidden, sealedBytes: http.StatusCreated} {
		req, err := http.NewRequest(http.MethodPut, d.ha.srv.URL+"/dav/depo/Gizli/chunked.bin", iotest{strings.NewReader(body)})
		require.NoError(t, err)
		req.SetBasicAuth(permUser, permPass)
		req.ContentLength = -1
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, want, resp.StatusCode)
	}
	assert.Equal(t, sealedBytes, at("Gizli/chunked.bin"), "nothing of the content went missing in the look at it")
}

// What is encrypted already goes in as it did: a sealed file under any name, a
// `.fxe`, the key file, the file of a long name, folders of those, and a copy
// of a whole encrypted folder or vault put back file by file. So do renames
// inside the folder, deletes, and everything outside it.
func TestWhatIsEncryptedStillGoesIn(t *testing.T) {
	d, at := encryptedDrive(t)
	long := strings.Repeat("A", 43) + e2e.SidecarSuffix
	name := strings.Repeat("x", 30)
	to := func(rel string) map[string]string {
		return map[string]string{"Destination": "/dav/depo/" + rel, "Overwrite": "T"}
	}
	for _, c := range []struct {
		method, rel, body string
		hdr               map[string]string
	}{
		{http.MethodPut, "Gizli/new.docx", sealedBytes, nil},
		{http.MethodPut, "Gizli/alt/sealed.docx", sealedBytes + "2", nil},
		{http.MethodPut, "Gizli/x.fxe", "", nil},
		{http.MethodPut, "Gizli/x.fxe", "filexfxe\x01x", nil},
		{http.MethodPut, "Gizli/" + long, "a long name", nil},
		{http.MethodPut, "Gizli/" + name, "", nil},
		{http.MethodPut, "Gizli/" + name, sealedBytes, nil},
		{http.MethodPut, "Gizli/.filex-e2e.json", `{"v":2}`, nil},
		{"LOCK", "Gizli/alt/sealed.docx", lockBody, nil},
		{"MKCOL", "Gizli/folder", "", nil},
		{"MOVE", "Gizli/left.docx", "", to("Gizli/folder/left.docx")},
		{"MOVE", "sealed", "", to("Gizli/sealed")},
		{"COPY", "one.fxe", "", to("Gizli/one.fxe")},
		{"COPY", "Gizli/alt/sealed.docx", "", to("Baska/sealed.docx")},
		{http.MethodDelete, "Gizli/new.docx", "", nil},
		{"MKCOL", "Yedek", "", nil},
		{http.MethodPut, "Yedek/.filex-e2e.json", `{"v":3}`, nil},
		{"MKCOL", "Yedek/v", "", nil},
		{"MKCOL", "Yedek/v/idx", "", nil},
		{http.MethodPut, "Yedek/" + e2e.VaultIndexPath(1), "", nil},
		{http.MethodPut, "Yedek/" + e2e.VaultIndexPath(1), "filexvlt\x01", nil},
		{http.MethodPut, "outside.txt", newReport, nil},
	} {
		status, text := d.ask(c.method, c.rel, c.body, c.hdr)
		assert.Less(t, status, 300, "%s %s %v: %s", c.method, c.rel, c.hdr, text)
	}
	assert.Equal(t, sealedBytes, at("Gizli/sealed/sub/b.bin"))
	assert.Equal(t, sealedBytes+"2", at("Gizli/alt/sealed.docx"))
	assert.Equal(t, "filexvlt\x01", at("Yedek/"+e2e.VaultIndexPath(1)))
}

// An encrypted folder with a readable file in it does not go into another one,
// whether or not the catalogue knows it is encrypted; without one it does.
func TestAnEncryptedFolderIntoAnother_TakesNoReadableFileAlong(t *testing.T) {
	d, at := encryptedDrive(t)
	to := func(rel string) map[string]string {
		return map[string]string{"Destination": "/dav/depo/" + rel, "Overwrite": "F"}
	}
	require.Equal(t, http.StatusCreated, d.do("MKCOL", "Ic", "", nil))
	require.Equal(t, http.StatusCreated, d.do(http.MethodPut, "Ic/.filex-e2e.json", `{"v":2}`, nil))
	require.Equal(t, http.StatusCreated, d.do(http.MethodPut, "Ic/a.docx", sealedBytes, nil))
	require.NoError(t, os.WriteFile(filepath.Join(d.root, "Ic", "left.docx"), []byte(oldReport), 0o644))
	for _, method := range []string{"COPY", "MOVE"} {
		status, text := d.ask(method, "Ic", "", to("Gizli/Ic"))
		assert.Equal(t, http.StatusForbidden, status, "%s: %s", method, text)
	}
	assert.Equal(t, oldReport, at("Ic/left.docx"))
	assert.Equal(t, "missing", at("Gizli/Ic/left.docx"))
	require.NoError(t, os.Remove(filepath.Join(d.root, "Ic", "left.docx")))
	assert.Equal(t, http.StatusCreated, d.do("MOVE", "Ic", "", to("Gizli/Ic")))
	assert.Equal(t, sealedBytes, at("Gizli/Ic/a.docx"))
}

// A lock on a folder that is there writes nothing. On a free name it makes a
// file, and that is still refused.
func TestAFolderInsideAnEncryptedFolderMayBeLocked(t *testing.T) {
	d, _ := encryptedDrive(t)
	status, held := d.lock("Gizli/alt")
	assert.Equal(t, http.StatusOK, status)
	d.unlock("Gizli/alt", held)
	status, _ = d.lock("Gizli/yeni")
	assert.Equal(t, http.StatusForbidden, status)
}
