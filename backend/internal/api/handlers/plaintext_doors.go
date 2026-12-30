package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"

	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// The files the SERVER writes in plaintext: a new document from its template,
// a saved draft, an archive it packs or adds to, the members it takes out of
// one, what an app hands back, what a visitor sends through a file request. Inside
// an end-to-end encrypted folder they would lie readable among files that are
// not, as if they belonged. A copy or a move is stopped there by
// e2e.GuardTransfer and the agent surface by plaintextRefusal; these doors
// ask here.
//
// An upload comes from a client, and only the client knows the folder's key.
// The explorer encrypts before it sends; what arrives is looked at all the same
// (uploadRefusal), because a folder can become encrypted while a file is on its
// way, and not every client is the explorer.
//
// The rule itself is internal/plaindoor's, which /dav asks too.

type (
	askMarker = plaindoor.AskMarker
	// driverResolver is every handler's StorageResolver.
	driverResolver = plaindoor.Resolver
)

var (
	encryptedRootAt    = plaindoor.RootAt
	encryptionUnknown  = plaindoor.Unknown
	askStorage         = plaindoor.AskStorage
	askStorages        = plaindoor.AskStorages
	guardTransfer      = plaindoor.GuardTransfer
	uploadRefusal      = plaindoor.UploadRefusal
	contentRefusal     = plaindoor.ContentRefusal
	belongsInEncrypted = plaindoor.BelongsInEncrypted
	peekHead           = plaindoor.PeekHead

	errUploadNotEncrypted = plaindoor.ErrUploadNotEncrypted
)

// refuseEncryptionUnknown answers encryptionUnknown: 503, try again.
func refuseEncryptionUnknown(w http.ResponseWriter, r *http.Request, err error) {
	slog.Warn("encrypted folder lookup failed", slog.String("path", r.URL.Path), slog.String("err", err.Error()))
	writeError(w, r, http.StatusServiceUnavailable, "encryption_unknown", nil)
}

// errPlaintextIntoEncrypted: a write that runs after its request was answered
// (a queued archive, an app's job) reached a folder that is encrypted by now.
var errPlaintextIntoEncrypted = errors.New("the folder is end-to-end encrypted: nothing is written into it unencrypted")

// plaintextWriteErr is refusePlaintextInto for such a write, asked just before
// the bytes go.
func plaintextWriteErr(ctx context.Context, store any, resolve driverResolver, storageID int64, dir string) error {
	_, enc, err := encryptedRootAt(ctx, store, askStorage(ctx, resolve, storageID), storageID, dir)
	if err != nil {
		return err
	}
	if enc {
		return errPlaintextIntoEncrypted
	}
	return nil
}

// refusePlaintextInto answers 409 when the server is about to write a file of
// its own making into dir and dir is in an encrypted folder.
func refusePlaintextInto(w http.ResponseWriter, r *http.Request, store any, ask askMarker, storageID int64, dir string) bool {
	_, enc, err := encryptedRootAt(r.Context(), store, ask, storageID, dir)
	if err != nil {
		refuseEncryptionUnknown(w, r, err)
		return true
	}
	if !enc {
		return false
	}
	writeError(w, r, http.StatusConflict, "plaintext_into_encrypted", nil, "code", "E2E_PLAINTEXT_REFUSED")
	return true
}

// refuseUpload answers uploadRefusal's verdict: 409, or 503 when nobody could
// tell. false for no refusal.
func refuseUpload(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errUploadNotEncrypted):
		writeError(w, r, http.StatusConflict, "upload_not_encrypted", nil, "code", codeE2EPlaintextRefused)
	case errors.Is(err, e2e.ErrOtherKey):
		writeError(w, r, http.StatusConflict, "encryption_key_changed", nil, "code", codeE2EKeyChanged)
	default:
		refuseEncryptionUnknown(w, r, err)
	}
	return true
}

// uploadKeyParam is where a client says which folder key it encrypted an upload
// under (e2e.KeyIDOf): a field of the multipart form, a query parameter of a
// staged commit. An older client sends none, an older server ignores it.
const uploadKeyParam = "e2e_key"

// keyStill is e2e.SameKey as the condition of a write: the folder rel is in has
// the key id, or none that is known of. Without an id nothing is asked. It
// answers e2e.ErrOtherKey, or an error of encryptionUnknown.
func keyStill(store any, ask askMarker, drv storage.Driver, storageID int64, rel, id string) writehook.Still {
	return func(ctx context.Context) error {
		if id == "" {
			return nil
		}
		root, enc, err := encryptedRootAt(ctx, store, ask, storageID, path.Dir(rel))
		if err != nil || !enc {
			return err
		}
		if err := e2e.SameKey(ctx, drv, root, id); errors.Is(err, e2e.ErrUnknown) {
			return encryptionUnknown(err)
		} else if err != nil {
			return err
		}
		return nil
	}
}

// refuseKeyStill answers what keyStill refused; false for any other error.
func refuseKeyStill(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, e2e.ErrOtherKey) && !errors.Is(err, e2e.ErrUnknown) {
		return false
	}
	return refuseUpload(w, r, err)
}

// uploadAsk is askStorage for the upload doors: a folder the catalogue vouches
// for is not looked at again on the storage, as the listing the explorer
// decides by does not either (annotateE2e). A thousand small files into a
// catalogued folder of an object store would otherwise ask it about each folder
// on the way up, a thousand times over.
func (h *Manager) uploadAsk(ctx context.Context, s *model.Storage) askMarker {
	ask := askStorage(ctx, h.StorageResolver, s.ID)
	if ask == nil {
		return nil
	}
	return askMarker(func(rel string) (bool, error) {
		if h.vouchesFor(s, rel) {
			return false, nil
		}
		return ask(rel)
	}).Remembered()
}

// TransferGuard is e2e.GuardTransfer for the operations worker
// (ops.Service.SetTransferGuard): one per run of a job.
func TransferGuard(store e2e.NodeByPathLookup, resolve driverResolver) func(ctx context.Context, srcStorageID, dstStorageID int64) func(src, dstDir string) error {
	return func(ctx context.Context, srcStorageID, dstStorageID int64) func(src, dstDir string) error {
		ask := askStorages(ctx, resolve)
		return func(src, dstDir string) error {
			return guardTransfer(ctx, store, ask, srcStorageID, []string{src}, dstStorageID, dstDir)
		}
	}
}

// writeTransferRefusal answers what e2e.GuardTransfer said of a copy or a
// move: 409 with its sentence, or 503 when nobody could tell.
func writeTransferRefusal(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, e2e.ErrUnknown) {
		refuseEncryptionUnknown(w, r, err)
		return
	}
	// `error` is the sentence, as it always was; the code is for a program.
	writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": codeE2EBoundary})
}
