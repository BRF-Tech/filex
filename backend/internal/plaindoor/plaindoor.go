// Package plaindoor is the one rule about readable files and end-to-end
// encrypted folders, for every door that takes a file: the file API, the files
// the server writes itself (internal/api/handlers), and the protocols (Door:
// WebDAV, SFTP, FTPS, NFS, S3).
//
// Only the client knows a folder's key, so a client encrypts before it sends.
// What arrives is looked at all the same: a folder can become encrypted while a
// file is on its way, and not every client encrypts.
package plaindoor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"syscall"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// RootAt is the encrypted folder dir is, or lies in. ⚠ An error is "not
// known", and then nothing is written.
//
// ask looks on the storage where the catalogue has no key file (AskStorage).
func RootAt(ctx context.Context, store any, ask AskMarker, storageID int64, dir string) (string, bool, error) {
	lk, ok := store.(e2e.NodeByPathLookup)
	if !ok {
		return "", false, nil
	}
	root, enc, err := e2e.FindRootAsking(ctx, lk, storageID, strings.Trim(dir, "/"), ask)
	if err != nil {
		return "", false, Unknown(fmt.Errorf("%w: %w", e2e.ErrUnknown, err))
	}
	return root, enc, nil
}

// Unknown is e2e.ErrUnknown with the code a person's screen, and the row of a
// job, says it by. The cause stays in it, for the log.
func Unknown(err error) error {
	return apierr.New("encryption_unknown", nil, err)
}

// AskMarker reports whether the folder rel holds an encrypted folder's key
// file, by the storage itself.
type AskMarker func(rel string) (bool, error)

// Resolver is every handler's StorageResolver.
type Resolver = func(int64) (storage.Driver, error)

// AskStorage is the AskMarker of a storage: the catalogue may not have met a
// key file yet (a storage still being scanned, a lazy one, a folder put there
// past filex). ⚠ Only a definite "not found" is no key file, and
// one held in another letter case is one. A storage that
// does not answer (a timeout, a 403, a 503) is an error, so not known.
func AskStorage(ctx context.Context, resolve Resolver, storageID int64) AskMarker {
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

// Remembered asks about each folder once: an archive's members share theirs.
// The catalogue is still asked every time, and a folder encrypted through
// filex while the archive unpacks is in it at once.
func (ask AskMarker) Remembered() AskMarker {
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

// ErrUploadNotEncrypted: an upload would lie in an encrypted folder as it was
// sent, readable.
var ErrUploadNotEncrypted = errors.New("the folder is end-to-end encrypted and the file was not encrypted before it was sent")

// UploadRefusal judges one uploaded file by where it goes and by its first
// bytes. Ciphertext, the folder's key file and the file of a long name belong
// there; those are told apart without asking anybody, so an upload the explorer
// encrypted costs no question.
//
// ⚠ It is the shape that is looked at. The server has no key, so it cannot say
// that what follows the magic opens with this folder's.
func UploadRefusal(ctx context.Context, store any, ask AskMarker, storageID int64, rel string, head []byte) error {
	if BelongsInEncrypted(rel, head) {
		return nil
	}
	return refusedIn(ctx, store, ask, storageID, rel)
}

// OpeningRefusal is UploadRefusal for a file whose content has not come yet: a
// WebDAV client that makes an empty file, or takes a lock, before it writes. A
// name only encrypted items have lets it through, and the content is judged
// when it comes.
func OpeningRefusal(ctx context.Context, store any, ask AskMarker, storageID int64, rel string) error {
	base := path.Base(rel)
	if BelongsInEncrypted(rel, nil) || e2e.LooksEncryptedFile(base) || e2e.LooksEncryptedName(base) || inVaultCopy(rel) {
		return nil
	}
	return refusedIn(ctx, store, ask, storageID, rel)
}

// inVaultCopy reports whether rel ends as a pack's or an index file's path in
// a vault does.
func inVaultCopy(rel string) bool {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		if p != "v" {
			continue
		}
		if kind, _, _ := e2e.ParseVaultPath(strings.Join(parts[i:], "/")); kind == e2e.VaultPathPack || kind == e2e.VaultPathIndex {
			return true
		}
	}
	return false
}

func refusedIn(ctx context.Context, store any, ask AskMarker, storageID int64, rel string) error {
	_, enc, err := RootAt(ctx, store, ask, storageID, leafname.Folder(rel))
	if err != nil {
		return err
	}
	if enc {
		return apierr.New("upload_not_encrypted", nil, ErrUploadNotEncrypted)
	}
	return nil
}

// AskStorages is AskStorage for the two storages of a transfer; each folder is
// asked about once.
func AskStorages(ctx context.Context, resolve Resolver) func(storageID int64, rel string) (bool, error) {
	if resolve == nil {
		return nil
	}
	asks := map[int64]AskMarker{}
	return func(storageID int64, rel string) (bool, error) {
		if asks[storageID] == nil {
			asks[storageID] = AskStorage(ctx, resolve, storageID).Remembered()
		}
		return asks[storageID](rel)
	}
}

// GuardTransfer is e2e.GuardTransfer, looking on the storages too (ask, of
// AskStorages).
func GuardTransfer(ctx context.Context, lk e2e.NodeByPathLookup, ask func(int64, string) (bool, error), srcStorageID int64, srcRels []string, dstStorageID int64, dstRel string) error {
	err := e2e.GuardTransferAsking(ctx, lk, ask, srcStorageID, srcRels, dstStorageID, dstRel)
	if errors.Is(err, e2e.ErrUnknown) {
		return Unknown(err)
	}
	return err
}

// BelongsInEncrypted reports whether a member may land in an encrypted folder
// as it is: ciphertext, the folder's key file, or the file that holds a long
// encrypted name. An archive of an encrypted folder is made of these, so it
// can be unpacked where it came from. head is the member's first bytes.
func BelongsInEncrypted(name string, head []byte) bool {
	base := path.Base(name)
	return base == e2e.MarkerName || strings.HasSuffix(base, e2e.SidecarSuffix) || e2e.HasEncryptedPrefix(head)
}

// peekedReader puts back the bytes a look at the head took.
type peekedReader struct {
	io.Reader
	io.Closer
}

// PeekHead reads the first bytes of rc and answers them with a reader that
// still gives the whole.
func PeekHead(rc io.ReadCloser) ([]byte, io.ReadCloser, error) {
	head := make([]byte, len(e2e.MagicPrefix))
	n, err := io.ReadFull(rc, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, rc, err
	}
	head = head[:n]
	return head, peekedReader{io.MultiReader(bytes.NewReader(head), rc), rc}, nil
}
