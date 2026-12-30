package s3api_test

import (
	"fmt"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/s3api"
	"github.com/brf-tech/filex/backend/internal/testutil/plainmarktest"
)

// This server stores no readable file in an encrypted folder, and what it does
// store there is not marked (`plaintext` on its row, internal/plainmark).
func TestWhatS3LeavesInAnEncryptedFolder(t *testing.T) {
	hz := newHarnessCfg(t, false, func(*s3api.Config) {})
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	plainmarktest.Door(t, hz.store, st.ID, hz.rootOf(t, st), func(rel, content string) error {
		if rec := hz.put(t, key, "https://s3.filex.test/main/"+rel, []byte(content)); rec.Code >= 300 {
			return fmt.Errorf("PUT = %d", rec.Code)
		}
		return nil
	})
}
