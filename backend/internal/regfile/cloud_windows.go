package regfile

import (
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// maybeCloudFile: Go calls a file with a reparse point it does not know
// "irregular", and the files of a sync folder (Files On-Demand, OneDrive) are
// that to a program that sees them as what they are. They are files all the
// same; cloudFile says of the open one whether it is that.
func maybeCloudFile(fi fs.FileInfo) bool { return fi.Mode().Type() == fs.ModeIrregular }

func cloudFile(f *os.File) bool {
	var tag struct{ attributes, reparse uint32 }
	if windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))) != nil {
		return false
	}
	return isCloudTag(tag.reparse)
}

// isCloudTag: IO_REPARSE_TAG_CLOUD and its sixteen variants.
func isCloudTag(tag uint32) bool { return tag&^0xF000 == 0x9000001A }
