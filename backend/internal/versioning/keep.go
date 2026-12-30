package versioning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// KeepAsVersion makes the bytes at key the newest version of node, and is
// writehook.KeepAsVersionFunc.
//
// It is Snapshot for bytes that are no longer at the file's path: a save by
// replacement (GitHub #197) leaves the document's previous content in the
// trash, under the name the program moved it to, and the document's row in
// the trash with it. Snapshot copies what the row's path holds, which by then
// is the new copy; this takes what key holds.
//
// The bytes are MOVED, not copied: they were on their way out of the trash
// into the history either way, and a document of a few hundred megabytes
// should not be written twice on every save. node is the row as it is in the
// trash, so its size, etag and digest still describe them.
//
// An error means the bytes are at key, as before, and no version row stays.
// One exception: when the database does not say whether it made the row, the
// bytes are in both places, so that neither the version nor the trash entry is
// one with nothing behind it.
func (s *Service) KeepAsVersion(ctx context.Context, storageID int64, node *model.Node, key string) error {
	return s.keep(ctx, storageID, node, key, true)
}

// CopyAsVersion is KeepAsVersion for bytes that must stay at key until
// something is written over them: they are copied. Content that is the newest
// version already, by its etag, is not kept again (a transfer that is retried).
func (s *Service) CopyAsVersion(ctx context.Context, storageID int64, node *model.Node, key string) error {
	return s.keep(ctx, storageID, node, key, false)
}

func (s *Service) keep(ctx context.Context, storageID int64, node *model.Node, key string, move bool) error {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return errors.New("versioning: service not initialised")
	}
	if node == nil || node.Type != model.NodeTypeFile {
		return errors.New("versioning: only a file keeps versions")
	}
	key = strings.TrimPrefix(strings.TrimSpace(key), "/")
	if key == "" {
		return errors.New("versioning: no key to keep")
	}
	drv, err := s.Resolver(storageID)
	if err != nil {
		return fmt.Errorf("versioning: resolve storage: %w", err)
	}
	obj, err := drv.Stat(ctx, key)
	if err != nil {
		return fmt.Errorf("versioning: stat %q: %w", key, err)
	}
	// The empty placeholder a program puts on a new document's name before its
	// first save is no version either (passing_empty.go). It goes, so that
	// nothing is left at key; a storage that will not delete it keeps it as a
	// version.
	if passingEmpty(ctx, storageID, node, drv, key) {
		if !move {
			return nil
		}
		if err := tryDelete(ctx, drv, key); err == nil || errors.Is(err, storage.ErrNotFound) {
			return nil
		}
	}
	unlock := s.holds.takes.Lock(nodeKey(node.ID))
	defer unlock()
	if !move && node.Etag != "" {
		rows, err := s.Store.ListNodeVersions(ctx, node.ID) // newest first
		if err != nil {
			return fmt.Errorf("versioning: list: %w", err)
		}
		if len(rows) > 0 && rows[0].Etag == node.Etag && rows[0].Size == obj.Size {
			return nil
		}
	}
	versionN, err := s.Store.NextNodeVersionNumber(ctx, node.ID)
	if err != nil {
		return fmt.Errorf("versioning: next number: %w", err)
	}
	vkey := versionKey(node.ID, versionN)
	if err := storage.EnsureFileTarget(ctx, drv, vkey); err != nil {
		return fmt.Errorf("versioning: version target: %w", err)
	}
	take := relocateBytes
	if !move {
		take = func(ctx context.Context, drv storage.Driver, src, dst string) error {
			return copyOrRead(ctx, drv, src, dst, obj.Size)
		}
	}
	if err := take(ctx, drv, key, vkey); err != nil {
		// What it left at vkey is a copy, as long as the bytes are at key.
		if _, serr := drv.Stat(ctx, key); serr == nil {
			discard(ctx, drv, vkey)
		}
		return fmt.Errorf("versioning: keep %q: %w", key, err)
	}
	v := &model.NodeVersion{
		NodeID:     node.ID,
		VersionN:   versionN,
		StorageKey: vkey,
		Size:       obj.Size,
		Etag:       node.Etag,
	}
	// The digest only while the row's fingerprint still matches the bytes
	// stat'ed, the rule Snapshot follows.
	if node.SHA256 != "" && node.MatchesContent(obj.Size, obj.Etag, obj.Mtime) {
		v.SHA256 = node.SHA256
	}
	if _, sure, err := s.record(ctx, v, time.Time{}); err != nil {
		if !move {
			if sure {
				discard(ctx, drv, vkey)
			}
			return fmt.Errorf("versioning: persist row: %w", err)
		}
		// Put the bytes back where the trash expects them. ⚠ A copy of them,
		// unless it is sure that no row names vkey.
		back := relocateBytes
		if !sure {
			back = copyBytes
		}
		if berr := back(context.WithoutCancel(ctx), drv, vkey, key); berr != nil {
			slog.Warn("versioning: the bytes of a kept version could not go back to the trash",
				slog.Int64("node", node.ID), slog.String("key", key), slog.String("at", vkey),
				slog.String("err", berr.Error()))
		}
		return fmt.Errorf("versioning: persist row: %w", err)
	}
	_, _ = s.Cleanup(ctx, node.ID, s.limit(ctx))
	return nil
}

// copyBytes copies one object inside its storage.
func copyBytes(ctx context.Context, drv storage.Driver, src, dst string) error {
	cp, ok := drv.(storage.Copier)
	if !ok {
		return fmt.Errorf("%w: the driver does not copy", storage.ErrUnsupported)
	}
	return cp.Copy(ctx, src, dst)
}

// copyOrRead is copyBytes, through this server where the storage does not copy.
func copyOrRead(ctx context.Context, drv storage.Driver, src, dst string, size int64) error {
	if err := copyBytes(ctx, drv, src, dst); err == nil || !errors.Is(err, storage.ErrUnsupported) {
		return err
	}
	wr, ok := drv.(storage.Writer)
	if !ok {
		return fmt.Errorf("%w: the driver cannot write", storage.ErrUnsupported)
	}
	rc, err := drv.Read(ctx, src)
	if err != nil {
		return err
	}
	defer rc.Close()
	return wr.Write(ctx, dst, rc, size)
}

// relocateBytes moves one object: a rename when the driver has one, a copy and
// a delete otherwise. The delete runs only once the copy succeeded.
func relocateBytes(ctx context.Context, drv storage.Driver, src, dst string) error {
	if mv, ok := drv.(storage.Mover); ok {
		return mv.Move(ctx, src, dst)
	}
	if _, ok := drv.(storage.Copier); !ok {
		return fmt.Errorf("%w: the driver neither moves nor copies", storage.ErrUnsupported)
	}
	del, ok := drv.(storage.Deleter)
	if !ok {
		return fmt.Errorf("%w: the driver cannot delete", storage.ErrUnsupported)
	}
	if err := copyBytes(ctx, drv, src, dst); err != nil {
		return err
	}
	if err := del.Delete(ctx, src); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return nil
}
