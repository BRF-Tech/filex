package osmount

import "strconv"

// SMB is a share of an SMB server on this computer, to be attached.
type SMB struct {
	Port  int
	Share string
	// Username and Password are the server's account for this run.
	//
	// ⚠ They are handed to the system by a call or typed into its prompt, and
	// never put on a command line: every program here can read those, and a
	// computer that is watched writes them down.
	Username, Password string
	// Mountpoint is where: a drive letter, a folder. "" is the system's choice.
	Mountpoint string
	// Alone: no other filex of this account has a drive like this, so what
	// Windows says of one is about the past.
	Alone bool
}

// host is the server as the system is told it.
//
// ⚠ localhost and not 127.0.0.1, which Windows takes for the internet: Office
// opens a document from there in Protected View.
const host = "localhost"

func (s SMB) port() string { return strconv.Itoa(s.Port) }
