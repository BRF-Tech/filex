package plaindoor_test

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

// A program that knows nothing of the encryption adds to an encrypted file, or
// writes into the middle of it. The start is right, the rest is not.
func TestDoorWhole_AnEncryptedFileThatWasChanged(t *testing.T) {
	big := sealedtest.File("big", 200_000)
	d := newDoor(t, map[string]string{
		"one/.filex-e2e.json": level1, "one/a.docx": sealed, "one/big.bin": big, "one/torn.bin": sealed + sealedtest.Text, "plain/a.docx": sealed,
	})
	ctx := context.Background()
	whole := func(rel, body string) string {
		r := strings.NewReader(body)
		v := verdict(d.Whole(ctx, 1, rel, r))
		if v == "goes in" {
			assert.Equal(t, len(body), r.Len(), "%s is left at its start", rel)
		}
		return v
	}
	take := func(rel, body string) string {
		got, err := d.Take(ctx, 1, rel, io.MultiReader(strings.NewReader(body)))
		if err == nil {
			b, rerr := io.ReadAll(got)
			require.NoError(t, rerr)
			assert.Equal(t, body, string(b), "what goes on is what came")
		}
		return verdict(err)
	}
	for name, judge := range map[string]func(rel, body string) string{"whole": whole, "take": take} {
		for rel, f := range map[string]string{"one/a.docx": sealed, "one/big.bin": big} {
			all, fresh := sealedtest.Changed(f)
			for what, body := range all {
				assert.Equal(t, "content", judge(rel, body), "%s: %s, %s", name, rel, what)
				assert.Equal(t, "goes in", judge("plain/a.docx", body), "%s: outside, %s", name, what)
			}
			for what, body := range fresh {
				assert.Equal(t, "content", judge("one/new.bin", body), "%s: a new file, %s", name, what)
			}
		}
		assert.Equal(t, "goes in", judge("one/a.docx", sealed), "%s: the same again", name)
		assert.Equal(t, "goes in", judge("one/a.docx", sealedtest.File("two", 40)), "%s: encrypted anew", name)
		assert.Equal(t, "goes in", judge("one/torn.bin", sealed), "%s: the good copy of a file that was changed before", name)
		assert.Equal(t, "goes in", judge("one/.filex-e2e.json", level1), name)
		assert.Equal(t, "content", judge("one/a.docx", "PK\x03\x04text"), name)
	}
}

func TestDoorCarried_AnEncryptedFileThatWasChanged(t *testing.T) {
	d := newDoor(t, map[string]string{
		"one/.filex-e2e.json": level1, "one/a.docx": sealed, "one/sub/beside.tmp": sealed + "x\n",
		"bag/deep/b.bin": sealed + sealedtest.Text, "plain/long.bin": sealed + sealedtest.Text, "plain/few.bin": sealed + "x\n", "plain/good.bin": sealed,
	})
	for _, c := range []struct{ src, dst, want string }{
		{"plain/long.bin", "one/new.bin", "content"},
		{"bag", "one/bag", "content"},
		{"plain/few.bin", "one/a.docx", "content"},
		{"one/sub/beside.tmp", "one/a.docx", "content"},
		{"plain/good.bin", "one/a.docx", "goes in"},
		{"plain/long.bin", "plain/good.bin", "goes in"},
	} {
		assert.Equal(t, c.want, verdict(d.Carried(context.Background(), 1, c.src, 1, c.dst)), "%s to %s", c.src, c.dst)
	}
}

// What Take kept of a content is gone with the request.
func TestDoorTake_LeavesNothingBehind(t *testing.T) {
	tmp := t.TempDir()
	for _, env := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(env, tmp)
	}
	d := newDoor(t, map[string]string{"one/.filex-e2e.json": level1})
	left := func() int {
		all, err := os.ReadDir(tmp)
		require.NoError(t, err)
		n := 0
		for _, e := range all {
			if strings.HasPrefix(e.Name(), "filex-sealed-") {
				n++
			}
		}
		return n
	}
	ctx, end := context.WithCancel(context.Background())
	_, err := d.Take(ctx, 1, "one/a.bin", strings.NewReader(sealed))
	require.NoError(t, err)
	assert.Equal(t, 1, left())
	end()
	assert.Eventually(t, func() bool { return left() == 0 }, 5e9, 1e7)
	_, err = d.Take(context.Background(), 1, "one/a.bin", strings.NewReader(sealed+sealedtest.Text))
	assert.Equal(t, "content", verdict(err))
	_, err = d.Take(context.Background(), 1, "one/a.bin", io.MultiReader(strings.NewReader(sealed), errReader{io.ErrClosedPipe}))
	assert.ErrorIs(t, err, plaindoor.ErrBody)
	assert.Zero(t, left())
}
