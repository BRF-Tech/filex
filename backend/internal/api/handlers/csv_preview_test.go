package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// TestPreview_ACSVSaysHowItIsWritten: the table preview decodes a CSV in the
// encoding its answer names, as an app's read of it does. Excel's plain "CSV"
// is in the code page of the person's Windows, its "Unicode text" in UTF-16.
func TestPreview_ACSVSaysHowItIsWritten(t *testing.T) {
	_, store, drv, st, dir := newMutateFixture(t)
	cd := &countingDriver{Driver: drv}
	mh := handlers.NewManager(store, func(id int64) (storage.Driver, error) {
		if id != st.ID {
			return nil, fmt.Errorf("unknown id %d", id)
		}
		return cd, nil
	})
	get := func(action, name, body, rangeHdr string) *httptest.ResponseRecorder {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
		cd.reads, cd.offs = 0, nil
		q := url.Values{"action": {action}, "path": {"main://" + name}}
		req := httptest.NewRequest(http.MethodGet, "/api/files/manager?"+q.Encode(), nil)
		if rangeHdr != "" {
			req.Header.Set("Range", rangeHdr)
		}
		rec := httptest.NewRecorder()
		mh.List(rec, req)
		return rec
	}

	turkish := strings.Repeat("\xFEehir;\xFCr\xFCn;\xE7e\xFEit\r\nI\xF0d\xFDr;ta\xFE;a\xF0a\xE7\r\n", 4000) // over the 64 KiB that are read for it
	for _, c := range []struct{ name, body, encoding string }{
		{"liste.csv", turkish, "windows-1254"},
		{"KUNDEN.CSV", "Stra\xDFe;St\xFCck\r\nM\xFCnchener Stra\xDFe;3\r\n", "windows-1252"},
		{"unicode.tsv", "\xFF\xFEa\x00\t\x00\xFC\x00\r\x00\n\x00", "utf-16le"},
		{"plain.csv", "ad;adet\nşeker;3\n", "utf-8"},
	} {
		rec := get("preview", c.name, c.body, "")
		require.Equal(t, http.StatusOK, rec.Code, c.name)
		require.Equal(t, c.body, rec.Body.String(), "%s: the bytes of the file, all of them", c.name)
		var said struct{ Encoding string }
		require.NoError(t, json.Unmarshal([]byte(rec.Header().Get("X-Filex-Text-Dialect")), &said), c.name)
		require.Equal(t, c.encoding, said.Encoding, c.name)
		require.Equal(t, 1, cd.reads, "%s: the storage is opened once", c.name)
		require.Empty(t, cd.offs, c.name)
	}

	// One broken byte does not turn a UTF-8 file into a code page's.
	rec := get("preview", "broken.csv", "ad;adet\nşeker;3\nçay;5\nka\xFFve;1\n", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, rec.Header().Get("X-Filex-Text-Dialect"))

	// Nothing else says it: a download, a part of the file, another type.
	require.Empty(t, get("download", "liste.csv", turkish, "").Header().Get("X-Filex-Text-Dialect"))
	require.Empty(t, get("preview", "liste.csv", turkish, "bytes=0-99").Header().Get("X-Filex-Text-Dialect"))
	require.Empty(t, get("preview", "liste.txt", turkish, "").Header().Get("X-Filex-Text-Dialect"))
}
