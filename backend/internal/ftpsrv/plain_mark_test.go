package ftpsrv_test

import (
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/ftpsrv"
	"github.com/brf-tech/filex/backend/internal/testutil/plainmarktest"
)

// This server stores no readable file in an encrypted folder, and what it does
// store there is not marked (`plaintext` on its row, internal/plainmark).
func TestWhatFTPLeavesInAnEncryptedFolder(t *testing.T) {
	hz := newHarnessCfg(t, func(*ftpsrv.Config) {})
	hz.user(t, "ftp@example.com")
	st := hz.storage(t, "main")
	c := hz.mustLogin(t, "ftp@example.com", testPassword)
	plainmarktest.Door(t, hz.store, st.ID, hz.rootOf(t, st), func(rel, content string) error {
		return c.Stor("/main/"+rel, strings.NewReader(content))
	})
}
