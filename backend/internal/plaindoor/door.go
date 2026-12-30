package plaindoor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/sharezip"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Door is the rule for the protocols, whose clients do not encrypt: WebDAV,
// SFTP, FTPS, NFS and S3. Into an encrypted folder goes what is encrypted
// already (a copy of such a folder put back, a sync of one, a vault's packs),
// and nothing else: the content, and in a folder whose names are encrypted
// (level 2) every new name.
//
// Every method answers nil, a refusal (Refused), or an error for "nobody could
// tell", and then nothing is written either. Say is what the person is told.
type Door struct {
	// Store is the catalogue (e2e.NodeByPathLookup; without it nothing is
	// refused, as everywhere).
	Store   any
	Resolve Resolver
}

// ErrNameNotEncrypted: a new name would be readable in a folder whose names
// are encrypted.
var ErrNameNotEncrypted = errors.New("the folder's names are end-to-end encrypted and this name is not")

// Refused reports whether err is the rule's no, rather than a question nobody
// could answer.
func Refused(err error) bool {
	return errors.Is(err, ErrUploadNotEncrypted) || errors.Is(err, ErrNameNotEncrypted)
}

// Say is err for the person whose session ctx is, in their language.
func Say(ctx context.Context, err error) string {
	lang := srvtext.Pick()
	if u := auth.UserFrom(ctx); u != nil {
		lang = srvtext.Pick(u.Locale)
	}
	key := "encryption_unknown"
	switch {
	case errors.Is(err, ErrNameNotEncrypted):
		key = "name_not_encrypted"
	case errors.Is(err, ErrUploadNotEncrypted):
		key = "upload_not_encrypted"
	}
	return srvtext.Text(lang, "server.error."+key, nil)
}

func (d Door) root(ctx context.Context, storageID int64, dir string) (string, bool, error) {
	return RootAt(ctx, d.Store, AskStorage(ctx, d.Resolve, storageID), storageID, dir)
}

// Upload judges a file about to be written at rel by its first bytes: the
// answer a client can have before it sent the rest. Whole judges the rest.
// ⚠ It is asked before anything at rel changes: a refusal leaves what was there.
func (d Door) Upload(ctx context.Context, storageID int64, rel string, head []byte) error {
	if len(head) == 0 {
		return d.empty(ctx, storageID, rel)
	}
	if !BelongsInEncrypted(path.Join(path.Dir(rel), landed(path.Base(rel))), head) {
		if err := UploadRefusal(ctx, d.Store, AskStorage(ctx, d.Resolve, storageID), storageID, rel, head); err != nil {
			return err
		}
	}
	return d.Name(ctx, storageID, rel)
}

// empty judges a file of no bytes: a name only an encrypted item has may be
// made so, and nothing is ever replaced by one.
func (d Door) empty(ctx context.Context, storageID int64, rel string) error {
	if path.Base(rel) == storage.EmptyMarker {
		return nil
	}
	if err := OpeningRefusal(ctx, d.Store, AskStorage(ctx, d.Resolve, storageID), storageID, rel); err != nil {
		return err
	}
	_, err := d.Placeholder(ctx, storageID, rel)
	return err
}

// Placeholder judges a file made, or cut, to nothing by a protocol that sends
// its content in later requests (NFS): there is nothing readable in it yet, and
// the content is judged when it comes (Upload). ⚠ A file that holds something
// is not emptied: the content may be refused, and the document would be gone.
// encrypted says rel lies in an encrypted folder.
func (d Door) Placeholder(ctx context.Context, storageID int64, rel string) (encrypted bool, err error) {
	root, enc, err := d.root(ctx, storageID, leafname.Folder(rel))
	if err != nil || !enc {
		return false, err
	}
	if path.Base(rel) == storage.EmptyMarker {
		return true, nil
	}
	drv, err := d.Resolve(storageID)
	if err != nil {
		return true, Unknown(err)
	}
	switch o, err := drv.Stat(ctx, rel); {
	case err == nil && o.Kind != storage.KindDirectory && o.Size > 0:
		return true, apierr.New("upload_not_encrypted", nil, ErrUploadNotEncrypted)
	case err != nil && !errors.Is(err, storage.ErrNotFound):
		return true, Unknown(err)
	}
	return true, d.name(ctx, drv, root, rel)
}

// Name judges the name a new file or folder is given at rel. A file that is
// there already keeps the name it has.
func (d Door) Name(ctx context.Context, storageID int64, rel string) error {
	if !slices.ContainsFunc(strings.Split(strings.Trim(rel, "/"), "/"), readableName) {
		return nil
	}
	root, enc, err := d.root(ctx, storageID, leafname.Folder(rel))
	if err != nil || !enc {
		return err
	}
	drv, err := d.Resolve(storageID)
	if err != nil {
		return Unknown(err)
	}
	return d.name(ctx, drv, root, rel)
}

// name is Name in the encrypted folder root. The folders on the way are asked
// too: an object store makes them with the file.
func (d Door) name(ctx context.Context, drv storage.Driver, root, rel string) error {
	if inVaultCopy(rel) {
		return nil
	}
	hidden, known := false, false
	root = strings.Trim(root, "/")
	for at := strings.Trim(rel, "/"); at != root && at != "." && at != ""; at = path.Dir(at) {
		if !readableName(path.Base(at)) {
			continue
		}
		if !known {
			var err error
			if hidden, err = namesHidden(ctx, drv, root); err != nil {
				return err
			}
			known = true
		}
		if !hidden {
			return nil
		}
		switch _, err := drv.Stat(ctx, at); {
		case err == nil:
			return nil // it has the name, and so has all above it
		case !errors.Is(err, storage.ErrNotFound):
			return Unknown(err)
		}
		return apierr.New("name_not_encrypted", nil, ErrNameNotEncrypted)
	}
	return nil
}

// readableName: base is not a name an encrypted folder's client gives.
func readableName(base string) bool {
	base = landed(base)
	return !BelongsInEncrypted(base, nil) && base != storage.EmptyMarker && !e2e.LooksEncryptedName(base)
}

// partSuffixes end the name of an upload that has not finished.
var partSuffixes = []string{".partial", ".filepart", ".part", ".tmp"}

// landed is the name a client that uploads beside the file and renames gives
// it in the end: `<name>.<8 characters>.partial` (rclone), `<name>.filepart`
// (WinSCP), `.<name>.<6 characters>` (rsync). A copy of an encrypted folder put
// back with one of them is judged by the names it ends with; the rename is
// judged again. base itself when it is no such name of an encrypted item.
func landed(base string) string {
	known := func(s string) bool { return BelongsInEncrypted(s, nil) || e2e.LooksEncryptedName(s) }
	core := base
	for _, s := range partSuffixes {
		if cut, ok := strings.CutSuffix(base, s); ok {
			core = cut
			break
		}
	}
	if core != base && known(core) {
		return core
	}
	if i := strings.LastIndexByte(core, '.'); i > 0 && len(core)-i-1 <= 8 {
		if cut := core[:i]; core != base && known(cut) {
			return cut
		} else if cut, ok := strings.CutPrefix(cut, "."); ok && known(cut) {
			return cut
		}
	}
	return base
}

// maxKeyFile bounds what is read of a key file.
const maxKeyFile = 1 << 20

// namesHidden reports whether the encrypted folder root has every name in it
// encrypted: level 2, and not a change to it still under way.
func namesHidden(ctx context.Context, drv storage.Driver, root string) (bool, error) {
	rc, err := drv.Read(ctx, path.Join(root, e2e.MarkerName))
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, Unknown(err)
	}
	defer rc.Close()
	key, err := io.ReadAll(io.LimitReader(rc, maxKeyFile))
	if err != nil {
		return false, Unknown(err)
	}
	var m struct {
		Names struct {
			Pending bool `json:"pending"`
		} `json:"names"`
	}
	_ = json.Unmarshal(key, &m)
	return e2e.NamesEncrypted(key) && !m.Names.Pending, nil
}

// Carried judges a move or a copy of src to dst: what is encrypted already
// goes into an encrypted folder, a readable file does not, alone or anywhere
// in a folder. A rename inside one folder is asked about the new name only.
// Taking something out is not this rule's business.
func (d Door) Carried(ctx context.Context, srcStorageID int64, src string, dstStorageID int64, dst string) error {
	if err := d.carried(ctx, srcStorageID, src, dstStorageID, dst); err != nil {
		return err
	}
	return d.replaces(ctx, srcStorageID, src, dstStorageID, dst)
}

func (d Door) carried(ctx context.Context, srcStorageID int64, src string, dstStorageID int64, dst string) error {
	lk, ok := d.Store.(e2e.NodeByPathLookup)
	if !ok {
		return nil
	}
	err := GuardTransfer(ctx, lk, AskStorages(ctx, d.Resolve), srcStorageID, []string{src}, dstStorageID, leafname.Folder(dst))
	if errors.Is(err, e2e.ErrUnknown) {
		return err
	}
	// Between two encrypted folders too, and an encrypted folder into another:
	// a file written in the clear before lies readable in the first.
	if !errors.Is(err, e2e.ErrPlaintextIntoEncrypted) && !errors.Is(err, e2e.ErrAcrossEncrypted) && !errors.Is(err, e2e.ErrNestedEncrypted) {
		return d.Name(ctx, dstStorageID, dst)
	}
	drv, err := d.Resolve(srcStorageID)
	if err != nil {
		return Unknown(err)
	}
	obj, err := drv.Stat(ctx, src)
	if errors.Is(err, storage.ErrNotFound) {
		return nil // the door's own "not found"
	}
	if err != nil {
		return Unknown(err)
	}
	if obj.Kind != storage.KindDirectory {
		// It may become the key file, or a long name's file.
		if !BelongsInEncrypted(dst, nil) {
			if err := d.carriedWhole(ctx, drv, src); err != nil {
				return err
			}
		}
		return d.Name(ctx, dstStorageID, dst)
	}
	files, empty, err := sharezip.CollectTree(ctx, drv, src)
	if err != nil {
		return Unknown(err)
	}
	for _, f := range files {
		if err := d.carriedWhole(ctx, drv, f.Path); err != nil {
			return err
		}
	}
	if err := d.Name(ctx, dstStorageID, dst); err != nil {
		return err
	}
	into, err := d.Resolve(dstStorageID)
	if err != nil {
		return Unknown(err)
	}
	root, enc, err := d.root(ctx, dstStorageID, leafname.Folder(dst))
	if err != nil || !enc {
		return err
	}
	hidden, err := namesHidden(ctx, into, root)
	if err != nil || !hidden {
		return err
	}
	for _, f := range append(files, empty...) {
		if f.Rel != "" && !inVaultCopy(f.Rel) && slices.ContainsFunc(strings.Split(f.Rel, "/"), readableName) {
			return apierr.New("name_not_encrypted", nil, ErrNameNotEncrypted)
		}
	}
	return nil
}

// SealedAt reports whether the file at rel is encrypted, by its first bytes.
func SealedAt(ctx context.Context, drv storage.Driver, rel string) bool {
	rc, err := drv.Read(ctx, rel)
	if err != nil {
		return false
	}
	defer rc.Close()
	head, _, err := PeekHead(rc)
	return err == nil && BelongsInEncrypted(rel, head)
}

// Peek is PeekHead for a stream whose failure is the writer's to report: the
// error comes after the bytes that were read.
func Peek(r io.Reader) ([]byte, io.Reader) {
	head, whole, err := PeekHead(io.NopCloser(r))
	if err != nil {
		return head, failing{err}
	}
	return head, whole
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }
