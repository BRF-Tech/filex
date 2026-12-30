package sftpsrv_test

import (
	"testing"

	"github.com/brf-tech/filex/backend/internal/sftpsrv"
	"github.com/brf-tech/filex/backend/internal/testutil/plainmarktest"
)

// This server stores no readable file in an encrypted folder, and what it does
// store there is not marked (`plaintext` on its row, internal/plainmark).
func TestWhatSFTPLeavesInAnEncryptedFolder(t *testing.T) {
	hz := newHarnessCfg(t, func(*sftpsrv.Config) {})
	hz.user(t, "sftp@example.com")
	st := hz.storage(t, "main")
	cl := hz.mustDial(t, "sftp@example.com", testPassword)
	plainmarktest.Door(t, hz.store, st.ID, hz.rootOf(t, st), func(rel, content string) error {
		w, err := cl.Create("/main/" + rel)
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(content)); err != nil {
			return err
		}
		return w.Close()
	})
}
