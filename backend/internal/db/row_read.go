package db

import (
	"context"

	"github.com/brf-tech/filex/backend/internal/model"
)

type rowReadKey struct{}

// WithRowRead hands a store wrapper below the row its caller read a moment
// ago, so that one write does not read it twice (quotastore, internal/history).
func WithRowRead(ctx context.Context, n *model.Node) context.Context {
	if n == nil {
		return ctx
	}
	return context.WithValue(ctx, rowReadKey{}, n)
}

// RowRead is that row, when it is the one with this id.
func RowRead(ctx context.Context, id int64) *model.Node {
	if n, ok := ctx.Value(rowReadKey{}).(*model.Node); ok && n.ID == id {
		return n
	}
	return nil
}
