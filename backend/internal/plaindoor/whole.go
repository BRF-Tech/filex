package plaindoor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// The first bytes say what a file claims to be. In an encrypted folder all of
// it has to be: a client that adds to an encrypted file, or writes into the
// middle of one, sends a file with the right start and a readable rest.

// ContentRefusal is UploadRefusal for a file that is there from its first byte
// to its last. body is read, and left at its start.
func ContentRefusal(ctx context.Context, store any, ask AskMarker, drv storage.Driver, storageID int64, rel string, body io.ReadSeeker) error {
	head := make([]byte, len(e2e.MagicPrefix))
	n, err := io.ReadFull(body, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := UploadRefusal(ctx, store, ask, storageID, rel, head[:n]); err != nil {
		return err
	}
	if !judgedByContent(rel, head[:n]) {
		return nil
	}
	_, enc, unknown := RootAt(ctx, store, ask, storageID, leafname.Folder(rel))
	if unknown == nil && !enc {
		return nil
	}
	return onlyIf(unknown, wholeRefusal(ctx, drv, rel, body))
}

// onlyIf is the refusal of a content where it could not be told whether the
// folder is encrypted: what goes into both needs no answer, and what does not
// has that error for one.
func onlyIf(unknown, refusal error) error {
	if unknown != nil && errors.Is(refusal, ErrUploadNotEncrypted) {
		return unknown
	}
	return refusal
}

// judgedByContent: rel may go into an encrypted folder for its content, not for
// its name (the key file, the file of a long name).
func judgedByContent(rel string, head []byte) bool {
	return e2e.HasEncryptedPrefix(head) && !BelongsInEncrypted(rel, nil)
}

func wholeRefusal(ctx context.Context, drv storage.Driver, rel string, body io.ReadSeeker) error {
	refused := apierr.New("upload_not_encrypted", nil, ErrUploadNotEncrypted)
	if err := e2e.CheckSealed(body); errors.Is(err, e2e.ErrNotSealed) {
		return refused
	} else if err != nil {
		return err
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return err
	}
	changed, err := changedInPart(ctx, drv, rel, body)
	if err != nil {
		return err
	}
	if changed {
		return refused
	}
	_, err = body.Seek(0, io.SeekStart)
	return err
}

// changedInPart reports whether body has the header of the encrypted file at
// rel and not its content. Every encryption draws a new key or nonce, so
// nothing that encrypts makes such a file: something was added to the one that
// is there, taken from it or written into it. A file that is no whole
// encrypted file itself may be replaced, by the good copy of it too.
func changedInPart(ctx context.Context, drv storage.Driver, rel string, body io.Reader) (bool, error) {
	if drv == nil {
		return false, nil
	}
	o, err := drv.Stat(ctx, rel)
	if err != nil || o.Kind == storage.KindDirectory || o.Size == 0 {
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return false, Unknown(err)
		}
		return false, nil
	}
	there, err := drv.Read(ctx, rel)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, Unknown(err)
	}
	defer there.Close()
	mine, err := e2e.SealHead(body)
	if err != nil {
		return false, err
	}
	theirs, err := e2e.SealHead(there)
	if errors.Is(err, e2e.ErrNotSealed) {
		return false, nil
	}
	if err != nil {
		return false, Unknown(err)
	}
	if !bytes.Equal(mine, theirs) {
		return false, nil
	}
	same, err := sameRest(body, there)
	if err != nil || same {
		return false, err
	}
	again, err := drv.Read(ctx, rel)
	if err != nil {
		return false, Unknown(err)
	}
	defer again.Close()
	switch err := e2e.CheckSealed(again); {
	case errors.Is(err, e2e.ErrNotSealed):
		return false, nil
	case err != nil:
		return false, Unknown(err)
	}
	return true, nil
}

func sameRest(a, b io.Reader) (bool, error) {
	x, y := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, errA := io.ReadFull(a, x)
		m, errB := io.ReadFull(b, y)
		for _, err := range []error{errA, errB} {
			if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				return false, err
			}
		}
		if !bytes.Equal(x[:n], y[:m]) {
			return false, nil
		}
		if errA != nil || errB != nil {
			return true, nil
		}
	}
}

// Whole is Upload for a file that is there from its first byte to its last.
// body is read, and left at its start. ⚠ Like Upload it is asked before
// anything at rel changes.
func (d Door) Whole(ctx context.Context, storageID int64, rel string, body io.ReadSeeker) error {
	head := make([]byte, len(e2e.MagicPrefix))
	n, err := io.ReadFull(body, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := d.Upload(ctx, storageID, rel, head[:n]); err != nil {
		return err
	}
	if !judgedByContent(rel, head[:n]) {
		return nil
	}
	enc, unknown := d.Inside(ctx, storageID, rel)
	if unknown == nil && !enc {
		return nil
	}
	drv, err := d.Resolve(storageID)
	if err != nil {
		return Unknown(err)
	}
	return onlyIf(unknown, wholeRefusal(ctx, drv, rel, body))
}

// Inside reports whether rel lies in an encrypted folder.
func (d Door) Inside(ctx context.Context, storageID int64, rel string) (bool, error) {
	_, enc, err := d.root(ctx, storageID, leafname.Folder(rel))
	return enc, err
}

// ErrBody: the content could not be read to its end.
var ErrBody = errors.New("the content could not be read")

// Take is Whole for a content that is still coming. What goes into an encrypted
// folder is kept in a file of the server until all of it was judged, because a
// storage that writes in place has lost the old file by then; anything else
// passes through as it comes. The file is gone when ctx, the request's, ends.
func (d Door) Take(ctx context.Context, storageID int64, rel string, r io.Reader) (io.Reader, error) {
	head, whole := Peek(r)
	if err := d.Upload(ctx, storageID, rel, head); err != nil {
		return nil, err
	}
	if !judgedByContent(rel, head) {
		return whole, nil
	}
	if enc, err := d.Inside(ctx, storageID, rel); err == nil && !enc {
		return whole, nil
	}
	f, err := os.CreateTemp("", "filex-sealed-*")
	if err != nil {
		return nil, err
	}
	drop := func() {
		_ = f.Close()
		_ = os.Remove(f.Name())
	}
	if _, err := io.Copy(f, whole); err != nil {
		drop()
		return nil, errors.Join(ErrBody, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		drop()
		return nil, err
	}
	if err := d.Whole(ctx, storageID, rel, f); err != nil {
		drop()
		return nil, err
	}
	context.AfterFunc(ctx, drop)
	return f, nil
}

// carriedWhole judges the content of one file that is moved or copied into an
// encrypted folder.
func (d Door) carriedWhole(ctx context.Context, drv storage.Driver, rel string) error {
	if BelongsInEncrypted(rel, nil) {
		return nil
	}
	rc, err := drv.Read(ctx, rel)
	if err != nil {
		return Unknown(err)
	}
	defer rc.Close()
	switch err := e2e.CheckSealed(rc); {
	case errors.Is(err, e2e.ErrNotSealed):
		return apierr.New("upload_not_encrypted", nil, ErrUploadNotEncrypted)
	case err != nil:
		return Unknown(err)
	}
	return nil
}

// replaces refuses a move or a copy of the file src onto the encrypted file
// dst was made from (changedInPart).
func (d Door) replaces(ctx context.Context, srcStorageID int64, src string, dstStorageID int64, dst string) error {
	if d.Resolve == nil || BelongsInEncrypted(dst, nil) {
		return nil
	}
	into, err := d.Resolve(dstStorageID)
	if err != nil {
		return Unknown(err)
	}
	if o, err := into.Stat(ctx, dst); err != nil || o.Kind == storage.KindDirectory {
		return nil // nothing there, or the door's own answer to come
	}
	from, err := d.Resolve(srcStorageID)
	if err != nil {
		return Unknown(err)
	}
	if o, err := from.Stat(ctx, src); err != nil || o.Kind == storage.KindDirectory {
		return nil
	}
	rc, err := from.Read(ctx, src)
	if err != nil {
		return Unknown(err)
	}
	defer rc.Close()
	head, whole := Peek(rc)
	if !e2e.HasEncryptedPrefix(head) {
		return nil
	}
	enc, unknown := d.Inside(ctx, dstStorageID, dst)
	if unknown == nil && !enc {
		return nil
	}
	changed, err := changedInPart(ctx, into, dst, whole)
	if errors.Is(err, e2e.ErrNotSealed) || err == nil && !changed {
		return nil
	}
	if err != nil {
		return err
	}
	return onlyIf(unknown, apierr.New("upload_not_encrypted", nil, ErrUploadNotEncrypted))
}

// Kept judges a version of the file at rel that the server kept, to be put
// back. ⚠ What is there now is not compared with it: the version may be the
// file before something was added to it.
func (d Door) Kept(ctx context.Context, storageID int64, rel string, r io.Reader) error {
	head, whole := Peek(r)
	if err := d.Upload(ctx, storageID, rel, head); err != nil {
		return err
	}
	if !judgedByContent(rel, head) {
		return nil
	}
	enc, unknown := d.Inside(ctx, storageID, rel)
	if unknown == nil && !enc {
		return nil
	}
	if err := e2e.CheckSealed(whole); errors.Is(err, e2e.ErrNotSealed) {
		return onlyIf(unknown, apierr.New("upload_not_encrypted", nil, ErrUploadNotEncrypted))
	} else if err != nil {
		return Unknown(err)
	}
	return nil
}
