package history

import (
	"context"
	"log/slog"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/recovery"
)

const (
	// Slack is how much longer than the protection period a line is kept.
	Slack = 7 * 24 * time.Hour
	// pruneChunk is how many lines one statement deletes, prunePause how long
	// the pass leaves the database to everybody else after it.
	pruneChunk = 5000
	prunePause = 20 * time.Millisecond
)

// Prune deletes the lines older than the protection period and a week, and
// answers how many.
func Prune(ctx context.Context, store db.Store) (int64, error) {
	before := time.Now().Add(-recovery.Period(ctx, store) - Slack).UnixMilli()
	var total int64
	for {
		n, more, err := store.PruneFileChanges(ctx, before, pruneChunk)
		total += n
		if err != nil || !more {
			return total, err
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(prunePause):
		}
	}
}

// Run prunes every hour until ctx ends, the first time an hour after the
// start, and calls also each time (the kept versions' own expiry).
func Run(ctx context.Context, store db.Store, also ...func(ctx context.Context)) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := Prune(ctx, store); err != nil {
				slog.Warn("history: old file changes could not be pruned", slog.String("err", err.Error()))
			} else if n > 0 {
				slog.Info("history: pruned old file changes", slog.Int64("rows", n))
			}
			for _, f := range also {
				f(ctx)
			}
		}
	}
}
