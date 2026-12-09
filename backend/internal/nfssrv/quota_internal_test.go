package nfssrv

import (
	"errors"
	"syscall"
	"testing"

	"github.com/brf-tech/filex/backend/internal/quota"
)

// Task #429: the account's quota is NFS3ERR_DQUOT and its per-file upload
// limit NFS3ERR_FBIG (go-nfs answers a WRITE by the errno it finds), where
// both were NFS3ERR_IO - "the disk failed", which a client retries.
func TestMapErr_TheAccountsCeilingsHaveTheirOwnStatus(t *testing.T) {
	if got := mapErr(quota.ErrQuotaExceeded); !errors.Is(got, syscall.EDQUOT) {
		t.Errorf("mapErr(quota exceeded) = %v, want EDQUOT (NFS3ERR_DQUOT)", got)
	}
	got := mapErr(quota.ErrFileTooLarge)
	if !errors.Is(got, syscall.EFBIG) || errors.Is(got, syscall.EDQUOT) {
		t.Errorf("mapErr(per-file limit) = %v, want EFBIG (NFS3ERR_FBIG) alone", got)
	}
}
