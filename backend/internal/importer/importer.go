// Package importer opens the clouds a person can bring their files from.
//
// # The design, in short
//
// An import is somebody's own act: they sign in to their account at another
// cloud, pick a folder there and a folder here, and the files are copied while
// they do something else. Nobody makes a storage for it, and no administrator
// is asked - which is what decides everything else:
//
//   - The address is typed by anybody with an account, so filex makes the
//     request on their word from inside the network. Every request goes
//     through netguard (one address resolved, checked and dialled; no proxy;
//     no redirect followed). A cloud on the internal network is reachable
//     only once the administrator says so (import.allow_private).
//   - The credential is theirs. It is sealed in the database, bound to its
//     row, never in an answer or a log line, and deleted when an import ends
//     with nothing left to do, when the person disconnects, or after a month
//     unused.
//   - The source is only ever read: PROPFIND and GET. Nothing here writes,
//     moves or deletes there. (The one exception is the credential itself:
//     an app password Nextcloud made FOR filex is taken back on disconnect.)
//   - The copying is ops.Transfer, the engine a copy between two storages
//     uses, with the WebDAV storage driver as its source. handlers/
//     imports_run.go decides per file whether, where and what a failure
//     means (ops.TransferHooks.Place and Failed), asking every rule an upload
//     asks: names, app locks, permission, quota, encryption, versions.
//   - import_files (migration 00156) has a row per file. It is what a restart
//     carries on from, how running the same import again knows what has not
//     changed, and the list of what could not be brought. A run counts the
//     source first and compares: "done" means every file found is accounted
//     for.
//   - A run lasts hours, so what it was allowed at its start is asked again
//     on the way: the person's rights and the two switches here (importRun's
//     caller and allowed). And it does not keep a place others wait for
//     (ops.ImportTurn).
//
// Another provider is another value of model.ImportSource.Provider and
// another branch in Open and Connect: a source is an address, an account, a
// sealed credential and a storage.Driver.
package importer

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/netguard"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Rules are what the administrator allows, read when a request is made.
type Rules struct {
	// AllowPrivate: a source on the internal network, and plain http.
	AllowPrivate bool
	// Loopback also lets a source be on this machine. Tests only.
	Loopback bool
}

func (r Rules) policy() netguard.Policy {
	return netguard.Policy{Private: r.AllowPrivate, Loopback: r.Loopback}
}

// Account is a signed-in source: what a source row and its credential are
// made from.
type Account struct {
	URL, Login, Account, Secret string
	// Minted: the credential was made for filex by the sign-in flow.
	Minted bool
}

// Refusal is why a source could not be opened, as an API error code
// (docs/API-ERRORS.md) with its sentence's values. Err is the cause, for the
// log; it names no credential.
type Refusal struct {
	Code   string
	Params apierr.Params
	Err    error
}

func (e *Refusal) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code
}
func (e *Refusal) Unwrap() error { return e.Err }

// The refusals' codes.
const (
	CodeBadAddress   = "import_address_invalid"
	CodePlainHTTP    = "import_address_plain_http"
	CodePrivate      = "import_address_private"
	CodeUnreachable  = "import_source_unreachable"
	CodeRedirected   = "import_source_redirects"
	CodeNotNextcloud = "import_not_nextcloud"
	CodeLoginRefused = "import_login_refused"
	CodeFlowGone     = "import_sign_in_expired"
	CodeTooMany      = "import_too_many"
)

// Classify says what err, a failure of the source, means: a Refusal it
// already is, or one made from what the driver answered. nil when it is not
// about reaching or signing in to the source.
func Classify(err error) *Refusal {
	var r *Refusal
	if errors.As(err, &r) {
		return r
	}
	var status interface{ HTTPStatusCode() int }
	switch {
	case err == nil:
		return nil
	case errors.Is(err, netguard.ErrPrivateTarget):
		return &Refusal{Code: CodePrivate, Err: err}
	case errors.As(err, &status):
		switch code := status.HTTPStatusCode(); {
		case code == http.StatusUnauthorized:
			return &Refusal{Code: CodeLoginRefused, Err: err}
		case code >= 300 && code < 400:
			return &Refusal{Code: CodeRedirected, Err: err}
		}
	}
	if errors.Is(err, storage.ErrUnavailable) {
		return &Refusal{Code: CodeUnreachable, Err: err}
	}
	return nil
}

// Source is an opened source: a driver that is only read.
type Source interface {
	storage.Driver
	CloseIdle()
}

// Open opens the files of a source with its credential, already unsealed.
func Open(ctx context.Context, src *model.ImportSource, secret string, rules Rules) (Source, error) {
	switch src.Provider {
	case model.ProviderNextcloud:
		return openNextcloud(ctx, src, secret, rules)
	}
	return nil, errors.New("import: unknown provider " + src.Provider)
}

// requestTimeout bounds one request of the sign-in; a transfer's are bounded
// for silence by the driver.
const requestTimeout = 20 * time.Second
