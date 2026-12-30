package mountfs

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/brf-tech/filex/backend/internal/cliclient"
)

// One classification of an error, shared by every platform binding.
//
// ⚠ It lives here rather than in each binding because the two bindings speak
// different vocabularies — Linux wants a syscall.Errno, WinFsp wants a negative
// cgofuse constant — and the thing that must NOT differ between them is which
// failure counts as "no such file" and which counts as "out of space". Two
// copies of that judgement would drift, and the drift would show up as a
// Windows mount reporting a quota rejection as a generic I/O error.

// ErrKind is what went wrong, in terms a filesystem can express.
type ErrKind int

const (
	// ErrNone is success.
	ErrNone ErrKind = iota
	// ErrIO is the fallback: something failed and nothing more precise fits.
	ErrIO
	// ErrNotFound — the path is not there.
	ErrNotFound
	// ErrDenied — the caller may not do this.
	ErrDenied
	// ErrExists — something is already there.
	ErrExists
	// ErrReadOnlyFS — the mount, or the storage behind it, refuses writes.
	ErrReadOnlyFS
	// ErrNoSpace — a quota or a disk said no. ⚠ Distinct from ErrDenied on
	// purpose: "you are out of space" is a thing the user can act on, and
	// every file manager on both platforms shows it differently.
	ErrNoSpace
	// ErrTooBig — the file is larger than the write spool allows.
	ErrTooBig
	// ErrBadName — the server refused the request as malformed: above all a
	// name no filex door may create (a backslash, `...`; internal/leafname).
	// EINVAL, which a file manager shows as "invalid argument", rather than
	// the "input/output error" that reads as a broken disk.
	ErrBadName
	// ErrNameTooLong — the storage could not hold a name that long
	// (ENAMETOOLONG, the errno a local disk gives for the same name).
	ErrNameTooLong
	// ErrStale — the file open here is no longer the server's: somebody else
	// saved or deleted it meanwhile. ESTALE, "stale file handle", what a
	// network file system has always said for this; Windows has no such word
	// and gets an I/O error.
	ErrStale
	// ErrEncrypted — an end-to-end encrypted folder is the reason: the file was
	// not encrypted before it was sent, or it was to be moved into or out of
	// one. The programs see "permission denied": there is no errno for it, and
	// "file exists", which its 409 was read as, sends people looking for a file
	// that is not there. The mount's own window says the rest (keep, renamed).
	ErrEncrypted
)

// nameTooLongCode is the code the server's refusal carries for a name the
// storage could not hold (storage.IsNameTooLong, task #238).
const nameTooLongCode = "name_too_long"

// Classify turns an error from the filex client into an ErrKind.
func Classify(err error) ErrKind {
	if err == nil {
		return ErrNone
	}
	switch {
	case err == io.EOF: //nolint:errorlint // ⚠⚠ a request whose connection was cut wraps one
		return ErrNone
	case errors.Is(err, errReadOnly):
		return ErrReadOnlyFS
	case errors.Is(err, errStale):
		return ErrStale
	case errors.Is(err, errEdited):
		return ErrDenied
	case errors.Is(err, ErrTooLarge):
		return ErrTooBig
	case errors.Is(err, cliclient.ErrTargetExists):
		return ErrExists
	case os.IsNotExist(err):
		return ErrNotFound
	case os.IsExist(err):
		return ErrExists
	case os.IsPermission(err), errors.Is(err, fs.ErrPermission):
		return ErrDenied
	}
	// The server's own status is the most reliable signal there is — it is the
	// only place that knows whether 403 meant "not yours" or 507 meant "no
	// room", and both look identical from here otherwise.
	var apiErr *cliclient.APIError
	if errors.As(err, &apiErr) {
		if strings.EqualFold(apiErr.Code, nameTooLongCode) {
			return ErrNameTooLong
		}
		if code, _ := encryptionRefusal(err); code != "" {
			return ErrEncrypted
		}
		switch apiErr.Status {
		case 400:
			return ErrBadName
		case 401, 403:
			return ErrDenied
		case 404:
			return ErrNotFound
		case 409:
			return ErrExists
		case 413, 507:
			return ErrNoSpace
		case 414:
			return ErrNameTooLong
		}
	}
	return ErrIO
}

// The codes of the server's refusals about end-to-end encrypted folders
// (docs/E2E-ENCRYPTION.md).
const (
	// refusedPlaintext: the file would lie readable in one.
	refusedPlaintext = "E2E_PLAINTEXT_REFUSED"
	// refusedBoundary: a move into one, out of one or between two.
	refusedBoundary = "E2E_BOUNDARY"
)

// encryptionRefusal is the server's refusal when an encrypted folder is the
// reason of it, and which of the two it is; "" for every other error.
func encryptionRefusal(err error) (code string, refusal *cliclient.APIError) {
	if !errors.As(err, &refusal) {
		return "", nil
	}
	var body struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(refusal.Body, &body) != nil {
		return "", nil
	}
	switch body.Code {
	case refusedPlaintext, refusedBoundary:
		return body.Code, refusal
	}
	return "", nil
}
