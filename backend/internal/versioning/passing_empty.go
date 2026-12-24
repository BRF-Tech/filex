package versioning

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// The empty state in the middle of a save (GitHub #201, task #564).
//
// Windows' WebDAV client saves a file with two PUTs: an empty one, then the
// content, 110-140 ms apart in the report. A new file starts the same way,
// from an empty PUT or an empty file its LOCK made. The guard keeps what a
// write replaces, so every save left two versions, the content and the empty
// state, and half of the retention limit went to versions with nothing in
// them. With one version kept, the empty one pushed out the only content.
//
// Emptying a file is also a save somebody can mean, so an empty file as such
// is kept like any other. What is not kept is an empty state that was only
// passed through, and all of this has to hold for it:
//
//   - filex itself recorded the write that left the file empty, and it is
//     less than EmptyPassing ago, by this process's own clock. The storage's
//     dates are not asked: a remote disk's clock is not ours;
//   - the write about to replace it comes from the same person over the same
//     protocol, address and credential. Nobody (no signed-in person) is never
//     the same as nobody;
//   - the file is empty now: the storage says 0 bytes and a read of it ends
//     at once. Whatever the notes below say, bytes that are there are kept.
//
// Anything else, a question that cannot be answered included, takes the
// version. So the rule can leave out a version that holds nothing, and never
// one that holds something.
//
// The notes are in memory, like the journal of saves by replacement
// (protocolsync, replacesave.go) and for its reasons: filex is one process,
// they matter for seconds, and one lost to a restart costs an empty version.

// EmptyPassing is how long an empty state may stand and still be the middle
// of a save.
//
// The two PUTs follow each other in a fraction of a second, but the guard
// sees the second one when it reaches filex, and a proxy that takes the whole
// body in first (nginx does by default) hands it over that much later. It is
// short on purpose: a file somebody empties and leaves empty for longer has
// that state in its history.
const EmptyPassing = 10 * time.Second

// emptyNotesMax bounds the notes. Past it a new one is not taken, and the
// version is.
const emptyNotesMax = 4096

// emptyNow is the notes' clock (tests).
var emptyNow = time.Now

// emptyKey is the file: its row, in its storage.
type emptyKey struct{ storage, node int64 }

// emptyWriter is who wrote, and from where.
type emptyWriter struct {
	user                     int64
	protocol, ip, credential string
}

// emptyNote is one file filex saw written empty. born is its row's creation,
// so a row id another catalogue uses too is not taken for this one. since is
// the first empty write of a run of them by one writer.
type emptyNote struct {
	by    emptyWriter
	born  time.Time
	since time.Time
}

var emptyNotes = struct {
	sync.Mutex
	m map[emptyKey]emptyNote
}{m: map[emptyKey]emptyNote{}}

func init() {
	writehook.ObserveWrites("versioning.passing-empty", noteEmptyWrite)
}

// writerOf is who is writing on ctx; false when nobody is signed in.
func writerOf(ctx context.Context) (emptyWriter, bool) {
	u := auth.UserFrom(ctx)
	if u == nil || u.ID <= 0 {
		return emptyWriter{}, false
	}
	src := activity.SourceFrom(ctx)
	return emptyWriter{user: u.ID, protocol: src.Protocol, ip: src.IP, credential: src.Credential}, true
}

// noteEmptyWrite sees every finished write (writehook.ObserveWrites): an empty
// one is noted, any other one ends the file's note.
func noteEmptyWrite(ctx context.Context, storageID int64, node *model.Node, _ string, _ bool) {
	if node == nil || node.ID == 0 || node.Type != model.NodeTypeFile {
		return
	}
	k := emptyKey{storage: storageID, node: node.ID}
	by, known := writerOf(ctx)

	emptyNotes.Lock()
	defer emptyNotes.Unlock()
	if node.Size != 0 || !known {
		delete(emptyNotes.m, k)
		return
	}
	now := emptyNow()
	for key, n := range emptyNotes.m {
		if now.Sub(n.since) >= EmptyPassing {
			delete(emptyNotes.m, key)
		}
	}
	n, noted := emptyNotes.m[k]
	if noted && n.by == by && n.born.Equal(node.CreatedAt) {
		return
	}
	if !noted && len(emptyNotes.m) >= emptyNotesMax {
		return
	}
	emptyNotes.m[k] = emptyNote{by: by, born: node.CreatedAt, since: now}
}

// passingEmpty reports whether node's content, at key on drv, is an empty
// state the writer on ctx left a moment ago and is now writing over.
func passingEmpty(ctx context.Context, storageID int64, node *model.Node, drv storage.Driver, key string) bool {
	if node == nil || node.Type != model.NodeTypeFile || node.Size != 0 || keepsEmpty(ctx) {
		return false
	}
	by, known := writerOf(ctx)
	if !known {
		return false
	}
	emptyNotes.Lock()
	n, ok := emptyNotes.m[emptyKey{storage: storageID, node: node.ID}]
	age := emptyNow().Sub(n.since)
	emptyNotes.Unlock()
	if !ok || n.by != by || !n.born.Equal(node.CreatedAt) || age < 0 || age >= EmptyPassing {
		return false
	}
	return holdsNothing(ctx, drv, key)
}

// holdsNothing asks the storage, not the catalogue: 0 bytes, and a read that
// ends before its first byte. The read is for a driver that says 0 when it
// does not know the size.
func holdsNothing(ctx context.Context, drv storage.Driver, key string) bool {
	obj, err := drv.Stat(ctx, key)
	if err != nil || obj.Kind == storage.KindDirectory || obj.Size != 0 {
		return false
	}
	rc, err := drv.Read(ctx, key)
	if err != nil {
		return false
	}
	defer rc.Close()
	var b [1]byte
	n, err := io.ReadFull(rc, b[:])
	return n == 0 && errors.Is(err, io.EOF)
}

type keepEmptyKey struct{}

// KeepingEmpty marks ctx: what the write replaces is kept even when it is an
// empty state of a moment ago. A restore sets it: it is asked for by hand,
// and its dialog says the current content is kept.
func KeepingEmpty(ctx context.Context) context.Context {
	return context.WithValue(ctx, keepEmptyKey{}, true)
}

func keepsEmpty(ctx context.Context) bool {
	v, _ := ctx.Value(keepEmptyKey{}).(bool)
	return v
}

// SnapshotReplaced is Snapshot for a write that is about to replace the file:
// it takes no version of an empty state the same save passed through. Every
// write door asks it, the guard for most and the text editor by itself;
// Snapshot is what a person asks for by hand, and always takes one.
func (s *Service) SnapshotReplaced(ctx context.Context, node *model.Node) (*model.NodeVersion, error) {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return nil, errors.New("versioning: service not initialised")
	}
	if node == nil {
		return nil, nil
	}
	if s.replacesPassingEmpty(ctx, node) {
		slog.Debug("versioning: an empty state in the middle of a save is not kept",
			slog.Int64("storage", node.StorageID), slog.Int64("node", node.ID))
		return nil, nil
	}
	return s.Snapshot(ctx, node.ID)
}

// replacesPassingEmpty is passingEmpty for the content at the file's own
// place. A file still in filex's staging area is not asked about: what the
// storage holds there is another content.
func (s *Service) replacesPassingEmpty(ctx context.Context, node *model.Node) bool {
	if node.Type != model.NodeTypeFile || node.Size != 0 {
		return false
	}
	livePath := node.Path
	if node.StorageKey != "" {
		livePath = node.StorageKey
	}
	drv, err := s.Resolver(node.StorageID)
	if err != nil {
		return false
	}
	source, err := s.Body.Resolve(ctx, drv, node.StorageID, livePath, node)
	if err != nil || source.Staged {
		return false
	}
	return passingEmpty(ctx, node.StorageID, node, drv, livePath)
}
