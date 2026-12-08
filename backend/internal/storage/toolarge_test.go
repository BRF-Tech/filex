package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"testing"
)

// Issue #159: a storage's size limit is one question with one answer, however
// the driver came to it - wrapped by a driver that speaks a protocol, or the
// errno a local disk answers.
func TestIsTooLarge(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"the sentinel", ErrTooLarge, true},
		{"the sentinel beside the store's own error", fmt.Errorf("%w: %w", ErrTooLarge, errors.New("api error EntityTooLarge")), true},
		{"a local disk past its file-size limit", &fs.PathError{Op: "write", Path: "/srv/root/big.iso", Err: syscall.EFBIG}, true},
		{"a disk that is full is not a size limit", &fs.PathError{Op: "write", Path: "/srv/root/big.iso", Err: syscall.ENOSPC}, false},
		{"a missing object", ErrNotFound, false},
		{"anything else", errors.New("connection reset by peer"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsTooLarge(tc.err); got != tc.want {
				t.Fatalf("IsTooLarge(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
