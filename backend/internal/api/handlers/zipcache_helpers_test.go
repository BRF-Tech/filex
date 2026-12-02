package handlers_test

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// zipCacheDir is the directory of a test's share ZIP cache (sharezip.New).
//
// ⚠ Not t.TempDir. A FOLDER share warms its archive in a goroutine that
// outlives the request on purpose (Share.warmFolderZip: a detached context),
// so the test can end while that goroutine still writes the archive into the
// cache. t.TempDir's cleanup then meets a file appearing under it and fails
// the test - "TempDir RemoveAll cleanup: ... directory not empty" - although
// every assertion passed: TestTenantURLs_ShareAndDropLinks, once in the 0.63
// rehearsal (2026-11-29, task #380) with the browser suites running beside it,
// 40/40 on the re-run. The directory is removed here instead, and tried again
// for a few seconds while a warm is still finishing; what is left after that
// is the system's temp directory's to clear, never a failed test.
func zipCacheDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "filex-zipcache-")
	require.NoError(t, err)
	t.Cleanup(func() {
		for i := 0; i < 50; i++ {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Logf("zip cache %s: still busy after 5s, left for the temp directory", dir)
	})
	return dir
}
