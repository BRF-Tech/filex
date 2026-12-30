//go:build !windows

package regfile

import (
	"io/fs"
	"os"
)

func maybeCloudFile(fs.FileInfo) bool { return false }
func cloudFile(*os.File) bool         { return false }
