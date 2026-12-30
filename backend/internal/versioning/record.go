package versioning

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"path"
	"strconv"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Taking a version: a number, a copy of the content, a row that names both.
//
// ⚠ The number is the highest one plus one, and the copy's key used to be that
// number alone. Two versions of one file taken at the same moment (two saves,
// or a save and a restore) had the same number and the same key; the row of
// one was refused, and it deleted "its" copy - the other one's content. The
// history then listed a version with nothing behind it. So:
//
//   - one version of a file is taken at a time (holds.takes);
//   - that holds inside one process, and several may share a database and a
//     storage. So a copy's key is its own, whatever number it gets
//     (versionKey), nobody deletes a key somebody else wrote, and a number
//     that was taken meanwhile is asked for again (record).

// versionKey returns the storage key for a new version's content: the
// number, for whoever looks into the folder, and a random part that makes it
// this attempt's own. A version is read by the key in its row and never by its
// number, so those kept before, under the number alone, are found as ever.
func versionKey(nodeID int64, versionN int) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return path.Join(nodeDir(nodeID), strconv.Itoa(versionN)+"-"+hex.EncodeToString(b[:]))
}

const (
	// recordTries bounds how often a number somebody else took is asked for
	// again. Each time means that another version was recorded meanwhile.
	recordTries = 20
	// settleWait bounds what is asked after the content is copied, which runs
	// on when the caller leaves: the row is what makes the copy findable.
	settleWait = 30 * time.Second
)

// record makes v's row, held until `until` when that is given. With an error, sure says that no row has v's content.
func (s *Service) record(ctx context.Context, v *model.NodeVersion, until time.Time) (_ *model.NodeVersion, sure bool, _ error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleWait)
	defer cancel()
	for try := 1; ; try++ {
		created, err := s.create(ctx, v, until)
		if err == nil {
			return created, true, nil
		}
		rows, lerr := s.Store.ListNodeVersions(ctx, v.NodeID) // newest first
		if lerr != nil {
			return nil, false, err
		}
		for _, r := range rows {
			if r.StorageKey == v.StorageKey {
				return r, true, nil // made, and the answer was lost
			}
		}
		if try == recordTries || len(rows) == 0 || rows[0].VersionN < v.VersionN {
			return nil, true, err
		}
		v.VersionN = rows[0].VersionN + 1
	}
}

func (s *Service) create(ctx context.Context, v *model.NodeVersion, until time.Time) (created *model.NodeVersion, err error) {
	if until.IsZero() {
		return s.Store.CreateNodeVersion(ctx, v)
	}
	err = s.Store.WithTx(db.OnlySQL(ctx), func(ctx context.Context) error {
		if created, err = s.Store.CreateNodeVersion(ctx, v); err != nil {
			return err
		}
		return s.Store.HoldNodeVersion(ctx, created.ID, until.Unix())
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// discard deletes a copy nothing refers to, also when the caller has left.
// Best effort: what stays is an orphan and nobody's version.
func discard(ctx context.Context, drv storage.Driver, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleWait)
	defer cancel()
	_ = tryDelete(ctx, drv, key)
}
