package cloudfiles

import (
	"bytes"
	"errors"
	"math/rand"
	"testing"
)

func TestClampRange(t *testing.T) {
	cases := []struct {
		name              string
		off, length, size int64
		wantOff, wantLen  int64
		wantErr           bool
	}{
		{"whole file by CF_EOF", 0, -1, 10000, 0, 10000, false},
		{"length past the end", 4096, 1 << 30, 10000, 4096, 10000 - 4096, false},
		{"exact range", 4096, 8192, 1 << 20, 4096, 8192, false},
		{"empty file", 0, -1, 0, 0, 0, false},
		{"offset at the end", 8192, -1, 8192, 8192, 0, false},
		{"unaligned offset", 100, 10, 10000, 0, 0, true},
		{"offset past the end", 16384, 10, 10000, 0, 0, true},
		{"negative offset", -4096, 10, 10000, 0, 0, true},
		{"negative size", 0, 10, -1, 0, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			off, n, err := clampRange(c.off, c.length, c.size)
			if c.wantErr {
				if err == nil {
					t.Fatalf("clampRange(%d, %d, %d) = %d, %d, nil; want an error", c.off, c.length, c.size, off, n)
				}
				return
			}
			if err != nil || off != c.wantOff || n != c.wantLen {
				t.Fatalf("clampRange(%d, %d, %d) = %d, %d, %v; want %d, %d", c.off, c.length, c.size, off, n, err, c.wantOff, c.wantLen)
			}
		})
	}
}

type transferLog struct {
	got  bytes.Buffer
	offs []int64
	lens []int
	next int64
}

func (l *transferLog) transfer(t *testing.T) func(int64, []byte) error {
	return func(off int64, b []byte) error {
		if off != l.next {
			t.Fatalf("transfer at %d, want %d (out of order or a gap)", off, l.next)
		}
		if off%Alignment != 0 {
			t.Fatalf("transfer at unaligned offset %d", off)
		}
		l.offs = append(l.offs, off)
		l.lens = append(l.lens, len(b))
		l.got.Write(b)
		l.next = off + int64(len(b))
		return nil
	}
}

// Every transfer but the one that ends the file is a whole number of
// alignment units, whatever sizes the provider writes in.
func TestDataWriterAlignsBlocks(t *testing.T) {
	const size = 10<<20 + 123
	src := make([]byte, size)
	rand.New(rand.NewSource(1)).Read(src)

	var log transferLog
	w, err := newDataWriter(0, -1, size, DefaultBlock, log.transfer(t))
	if err != nil {
		t.Fatal(err)
	}
	for p := src; len(p) > 0; {
		n := 1000 + rand.Intn(70000)
		if n > len(p) {
			n = len(p)
		}
		if _, err := w.Write(p[:n]); err != nil {
			t.Fatal(err)
		}
		p = p[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(log.got.Bytes(), src) {
		t.Fatal("transferred bytes differ from the source")
	}
	if want := []int{DefaultBlock, DefaultBlock, size - 2*DefaultBlock}; len(log.lens) != 3 || log.lens[0] != want[0] || log.lens[1] != want[1] || log.lens[2] != want[2] {
		t.Fatalf("transfer lengths %v, want %v", log.lens, want)
	}
	for i, n := range log.lens[:len(log.lens)-1] {
		if n%Alignment != 0 {
			t.Fatalf("transfer %d is %d bytes, not a multiple of %d", i, n, Alignment)
		}
	}
}

func TestDataWriterMiddleRange(t *testing.T) {
	const size = 1 << 20
	var log transferLog
	log.next = 8192
	w, err := newDataWriter(8192, 3*Alignment, size, Alignment, log.transfer(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, 3*Alignment)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if len(log.lens) != 3 || log.got.Len() != 3*Alignment {
		t.Fatalf("transfers %v (%d bytes), want three of %d", log.lens, log.got.Len(), Alignment)
	}
}

func TestDataWriterShort(t *testing.T) {
	var log transferLog
	w, err := newDataWriter(0, -1, 3*Alignment+10, Alignment, log.transfer(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, Alignment+5)); err != nil {
		t.Fatal(err)
	}
	if got := w.Remaining(); got != 2*Alignment+5 {
		t.Fatalf("Remaining = %d, want %d", got, 2*Alignment+5)
	}
	if err := w.Close(); !errors.Is(err, ErrShort) {
		t.Fatalf("Close = %v, want ErrShort", err)
	}
	// What was transferred is the aligned part; the rest is failed from
	// failFrom, which is aligned.
	if w.failFrom() != Alignment {
		t.Fatalf("failFrom = %d, want %d", w.failFrom(), Alignment)
	}
}

func TestDataWriterTooMuch(t *testing.T) {
	var log transferLog
	w, err := newDataWriter(0, Alignment, 1<<20, Alignment, log.transfer(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, Alignment+1)); !errors.Is(err, ErrTooMuch) {
		t.Fatalf("Write = %v, want ErrTooMuch", err)
	}
}

func TestDataWriterEmptyFile(t *testing.T) {
	var log transferLog
	w, err := newDataWriter(0, -1, 0, DefaultBlock, log.transfer(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if len(log.lens) != 0 {
		t.Fatalf("an empty file made %d transfers", len(log.lens))
	}
}

func TestDataWriterRejectsUnalignedBlock(t *testing.T) {
	if _, err := newDataWriter(0, -1, 100, 1000, func(int64, []byte) error { return nil }); err == nil {
		t.Fatal("a block of 1000 bytes was accepted")
	}
}

func TestRootID(t *testing.T) {
	id, err := RootID("filex", "S-1-5-21-1", "acct-3f2a")
	if err != nil || id != "filex!S-1-5-21-1!acct-3f2a" {
		t.Fatalf("RootID = %q, %v", id, err)
	}
	if _, err := RootID("filex", "S-1-5-21-1", "a!b"); err == nil {
		t.Fatal("a '!' in the account part was accepted")
	}
	if _, err := RootID("", "S", "a"); err == nil {
		t.Fatal("an empty provider was accepted")
	}
}

func TestPlaceholderValidate(t *testing.T) {
	if err := (Placeholder{Name: "a", Identity: make([]byte, MaxIdentity)}).validate(); err != nil {
		t.Fatalf("identity of exactly MaxIdentity refused: %v", err)
	}
	if err := (Placeholder{Name: "a", Identity: make([]byte, MaxIdentity+1)}).validate(); err == nil {
		t.Fatal("identity over MaxIdentity accepted")
	}
	if err := (Placeholder{}).validate(); err == nil {
		t.Fatal("placeholder without a name accepted")
	}
}
