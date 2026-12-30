package cliclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Issue #195: when is a file still the one that was read?
func TestFileVersion_Same(t *testing.T) {
	at := time.UnixMilli(1_790_000_000_250)
	asked := func(v FileVersion, after time.Duration) FileVersion {
		v.Asked = v.ModTime.Add(after).Truncate(time.Second)
		return v
	}
	exact := FileVersion{Size: 5, ModTime: at, Exact: true}
	coarse := FileVersion{Size: 5, ModTime: at.Truncate(time.Second)}
	s3 := FileVersion{Size: 5, ModTime: at.Truncate(time.Second), Exact: true}
	arriving := exact
	arriving.Transfer = "a1"
	arrived := exact
	arrived.ModTime = at.Add(time.Minute)
	other := arriving
	other.Transfer = "b2"
	for _, c := range []struct {
		name          string
		v, now        FileVersion
		same, forSure bool
	}{
		{"one date to the millisecond", exact, exact, true, true},
		{"another size", exact, FileVersion{Size: 6, ModTime: at, Exact: true}, false, false},
		{"a millisecond later", exact, FileVersion{Size: 5, ModTime: at.Add(time.Millisecond), Exact: true}, false, false},
		{"an older server, right after the save", coarse, coarse, true, false},
		{"an older server, later", asked(coarse, 10*time.Second), coarse, true, true},
		{"a listing's date and an older server's", exact, coarse, true, false},
		{"a storage with whole seconds, right after", asked(s3, time.Second), s3, true, false},
		{"a storage with whole seconds, later", asked(s3, 10*time.Second), s3, true, true},
		{"the upload still arriving", arriving, arriving, true, true},
		{"the upload arrived", arriving, arrived, true, false},
		{"another upload arriving", arriving, func() FileVersion { o := other; o.ModTime = arrived.ModTime; return o }(), false, false},
	} {
		if got := c.v.Same(c.now); got != c.same {
			t.Errorf("%s: Same = %v", c.name, got)
		}
		if got := c.v.SameForSure(c.now); got != c.forSure {
			t.Errorf("%s: SameForSure = %v", c.name, got)
		}
	}
}

// The bytes' own name says that a file is the same one under another date, and
// says nothing where one of the two has none.
func TestFileVersion_SameBytes(t *testing.T) {
	v := FileVersion{Size: 5, Content: "9e107d9d372bb6826bd81d3542a419d6"}
	for _, c := range []struct {
		name string
		now  FileVersion
		same bool
	}{
		{"dated anew", FileVersion{Size: 5, ModTime: time.Unix(9, 0), Content: v.Content}, true},
		{"other bytes", FileVersion{Size: 5, Content: "e4d909c290d0fb1ca068ffaddf22cbd0"}, false},
		{"another size", FileVersion{Size: 6, Content: v.Content}, false},
		{"not known now", FileVersion{Size: 5}, false},
	} {
		if got := v.SameBytes(c.now); got != c.same {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if (FileVersion{Size: 5}).SameBytes(FileVersion{Size: 5}) {
		t.Error("two versions nobody named the bytes of are not known to be the same")
	}
}

// serveFile answers downloads of one file the way the server does.
func serveFile(t *testing.T, body string, version string) (*Client, *[]string) {
	t.Helper()
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges = append(ranges, r.Header.Get("Range"))
		if version != "" {
			w.Header().Set("X-Filex-Version", version)
		}
		http.ServeContent(w, r, "f", time.UnixMilli(1_790_000_000_250), readSeeker(body))
	}))
	t.Cleanup(srv.Close)
	return New(Conn{URL: srv.URL, Token: "t"}), &ranges
}

func readSeeker(s string) io.ReadSeeker { return io.NewSectionReader(readerAt(s), 0, int64(len(s))) }

type readerAt string

func (r readerAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(r)) {
		return 0, io.EOF
	}
	n := copy(p, r[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func TestVersion_AsksForOneByte(t *testing.T) {
	ctx := context.Background()
	c, ranges := serveFile(t, "hello", "5:1790000000250")
	v, err := c.Version(ctx, "docs://f")
	if err != nil || v.String() != "5:1790000000250" || v.Expect() != v.String() {
		t.Fatalf("version = %v (%q), %v", v, v.Expect(), err)
	}
	if len(*ranges) != 1 || (*ranges)[0] != "bytes=-1" {
		t.Errorf("asked %v", *ranges)
	}
	// A server before 0.72 names no version, and nothing may be uploaded
	// against a date it did not say.
	c, _ = serveFile(t, "hello", "")
	if v, err = c.Version(ctx, "docs://f"); err != nil || v.String() != "5:1790000000000" || v.Expect() != "" {
		t.Errorf("an older server: %v (%q), %v", v, v.Expect(), err)
	}
}

// GitHub #216: a server from 0.76.1 on answers with the headers alone.
func TestVersion_AnswerWithoutABody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Filex-Version-Only") == "" {
			t.Error("the bytes were asked for too")
		}
		w.Header().Set("X-Filex-Version", "5:1790000000250")
		w.Header().Set("X-Filex-Content", "etag")
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	v, err := New(Conn{URL: srv.URL, Token: "t"}).Version(context.Background(), "docs://f")
	if err != nil || v.Size != 5 || v.Expect() != "5:1790000000250" || v.Content != "etag" || v.Asked.IsZero() {
		t.Fatalf("version = %+v, %v", v, err)
	}
}

func TestReadRangeOf_IsOfThatVersion(t *testing.T) {
	ctx := context.Background()
	c, _ := serveFile(t, "hello", "5:1790000000250")
	v, err := c.Version(ctx, "docs://f")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := c.ReadRangeOf(ctx, "docs://f", 1, 3, v); err != nil || string(b) != "ell" {
		t.Errorf("read %q, %v", b, err)
	}
	was := v
	was.ModTime = was.ModTime.Add(-time.Second)
	b, err := c.ReadRangeOf(ctx, "docs://f", 1, 3, was)
	var changed *VersionChangedError
	if b != nil || !errors.As(err, &changed) || changed.Now.String() != v.String() {
		t.Errorf("another version: %q, %v", b, err)
	}
}
