package ops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"
)

// FinishedRetention is how long a finished row stays in pending_ops: the
// operations center's "recent" list (#236) reads them back after a reload.
const FinishedRetention = 30 * 24 * time.Hour

// pruneEvery is how often a running queue prunes (and once when it starts).
const pruneEvery = 24 * time.Hour

// finishedStatuses are the statuses no worker writes again by itself.
const finishedStatuses = `'` + StatusOK + `','` + StatusFailed + `','` + StatusPartial + `','` + StatusCancelled + `'`

// PruneFinished deletes the finished rows older than age, and the transfer
// steps (op_transfer_steps) no row needs any more: those of a row gone or of
// one that ended ok. It reports how many rows it deleted.
//
// ⚠ A failed, partial or cancelled transfer keeps its steps until it is
// pruned: its Retry carries on from them (the destination it chose, the files
// it verified). Deleting them when the row ended would make the Retry write
// everything again beside the first try, under a `-copy` name.
//
// A trash empty and a thumbnail repair are left: the admin pages read the
// latest of each back as "the last run", and there is one per press.
func (s *Service) PruneFinished(ctx context.Context, age time.Duration) (int64, error) {
	if age < time.Second {
		return 0, fmt.Errorf("ops: prune age %s", age)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM pending_ops WHERE status IN (`+finishedStatuses+`)
	 AND kind NOT IN ('`+OpTrashEmpty+`','`+OpThumbRepair+`')
	 AND COALESCE(finished_at, created_at) < `+s.cutoff(age))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM op_transfer_steps WHERE op_id NOT IN (SELECT id FROM pending_ops WHERE status <> '`+StatusOK+`')`); err != nil {
		return n, err
	}
	return n, nil
}

// DeletesSince answers when the oldest delete that is not over on storageID was
// asked for, false when none is waiting or running. Every trash key a delete
// makes is younger than its row, also when a restart carries it on
// (trash.Service.DeletesSince).
func (s *Service) DeletesSince(ctx context.Context, storageID int64) (time.Time, bool, error) {
	var at time.Time
	err := s.db.QueryRowContext(ctx, s.q(`SELECT created_at FROM pending_ops
	 WHERE kind=? AND storage_id=? AND status NOT IN (`+finishedStatuses+`) ORDER BY created_at, id LIMIT 1`),
		OpDelete, storageID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	return at.UTC(), err == nil, err
}

// cutoff is "age ago" in the engine's own spelling, compared with what
// CURRENT_TIMESTAMP wrote into finished_at on the same engine: no Go time is
// bound, so one engine's text, zone or timestamptz never meets another's. The
// number is the server's own, written into the statement.
func (s *Service) cutoff(age time.Duration) string {
	secs := strconv.FormatInt(int64(age/time.Second), 10)
	switch s.dialect {
	case "postgres":
		return `(NOW() - INTERVAL '` + secs + ` seconds')`
	case "mysql":
		return `(NOW() - INTERVAL ` + secs + ` SECOND)`
	}
	return `datetime('now', '-` + secs + ` seconds')`
}

// runPruner prunes once when the queue starts and then every pruneEvery,
// until the queue stops.
func (s *Service) runPruner(ctx context.Context, stop <-chan struct{}) {
	t := time.NewTicker(pruneEvery)
	defer t.Stop()
	for {
		if n, err := s.PruneFinished(ctx, FinishedRetention); err != nil {
			if ctx.Err() == nil {
				slog.Warn("ops: prune finished operations", slog.String("err", err.Error()))
			}
		} else if n > 0 {
			slog.Info("ops: pruned finished operations", slog.Int64("rows", n), slog.Duration("older_than", FinishedRetention))
		}
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-t.C:
		}
	}
}
