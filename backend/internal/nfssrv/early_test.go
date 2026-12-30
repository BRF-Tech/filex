package nfssrv_test

import (
	"bytes"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	nfsclient "github.com/willscott/go-nfs-client/nfs"

	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

// writeAt sends one WRITE of what at off, to a file that is there.
func writeAt(t *testing.T, target *nfsclient.Target, p string, off int64, what string) error {
	t.Helper()
	f, err := target.OpenFile(p, 0o644)
	if err != nil {
		t.Fatalf("open %s: %v", p, err)
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	_, err = f.Write([]byte(what))
	return err
}

func missingSoon(t *testing.T, read func(string) string, rel string) {
	t.Helper()
	for until := time.Now().Add(10 * time.Second); read(rel) != "missing"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("%s stays: %q", rel, read(rel))
		}
	}
}

// A client sends the parts of a file in any order: Linux sent the second
// megabyte of a copy first in one copy of five, and the copy of an encrypted
// file into its folder failed with "Input/output error".
func TestAnEncryptedFileWhoseStartComesLast(t *testing.T) {
	t.Cleanup(nfssrv.SetPlaceholderStay(300 * time.Millisecond))
	t.Cleanup(nfssrv.SetEarlyStay(time.Second))
	hz := newHarness(t)
	u := hz.user(t, "nfs@example.com")
	read := encryptedMain(t, hz)
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))
	create := func(p string) {
		t.Helper()
		if _, err := target.Create(p, 0o644); err != nil {
			t.Fatalf("create %s: %v", p, err)
		}
	}

	long := sealedtest.File("parts", 400)
	const p, name = "/kasa/İĞŞ ışık.fxe", "kasa/İĞŞ ışık.fxe"
	create(p)
	for _, part := range []struct {
		off  int64
		what string
	}{{100, long[100:]}, {60, long[60:100]}} {
		if err := writeAt(t, target, p, part.off, part.what); err != nil {
			t.Fatalf("the part at %d: %v", part.off, err)
		}
		if got := read(name); got != "" {
			t.Fatalf("stored before its start is known: %q", got)
		}
	}
	if err := writeAt(t, target, p, 0, long[:60]); err != nil {
		t.Fatal(err)
	}
	if read(name) != long {
		t.Errorf("%q, want %q", read(name), long)
	}

	// What turns out to be readable is refused, and so is what comes after
	create("/kasa/duz.txt")
	if err := writeAt(t, target, "/kasa/duz.txt", 10, "readable"); err != nil {
		t.Fatal(err)
	}
	for _, off := range []int64{0, 18} {
		if err := writeAt(t, target, "/kasa/duz.txt", off, "a readable"); err == nil {
			t.Errorf("the readable part at %d was taken", off)
		}
	}
	missingSoon(t, read, "kasa/duz.txt")

	// A copy that was cut off before its start came leaves nothing
	create("/kasa/yarim.fxe")
	if err := writeAt(t, target, "/kasa/yarim.fxe", 10, "ciphertext"); err != nil {
		t.Fatal(err)
	}
	missingSoon(t, read, "kasa/yarim.fxe")

	// Outside, a file is written from any end
	create("/duz/son.txt")
	if err := writeAt(t, target, "/duz/son.txt", 3, "def"); err != nil {
		t.Fatal(err)
	}
	if got := read("duz/son.txt"); got != "\x00\x00\x00def" {
		t.Errorf("%q", got)
	}
}

// Linux with nconnect=4 sends the parts of one file over four connections at
// once. Each WRITE read the whole file and wrote it back, and the copy came out
// with other content and no error.
func TestPartsSentAtOnceAreAllThere(t *testing.T) {
	hz := newHarness(t)
	u := hz.user(t, "nfs@example.com")
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "büyük.bin", nil)
	export := hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"})

	const connections, parts, size = 4, 8, 64 << 10
	want := make([]byte, connections*parts*size)
	for i := range want {
		want[i] = byte(i/size) + 1
	}
	var wg sync.WaitGroup
	for c := range connections {
		target := hz.mustMount(t, export)
		wg.Go(func() {
			for i := range parts {
				off := (i*connections + c) * size
				if err := writeAt(t, target, "/büyük.bin", int64(off), string(want[off:off+size])); err != nil {
					t.Errorf("the part at %d: %v", off, err)
				}
			}
		})
	}
	wg.Wait()
	got, err := os.ReadFile(hz.rootOf(t, st) + "/büyük.bin")
	if err != nil || !bytes.Equal(got, want) {
		bad := 0
		for i := 0; i < len(want); i += size {
			if i+size > len(got) || !bytes.Equal(got[i:i+size], want[i:i+size]) {
				bad++
			}
		}
		t.Errorf("%d of %d parts are lost, %v", bad, connections*parts, err)
	}
}
