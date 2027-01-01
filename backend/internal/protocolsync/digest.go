package protocolsync

import (
	"context"
	"io"
	"log/slog"
	"mime"
	"path"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// StoreUpload puts a whole upload that a protocol collected in spool (its first
// size bytes) on the storage, and does the bookkeeping every protocol shares:
// the version of what it replaces, the checksum, then the row (Write).
func (s *Syncer) StoreUpload(ctx context.Context, st *model.Storage, w storage.Writer, rel string, spool io.ReadSeeker, size int64) error {
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		return err
	}
	// One writer of a file at a time (writehook.Turn): not between the version
	// another surface takes of it and that surface's own write.
	done, err := writehook.Turn(ctx, st.ID, rel)
	if err != nil {
		return err
	}
	defer done()
	// What this write replaces is kept first, where the storage says so.
	if err := writehook.BeforeProtocolOverwrite(ctx, st, rel); err != nil {
		return err
	}
	ctx, err = filesum.Write(ctx, w, rel, io.LimitReader(spool, size), size)
	if err != nil {
		return err
	}
	s.Write(ctx, st, rel, size, mimeOf(rel))
	return nil
}

// mimeOf guesses a content type from the name. FTP and SFTP carry none, so the
// extension is all there is: the same guess /dav makes, so a file uploaded over
// any of them looks the same in the explorer.
func mimeOf(rel string) string {
	if ct := mime.TypeByExtension(strings.ToLower(path.Ext(rel))); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// The rest of this file keeps a file's SHA-256 with it through the changes that leave its
// bytes alone: a new modification time, a copy the storage makes itself, a
// rename on a storage that then answers another etag. Each asks the storage
// first whether the file is still the one the digest was recorded for: a file
// changed outside filex keeps no digest through any of them.

// DigestOf is the SHA-256 on record for the file at rel, or "" when there is
// none or the file on drv is no longer the content it was recorded for.
func (s *Syncer) DigestOf(ctx context.Context, storageID int64, drv storage.Driver, rel string) string {
	clean := NormalizePath(rel)
	n, _ := s.Store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, clean))
	if n == nil || n.Type != model.NodeTypeFile || n.SHA256 == "" || drv == nil || n.TransferState == model.TransferStateStaged {
		return ""
	}
	o, err := drv.Stat(ctx, rel)
	if err != nil || !n.MatchesContent(o.Size, o.Etag, o.Mtime) {
		return ""
	}
	return n.SHA256
}

// SetMtime gives the file at rel a modification time, on the storage and then
// on its row. Every protocol that can set one (SFTP, FTPS, NFS, S3) goes
// through here: on a storage without etags the time is part of what says that
// the content is the same, so the digest has to be carried over with it, and
// only when the file was the one on record the moment before.
//
// rclone, `cp -p` and rsync set the time right after every upload: without
// this no file they send would keep its checksum.
func (s *Syncer) SetMtime(ctx context.Context, st *model.Storage, drv storage.Driver, t storage.Toucher, rel string, mtime time.Time) error {
	digest := s.DigestOf(ctx, st.ID, drv, rel)
	if err := t.SetMtime(ctx, rel, mtime); err != nil {
		return err
	}
	if digest != "" {
		// What the storage kept of it: some hold whole seconds, or two.
		o, err := drv.Stat(ctx, rel)
		if err != nil || o.Mtime.IsZero() {
			digest = ""
		} else {
			mtime = o.Mtime
		}
	}
	s.Touch(db.WithNodeDigest(ctx, digest), st, rel, mtime)
	return nil
}

type renamedKey struct{}

type renamedAs struct {
	path string
	obj  storage.Object
}

// WithRenamed tells MoveRows what the storage answered about rel after the
// rename, so that a caller who asked already does not have it asked again: on
// an object store each question is a request.
func WithRenamed(ctx context.Context, rel string, obj storage.Object) context.Context {
	return context.WithValue(ctx, renamedKey{}, renamedAs{path: NormalizePath(rel), obj: obj})
}

// renamedEtag records the etag the storage gives a file under its new name.
// An object store renames by copying, and the copy of an object that was
// uploaded in parts has another etag: the next scan would take the file for
// changed, and drop the digest of bytes that never did.
func (s *Syncer) renamedEtag(ctx context.Context, st *model.Storage, n *model.Node) {
	if n.Type != model.NodeTypeFile || n.SHA256 == "" || n.Etag == "" || s.Resolver == nil {
		return
	}
	drv, err := s.Resolver(st.ID)
	if err != nil || drv == nil {
		return
	}
	known, asked := ctx.Value(renamedKey{}).(renamedAs)
	o := known.obj
	if !asked || known.path != NormalizePath(n.Path) {
		o, err = drv.Stat(ctx, n.Path[1:])
	}
	if err != nil || o.Size != n.Size || o.Etag == "" || o.Etag == n.Etag {
		return
	}
	mtime := o.Mtime
	if mtime.IsZero() {
		mtime = time.Now()
	}
	if err := s.Store.UpdateNodeMeta(db.WithNodeDigest(ctx, n.SHA256), n.ID, o.Size, n.Mime, o.Etag, mtime); err != nil {
		s.warn("the etag of a renamed file was not recorded", slog.Int64("node", n.ID), slog.String("err", err.Error()))
		return
	}
	n.Etag, n.BackendMtime = o.Etag, &mtime
}
