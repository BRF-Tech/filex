package handlers_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

// An encrypted file that a program changed which knows nothing of the
// encryption starts as one does. By both doors of an upload, over the file and
// as a new one, it is refused, and the encrypted one stays.
func TestPlaintextDoors_AnEncryptedFileThatWasChanged(t *testing.T) {
	f := newStagedFixture(t)
	sealed := sealedtest.File("one", 40)
	small := func(name, body string) int {
		code, _ := f.hnxMultipart(t, "Kasa", []hnxPart{{filename: name, content: body}})
		return code
	}
	inParts := func(name, body string) int {
		size := int64(len(body))
		code, begun := f.begin(t, map[string]any{"path": "main://Kasa", "name": name, "size": size})
		require.Equal(t, http.StatusOK, code, "%v", begun)
		id := begun["id"].(string)
		code, out := f.putChunk(t, id, 0, size, size, []byte(body))
		require.Equal(t, http.StatusOK, code, "%v", out)
		code, out = f.commit(t, id)
		if code == http.StatusAccepted {
			require.Equal(t, "ok", f.waitForOp(t, num(out["op_id"])))
		}
		return code
	}
	require.Equal(t, http.StatusOK, small(e2eKeyFile, aKeyFile))
	require.Equal(t, http.StatusOK, small("a.txt", sealed))
	all, fresh := sealedtest.Changed(sealed)
	for door, send := range map[string]func(name, body string) int{"small": small, "in parts": inParts} {
		for what, body := range all {
			assert.Equal(t, http.StatusConflict, send("a.txt", body), "%s: %s", door, what)
			assert.Equal(t, sealed, f.fileText(t, "Kasa/a.txt"), "%s: %s", door, what)
		}
		for what, body := range fresh {
			assert.Equal(t, http.StatusConflict, send("yeni.bin", body), "%s: a new file, %s", door, what)
		}
		assert.Less(t, send("a.txt", sealed), 300, "%s: the same again", door)
		next := sealedtest.File("two of "+door, 40)
		assert.Less(t, send("a.txt", next), 300, "%s: encrypted anew", door)
		assert.Equal(t, next, f.fileText(t, "Kasa/a.txt"), door)
		assert.Less(t, send("a.txt", sealed), 300, door)
	}
	assert.Equal(t, http.StatusConflict, f.saveText(t, "main://Kasa/a.txt", sealed+sealedtest.Text))
}
