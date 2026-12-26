package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// noMarkers is a catalogue that cannot be asked.
type noMarkers struct{ db.Store }

func (noMarkers) GetNodeByPath(context.Context, int64, string) (*model.Node, error) {
	return nil, errors.New("the database is away")
}

// Not knowing whether a folder is encrypted is not "it is not".
func TestPlaintextDoors_NothingIsWrittenWhenTheCatalogueCannotSay(t *testing.T) {
	f := newMovedFixture(t)
	ctx := context.Background()
	away := noMarkers{f.store}

	rec := httptest.NewRecorder()
	require.True(t, refusePlaintextInto(rec, httptest.NewRequest(http.MethodPost, "/", nil), away, nil, f.st.ID, "docs"))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.False(t, refusePlaintextInto(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), f.store, nil, f.st.ID, "docs"))
	assert.Error(t, plaintextWriteErr(ctx, away, nil, f.st.ID, "docs"))
	assert.NoError(t, plaintextWriteErr(ctx, f.store, nil, f.st.ID, "docs"))
	assert.ErrorIs(t, uploadRefusal(ctx, away, nil, f.st.ID, "docs/a.txt", []byte("a")), e2e.ErrUnknown)
	assert.NoError(t, uploadRefusal(ctx, away, nil, f.st.ID, "docs/a.txt", []byte("filexe2e\x01sealed")))
	assert.ErrorIs(t, publicLinkRefusal(ctx, nil, away, f.st.ID, "docs", perm.ShareLinks), e2e.ErrUnknown)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range []string{"bos/", "a.txt"} {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, _ = w.Write([]byte(map[string]string{"a.txt": "a"}[name]))
	}
	require.NoError(t, zw.Close())
	packed := filepath.Join(t.TempDir(), "p.zip")
	require.NoError(t, os.WriteFile(packed, buf.Bytes(), 0o600))
	a := NewArchive(away, func(int64) (storage.Driver, error) { return f.drv, nil })
	_, err := a.extractArchive(ctx, archiveRequest{StorageID: f.st.ID, Path: "p.zip", DestDir: "/cikan"}, f.drv, f.drv, packed, false, func(int) {})
	assert.Error(t, err)
	_, err = os.Stat(filepath.Join(f.root, "cikan"))
	assert.True(t, os.IsNotExist(err), "neither the file nor the folder")

	resp := map[string]any{}
	(&Manager{Store: away}).annotateE2e(ctx, f.st, "docs", nil, nil, resp)
	assert.Equal(t, map[string]any{"e2e_unknown": true}, resp)
}

// countingDriver counts the questions about a key file.
type countingDriver struct {
	storage.Driver
	asked int
}

func (d *countingDriver) Stat(ctx context.Context, p string) (storage.Object, error) {
	d.asked++
	return d.Driver.Stat(ctx, p)
}

// A thousand items of one folder ask its storage what one of them does.
func TestTransferGuard_AsksTheStorageOncePerFolder(t *testing.T) {
	f := newMovedFixture(t)
	drv := &countingDriver{Driver: f.drv}
	guard := TransferGuard(f.store, func(int64) (storage.Driver, error) { return drv, nil })(context.Background(), f.st.ID, f.st.ID)
	for i := 0; i < 1000; i++ {
		require.NoError(t, guard(fmt.Sprintf("a/b/%d.txt", i), "c/d"))
	}
	assert.Equal(t, 5, drv.asked, "a/b, a, c/d, c and the top")
}

// oddDriver answers a question about something below a file in words of its
// own, as a server may.
type oddDriver struct{ storage.Driver }

func (d oddDriver) Stat(ctx context.Context, p string) (storage.Object, error) {
	o, err := d.Driver.Stat(ctx, p)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		err = errors.New("failure")
	}
	return o, err
}

// A copy onto a taken name is asked about that name: a file, which holds no
// key file. That is a "no", not "nobody can say".
func TestAskStorage_AFileHoldsNoKeyFile(t *testing.T) {
	f := newMovedFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "taken.txt"), []byte("x"), 0o600))
	for _, drv := range []storage.Driver{f.drv, oddDriver{f.drv}} {
		there, err := askStorage(context.Background(), func(int64) (storage.Driver, error) { return drv, nil }, f.st.ID)("taken.txt")
		assert.NoError(t, err)
		assert.False(t, there)
	}
	_, err := askStorage(context.Background(), func(int64) (storage.Driver, error) { return nil, errors.New("away") }, f.st.ID)("taken.txt")
	assert.Error(t, err)
}

// heldKey answers for a key file as a disk does that holds it, or its folder,
// in another letter case.
type heldKey struct {
	storage.Driver
	as string
}

func (d heldKey) Stat(ctx context.Context, p string) (storage.Object, error) {
	parts := strings.Split(d.as, "/")
	return storage.Object{}, storage.NotThere(storage.AsHeld(ctx, p, func(_ context.Context, dir, _ string) (string, error) {
		return parts[len(strings.FieldsFunc(dir, func(r rune) bool { return r == '/' }))], nil
	}))
}

func TestAskStorage_AKeyFileInAnotherLetterCaseIsOne(t *testing.T) {
	f := newMovedFixture(t)
	for as, want := range map[string]bool{
		"docs/.FILEX-E2E.json": true,
		"Docs/.filex-e2e.json": false, // the folder's own name: nothing is at docs
	} {
		drv := heldKey{f.drv, as}
		there, err := askStorage(context.Background(), func(int64) (storage.Driver, error) { return drv, nil }, f.st.ID)("docs")
		assert.NoError(t, err)
		assert.Equal(t, want, there, as)
	}
}

// That a folder is encrypted is said to somebody who may see it, and to nobody else.
func TestPlaintextDoors_TheReasonSaysNoMoreThanThePersonMaySee(t *testing.T) {
	f := newMovedFixture(t)
	f.st.RBACEnabled = true
	require.NoError(t, f.store.UpdateStorage(context.Background(), f.st))
	reason := func(r *acl.Resolver) string {
		l := &landing{ctx: context.Background(), a: &Archive{Store: f.store, ACL: r}, req: archiveRequest{StorageID: f.st.ID}}
		l.skipEncrypted("a.txt", "kasa")
		require.Len(t, l.skips.List, 1)
		return l.skips.List[0].Reason
	}
	assert.Equal(t, "not_extracted", reason(acl.New(f.store)), "no grant there")
	assert.Equal(t, "encrypted_folder", reason(nil))
}
