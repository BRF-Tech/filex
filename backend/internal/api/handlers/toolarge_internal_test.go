package handlers

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// Issue #159: a file larger than the storage takes is the client's to change -
// 413, whichever driver refused it - never the 500 a client retries.
func TestMapDriverErr_TooLargeIs413(t *testing.T) {
	assert.Equal(t, http.StatusRequestEntityTooLarge,
		mapDriverErr(fmt.Errorf("%w: s3: api error EntityTooLarge", storage.ErrTooLarge)))
	assert.Equal(t, http.StatusRequestEntityTooLarge,
		mapDriverErr(&fs.PathError{Op: "write", Path: "/srv/root/big.iso", Err: syscall.EFBIG}))
}

// tooLargeErrs are the two shapes a storage refuses a file's size in: an
// object store's error with storage.ErrTooLarge beside it, and a local disk's
// EFBIG, whose text carries the server's path.
func tooLargeErrs() map[string]error {
	return map[string]error{
		"object store": fmt.Errorf("%w: s3: api error EntityTooLarge: Your proposed upload exceeds the maximum allowed size", storage.ErrTooLarge),
		"local disk":   &fs.PathError{Op: "write", Path: "/srv/filex-root/big.iso", Err: syscall.EFBIG},
	}
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	return body
}

// Task #425: the explorer's 413 carries a code a client can branch on
// (`storage_too_large`, STORAGE_TOO_LARGE) and a sentence in the reader's
// language - it was mapDriverErr's 413 with the driver's own words, the
// store's text or the server's path.
//
// Break: drop writeTooLarge from writeDriverErr and the body is
// `{"error": "write: <driver text>"}`.
func TestWriteDriverErr_TooLargeHasItsCode(t *testing.T) {
	for name, err := range tooLargeErrs() {
		t.Run(name, func(t *testing.T) {
			for _, lang := range []string{"en", "tr"} {
				r := httptest.NewRequest(http.MethodPost, "/api/manager/upload", nil)
				r.Header.Set("Accept-Language", lang)
				rec := httptest.NewRecorder()
				writeDriverErr(rec, r, "write", err)

				require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
				body := decodeBody(t, rec)
				assert.Equal(t, "storage_too_large", body["error"])
				assert.Equal(t, "STORAGE_TOO_LARGE", body["code"])
				msg, _ := body["message"].(string)
				assert.NotEmpty(t, msg, "%s: no sentence", lang)
				assert.NotEqual(t, "storage_too_large", msg, "%s: the sentence is the bare code", lang)
				raw := rec.Body.String()
				assert.NotContains(t, raw, "EntityTooLarge", "the store's own words reached the client")
				assert.NotContains(t, raw, "/srv/filex-root", "the server's path reached the client")
			}
		})
	}
}

// The agent API and MCP answer the same code, with words that are filex's,
// not the driver's.
//
// Break: drop the IsTooLarge cases from aiErrCode / aiErrText.
func TestAIError_TooLargeHasItsCode(t *testing.T) {
	for name, err := range tooLargeErrs() {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeAIError(rec, err)
			require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
			body := decodeBody(t, rec)
			assert.Equal(t, "STORAGE_TOO_LARGE", body["code"])
			assert.Contains(t, body["error"], "larger than this storage takes")
			assert.NotContains(t, rec.Body.String(), "/srv/filex-root")
			assert.NotContains(t, rec.Body.String(), "EntityTooLarge")
		})
	}
}

// The upload ticket answered a too-large file storage_unavailable's 503 and
// "retry it later" - which sends the whole file again for the same answer.
//
// Break: drop the IsTooLarge case from failWrite and the answer is 503
// storage_unavailable.
func TestTicketFailWrite_TooLargeIs413(t *testing.T) {
	for name, err := range tooLargeErrs() {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			(&TicketUpload{}).failWrite(rec, err, "main/big.iso", 1<<33)
			require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
			body := decodeBody(t, rec)
			assert.Equal(t, "storage_too_large", body["error"])
			assert.Contains(t, body["hint"], "Retrying will not help")
		})
	}
}
