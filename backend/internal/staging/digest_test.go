package staging_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"os"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/staging"
)

func sumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// put stages and places one part of a 4-byte grid.
func put(t *testing.T, a *staging.Area, id string, n int, body []byte) *staging.Manifest {
	t.Helper()
	p, err := a.StagePart(id, n, bytes.NewReader(body), int64(len(body)), true, nil)
	require.NoError(t, err)
	defer p.Discard()
	m, err := a.PlacePart(p)
	require.NoError(t, err)
	return m
}

func TestRunningDigest(t *testing.T) {
	src := []byte("abcdefghij") // parts: abcd efgh ij
	parts := [][]byte{src[:4], src[4:8], src[8:]}
	newUpload := func(t *testing.T) (*staging.Area, string) {
		a := newArea(t)
		id := "dddddddd-1111-2222-3333-444444444444"
		_, err := a.Create(id, int64(len(src)), 4, "")
		require.NoError(t, err)
		return a, id
	}

	t.Run("parts in order: the digest is known at once", func(t *testing.T) {
		a, id := newUpload(t)
		var m *staging.Manifest
		for i, p := range parts {
			m = put(t, a, id, i+1, p)
			if i < len(parts)-1 {
				require.Empty(t, m.SHA256(), "an incomplete upload has no digest")
			}
		}
		require.Equal(t, sumHex(src), m.SHA256())
		again, err := a.Manifest(id)
		require.NoError(t, err)
		require.Equal(t, sumHex(src), again.SHA256(), "the digest survives a restart: it is in the manifest")
	})

	t.Run("a part sent again with the same bytes keeps it", func(t *testing.T) {
		a, id := newUpload(t)
		put(t, a, id, 1, parts[0])
		put(t, a, id, 2, parts[1])
		put(t, a, id, 1, parts[0])
		m := put(t, a, id, 3, parts[2])
		require.Equal(t, sumHex(src), m.SHA256())
	})

	t.Run("a part sent again with other bytes stops it", func(t *testing.T) {
		a, id := newUpload(t)
		put(t, a, id, 1, []byte("ABCD"))
		put(t, a, id, 2, parts[1])
		put(t, a, id, 1, parts[0])
		m := put(t, a, id, 3, parts[2])
		require.True(t, m.Complete())
		require.Empty(t, m.SHA256(), "a digest of bytes the file no longer has")
	})

	t.Run("parts out of order stop it", func(t *testing.T) {
		a, id := newUpload(t)
		put(t, a, id, 2, parts[1])
		put(t, a, id, 1, parts[0])
		m := put(t, a, id, 3, parts[2])
		require.True(t, m.Complete())
		require.Empty(t, m.SHA256())
	})

	t.Run("two parts in flight at once stop it", func(t *testing.T) {
		a, id := newUpload(t)
		put(t, a, id, 1, parts[0])
		// Part 3 begins while part 2 is still arriving.
		p2, err := a.StagePart(id, 2, bytes.NewReader(parts[1]), 4, true, nil)
		require.NoError(t, err)
		p3, err := a.StagePart(id, 3, bytes.NewReader(parts[2]), 2, true, nil)
		require.NoError(t, err)
		_, err = a.PlacePart(p2)
		require.NoError(t, err)
		m, err := a.PlacePart(p3)
		require.NoError(t, err)
		require.True(t, m.Complete())
		require.Empty(t, m.SHA256())
	})

	t.Run("a sealed digest wins", func(t *testing.T) {
		a, id := newUpload(t)
		put(t, a, id, 2, parts[1])
		put(t, a, id, 1, parts[0])
		put(t, a, id, 3, parts[2])
		require.NoError(t, a.SetDigest(id, sumHex(src)))
		m, err := a.Manifest(id)
		require.NoError(t, err)
		require.Equal(t, sumHex(src), m.SHA256())
	})

	t.Run("a file of no bytes", func(t *testing.T) {
		a := newArea(t)
		id := "eeeeeeee-1111-2222-3333-444444444444"
		m, err := a.Create(id, 0, 4, "")
		require.NoError(t, err)
		require.Equal(t, sumHex(nil), m.SHA256())
	})

	t.Run("WritePart does not hash", func(t *testing.T) {
		a, id := newUpload(t)
		var m *staging.Manifest
		for i, p := range parts {
			var err error
			m, err = a.WritePart(id, i+1, bytes.NewReader(p), int64(len(p)))
			require.NoError(t, err)
		}
		require.True(t, m.Complete())
		require.Empty(t, m.SHA256())
	})
}

// A part that was staged and never placed leaves nothing behind.
func TestStagePart_DiscardRemovesTheBytes(t *testing.T) {
	a := newArea(t)
	id := "ffffffff-1111-2222-3333-444444444444"
	_, err := a.Create(id, 4, 4, "")
	require.NoError(t, err)
	p, err := a.StagePart(id, 1, bytes.NewReader([]byte("abcd")), 4, true, nil)
	require.NoError(t, err)
	p.Discard()
	m, err := a.Manifest(id)
	require.NoError(t, err)
	require.Empty(t, m.Parts)
	entries, err := os.ReadDir(a.Dir(id))
	require.NoError(t, err)
	require.Len(t, entries, 1, "only the manifest is left")
	require.Equal(t, staging.ManifestName, entries[0].Name())
}

// fullDisk takes room bytes and then no more.
type fullDisk struct {
	w    io.Writer
	room int
}

func (d *fullDisk) Write(p []byte) (int, error) {
	if len(p) <= d.room {
		d.room -= len(p)
		return d.w.Write(p)
	}
	n, _ := d.w.Write(p[:d.room])
	d.room = 0
	return n, syscall.ENOSPC
}

// A disk that is full is not a body that broke: told to send the rest again,
// a client would send it to the same full disk for ever.
func TestStageNext_AFullDiskIsNotABrokenBody(t *testing.T) {
	a := newArea(t)
	id := "90909090-2222-3333-4444-555555555555"
	_, err := a.Create(id, 100<<10, 100<<10, "")
	require.NoError(t, err)
	body := bytes.Repeat([]byte{'x'}, 100<<10)

	a.SetPartOut(func(w io.Writer) io.Writer { return &fullDisk{w: w, room: 40 << 10} })
	_, err = a.StageNext(id, bytes.NewReader(body))
	require.ErrorIs(t, err, staging.ErrDiskWrite)
	require.NotErrorIs(t, err, staging.ErrBodyBroke)
	require.NotErrorIs(t, err, staging.ErrShortPart)
	_, err = a.StagePart(id, 1, bytes.NewReader(body), int64(len(body)), true, nil)
	require.ErrorIs(t, err, staging.ErrDiskWrite)

	a.SetPartOut(nil)
	_, err = a.StageNext(id, io.MultiReader(bytes.NewReader(body[:1000]), iotest.ErrReader(io.ErrUnexpectedEOF)))
	require.ErrorIs(t, err, staging.ErrBodyBroke, "a broken body is still one")
	require.NotErrorIs(t, err, staging.ErrDiskWrite)
	at, err := a.ResumeAt(id)
	require.NoError(t, err)
	require.EqualValues(t, 1000, at)
}

// A part whose client declared a SHA-256 is told from another by that digest
// and not by an MD5: two hashes for a part, as without a declaration.
func TestStagePart_ADeclaredDigestTakesThePlaceOfTheMD5(t *testing.T) {
	a := newArea(t)
	id := "eeeeeeee-1111-2222-3333-444444444444"
	body := bytes.Repeat([]byte("0123456789abcdef"), 40<<10) // several blocks
	const part = 256 << 10
	_, err := a.Create(id, int64(len(body)), part, "")
	require.NoError(t, err)
	place := func(n int, data []byte, own hash.Hash) *staging.Manifest {
		p, err := a.StagePart(id, n, bytes.NewReader(data), int64(len(data)), true, own)
		require.NoError(t, err)
		want := sha256.Sum256(data)
		require.Equal(t, want[:], p.Sum())
		m, err := a.PlacePart(p)
		require.NoError(t, err)
		return m
	}
	place(1, body[:part], sha256.New())
	place(2, body[part:2*part], sha256.New())
	place(2, body[part:2*part], sha256.New()) // its answer was lost
	m := place(3, body[2*part:], sha256.New())
	for _, p := range m.Parts {
		require.Empty(t, p.MD5)
		require.Len(t, p.SHA256, 64)
	}
	whole := sha256.Sum256(body)
	require.Equal(t, hex.EncodeToString(whole[:]), m.SHA256(), "the whole file's digest is known without reading it")
}
