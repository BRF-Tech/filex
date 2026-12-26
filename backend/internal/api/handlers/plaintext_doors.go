package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"syscall"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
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

// encryptedRootAt is the encrypted folder dir is, or lies in. ⚠ An error is
// "not known", and then nothing is written.
//
// ask looks on the storage where the catalogue has no key file (askStorage).
func encryptedRootAt(ctx context.Context, store any, ask askMarker, storageID int64, dir string) (string, bool, error) {
	lk, ok := store.(e2e.NodeByPathLookup)
	if !ok {
		return "", false, nil
	}
	root, enc, err := e2e.FindRootAsking(ctx, lk, storageID, strings.Trim(dir, "/"), ask)
	if err != nil {
		return "", false, encryptionUnknown(fmt.Errorf("%w: %w", e2e.ErrUnknown, err))
	}
	return root, enc, nil
}

// encryptionUnknown is e2e.ErrUnknown with the code a person's screen, and the
// row of a job, says it by. The cause stays in it, for the log.
func encryptionUnknown(err error) error {
	return apierr.New("encryption_unknown", nil, err)
}

// refuseEncryptionUnknown answers it: 503, try again.
func refuseEncryptionUnknown(w http.ResponseWriter, r *http.Request, err error) {
	slog.Warn("encrypted folder lookup failed", slog.String("path", r.URL.Path), slog.String("err", err.Error()))
	writeError(w, r, http.StatusServiceUnavailable, "encryption_unknown", nil)
}

// askMarker reports whether the folder rel holds an encrypted folder's key
// file, by the storage itself.
type askMarker func(rel string) (bool, error)

// driverResolver is every handler's StorageResolver.
type driverResolver = func(int64) (storage.Driver, error)

// askStorage is the askMarker of a storage: the catalogue may not have met a
// key file yet (a storage still being scanned, a lazy one, a folder put there
// past filex). ⚠ Only a definite "not found" is no key file, and
// one held in another letter case is one. A storage that
// does not answer (a timeout, a 403, a 503) is an error, so not known.
func askStorage(ctx context.Context, resolve driverResolver, storageID int64) askMarker {
	if resolve == nil {
		return nil
	}
	return func(rel string) (bool, error) {
		drv, err := resolve(storageID)
		if err != nil {
			return false, err
		}
		marker := path.Join(rel, e2e.MarkerName)
		o, err := drv.Stat(ctx, marker)
		if as, otherwise := storage.HeldAs(err); otherwise && (as == "" || path.Dir(as) == path.Dir(marker)) {
			// The key file in another letter case is one: the folder is
			// encrypted. Any other spelling is rel's own, and nothing is at rel.
			return true, nil
		}
		switch {
		case errors.Is(err, storage.ErrNotFound), errors.Is(err, syscall.ENOTDIR):
			return false, nil
		case err != nil:
			// rel may be a file: a copy names where it lands, and that name can
			// be taken. Nothing lies in a file, whatever the storage calls it.
			if at, aerr := drv.Stat(ctx, rel); rel != "" && aerr == nil && at.Kind == storage.KindFile {
				return false, nil
			}
			return false, err
		}
		return o.Kind != storage.KindDirectory, nil
	}
}

// remembered asks about each folder once: an archive's members share theirs.
// The catalogue is still asked every time, and a folder encrypted through
// filex while the archive unpacks is in it at once.
func (ask askMarker) remembered() askMarker {
	if ask == nil {
		return nil
	}
	none := map[string]bool{}
	return func(rel string) (bool, error) {
		if none[rel] {
			return false, nil
		}
		there, err := ask(rel)
		none[rel] = !there && err == nil
		return there, err
	}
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

// errUploadNotEncrypted: an upload would lie in an encrypted folder as it was
// sent, readable.
var errUploadNotEncrypted = errors.New("the folder is end-to-end encrypted and the file was not encrypted before it was sent")

// uploadRefusal judges one uploaded file by where it goes and by its first
// bytes. Ciphertext, the folder's key file and the file of a long name belong
// there; those are told apart without asking anybody, so an upload the explorer
// encrypted costs no question.
//
// ⚠ It is the shape that is looked at. The server has no key, so it cannot say
// that what follows the magic opens with this folder's.
func uploadRefusal(ctx context.Context, store any, ask askMarker, storageID int64, rel string, head []byte) error {
	if belongsInEncrypted(rel, head) {
		return nil
	}
	_, enc, err := encryptedRootAt(ctx, store, ask, storageID, path.Dir(rel))
	if err != nil {
		return err
	}
	if enc {
		return apierr.New("upload_not_encrypted", nil, errUploadNotEncrypted)
	}
	return nil
}

// refuseUpload answers uploadRefusal's verdict: 409, or 503 when nobody could
// tell. false for no refusal.
func refuseUpload(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errUploadNotEncrypted):
		writeError(w, r, http.StatusConflict, "upload_not_encrypted", nil, "code", codeE2EPlaintextRefused)
	default:
		refuseEncryptionUnknown(w, r, err)
	}
	return true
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
	}).remembered()
}

// askStorages is askStorage for the two storages of a transfer; each folder is
// asked about once.
func askStorages(ctx context.Context, resolve driverResolver) func(storageID int64, rel string) (bool, error) {
	if resolve == nil {
		return nil
	}
	asks := map[int64]askMarker{}
	return func(storageID int64, rel string) (bool, error) {
		if asks[storageID] == nil {
			asks[storageID] = askStorage(ctx, resolve, storageID).remembered()
		}
		return asks[storageID](rel)
	}
}

// guardTransfer is e2e.GuardTransfer, looking on the storages too (ask, of
// askStorages).
func guardTransfer(ctx context.Context, lk e2e.NodeByPathLookup, ask func(int64, string) (bool, error), srcStorageID int64, srcRels []string, dstStorageID int64, dstRel string) error {
	err := e2e.GuardTransferAsking(ctx, lk, ask, srcStorageID, srcRels, dstStorageID, dstRel)
	if errors.Is(err, e2e.ErrUnknown) {
		return encryptionUnknown(err)
	}
	return err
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
	writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
}

// belongsInEncrypted reports whether a member may land in an encrypted folder
// as it is: ciphertext, the folder's key file, or the file that holds a long
// encrypted name. An archive of an encrypted folder is made of these, so it
// can be unpacked where it came from. head is the member's first bytes.
func belongsInEncrypted(name string, head []byte) bool {
	base := path.Base(name)
	return base == e2e.MarkerName || strings.HasSuffix(base, e2e.SidecarSuffix) || e2e.HasEncryptedPrefix(head)
}

// peekedReader puts back the bytes a look at the head took.
type peekedReader struct {
	io.Reader
	io.Closer
}

// peekHead reads the first bytes of rc and answers them with a reader that
// still gives the whole.
func peekHead(rc io.ReadCloser) ([]byte, io.ReadCloser, error) {
	head := make([]byte, len(e2e.MagicPrefix))
	n, err := io.ReadFull(rc, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, rc, err
	}
	head = head[:n]
	return head, peekedReader{io.MultiReader(bytes.NewReader(head), rc), rc}, nil
}
