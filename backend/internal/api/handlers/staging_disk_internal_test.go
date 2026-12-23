package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/staging"
)

// A disk that did not take a part is the server's to mend, and says so without
// naming its folders.
func TestWriteStagingErr_AFullDiskIs507(t *testing.T) {
	w := httptest.NewRecorder()
	(&StagedUpload{}).writeStagingErr(w, httptest.NewRequest(http.MethodPut, "/", nil),
		fmt.Errorf("%w: part 1: write /data/uploads/x: %w", staging.ErrDiskWrite, syscall.ENOSPC))
	require.Equal(t, http.StatusInsufficientStorage, w.Code)
	require.Contains(t, w.Body.String(), `"NO_DISK_SPACE"`)
	require.NotContains(t, w.Body.String(), "/data")
}
