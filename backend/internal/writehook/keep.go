package writehook

import (
	"context"
	"sync/atomic"

	"github.com/brf-tech/filex/backend/internal/model"
)

// KeepAsVersionFunc makes the bytes at key on the storage a version of node:
// they leave key and become the newest entry of node's history. It is the
// other half of the overwrite guard (OverwriteGuardFunc), for bytes that are
// no longer at the file's path when the file is replaced.
//
// A program that saves by replacement (Excel, Word, PowerPoint, an editor
// over a mount: GitHub #197) moves the document away, puts the new copy on
// its name and deletes the old one. By the time filex can tell that this was
// one save of the document, the old bytes are already in the trash, under the
// name the program moved them to. The guard snapshots what is at the path;
// this keeps what the trash holds (protocolsync, replacesave.go).
//
// node is the document's row as it is in the trash: its size, etag and digest
// still describe the bytes at key. An error means nothing changed: the bytes
// are still at key and no version row was written.
type KeepAsVersionFunc func(ctx context.Context, storageID int64, node *model.Node, key string) error

// keepAsVersion stays empty until ConfigureKeepAsVersion wires it, beside the
// overwrite guard and for the same reason: an instance that keeps no versions
// on overwrite keeps none here either, and a save by replacement is then
// recorded the way it always was. It is atomic because every surface's
// trash, move and write asks it, and a router built in a test configures it
// while another test's writes are still running.
var keepAsVersion atomic.Pointer[KeepAsVersionFunc]

// ConfigureKeepAsVersion installs the process-wide keeper. Call once at boot,
// next to ConfigureOverwriteGuard. nil disables it.
func ConfigureKeepAsVersion(k KeepAsVersionFunc) {
	if k == nil {
		keepAsVersion.Store(nil)
		return
	}
	keepAsVersion.Store(&k)
}

// KeepsAsVersion reports whether a keeper is installed.
func KeepsAsVersion() bool { return keepAsVersion.Load() != nil }

// KeepAsVersion runs the configured keeper. With none installed it answers
// errNoKeeper and changes nothing.
func KeepAsVersion(ctx context.Context, storageID int64, node *model.Node, key string) error {
	k := keepAsVersion.Load()
	if k == nil {
		return errNoKeeper
	}
	return (*k)(ctx, storageID, node, key)
}

type keeperError string

func (e keeperError) Error() string { return string(e) }

const errNoKeeper = keeperError("writehook: no version keeper is installed")
