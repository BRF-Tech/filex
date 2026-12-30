package db

import (
	"context"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

type digestKey struct{}

// boundDigest is a SHA-256 on its way to a row through the context.
type boundDigest struct {
	sha string
	// written: it is the digest of a file just written (WithWrittenDigest),
	// good for one path and one size only.
	written bool
	path    string
	size    int64
}

// WithNodeDigest binds a verified SHA-256 to a single UpdateNodeMeta call,
// keeping the metadata write atomic through the quota and actor decorators.
// "" says the content's digest is not known, whatever was bound before.
func WithNodeDigest(ctx context.Context, digest string) context.Context {
	return context.WithValue(ctx, digestKey{}, boundDigest{sha: digest})
}

// WithWrittenDigest binds the SHA-256 of the size bytes just written at rel
// (internal/filesum computed it while they were written) to the row that
// records them: UpdateNodeMeta stores it when the storage says the file has
// that size, CreateNode when the row is a file at that path with that size.
//
// ⚠ Bind it on the context of ONE file's bookkeeping. UpdateNodeMeta is given
// no path, so a context that outlives the file (a loop's, a job's) would put
// its digest on the next file of the same size.
func WithWrittenDigest(ctx context.Context, rel string, size int64, digest string) context.Context {
	return context.WithValue(ctx, digestKey{}, boundDigest{sha: digest, written: true, path: cleanRel(rel), size: size})
}

// WrittenDigest is the digest WithWrittenDigest bound for rel at size, or "".
func WrittenDigest(ctx context.Context, rel string, size int64) string {
	b, _ := ctx.Value(digestKey{}).(boundDigest)
	if !b.written || b.size != size || b.path != cleanRel(rel) {
		return ""
	}
	return b.sha
}

func cleanRel(rel string) string { return strings.Trim(rel, "/") }

// NodeDigest also handles drivers without etags (local, SFTP): use the
// catalogue's normal size/mtime fingerprint there. Unverified writes clear it.
func NodeDigest(ctx context.Context, size int64, etag string, mtime time.Time) (string, string) {
	b, _ := ctx.Value(digestKey{}).(boundDigest)
	if b.sha == "" || b.written && b.size != size {
		return "", ""
	}
	n := model.Node{Size: size, Etag: etag, BackendMtime: &mtime}
	return b.sha, n.ContentFingerprint()
}

// NewNodeDigest is the digest and its fingerprint for a row about to be
// created: the one the row carries, or the one bound for the file it records.
func NewNodeDigest(ctx context.Context, n *model.Node) (string, string) {
	digest := n.SHA256
	if digest == "" && n.Type == model.NodeTypeFile {
		digest = WrittenDigest(ctx, n.Path, n.Size)
	}
	if digest == "" {
		return "", ""
	}
	return digest, n.ContentFingerprint()
}

type nodeActorKey struct{}

// WithNodeActor makes a single UpdateNodeMeta call name who wrote the content
// (nil: nobody), in the statement that writes the rest: a commit of its own
// for it is a second one for every file overwritten.
func WithNodeActor(ctx context.Context, actor *int64) context.Context {
	return context.WithValue(ctx, nodeActorKey{}, nodeActor{actor})
}

type nodeActor struct{ id *int64 }

// NodeActor is what WithNodeActor bound; set is false when nothing was, and
// the row's own stays.
func NodeActor(ctx context.Context) (id *int64, set bool) {
	a, set := ctx.Value(nodeActorKey{}).(nodeActor)
	return a.id, set
}

// OutdatedDigestSQL is the value of nodes.hashed_etag for a row whose content
// changed with no digest for the new one: it remembers that there was one, so
// "the file changed since its checksum was recorded" is told apart from "no
// checksum was ever recorded" (model.Node.SHA256State).
//
// ⚠ In an UPDATE it stands BEFORE `sha256=`: MySQL evaluates SET from left to
// right, and would otherwise ask the sha256 it has just emptied.
const OutdatedDigestSQL = `CASE WHEN COALESCE(sha256,'')<>'' OR COALESCE(hashed_etag,'')='` + model.DigestOutdatedMark + `' THEN '` + model.DigestOutdatedMark + `' ELSE '' END`
