package nfssrv_test

import (
	"testing"

	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/testutil/plainmarktest"
)

// This server stores no readable file in an encrypted folder, and what it does
// store there is not marked (`plaintext` on its row, internal/plainmark).
func TestWhatNFSLeavesInAnEncryptedFolder(t *testing.T) {
	hz := newHarnessCfg(t, func(*nfssrv.Config) {})
	u := hz.user(t, "nfs@example.com")
	st := hz.storage(t, "main")
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))
	plainmarktest.Door(t, hz.store, st.ID, hz.rootOf(t, st), func(rel, content string) error {
		w, err := target.OpenFile("/"+rel, 0o644)
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(content)); err != nil {
			return err
		}
		return w.Close()
	})
}
