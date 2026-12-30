package nfssrv_test

import (
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

// `echo >>` and a program that saves in place send a WRITE into an encrypted
// file that is there. What they write would lie readable in it.
func TestAnEncryptedFileIsNotChangedInPart(t *testing.T) {
	hz := newHarness(t)
	u := hz.user(t, "nfs@example.com")
	read := encryptedMain(t, hz)
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))
	end := int64(len(sealedBytes))
	const p, name = "/kasa/rapor.docx", "kasa/rapor.docx"
	for _, c := range []struct {
		what string
		off  int64
		body string
	}{
		{"a text after it", end, sealedtest.Text}, {"a few bytes after it", end, "x\n"}, {"a zip after it", end, sealedtest.Random("zip", 4000)},
		{"past its end", end + 500, sealedtest.Text}, {"a text in the middle", 100, sealedtest.Text}, {"a few bytes in the middle", 100, "abc"},
		{"another start", 0, sealedtest.File("two", 90)}, {"its last page and more", 100, sealedBytes[100:] + sealedtest.Text},
	} {
		if err := writeAt(t, target, p, c.off, c.body); err == nil {
			t.Errorf("%s was taken", c.what)
		}
		wantFiles(t, read, map[string]string{name: sealedBytes})
	}
	if err := writeAt(t, target, p, 100, sealedBytes[100:]); err != nil {
		t.Errorf("a request that came twice: %v", err)
	}
	if err := writeAt(t, target, "/duz/sealed.bin", end, "x\n"); err != nil {
		t.Errorf("outside: %v", err)
	}
	wantFiles(t, read, map[string]string{name: sealedBytes, "duz/sealed.bin": sealedBytes + "x\n"})
}

// The parts of a copy come in any order, and some twice. A text put after the
// copy, or into it, while filex cannot know that it is finished, is none.
func TestAnEncryptedFileThatIsArriving(t *testing.T) {
	t.Cleanup(nfssrv.SetArrivalStay(time.Second))
	hz := newHarness(t)
	u := hz.user(t, "nfs@example.com")
	read := encryptedMain(t, hz)
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))
	const p, name, part = "/kasa/kopya.bin", "kasa/kopya.bin", 4096
	whole := sealedtest.File("copy", 5*part+50)
	piece := func(i int) (int64, string) { return int64(i * part), whole[i*part : min(len(whole), (i+1)*part)] }
	if _, err := target.Create(p, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{1, 0, 3, 3, 5, 2, 0, 4} {
		off, body := piece(i)
		if err := writeAt(t, target, p, off, body); err != nil {
			t.Fatalf("part %d: %v", i, err)
		}
	}
	wantFiles(t, read, map[string]string{name: whole})
	end := int64(len(whole))
	for what, off := range map[string]int64{"after it": end, "in the middle": 7000, "far after it": end + 9000} {
		if err := writeAt(t, target, p, off, sealedtest.Text); err == nil {
			t.Errorf("a text %s was taken", what)
		}
		wantFiles(t, read, map[string]string{name: whole})
	}
	if err := writeAt(t, target, p, end, "x\n"); err == nil {
		t.Error("a few bytes after it were taken")
	}
	time.Sleep(1200 * time.Millisecond)
	if err := writeAt(t, target, p, end, sealedtest.Random("zip", 9000)); err == nil {
		t.Error("the copy is finished, and more of it was taken")
	}
	// Renamed over: what is there now did not arrive here
	if err := write(target, "/kasa/yeni.bin", otherSealed); err != nil {
		t.Fatal(err)
	}
	if err := target.Rename("/kasa/yeni.bin", p); err != nil {
		t.Fatal(err)
	}
	if err := writeAt(t, target, p, int64(len(otherSealed)), sealedtest.Random("zip", 9000)); err == nil {
		t.Error("more of a renamed file was taken")
	}
	wantFiles(t, read, map[string]string{name: otherSealed})
}
