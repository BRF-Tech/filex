package handlers_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Task #377: a path left out is the confinement root itself to a `root:`
// token. A delete, a move or a rename that names it is refused on every door,
// and the folder keeps what is in it.
func TestOwnRoot_IsNotDeletedOrMoved(t *testing.T) {
	f := newDoorFix(t)
	f.put(t, f.Tok, "main://kutu/ic.txt", "icerde")
	f.put(t, f.Tok, "main://kutu/alt/iki.txt", "iki")
	tok := testutil.NewAPIToken(t, f.Store, f.MemberID, "read,write,delete,mcp,root:main://kutu")

	for _, c := range []struct {
		name, url string
		body      map[string]any
	}{
		{"ai delete, no path", "/api/ai/delete", map[string]any{}},
		{"ai delete, empty path", "/api/ai/delete", map[string]any{"path": ""}},
		{"ai delete, slash", "/api/ai/delete", map[string]any{"path": "/"}},
		{"ai delete, by name", "/api/ai/delete", map[string]any{"path": "main://kutu"}},
		{"ai move, no src", "/api/ai/move", map[string]any{"dst": "alt/yeni"}},
		{"ai move onto the root", "/api/ai/move", map[string]any{"src": "ic.txt", "dst": ""}},
		{"explorer delete, empty item", "/api/files/manager?action=delete", map[string]any{"path": "main://kutu", "items": []map[string]any{{"path": ""}}}},
		{"queued delete", "/api/files/delete", map[string]any{"source": []string{""}}},
	} {
		code, body := f.rest(t, tok, http.MethodPost, c.url, c.body)
		assert.Equal(t, http.StatusBadRequest, code, "%s: %v", c.name, body)
		got, ok := f.read(t, f.RootMain, "kutu/ic.txt")
		require.True(t, ok, "%s: the folder lost its file", c.name)
		require.Equal(t, "icerde", got)
		_, ok = f.read(t, f.RootMain, "kutu/alt/iki.txt")
		require.True(t, ok, c.name)
	}
	require.True(t, f.tool(t, tok, "file_delete", map[string]any{"path": ""}).IsError)

	// What is in it goes as before.
	code, body := f.rest(t, tok, http.MethodPost, "/api/ai/delete", map[string]any{"path": "alt"})
	require.Equal(t, http.StatusOK, code, body)
	_, ok := f.read(t, f.RootMain, "kutu/alt/iki.txt")
	require.False(t, ok)
	_, ok = f.read(t, f.RootMain, "kutu/ic.txt")
	require.True(t, ok)
}
