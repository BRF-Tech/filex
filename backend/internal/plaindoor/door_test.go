package plaindoor_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

const (
	level1 = `{"v":2}`
	level2 = `{"v":3,"req":["names"],"names":{"alg":"x"}}`
)

var sealed = sealedtest.File("one", 40)

var hidden = strings.Repeat("Ab3_", 10)

// newDoor is the rule over a disk holding files, which the catalogue has not
// met.
func newDoor(t *testing.T, files map[string]string) plaindoor.Door {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	drv := &local.Driver{}
	require.NoError(t, drv.Init(context.Background(), map[string]any{"root": root}))
	_, store := testutil.NewTestDB(t)
	return plaindoor.Door{Store: store, Resolve: func(int64) (storage.Driver, error) { return drv, nil }}
}

func verdict(err error) string {
	switch {
	case err == nil:
		return "goes in"
	case errors.Is(err, plaindoor.ErrNameNotEncrypted):
		return "name"
	case errors.Is(err, plaindoor.ErrUploadNotEncrypted):
		return "content"
	case errors.Is(err, e2e.ErrUnknown):
		return "unknown"
	}
	return err.Error()
}

func TestDoorUpload(t *testing.T) {
	d := newDoor(t, map[string]string{
		"one/.filex-e2e.json": level1, "one/sealed.docx": sealed, "one/empty.docx": "",
		"two/.filex-e2e.json": level2, "two/old.docx": sealed, "two/" + hidden + "/x": sealed,
		"half/.filex-e2e.json": `{"v":3,"req":["names"],"names":{"pending":true}}`,
		"plain/a.txt":          "a",
	})
	for _, c := range []struct{ rel, head, want string }{
		{"plain/b.txt", "text", "goes in"},
		{"plain/a.txt", "", "goes in"},
		{"one/new.docx", "PK\x03\x04text", "content"},
		{"one/new.docx", "x", "content"},
		{"one/new.docx", sealed, "goes in"},
		{"one/sub/new.docx", sealed, "goes in"},
		{"one/new.docx", "", "content"},
		{"one/sealed.docx", "", "content"},
		{"one/.filex-e2e.json", "", "content"},
		{"one/.filex-e2e.json", level1, "goes in"},
		{"one/x.fxe", "", "goes in"},
		{"one/x.fxe", "text", "content"},
		{"one/sub/.empty", "", "goes in"},
		{"two/new.docx", sealed, "name"},
		{"two/old.docx", sealed, "goes in"},
		{"two/" + hidden, sealed, "goes in"},
		{"two/" + hidden, "PK\x03\x04text", "content"},
		{"two/yeni/" + hidden, sealed, "name"},
		{"two/" + hidden + "/" + hidden, sealed, "goes in"},
		{"two/" + strings.Repeat("A", 43) + e2e.SidecarSuffix, "a long name", "goes in"},
		{"two/" + hidden + ".3f2a8b1c.partial", sealed, "goes in"},
		{"two/" + hidden + ".filepart", sealed, "goes in"},
		{"two/." + hidden + ".Xy12Zw", sealed, "goes in"},
		{"two/report.docx.3f2a8b1c.partial", sealed, "name"},
		{"two/" + strings.Repeat("A", 43) + e2e.SidecarSuffix + ".3f2a8b1c.partial", "a long name", "goes in"},
		{"one/.filex-e2e.json.3f2a8b1c.partial", level1, "goes in"},
		{"one/..filex-e2e.json.Xy12Zw", level1, "goes in"},
		{"one/report.docx.3f2a8b1c.partial", "text", "content"},
		{"half/new.docx", sealed, "goes in"},
	} {
		assert.Equal(t, c.want, verdict(d.Upload(context.Background(), 1, c.rel, []byte(c.head))), "%s %q", c.rel, c.head)
	}
	for rel, want := range map[string]string{"one/yeni": "goes in", "two/yeni": "name", "two/" + hidden: "goes in", "plain/yeni": "goes in"} {
		assert.Equal(t, want, verdict(d.Name(context.Background(), 1, rel)), rel)
	}
	for rel, want := range map[string]string{"one/new.docx": "goes in", "one/empty.docx": "goes in", "one/sealed.docx": "content", "two/new.docx": "name"} {
		_, err := d.Placeholder(context.Background(), 1, rel)
		assert.Equal(t, want, verdict(err), "placeholder %s", rel)
	}
}

func TestDoorCarried(t *testing.T) {
	d := newDoor(t, map[string]string{
		"one/.filex-e2e.json": level1, "one/left.docx": "readable", "one/sealed.docx": sealed,
		"two/.filex-e2e.json": level2, "two/" + hidden: sealed, "two/old.docx": sealed,
		"plain/a.txt": "a", "plain/one.bin": sealed, "bag/x.bin": sealed, "bag/sub/y.bin": sealed, "mixed/x.bin": sealed, "mixed/sub/y.txt": "y",
		"names/" + hidden: sealed,
	})
	for _, c := range []struct{ src, dst, want string }{
		{"plain/a.txt", "plain/b.txt", "goes in"},
		{"plain/a.txt", "one/a.txt", "content"},
		{"plain/one.bin", "one/one.bin", "goes in"},
		{"bag", "one/bag", "goes in"},
		{"mixed", "one/mixed", "content"},
		{"one/left.docx", "one/other.docx", "goes in"},
		{"one/left.docx", "two/" + hidden + "x", "content"},
		{"one/left.docx", "plain/left.docx", "goes in"},
		{"plain/one.bin", "two/one.bin", "name"},
		{"plain/one.bin", "two/" + hidden + "x", "goes in"},
		{"bag", "two/" + hidden + "x", "name"},
		{"names", "two/" + hidden + "x", "goes in"},
		{"two/" + hidden, "two/readable.docx", "name"},
		{"two/old.docx", "two/" + hidden + "x", "goes in"},
	} {
		assert.Equal(t, c.want, verdict(d.Carried(context.Background(), 1, c.src, 1, c.dst)), "%s to %s", c.src, c.dst)
	}
}

// deaf is a storage that does not answer.
type deaf struct{ storage.Driver }

func (deaf) Stat(context.Context, string) (storage.Object, error) {
	return storage.Object{}, errors.New("timeout")
}
func (deaf) Read(context.Context, string) (io.ReadCloser, error) { return nil, errors.New("timeout") }

func TestDoorWritesNothingWhenNobodyCanTell(t *testing.T) {
	d := newDoor(t, nil)
	d.Resolve = func(int64) (storage.Driver, error) { return deaf{&local.Driver{}}, nil }
	err := d.Upload(context.Background(), 1, "one/new.docx", []byte("text"))
	assert.Equal(t, "unknown", verdict(err))
	assert.False(t, plaindoor.Refused(err))
}

func TestDoorSaysWhyInThePersonsLanguage(t *testing.T) {
	ctx := auth.WithUser(context.Background(), &model.User{ID: 1, Locale: "tr"})
	assert.Contains(t, plaindoor.Say(ctx, plaindoor.ErrUploadNotEncrypted), "`filex encrypt`")
	assert.Contains(t, plaindoor.Say(ctx, plaindoor.ErrNameNotEncrypted), "adlar da uçtan uca şifreli")
	assert.Contains(t, plaindoor.Say(ctx, plaindoor.Unknown(errors.New("x"))), "anlaşılamadı")
	assert.Contains(t, plaindoor.Say(context.Background(), plaindoor.ErrUploadNotEncrypted), "`filex encrypt`")
}

func TestPeekHandsTheErrorOn(t *testing.T) {
	bad := errors.New("cut")
	head, whole := plaindoor.Peek(io.MultiReader(strings.NewReader("filexe2e and more")))
	assert.Equal(t, "filexe2e", string(head[:8]))
	b, err := io.ReadAll(whole)
	require.NoError(t, err)
	assert.Equal(t, "filexe2e and more", string(b))
	_, whole = plaindoor.Peek(errReader{bad})
	_, err = io.ReadAll(whole)
	assert.ErrorIs(t, err, bad)
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }
