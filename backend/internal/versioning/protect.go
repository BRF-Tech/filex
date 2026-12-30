package versioning

import (
	"context"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// hourly is how far back the first version of every hour is kept; before that,
// and up to the protection period, the first of every day.
const hourly = 48 * time.Hour

// Beyond answers which of a file's versions (newest first) may go: neither
// among the keepN newest nor held by the protection period.
//
// ⚠ The FIRST version of an hour, not the last. A version is dated by when its
// content was replaced, so the first one of an hour is what the file was when
// that hour began - and the first one of a bad night is the file as it was
// before the night. Keeping the last would keep what the damage left.
//
// The hours and days are the clock's (UTC), not counted back from now: the
// same version is the first of its hour at every pass, so passes do not eat
// what the one before them kept.
func Beyond(all []*model.NodeVersion, keepN int, period time.Duration, now time.Time) []*model.NodeVersion {
	if len(all) <= keepN {
		return nil
	}
	firstHour, firstDay := map[int64]int64{}, map[int64]int64{}
	for _, v := range all { // newest first: the last one written is the first
		firstHour[v.CreatedAt.Unix()/3600] = v.ID
		firstDay[v.CreatedAt.Unix()/86400] = v.ID
	}
	var out []*model.NodeVersion
	for _, v := range all[keepN:] {
		if v.Held(now) {
			continue // what a run of internal/rewind replaced
		}
		age := now.Sub(v.CreatedAt)
		if period > 0 && age < period {
			if firstDay[v.CreatedAt.Unix()/86400] == v.ID ||
				(age < hourly && firstHour[v.CreatedAt.Unix()/3600] == v.ID) {
				continue
			}
		}
		out = append(out, v)
	}
	return out
}

// LetGo is Keys for a file that is gone from its storage: while the protection
// period is on, its versions are moved to where they wait for the file to come
// back (issue #666), and no key is answered. Call it right before the row is
// deleted, with the delete's own transaction where there is one.
//
// ⚠ Not for a file purged from the trash: that delete is meant to be final.
func LetGo(ctx context.Context, store db.Store, n *model.Node) []string {
	if store == nil || n == nil || n.Type != model.NodeTypeFile {
		return nil
	}
	if n.DeletedAt == nil && !isInternalPath(n.Path) && recovery.Days(ctx, store) > 0 {
		kept, err := store.KeepNodeVersions(ctx, n, time.Now().Unix())
		if err == nil {
			if kept > 0 {
				slog.Info("versioning: a file is gone from its storage; its versions are kept for the protection period",
					slog.Int64("node", n.ID), slog.String("path", n.Path), slog.Int("versions", kept))
			}
			return nil
		}
		// Their rows go with the file's; the contents stay on the storage. A
		// leftover is better than a version somebody needed.
		slog.Warn("versioning: the versions of a file gone from its storage could not be kept in the catalogue; their contents are left on the storage",
			slog.Int64("node", n.ID), slog.String("path", n.Path), slog.String("err", err.Error()))
		return nil
	}
	return Keys(ctx, store, n.ID)
}

// ExpireKept deletes the kept versions whose protection period is over, the
// row first: a row that went to a file meanwhile keeps its content.
func (s *Service) ExpireKept(ctx context.Context) (int, error) {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return 0, nil
	}
	before := time.Now().Add(-recovery.Period(ctx, s.Store)).Unix()
	gone := 0
	for after := int64(0); ; {
		batch, err := s.Store.ListExpiredKeptVersions(ctx, before, after, 500)
		if err != nil || len(batch) == 0 {
			return gone, err
		}
		for _, k := range batch {
			after = k.ID
			if err := ctx.Err(); err != nil {
				return gone, err
			}
			if s.dropKept(ctx, k) {
				gone++
			}
		}
	}
}

// DropKeptUnder deletes the kept versions of the files that were below dir, for
// good: what a folder held before it was encrypted (E2E cleanup).
func (s *Service) DropKeptUnder(ctx context.Context, storageID int64, dir string) (int, error) {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return 0, nil
	}
	all, err := s.Store.ListKeptVersionsUnder(ctx, storageID, dir)
	if err != nil {
		return 0, err
	}
	return s.DropKept(ctx, all), nil
}

// DropKept deletes these kept versions for good, and answers how many went.
func (s *Service) DropKept(ctx context.Context, kept []*model.KeptVersion) int {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return 0
	}
	gone := 0
	for _, k := range kept {
		if s.dropKept(ctx, k) {
			gone++
		}
	}
	return gone
}

// dropKept deletes one kept version. A storage that does not answer keeps the
// row, and the next pass tries again.
func (s *Service) dropKept(ctx context.Context, k *model.KeptVersion) bool {
	drv, err := s.Resolver(k.StorageID)
	if err != nil || drv == nil {
		return false
	}
	ctx = context.WithoutCancel(ctx)
	if ok, err := s.Store.DeleteKeptVersion(ctx, k.ID); err != nil || !ok {
		return false
	}
	Forget(ctx, s.Store, drv, k.NodeID, []string{k.StorageKey})
	return true
}

// historyOf is the file whose history key belongs to: `.versions/<id>/<name>`.
func historyOf(key string) (nodeID int64, ok bool) {
	parts := strings.Split(strings.Trim(path.Clean("/"+key), "/"), "/")
	if len(parts) != 3 || parts[0] != VersionsPrefix {
		return 0, false
	}
	nodeID, err := strconv.ParseInt(parts[1], 10, 64)
	return nodeID, err == nil && nodeID > 0
}

// removeIfEmpty removes a node's folder under `.versions/` once nothing is
// left in it.
func removeIfEmpty(ctx context.Context, drv storage.Driver, d storage.Deleter, dir string) {
	if objs, err := drv.List(ctx, dir); err == nil && len(objs) == 0 {
		_ = d.Delete(ctx, dir)
	}
}
