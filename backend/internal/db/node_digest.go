package db

import (
	"context"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

type digestKey struct{}

// WithNodeDigest binds a verified SHA-256 to a single UpdateNodeMeta call,
// keeping the metadata write atomic through the quota and actor decorators.
func WithNodeDigest(ctx context.Context, digest string) context.Context {
	return context.WithValue(ctx, digestKey{}, digest)
}

// NodeDigest also handles drivers without etags (local, SFTP): use the
// catalogue's normal size/mtime fingerprint there. Unverified writes clear it.
func NodeDigest(ctx context.Context, size int64, etag string, mtime time.Time) (string, string) {
	digest, _ := ctx.Value(digestKey{}).(string)
	if digest == "" {
		return "", ""
	}
	n := model.Node{Size: size, Etag: etag, BackendMtime: &mtime}
	return digest, n.ContentFingerprint()
}
