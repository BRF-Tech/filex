package smbserve

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"
)

// The client of the Linux kernel, the one here that keeps files in a cache and
// reads ahead as those of Windows and macOS do. It takes root to mount one:
//
//	FILEX_SMB_CIFS=1 go test -run TestWithTheKernelsClient ./internal/smbserve
//
// in a container with --cap-add SYS_ADMIN --security-opt apparmor=unconfined.
func TestWithTheKernelsClient(t *testing.T) {
	if os.Getenv("FILEX_SMB_CIFS") != "1" {
		t.Skip("FILEX_SMB_CIFS is not 1")
	}
	h := newHarness(t)
	account := filepath.Join(t.TempDir(), "account")
	if err := os.WriteFile(account, fmt.Appendf(nil, "username=%s\npassword=%s\n", testUserName, testPassword), 0o600); err != nil {
		t.Fatal(err)
	}
	attach := func(options string) (string, error) {
		dir := t.TempDir()
		out, err := exec.Command("mount", "-t", "cifs", "//127.0.0.1/"+h.share.name, dir,
			// iocharset: without it the kernel's client knows no letter outside
			// its own table, and refuses to make büyük.bin (it wants nls_utf8,
			// on Ubuntu from linux-modules-extra)
			"-o", fmt.Sprintf("port=%d,credentials=%s,iocharset=utf8,%s", h.srv.Port(), account, options)).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		t.Cleanup(func() {
			if out, err := exec.Command("umount", dir).CombinedOutput(); err != nil {
				t.Errorf("umount: %v: %s", err, out)
			}
		})
		return dir, nil
	}
	for _, old := range []string{"vers=2.0", "vers=2.1", "vers=3.0", "vers=3.02", "vers=3.1.1,seal"} {
		if _, err := attach(old); err == nil {
			t.Errorf("%s: it got in", old)
		}
	}
	dir, err := attach("vers=3.1.1,sign")
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(dir, name) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	big := make([]byte, 40<<20+123)
	_, _ = rand.Read(big)
	must(os.WriteFile(at("büyük.bin"), big, 0o600))
	if got, _ := h.share.get("büyük.bin"); !bytes.Equal([]byte(got), big) {
		t.Errorf("%d bytes arrived", len(got))
	}
	if got, err := os.ReadFile(at("büyük.bin")); err != nil || !bytes.Equal(got, big) {
		t.Errorf("%d bytes came back, %v", len(got), err)
	}

	// Names of every alphabet, and the four letters i that only a Turkish
	// reader takes for two pairs
	apart := norm.NFD.String("Çöğüş ayrışık.txt")
	names := []string{"büyük.bin", "İĞŞ ışık.txt", "iğş ışık.txt", "IĞŞ IŞIK.txt", apart}
	for _, name := range names[1:] {
		must(os.WriteFile(at(name), []byte("in "+name), 0o600))
	}
	for _, name := range names[1:] {
		if got, err := os.ReadFile(at(name)); err != nil || string(got) != "in "+name {
			t.Errorf("%q holds %q, %v", name, got, err)
		}
	}
	list, err := os.ReadDir(dir)
	must(err)
	listed := map[string]bool{}
	for _, e := range list {
		listed[e.Name()] = true
	}
	for _, name := range names {
		if !listed[name] {
			t.Errorf("%q is not in the listing %v", name, list)
		}
	}
	must(os.Rename(at(names[1]), at("Işıklı İş.txt")))
	must(os.Remove(at(names[2])))
	if got, _ := h.share.get("Işıklı İş.txt"); got != "in "+names[1] {
		t.Errorf("after the rename: %q", got)
	}
	if got, _ := h.share.get(names[3]); got != "in "+names[3] {
		t.Errorf("%q holds %q after the others went", names[3], got)
	}

	must(os.MkdirAll(at("a/b"), 0o700))
	must(os.WriteFile(at("a/b/new.tmp"), []byte("new"), 0o600))
	must(os.WriteFile(at("a/b/doc"), []byte("old"), 0o600))
	must(os.Rename(at("a/b/new.tmp"), at("a/b/doc")))
	if got, _ := os.ReadFile(at("a/b/doc")); string(got) != "new" {
		t.Errorf("after the rename: %q", got)
	}
	f, err := os.OpenFile(at("a/b/doc"), os.O_RDWR|os.O_APPEND, 0)
	must(err)
	_, err = f.WriteString(" and more")
	must(errors.Join(err, f.Sync(), f.Truncate(5), f.Close()))
	if got, _ := os.ReadFile(at("a/b/doc")); string(got) != "new a" {
		t.Errorf("after the truncate: %q", got)
	}
	if err := os.Remove(at("a")); err == nil {
		t.Error("a folder with something in it was deleted")
	}

	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			name := at(fmt.Sprintf("a/file %03d", i))
			if err := os.WriteFile(name, bytes.Repeat([]byte{byte(i)}, i*100), 0o600); err != nil {
				t.Error(err)
			}
			if got, err := os.ReadFile(name); err != nil || len(got) != i*100 {
				t.Errorf("%s: %d bytes, %v", name, len(got), err)
			}
		})
	}
	wg.Wait()
	n := 0
	must(filepath.WalkDir(at("a"), func(p string, e fs.DirEntry, err error) error {
		if strings.HasPrefix(e.Name(), "file ") {
			n++
		}
		return err
	}))
	if n != 200 {
		t.Errorf("%d of 200 files listed", n)
	}

	// Somebody else's change is seen, whatever the kernel had kept
	h.share.put("a/b/doc", "theirs, and longer")
	h.drive.Changed("a/b/doc")
	eventually(t, "the change is not seen", func() bool {
		got, _ := os.ReadFile(at("a/b/doc"))
		return string(got) == "theirs, and longer"
	})

	// A close that takes long is waited for, and does not hold up the rest
	h.share.onClose = func(string) error { time.Sleep(8 * time.Second); return nil }
	done := make(chan error, 1)
	go func() { done <- os.WriteFile(at("slow"), []byte("x"), 0o600) }()
	time.Sleep(time.Second)
	begun := time.Now()
	if _, err := os.ReadDir(at("a")); err != nil {
		t.Error(err)
	}
	if d := time.Since(begun); d > 5*time.Second {
		t.Errorf("a listing took %v meanwhile", d)
	}
	must(<-done)
	h.share.onClose = nil
	must(os.RemoveAll(at("a")))
	if _, err := os.Stat(at("a")); !os.IsNotExist(err) {
		t.Errorf("err = %v", err)
	}
}
