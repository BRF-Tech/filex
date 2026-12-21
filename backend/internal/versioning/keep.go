package versioning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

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
// An error means nothing changed: the bytes are back at key (or never left)
// and no version row stays.
func (s *Service) KeepAsVersion(ctx context.Context, storageID int64, node *model.Node, key string) error {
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
	versionN, err := s.Store.NextNodeVersionNumber(ctx, node.ID)
	if err != nil {
		return fmt.Errorf("versioning: next number: %w", err)
	}
	vkey := versionKey(node.ID, versionN)
	if err := storage.EnsureFileTarget(ctx, drv, vkey); err != nil {
		return fmt.Errorf("versioning: version target: %w", err)
	}
	if err := relocateBytes(ctx, drv, key, vkey); err != nil {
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
	if _, err := s.Store.CreateNodeVersion(ctx, v); err != nil {
		// Put the bytes back where the trash expects them.
		if berr := relocateBytes(ctx, drv, vkey, key); berr != nil {
			slog.Warn("versioning: the bytes of a kept version could not go back to the trash",
				slog.Int64("node", node.ID), slog.String("key", key), slog.String("at", vkey),
				slog.String("err", berr.Error()))
		}
		return fmt.Errorf("versioning: persist row: %w", err)
	}
	keep := s.KeepN(ctx)
	if keep <= 0 {
		keep = DefaultRetention
	}
	_, _ = s.Cleanup(ctx, node.ID, keep)
	return nil
}

// relocateBytes moves one object: a rename when the driver has one, a copy and
// a delete otherwise. The delete runs only once the copy succeeded.
func relocateBytes(ctx context.Context, drv storage.Driver, src, dst string) error {
	if mv, ok := drv.(storage.Mover); ok {
		return mv.Move(ctx, src, dst)
	}
	cp, ok := drv.(storage.Copier)
	if !ok {
		return fmt.Errorf("%w: the driver neither moves nor copies", storage.ErrUnsupported)
	}
	del, ok := drv.(storage.Deleter)
	if !ok {
		return fmt.Errorf("%w: the driver cannot delete", storage.ErrUnsupported)
	}
	if err := cp.Copy(ctx, src, dst); err != nil {
		return err
	}
	if err := del.Delete(ctx, src); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return nil
}
