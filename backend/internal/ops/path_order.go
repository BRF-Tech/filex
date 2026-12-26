package ops

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
)

// Jobs on the same paths keep the order they were queued in, across lanes.
//
// ⚠⚠ The queue used to be ONE worker taking rows in id order: a delete or a
// rename of folder X queued behind a copy or a move of X ran after it. The
// transfer lane (transfer_lane.go) takes copies and moves between storages
// off that worker so a large one does not hold everything else back - and
// with it went the order: "delete X" queued while X was still being moved to
// another storage ran at once, under the transfer. So a lane does not claim a
// row whose paths meet the paths of a row of ANOTHER lane group (transfers on
// one side, the main and finishing lanes' copies, moves, deletes and renames
// on the other) that is running, or queued before it; it takes the next row
// instead, and comes back when that job has ended (pokeOthers wakes it).
//
// Two paths meet when they are on the same storage, one is the other or
// inside it, and at least one of the two jobs changes it: two copies of the
// same folder do not wait for each other. A paused transfer holds nothing
// back - it is the person's to resume, and the jobs behind it are not stuck
// for as long as it waits.

// pathOrderScan bounds the rows one claim looks past.
const pathOrderScan = 256

// pathTouch is one path a job reads or changes.
type pathTouch struct {
	storage int64
	rel     string
	changes bool
}

// queuedPaths is a row as path ordering sees it.
type queuedPaths struct {
	id       int64
	status   string
	transfer bool
	paths    []pathTouch
}

// orderedKinds are the kinds whose paths are known from the row itself.
const orderedKinds = `'` + OpCopy + `','` + OpMove + `','` + OpDelete + `','` + OpRename + `','` + OpRenameBatch + `'`

func touchesOf(kind string, storageID, destStorageID int64, sources []string, dest string) []pathTouch {
	if destStorageID == 0 {
		destStorageID = storageID
	}
	if kind == OpRenameBatch {
		return renameBatchTouches(storageID, sources)
	}
	var out []pathTouch
	for _, src := range sources {
		switch kind {
		case OpCopy, OpMove:
			out = append(out,
				pathTouch{storage: storageID, rel: opRel(src), changes: kind == OpMove},
				pathTouch{storage: destStorageID, rel: opRel(joinIntoDir(dest, src)), changes: true})
		case OpDelete, OpRename:
			out = append(out, pathTouch{storage: storageID, rel: opRel(src), changes: true})
		}
	}
	if kind == OpRename {
		out = append(out, pathTouch{storage: storageID, rel: opRel(dest), changes: true})
	}
	return out
}

func (a pathTouch) meets(b pathTouch) bool {
	if a.storage != b.storage || !(a.changes || b.changes) {
		return false
	}
	return pathWithin(a.rel, b.rel) || pathWithin(b.rel, a.rel)
}

// pathWithin reports whether p is dir or inside it ("" is the storage root).
func pathWithin(p, dir string) bool {
	return dir == "" || p == dir || strings.HasPrefix(p, dir+"/")
}

func (a queuedPaths) meets(b queuedPaths) bool {
	for _, x := range a.paths {
		for _, y := range b.paths {
			if x.meets(y) {
				return true
			}
		}
	}
	return false
}

// holdsBack reports whether row o, of the other lane group, keeps candidate c
// waiting: o runs (whatever its id - a retried transfer keeps its old one), or
// was queued before c.
func (o queuedPaths) holdsBack(c queuedPaths) bool {
	if o.status == StatusPending && o.id > c.id {
		return false
	}
	return o.meets(c)
}

func scanQueuedPaths(rows *sql.Rows) ([]queuedPaths, error) {
	defer rows.Close()
	var out []queuedPaths
	for rows.Next() {
		var (
			r                  queuedPaths
			kind, src, dest    string
			storageID, destSID int64
		)
		if err := rows.Scan(&r.id, &r.status, &kind, &storageID, &destSID, &src, &dest); err != nil {
			return nil, err
		}
		var sources []string
		_ = json.Unmarshal([]byte(src), &sources)
		op := Op{Kind: kind, StorageID: storageID, DestStorageID: destSID}
		r.transfer = op.IsTransfer()
		r.paths = touchesOf(kind, storageID, destSID, sources, dest)
		out = append(out, r)
	}
	return out, rows.Err()
}

const queuedPathCols = `id, status, kind, storage_id, COALESCE(dest_storage_id,0), sources_json, COALESCE(dest,'')`

// inPathOrder narrows a lane's claim condition to the first row path ordering
// does not hold back (see above). ok false: nothing may be claimed this time.
func (s *Service) inPathOrder(ctx context.Context, cond string) (string, bool, error) {
	var (
		skipped []queuedPaths
		ids     []string
		// others is, by group (transfer or not), the rows of that group still
		// at work or queued: loaded once a candidate of the other group needs them.
		others = map[bool][]queuedPaths{}
		loaded = map[bool]bool{}
	)
	narrowed := func() string {
		if len(ids) == 0 {
			return cond
		}
		return cond + ` AND id NOT IN (` + strings.Join(ids, ",") + `)`
	}
	for range pathOrderScan {
		c := narrowed()
		rows, err := s.db.QueryContext(ctx, `SELECT `+queuedPathCols+` FROM pending_ops WHERE status='pending' AND `+c+` ORDER BY id ASC LIMIT 1`)
		if err != nil {
			return "", false, err
		}
		found, err := scanQueuedPaths(rows)
		if err != nil {
			return "", false, err
		}
		if len(found) == 0 {
			return "", false, nil
		}
		cand := found[0]
		// The claim takes this row and no other: one queued after the check
		// is not the row it judged.
		pinned := c + ` AND id=` + strconv.FormatInt(cand.id, 10)
		if len(cand.paths) == 0 {
			return pinned, true, nil
		}
		group := !cand.transfer
		if !loaded[group] {
			q := `SELECT ` + queuedPathCols + ` FROM pending_ops WHERE status IN ('pending','running','pausing','cancelling') AND kind IN (` + orderedKinds + `) AND `
			if group {
				q += `(` + transferCond + `)`
			} else {
				q += `NOT (` + transferCond + `)`
			}
			rows, err := s.db.QueryContext(ctx, q)
			if err != nil {
				return "", false, err
			}
			if others[group], err = scanQueuedPaths(rows); err != nil {
				return "", false, err
			}
			loaded[group] = true
		}
		held := false
		for _, o := range others[group] {
			if o.id != cand.id && o.holdsBack(cand) {
				held = true
				break
			}
		}
		for _, k := range skipped {
			if held {
				break
			}
			held = k.meets(cand)
		}
		if !held {
			return pinned, true, nil
		}
		skipped = append(skipped, cand)
		ids = append(ids, strconv.FormatInt(cand.id, 10))
	}
	return "", false, nil
}

// pokeOthers wakes the lanes a job of one group may have held back: a
// transfer that ended (or paused) wakes the main and finishing lanes, any
// other job the transfer lane.
func (s *Service) pokeOthers(transfer bool) {
	if transfer {
		s.poke()
		s.pokeFinishing()
		return
	}
	s.pokeTransfer()
}
