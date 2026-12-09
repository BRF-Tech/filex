package sftpsrv

import (
	"errors"
	"fmt"
	"testing"

	"github.com/brf-tech/filex/backend/internal/quota"
)

// Task #429: the account's ceilings answer in the reply's own words, the
// per-file limit apart from the quota, and a failure to read the usage is
// the server's own (SSH_FX_FAILURE, no message), never the database's text.
func TestMapStorageErr_TheAccountsCeilings(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{quota.ErrQuotaExceeded, "quota exceeded"},
		{quota.ErrFileTooLarge, "the file is larger than your per-file upload limit"},
	} {
		var r refusal
		if got := mapStorageErr(c.err); !errors.As(got, &r) || r.msg != c.want {
			t.Errorf("mapStorageErr(%v) = %#v, want refusal %q", c.err, got, c.want)
		}
	}
	dbErr := fmt.Errorf("quota: read usage: %w", errors.New("pq: relation \"users\" does not exist"))
	var r refusal
	if got := mapStorageErr(dbErr); errors.As(got, &r) || got.Error() == dbErr.Error() {
		t.Errorf("mapStorageErr(%v) = %v, want the server's failure without its text", dbErr, got)
	}
}
