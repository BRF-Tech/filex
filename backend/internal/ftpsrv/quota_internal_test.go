package ftpsrv

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	ftpserver "github.com/fclairamb/ftpserverlib"

	"github.com/brf-tech/filex/backend/internal/quota"
)

// Task #429: an account's own ceilings are 552, FTP's "exceeded storage
// allocation", like a file larger than the storage takes (#159), in words of
// the reply's own and not the quota package's ("quota: exceeded").
func TestMapStorageErr_QuotaIs552(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{quota.ErrQuotaExceeded, "quota exceeded"},
		{quota.ErrFileTooLarge, "larger than your per-file upload limit"},
		{fmt.Errorf("stor: %w", quota.ErrQuotaExceeded), "quota exceeded"},
	} {
		got := mapStorageErr(c.err)
		if !errors.Is(got, ftpserver.ErrStorageExceeded) {
			t.Errorf("mapStorageErr(%v) = %v, want ftpserver.ErrStorageExceeded (552)", c.err, got)
			continue
		}
		if !strings.Contains(got.Error(), c.want) || strings.Contains(got.Error(), "quota: ") {
			t.Errorf("mapStorageErr(%v) says %q, want %q in the reply's own words", c.err, got.Error(), c.want)
		}
	}
}
