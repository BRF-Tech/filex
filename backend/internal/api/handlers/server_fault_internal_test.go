package handlers

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The agent's REST door and its MCP tools (aiErrorBody, toolErr) answered a
// failure of the server's own in the error's words: a local disk's
// *fs.PathError names the storage root, an object store's error its bucket
// and keys (task #425). The agent reads that the server failed and the
// request id; the words go to the log.
//
// Break: drop the aiStatus 500 case from aiErrTextID (ai.go) and the answer
// names the root.
func TestAIError_ServerFaultNamesNoPath(t *testing.T) {
	err := &fs.PathError{Op: "open", Path: "/srv/filex-root-425/apps/rating/x.txt", Err: syscall.EIO}
	require.Equal(t, http.StatusInternalServerError, aiStatus(err), "precondition: a server fault")

	rec := httptest.NewRecorder()
	writeAIError(rec, err)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	body := decodeBody(t, rec)
	id, _ := body["request_id"].(string)
	require.NotEmpty(t, id, "no request id: %s", rec.Body.String())
	assert.Contains(t, body["error"], id, "the words an agent reads do not give the id")
	for _, leak := range []string{"/srv/filex-root-425", "apps/rating", "input/output error"} {
		assert.NotContains(t, rec.Body.String(), leak, "the cause reached the agent")
	}

	text := aiErrText(err)
	assert.NotContains(t, text, "/srv/filex-root-425", "an MCP tool's error result names the root")
	assert.Contains(t, text, "request id")
}

// A refusal that is not the server's fault keeps its words: the agent acts on
// them.
func TestAIError_ARefusalKeepsItsWords(t *testing.T) {
	err := fmt.Errorf("%w: rapor.txt", errAIBadInput)
	require.Equal(t, http.StatusBadRequest, aiStatus(err))
	assert.Equal(t, err.Error(), aiErrText(err))
}

// The id a failure is answered and logged with is the caller's X-Request-Id
// when it sent one of a sane length, a fresh one otherwise.
func TestServerFaultID(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	fresh := regexp.MustCompile(`^[0-9a-f]{16}$`)
	assert.Regexp(t, fresh, serverFaultID(r))
	assert.Regexp(t, fresh, serverFaultID(nil))
	assert.NotEqual(t, serverFaultID(r), serverFaultID(r), "two failures share an id")

	r.Header.Set("X-Request-Id", " proxy-425 ")
	assert.Equal(t, "proxy-425", serverFaultID(r))

	r.Header.Set("X-Request-Id", strings.Repeat("a", 129))
	assert.Regexp(t, fresh, serverFaultID(r), "a header this long is not an id to log")
}
