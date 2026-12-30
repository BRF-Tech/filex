package mountsmb

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"golang.org/x/sys/windows"
)

// alone reports whether this is the only filex of this account with drives over
// SMB; it is so until release.
func alone() (release func(), yes bool) {
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return func() {}, true
	}
	return claim("account " + me.User.Sid.String())
}

// claim takes name for this process among all on this computer, until release.
//
// ⚠ Two accounts with a \\localhost\docs each, on two ports: Windows 11 (24H2)
// takes a file there for one and the same. When the second one opened a document
// that is open at the first, the first one's save never left Windows, and its
// program was told "invalid argument" (filex-windows-lab).
func claim(name string) (release func(), free bool) {
	sum := sha256.Sum256([]byte(strings.ToUpper(name)))
	at, err := windows.UTF16PtrFromString(`Global\filex-drive-` + hex.EncodeToString(sum[:8]))
	if err != nil {
		return func() {}, true
	}
	h, err := windows.CreateMutex(nil, false, at)
	if h != 0 {
		release = func() { _ = windows.CloseHandle(h) }
	} else {
		release = func() {}
	}
	// ERROR_ACCESS_DENIED: it is another account's.
	return release, err == nil || (err != windows.ERROR_ALREADY_EXISTS && err != windows.ERROR_ACCESS_DENIED)
}
