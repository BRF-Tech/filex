//go:build !windows

package filesync

import (
	"errors"
	"os"
	"syscall"
)

func isDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
func isInUse(err error) bool       { return errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.ETXTBSY) }
func isNameTooLong(err error) bool { return errors.Is(err, syscall.ENAMETOOLONG) }

// nameOnly: Files On-Demand is Windows'.
func nameOnly(os.FileInfo) bool { return false }
