package sealedspool

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func newFile(t *testing.T) *File {
	t.Helper()
	s, err := New(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(s.Discard)
	return s
}

func onDisk(t *testing.T, s *File) []byte {
	t.Helper()
	b, err := os.ReadFile(s.f.Name())
	require.NoError(t, err)
	return b
}

// Whatever is done to it, it reads as a plain file does.
func TestFile_ReadsLikeAPlainFile(t *testing.T) {
	rnd := rand.New(rand.NewPCG(6, 30))
	for range 20 {
		s := newFile(t)
		plain, err := os.CreateTemp(t.TempDir(), "")
		require.NoError(t, err)
		defer plain.Close()
		for step := range 80 {
			// Near a block's end as often as not, and over a batch now and then.
			off := int64(rnd.IntN(12))*blockSize + int64(rnd.IntN(7)) - 3
			off = max(off, 0)
			if rnd.IntN(4) == 0 {
				require.NoError(t, s.Truncate(off))
				require.NoError(t, plain.Truncate(off))
			} else {
				p := make([]byte, rnd.IntN(3*blockSize))
				if rnd.IntN(20) == 0 {
					p = make([]byte, batch*blockSize+rnd.IntN(3*blockSize))
				}
				for i := range p {
					p[i] = byte(rnd.Uint32())
				}
				n, err := s.WriteAt(p, off)
				require.NoError(t, err)
				require.Equal(t, len(p), n)
				if len(p) > 0 { // WriteAt of nothing makes no file longer
					_, err = plain.WriteAt(p, off)
					require.NoError(t, err)
				}
			}
			want, err := os.ReadFile(plain.Name())
			require.NoError(t, err)
			require.Equal(t, int64(len(want)), s.Size(), "step %d", step)
			got, err := io.ReadAll(io.NewSectionReader(s, 0, s.Size()))
			require.NoError(t, err)
			require.True(t, bytes.Equal(want, got), "step %d", step)

			at, n := int64(rnd.IntN(13*blockSize)), rnd.IntN(2*blockSize)+1
			a, b := make([]byte, n), make([]byte, n)
			an, aerr := plain.ReadAt(a, at)
			bn, berr := s.ReadAt(b, at)
			require.Equal(t, an, bn)
			require.Equal(t, aerr, berr)
			require.Equal(t, a[:an], b[:bn])
		}
	}
}

func TestFile_TheDiskHoldsNoText(t *testing.T) {
	s := newFile(t)
	secret := bytes.Repeat([]byte("the known sentence "), 1000)
	_, err := s.WriteAt(secret, 0)
	require.NoError(t, err)
	require.NotContains(t, string(onDisk(t, s)), "sentence")
	require.NoError(t, s.Truncate(5))
	require.NotContains(t, string(onDisk(t, s)), "sentence")
}

// Two states of the disk say nothing about the difference of the two texts,
// and an empty stretch says nothing about the keystream.
func TestFile_NoKeystreamIsUsedTwice(t *testing.T) {
	s := newFile(t)
	a, b := bytes.Repeat([]byte("a"), blockSize), bytes.Repeat([]byte("b"), blockSize)
	_, err := s.WriteAt(a, 0)
	require.NoError(t, err)
	one := onDisk(t, s)
	_, err = s.WriteAt(b, 0)
	require.NoError(t, err)
	two := onDisk(t, s)
	require.Len(t, one, blockSize)
	require.Len(t, two, blockSize)
	differ := 0
	for i := range one {
		if one[i]^two[i] != 'a'^'b' {
			differ++
		}
	}
	require.Greater(t, differ, blockSize/2, "the two states differ by the two texts' difference")

	require.NoError(t, s.Truncate(0))
	require.NoError(t, s.Truncate(3*blockSize))
	_, err = s.WriteAt(a[:1], 2*blockSize)
	require.NoError(t, err)
	require.Equal(t, make([]byte, 2*blockSize), onDisk(t, s)[:2*blockSize], "what nobody wrote is a hole")
}

// A write the disk refused halfway is an error to read, not a mix of two.
func TestFile_AFailedWriteIsNotReadBack(t *testing.T) {
	s := newFile(t)
	_, err := s.WriteAt(bytes.Repeat([]byte("a"), 2*blockSize), 0)
	require.NoError(t, err)
	s.blocks[1] = torn
	b := make([]byte, blockSize)
	_, err = s.ReadAt(b, 0)
	require.NoError(t, err)
	_, err = s.ReadAt(b, blockSize)
	require.ErrorIs(t, err, errTorn)
	_, err = s.WriteAt([]byte("x"), blockSize+5)
	require.ErrorIs(t, err, errTorn)
	_, err = s.WriteAt(b, blockSize)
	require.NoError(t, err, "written over as a whole it is good again")
	_, err = s.ReadAt(b, blockSize)
	require.NoError(t, err)
}

func TestFile_DiscardAndUnname(t *testing.T) {
	dir := t.TempDir()
	left := func() int {
		e, err := os.ReadDir(dir)
		require.NoError(t, err)
		return len(e)
	}
	s, err := New(dir)
	require.NoError(t, err)
	require.Equal(t, 1, left())
	s.Discard()
	s.Discard()
	require.Zero(t, left())
	_, err = s.WriteAt([]byte("x"), 0)
	require.ErrorIs(t, err, ErrGone)
	_, err = s.ReadAt(make([]byte, 1), 0)
	require.ErrorIs(t, err, ErrGone)
	require.ErrorIs(t, s.Truncate(0), ErrGone)

	s, err = New(dir)
	require.NoError(t, err)
	s.Unname()
	_, err = s.WriteAt([]byte("still here"), 0)
	require.NoError(t, err)
	b := make([]byte, 10)
	_, err = s.ReadAt(b, 0)
	require.NoError(t, err)
	require.Equal(t, "still here", string(b))
	s.Discard()
	require.Zero(t, left())

	_, err = New(dir + "/none")
	require.True(t, errors.Is(err, os.ErrNotExist))
}

// Another process opens the file with what its maker put away, and reads what
// was there at that moment.
func TestOpen_AnotherProcessReadsIt(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "")
	require.NoError(t, err)
	s, key, err := Create(f)
	require.NoError(t, err)
	want := bytes.Repeat([]byte("the known sentence "), 700)
	_, err = s.WriteAt(want, 2*blockSize+5) // and a hole before it
	require.NoError(t, err)
	_, err = s.WriteAt([]byte("THE"), 2*blockSize+5)
	require.NoError(t, err)
	copy(want, "THE")
	require.NoError(t, s.Truncate(s.Size()+blockSize))
	require.NoError(t, s.Sync())
	index := s.Index()

	back, err := Open(f.Name(), key, index)
	require.NoError(t, err)
	got, err := io.ReadAll(io.NewSectionReader(back, 0, back.Size()))
	require.NoError(t, err)
	all := append(make([]byte, 2*blockSize+5), want...)
	require.Equal(t, append(all, make([]byte, blockSize)...), got)
	back.Discard()
	require.FileExists(t, f.Name(), "whoever reads it deletes nothing")

	for _, bad := range [][]byte{nil, index[:7], append(index[:8:8], make([]byte, 8*100)...)} {
		_, err = Open(f.Name(), key, bad)
		require.ErrorIs(t, err, ErrIndex)
	}
	s.Discard()
}
