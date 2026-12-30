// Package mountctl is the control channel of a mounted drive: whoever is at the
// computer asks the running `filex mount` through it what is open, has an
// encrypted folder unlocked or locked, and is told what the mount has to say.
// The terminal (`filex mount status`) and the desktop app use the same one.
//
// It is a named pipe on Windows and a socket in a private folder on macOS and
// Linux, and only the same user of the same computer gets through (endpoint_*).
//
// One message is one line of JSON. A request is
//
//	{"id":1,"op":"unlock","folder":"docs://Accounts","password":"..."}
//
// and its answer, which may come after that of a later request,
//
//	{"id":1,"ok":true,"result":{"root":"docs://Accounts"}}
//	{"id":1,"ok":false,"code":"wrong_password","message":"..."}
//
// After "watch", events come in between, with no id:
//
//	{"event":"notice","kind":"locked","path":"/Accounts","folder":"docs://Accounts",...}
//	{"event":"changed"}
//	{"event":"uploads","uploads":[{"path":"/a.bin","state":"uploading","size":9,"sent":3}],"count":1,"pending":6}
//
// Fields are added and never change their meaning; what a reader does not know
// it passes over. Whoever acts on a message reads code, kind and actions;
// message and text are for people.
//
// ⚠ A password goes through here and nowhere else: no line of the channel is
// ever logged, and an error never repeats a request.
package mountctl

import (
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
)

// Protocol is raised when a reader of the one before would misread it.
const Protocol = 1

// What can be asked.
const (
	OpStatus  = "status"  // Status
	OpUnlock  = "unlock"  // folder, and password or recovery_key: Unlocked
	OpLock    = "lock"    // folder: Unlocked, of which only Root
	OpResolve = "resolve" // path: Place
	OpUnmount = "unmount" // force: nothing, once the drive is gone
	OpWatch   = "watch"   // nothing, and events from then on
	OpLeft    = "left"    // check: []mountfs.LeftFile
	OpRecover = "recover" // item, action, to, readable, password or recovery_key: mountfs.Recovered
	// OpTransfers answers []mountfs.Transfer, the latest uploads that are over.
	OpTransfers = "transfers"
)

// The codes of a refusal. One of recover is mountfs.RecoverError's.
const (
	CodeWrongPassword    = "wrong_password"
	CodeWrongRecoveryKey = "wrong_recovery_key"
	CodeNotEncrypted     = "not_encrypted"
	CodeVault            = "vault"
	CodeBusy             = "busy"      // paths: open for writing
	CodeNotFound         = "not_found" // resolve: there is no such file
	CodeOutside          = "outside"   // resolve: not on this drive
	CodeAuth             = "auth"      // the server wants a new sign-in
	CodeUnknown          = "unknown"   // the server could not tell, or the op is not known
	CodeFailed           = "failed"
)

// Request is one question.
type Request struct {
	ID          int64  `json:"id"`
	Op          string `json:"op"`
	Folder      string `json:"folder,omitempty"`
	Password    string `json:"password,omitempty"`
	RecoveryKey string `json:"recovery_key,omitempty"`
	Path        string `json:"path,omitempty"`
	// Force unmounts although programs have files open for writing. What they
	// wrote so far is saved.
	Force bool `json:"force,omitempty"`
	// Check has the server asked about each file that is left.
	Check bool `json:"check,omitempty"`
	// Item is the id of a file that is left, Action what becomes of it, To where
	// on this computer it is saved, and Readable that the person knows it is not
	// encrypted there (mountfs.Recovery).
	Item     string                `json:"item,omitempty"`
	Action   mountfs.RecoverAction `json:"action,omitempty"`
	To       string                `json:"to,omitempty"`
	Readable bool                  `json:"readable,omitempty"`
}

// Error is a refusal.
type Error struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Paths   []string `json:"paths,omitempty"`
	// Folder is the encrypted folder a password is needed for ("locked").
	Folder string `json:"folder,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Info is what stays the same while the drive is there.
type Info struct {
	// Path is the folder programs open files in ("Z:\", "/home/a/filex-drives/docs"),
	// "" when there is none. Where names the place for a person.
	Path   string `json:"path"`
	Where  string `json:"where"`
	Via    string `json:"via"`
	Remote string `json:"remote"` // "" is every storage
	Server string `json:"server"`
	// Session is SessionMark of the token the drive talks to the server with.
	Session string `json:"session,omitempty"`
	// LeavesCopies: the system keeps readable copies of opened files on this
	// computer's disk for a while. Whoever asks for a password says so.
	LeavesCopies bool      `json:"leaves_copies"`
	ReadOnly     bool      `json:"read_only"`
	Lang         string    `json:"lang"`
	PID          int       `json:"pid"`
	Version      string    `json:"version"`
	Since        time.Time `json:"since"`
}

// Status is the drive now.
type Status struct {
	Protocol int `json:"protocol"`
	Info
	// Control is the address of this channel.
	Control string   `json:"control"`
	Folders []Folder `json:"folders"`
	// Waiting are the files that are saved once their folder is unlocked.
	Waiting []string `json:"waiting"`
	// Uploads are the files that are newer here than on the server, Waiting
	// included, and Pending how many bytes of them are not there yet.
	Uploads []mountfs.Upload `json:"uploads"`
	Pending int64            `json:"pending"`
	// Left is how many files of this account are on this computer because an
	// upload failed for good or an earlier mount did not live to end it. They
	// wait for a decision (OpLeft, OpRecover).
	Left int `json:"left"`
	// Settled: everything that was written through this drive, and before it, is
	// on the server.
	Settled bool `json:"settled"`
}

// Folder is an encrypted folder somebody has come across on the drive.
type Folder struct {
	mountunlock.Folder
	// Path is the folder in the mount ("/Accounts"), and "/" when all of the
	// drive lies in it; File is the same as programs open it.
	Path string `json:"path"`
	File string `json:"file,omitempty"`
}

// Unlocked is the answer to unlock.
type Unlocked struct {
	Root string `json:"root"`
	// Unsaved: the folder is open, and something that waited for it could not
	// be saved. It goes on waiting.
	Unsaved string `json:"unsaved,omitempty"`
}

// Place is a file or folder of the drive on the server.
type Place struct {
	// Remote is its path as the person sees it, and Stored as the server has
	// it: another one when the folder encrypts its names. That is the one an
	// address in the browser takes.
	Remote string `json:"remote"`
	Stored string `json:"stored"`
	Path   string `json:"path"` // in the mount
	Dir    bool   `json:"dir"`
	// Encrypted: it lies in the encrypted folder Root, which is State here.
	Encrypted bool              `json:"encrypted"`
	Root      string            `json:"root,omitempty"`
	State     mountunlock.State `json:"state,omitempty"`
	// Writing: a program here has it open for writing.
	Writing bool `json:"writing"`
}

// Events.
const (
	EventNotice  = "notice"
	EventChanged = "changed" // Status is not what it was
	// EventUploads: Status.Uploads and Pending, when they are not what they
	// were, once a second at the most. Of many only the first are named, and
	// Count is how many there are; without it there is none.
	EventUploads = "uploads"
)

// Event is something nobody asked for.
type Event struct {
	Event   string                 `json:"event"`
	At      time.Time              `json:"at,omitzero"`
	Kind    mountfs.NoticeKind     `json:"kind,omitempty"`
	Path    string                 `json:"path,omitempty"` // in the mount
	File    string                 `json:"file,omitempty"` // as programs open it
	Folder  string                 `json:"folder,omitempty"`
	Person  string                 `json:"person,omitempty"`
	Actions []mountfs.NoticeAction `json:"actions,omitempty"`
	Text    string                 `json:"text,omitempty"`
	Uploads []mountfs.Upload       `json:"uploads,omitempty"`
	Count   int                    `json:"count,omitempty"`
	Pending int64                  `json:"pending,omitempty"`
}

// answer is a line of the server: an answer (ID) or an event.
type answer struct {
	ID     int64 `json:"id"`
	OK     bool  `json:"ok"`
	Result any   `json:"result,omitempty"`
	*Error
}
