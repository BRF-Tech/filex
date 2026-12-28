// Package enccopy asks the one question that matters of a copy of an
// end-to-end encrypted folder: does it open with the folder's password?
//
// A folder's key file is hidden from the people-facing listings, so a program
// that copies what a listing names can bring every sealed file and leave the
// key behind: a backup nobody can open, found out on the day it is needed
// (task #641). Each door a copy is taken through has a test that seeds a
// folder, copies ONLY what that door lists, and calls Opens.
//
// For tests alone, and under e2edecrypt so that TestNothingButTheCLIImportsTheDecryptor
// refuses it to server code like the decryptor itself.
package enccopy

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// Password opens the folder Seed makes.
const Password = "correct horse battery staple"

var plain = map[string]string{
	"report.txt":         "q3 numbers",
	"contracts/acme.txt": "signed",
}

// Seed writes an encrypted folder at dir, which must not exist: its key file,
// two sealed files, names encrypted too.
func Seed(t testing.TB, dir string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "plain")
	for rel, body := range plain {
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	job, err := e2edecrypt.OpenEncrypt(src, e2edecrypt.EncryptTreeOptions{Out: dir, Names: true})
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if _, err := job.Create(Password); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if _, err := job.Run(context.Background(), nil); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
}

// Put writes one copied file at rel ("/"-separated) below dir.
func Put(t testing.TB, dir, rel string, body []byte) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Opens fails the test unless the copy (a folder, or a .zip of one) decrypts
// with Password into what Seed encrypted.
func Opens(t testing.TB, copied string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "opened")
	if _, err := e2edecrypt.DecryptTree(copied, e2edecrypt.OpenOptions{Out: out}, Password, false); err != nil {
		t.Fatalf("the copy does not open with the folder's password: %v", err)
	}
	for rel, want := range plain {
		got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Fatalf("%s in the opened copy: %q, %v", rel, got, err)
		}
	}
}
