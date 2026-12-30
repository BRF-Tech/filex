package oslitter

import (
	"errors"
	"io"
	"io/fs"
	"testing"
)

func TestIs(t *testing.T) {
	for name, want := range map[string]bool{
		"/a/.DS_Store": true, "/a/._plan.docx": true, "thumbs.db": true, "/Desktop.INI": true,
		".filex-trial-ab": true,
		"/a/plan.docx":    false, "/.DS_Store/plan.docx": false, ".ds_store.txt": false, "~$plan.docx": false,
	} {
		if Is(name) != want {
			t.Errorf("Is(%q) = %v", name, !want)
		}
	}
}

func TestAFileIsWrittenReadMovedAndRemoved(t *testing.T) {
	s := New(nil)
	w := s.Create("/a/.DS_Store", true)
	if _, err := io.WriteString(w, "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt([]byte("J"), 0); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(s.Open("a/.DS_Store"))
	if err != nil || string(b) != "Jello" {
		t.Fatalf("%q, %v", b, err)
	}
	if in := s.In("/a"); len(in) != 1 || in[0].Name() != ".DS_Store" || in[0].Size() != 5 {
		t.Fatalf("in the folder: %v", in)
	}
	if s.Rename("/a", "/b") {
		t.Error("a folder is not a file here")
	}
	if _, ok := s.Read("/b/.DS_Store"); !ok {
		t.Error("it did not go with its folder")
	}
	if !s.Rename("/b/.DS_Store", "/b/._x") || !s.Remove("/b/._x") || s.Remove("/b/._x") {
		t.Error("a file is renamed, and removed once")
	}
	if s.total != 0 {
		t.Errorf("%d bytes are counted with nothing left", s.total)
	}
}

func TestTheyTakeNoMoreThanTheirShareOfMemory(t *testing.T) {
	s := New(nil)
	if err := s.Create("/Thumbs.db", true).Truncate(fileMax + 1); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("one file: %v", err)
	}
	var err error
	for i := 0; i <= allMax/fileMax && err == nil; i++ {
		err = s.Create("/._"+string(rune('a'+i)), true).Truncate(fileMax)
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("all of them: %v", err)
	}
}
