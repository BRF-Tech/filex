package e2edecrypt

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlainSizeOf_IsTheInverse(t *testing.T) {
	for _, n := range []int64{0, 1, 113, 5000, MaxOneShot - 1, MaxOneShot, MaxOneShot + 1, 201 << 20, 201<<20 + 1, 5 << 30} {
		got, ok := PlainSizeOf(EncryptedFileSize(n))
		require.True(t, ok, n)
		require.Equal(t, n, got)
	}
	for _, stored := range []int64{0, 1, 112, EncryptedFileSize(MaxOneShot) + 1, EncryptedFileSize(201<<20) + 3} {
		_, ok := PlainSizeOf(stored)
		require.False(t, ok, stored)
	}
}

// Every window of a STREAM body equals the same window of the content, for
// lengths around a chunk's.
func TestStreamBody_EveryWindow(t *testing.T) {
	fmk := bytes.Repeat([]byte{7}, 32)
	for _, size := range []int64{0, 1, 1023, 1024, 1025, 2048, 3000} {
		plain := make([]byte, size)
		for i := range plain {
			plain[i] = byte(i * 13)
		}
		var file bytes.Buffer
		require.NoError(t, encryptStreamFile(&file, bytes.NewReader(plain), size, fmk, 10, nil))
		h, err := OpenFileHead(file.Bytes()[:HeaderLen], fmk, nil)
		require.NoError(t, err)
		require.True(t, h.Stream())
		got, err := h.PlainSize(int64(file.Len()))
		require.NoError(t, err)
		require.Equal(t, size, got)
		body, sealed := h.Body(size), file.Bytes()[HeaderLen:]
		open := func(off, n int64) ([]byte, error) {
			from, m := body.Span(off, n)
			return body.Open(bytes.Clone(sealed[from:from+m]), off, n)
		}
		_, err = open(max(size-1, 0), min(size, 1))
		require.NoError(t, err, "the last chunk proves the length")
		for off := int64(0); off < size; off += 111 {
			for _, n := range []int64{1, 500, 1024, 1500, size - off} {
				if off+n > size {
					continue
				}
				b, err := open(off, n)
				require.NoError(t, err, "%d+%d of %d", off, n, size)
				require.Equal(t, plain[off:off+n], b, "%d+%d of %d", off, n, size)
			}
		}
	}
}

// The previous folder key opens a file of a folder mid re-key, and a header is
// its content's name.
func TestOpenFileHead(t *testing.T) {
	old, now := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	file, err := EncryptContent(old, []byte("content"), nil)
	require.NoError(t, err)
	_, err = OpenFileHead(file, now, nil)
	require.ErrorIs(t, err, ErrFileKey)
	h, err := OpenFileHead(file, now, old)
	require.NoError(t, err)
	b, err := h.OpenWhole(bytes.Clone(file))
	require.NoError(t, err)
	require.Equal(t, "content", string(b))
	again, err := EncryptContent(old, []byte("content"), nil)
	require.NoError(t, err)
	h2, err := OpenFileHead(again, old, nil)
	require.NoError(t, err)
	require.NotEqual(t, h.ID(), h2.ID())
	again[8] = 9
	_, err = OpenFileHead(again, old, nil)
	var newer *UnsupportedError
	require.ErrorAs(t, err, &newer)
}
