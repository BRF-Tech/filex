package osmount

import "github.com/brf-tech/filex/backend/internal/davlogin"

// The address of a drive's WebDAV server is random, but no secret from the
// other accounts of the computer: macOS shows it to everybody in the list of
// mounts and in the arguments of the program that mounts, Linux in the same two
// places. So the server also asks for a user name and a password made for this
// mount, which the program that mounts is given where nobody else can read them
// (internal/davlogin), never in an argument.
//
// ⚠ Not on Windows: its WebDAV client sends a password over plain http only
// after an administrator changed a setting (BasicAuthLevel), so asking for one
// would stop the drive from mounting. There the address is not
// in a place an ordinary account can read of another one's: the arguments of its
// programs and the drives of its session are its own.

// NewLogin is the login of a drive on goos, nil where none is asked for.
func NewLogin(goos string) (*davlogin.Login, error) {
	if goos == "windows" {
		return nil, nil
	}
	return davlogin.New()
}

// webdavArgs are macOS's mount_webdav arguments: -i asks for the login on the
// terminal, -S keeps it from showing dialogs of its own.
func webdavArgs(d DAV, dir string) []string {
	args := []string{"-S", "-v", VolumeName(d.Label), d.URL, dir}
	if d.Login != nil {
		args = append([]string{"-i"}, args...)
	}
	return args
}
