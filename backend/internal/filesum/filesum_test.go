package filesum_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filesum"
)

// plainReader hides every other interface of a body.
type plainReader struct{ io.Reader }

type sink struct {
	got  bytes.Buffer
	read func(io.Reader) error
}

func (s *sink) Write(_ context.Context, _ string, r io.Reader, _ int64) error {
	if s.read != nil {
		return s.read(r)
	}
	_, err := io.Copy(&s.got, r)
	return err
}

func (s *sink) Mkdir(context.Context, string) error  { return nil }
func (s *sink) Delete(context.Context, string) error { return nil }

func TestWrite_TheDigestOfTheBytesReachesTheRow(t *testing.T) {
	data := bytes.Repeat([]byte("filex"), 50_000)
	for name, body := range map[string]io.Reader{
		"rewindable": bytes.NewReader(data),
		"a stream":   plainReader{bytes.NewReader(data)},
	} {
		t.Run(name, func(t *testing.T) {
			var s sink
			ctx, err := filesum.Write(context.Background(), &s, "a/b.bin", body, int64(len(data)))
			require.NoError(t, err)
			require.Equal(t, data, s.got.Bytes())
			require.Equal(t, filesum.Of(data), db.WrittenDigest(ctx, "a/b.bin", int64(len(data))))
			require.Empty(t, db.WrittenDigest(ctx, "a/other.bin", int64(len(data))), "another file's row")
			require.Empty(t, db.WrittenDigest(ctx, "a/b.bin", 3), "a row of another size")
		})
	}
}

// The S3 signer reads a body, rewinds it and sends it: one digest, and the
// driver still sees a body it can rewind - and one it cannot stays so.
func TestReader_ARewoundBodyIsHashedOnce(t *testing.T) {
	data := []byte("0123456789abcdef")
	body, sum := filesum.NewReader(bytes.NewReader(data))
	sk, ok := body.(io.Seeker)
	require.True(t, ok)
	_, err := io.CopyN(io.Discard, body, 10)
	require.NoError(t, err)
	_, err = sk.Seek(4, io.SeekStart)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, body)
	require.NoError(t, err)
	got, n := sum.Sum(int64(len(data)))
	require.EqualValues(t, len(data), n)
	require.Equal(t, filesum.Of(data), got)

	stream, _ := filesum.NewReader(plainReader{bytes.NewReader(data)})
	_, ok = stream.(io.Seeker)
	require.False(t, ok)
}

func TestReader_NoDigestForBytesNobodyRead(t *testing.T) {
	data := []byte("0123456789abcdef")
	half, sum := filesum.NewReader(bytes.NewReader(data))
	_, _ = io.CopyN(io.Discard, half, 8)
	got, _ := sum.Sum(int64(len(data)))
	require.Empty(t, got, "half of the body")

	skipped, sum := filesum.NewReader(bytes.NewReader(data))
	_, _ = skipped.(io.Seeker).Seek(8, io.SeekStart)
	_, _ = io.Copy(io.Discard, skipped)
	got, _ = sum.Sum(int64(len(data)))
	require.Empty(t, got, "the first half was never read")
}

func TestParse(t *testing.T) {
	sha := filesum.Of([]byte("x"))
	for in, want := range map[string]string{
		"":                                     "",
		sha:                                    "sha256:" + sha,
		"SHA256: " + sha:                       "sha256:" + sha,
		"md5:9dd4e461268c8034f5c8564e155c67a6": "md5:9dd4e461268c8034f5c8564e155c67a6",
	} {
		d, err := filesum.Parse(in)
		require.NoError(t, err, in)
		require.Equal(t, want, d.String())
	}
	for _, bad := range []string{"sha256:", "sha256:zz", "sha256:abcd", "crc32:00000000", "hello"} {
		_, err := filesum.Parse(bad)
		require.ErrorIs(t, err, filesum.ErrBadDeclared, bad)
	}
}

func TestFromRequest_ContentDigest(t *testing.T) {
	r := httptest.NewRequest("PUT", "/x", nil)
	r.Header.Set("Content-Digest", "md5=:AAAA:, sha-256=:LXEWQrcmsEQBYnyp+6wy9chTD7GQPMTbAiWHF5IaSIE=:")
	d, err := filesum.FromRequest(r)
	require.NoError(t, err)
	require.Equal(t, "sha256:"+filesum.Of([]byte("x")), d.String())
}

func TestCheck_RefusesBeforeAByteIsWritten(t *testing.T) {
	data := bytes.Repeat([]byte("z"), 9<<20) // over what is kept in memory
	good, err := filesum.Parse(filesum.Of(data))
	require.NoError(t, err)
	bad, err := filesum.Parse(filesum.Of([]byte("other")))
	require.NoError(t, err)

	for name, open := range map[string]func() io.Reader{
		"rewindable": func() io.Reader { return bytes.NewReader(data) },
		"a stream":   func() io.Reader { return plainReader{bytes.NewReader(data)} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())
			_, release, err := filesum.Check(bad, open(), int64(len(data)))
			release()
			var mismatch *filesum.MismatchError
			require.True(t, errors.As(err, &mismatch))
			require.Equal(t, filesum.Of(data), mismatch.Got)

			body, release, err := filesum.Check(good, open(), int64(len(data)))
			require.NoError(t, err)
			var s sink
			ctx, err := filesum.Write(context.Background(), &s, "f", body, int64(len(data)))
			require.NoError(t, err)
			release()
			require.Equal(t, data, s.got.Bytes())
			require.Equal(t, filesum.Of(data), db.WrittenDigest(ctx, "f", int64(len(data))))
			left, err := os.ReadDir(os.TempDir())
			require.NoError(t, err)
			require.Empty(t, left, "nothing stays in the temporary folder")
		})
	}
}
