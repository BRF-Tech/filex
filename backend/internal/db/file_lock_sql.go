package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
)

// FileLockStore is the file_locks half of Store (migration 00155), what
// internal/filelock asks the database for. Every time is Unix milliseconds,
// and `now` is always the caller's: the engines' clocks are not asked, so the
// machines of one deployment have to agree on the time (docs/CONFIGURATION.md).
//
// A lock is live while its lease lasts and nobody ended it. ⚠ Both are always
// asked: a caller's `now` can be from before the lock was ended, when it
// waited for the one who ended it.
type FileLockStore interface {
	// TakeFileLock writes l unless a live lock is in its way, which it then
	// answers; above are the hashes of the folders l's path is in. With
	// maxPerUser > 0 an account that already holds that many live locks gets
	// ErrFileLockLimit.
	TakeFileLock(ctx context.Context, l *model.FileLock, now int64, above []string, maxPerUser int) (*model.FileLock, error)
	// HandFileLock is TakeFileLock in place of the lock id of the same
	// storage, in one step: nobody gets in between. The old one is gone
	// either way.
	HandFileLock(ctx context.Context, id int64, l *model.FileLock, now int64, above []string) (*model.FileLock, error)
	// FileLocksAt answers the live locks on exactly the paths of hashes.
	FileLocksAt(ctx context.Context, storageID int64, hashes []string, now int64) ([]*model.FileLock, error)
	// FileLocksIn answers every live lock of a storage.
	FileLocksIn(ctx context.Context, storageID, now int64) ([]*model.FileLock, error)
	// FileLocksByTokens answers the rows of the tokens, live or not.
	FileLocksByTokens(ctx context.Context, tokenHashes []string) ([]*model.FileLock, error)
	// FileLocksOver answers the locks that ran out after `after` and not later
	// than `until`, ended by nobody, and whether any is still live at `until`.
	FileLocksOver(ctx context.Context, after, until int64) (over []*model.FileLock, live bool, err error)
	// RenewFileLocks moves the end of locks of one storage on and answers the
	// ids it did that for: not one that is not live, nor one that somebody
	// else's live lock is in the way of.
	RenewFileLocks(ctx context.Context, storageID int64, locks []FileLockRenewal, durationMs, leaseMs, now int64) (map[int64]bool, error)
	// EndFileLock ends a live lock and keeps how; false when it is not live.
	EndFileLock(ctx context.Context, id int64, reason, by string, now int64) (bool, error)
	// DeleteFileLock removes a row: its holder let go of it.
	DeleteFileLock(ctx context.Context, id int64) error
	// PruneFileLocks removes the rows that stopped being live before `before`.
	PruneFileLocks(ctx context.Context, before int64) error
}

// FileLockRenewal is a lock to renew; Above as in TakeFileLock.
type FileLockRenewal struct {
	Lock  *model.FileLock
	Above []string
}

// ErrFileLockLimit: the account holds as many live locks as it may.
var ErrFileLockLimit = errors.New("too many file locks held by one account")

// FileLockSQL implements FileLockStore, written ONCE for every engine and
// embedded in each driver's Store - the arrangement of VaultLockSQL.
type FileLockSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

func (p *FileLockSQL) q(query string) string { return rebind(p.Placeholders, query) }

func (p *FileLockSQL) exec(ctx context.Context, what, query string, args ...any) (int64, error) {
	res, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(query), args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	return n, nil
}

const fileLockCols = `storage_id, path_hash, rel, depth_infinite, rev, token_hash, holder_user_id, holder_name,
	client, label, device, owner_xml, duration_ms, taken_ms, lease_ms, ended_reason, ended_by`

func scanFileLock(r rowScanner) (*model.FileLock, error) {
	var l model.FileLock
	var infinite int64
	if err := r.Scan(&l.ID, &l.StorageID, &l.PathHash, &l.Rel, &infinite, &l.Rev, &l.TokenHash, &l.HolderUserID, &l.HolderName,
		&l.Client, &l.Label, &l.Device, &l.OwnerXML, &l.DurationMs, &l.TakenMs, &l.LeaseMs, &l.EndedReason, &l.EndedBy); err != nil {
		return nil, fmt.Errorf("scan file lock: %w", err)
	}
	l.Infinite = infinite != 0
	return &l, nil
}

func (p *FileLockSQL) list(ctx context.Context, where string, args ...any) ([]*model.FileLock, error) {
	return queryRows(ctx, p.Pool, scanFileLock, "file locks", p.q(`SELECT id, `+fileLockCols+` FROM file_locks WHERE `+where), args...)
}

// liveFileLock is the live rows, with `now` as its argument.
const liveFileLock = `lease_ms>? AND ended_reason=''`

// fileLockChunk is how many paths one query asks about.
const fileLockChunk = 400

func (p *FileLockSQL) FileLocksAt(ctx context.Context, storageID int64, hashes []string, now int64) ([]*model.FileLock, error) {
	var out []*model.FileLock
	for len(hashes) > 0 {
		n := min(len(hashes), fileLockChunk)
		args := []any{storageID, now}
		for _, h := range hashes[:n] {
			args = append(args, h)
		}
		got, err := p.list(ctx, `storage_id=? AND `+liveFileLock+` AND path_hash IN (?`+strings.Repeat(`,?`, n-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
		hashes = hashes[n:]
	}
	return out, nil
}

func (p *FileLockSQL) FileLocksIn(ctx context.Context, storageID, now int64) ([]*model.FileLock, error) {
	return p.list(ctx, `storage_id=? AND `+liveFileLock, storageID, now)
}

func (p *FileLockSQL) FileLocksByTokens(ctx context.Context, tokenHashes []string) ([]*model.FileLock, error) {
	var out []*model.FileLock
	for chunk := range slices.Chunk(tokenHashes, fileLockChunk) {
		args := make([]any, len(chunk))
		for i, h := range chunk {
			args[i] = h
		}
		got, err := p.list(ctx, `token_hash IN (?`+strings.Repeat(`,?`, len(chunk)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

func (p *FileLockSQL) FileLocksOver(ctx context.Context, after, until int64) ([]*model.FileLock, bool, error) {
	over, err := p.list(ctx, `lease_ms>? AND lease_ms<=? AND ended_reason=''`, after, until)
	if err != nil {
		return nil, false, err
	}
	var live int
	if err := Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(`SELECT COUNT(*) FROM file_locks WHERE `+liveFileLock), until).Scan(&live); err != nil {
		return nil, false, fmt.Errorf("count file locks: %w", err)
	}
	return over, live > 0, nil
}

// alone runs fn in a transaction that has the storage's locks to itself: it
// writes the storage's own row first, and only then may fn look. That write is
// what makes two of them wait for each other, and it comes before the first
// read so that every engine reads what the one before it committed.
func (p *FileLockSQL) alone(ctx context.Context, storageID int64, fn func(ctx context.Context) error) error {
	try := func() (known bool, err error) {
		err = RunInTx(ctx, p.Pool, func(ctx context.Context) error {
			n, err := p.exec(ctx, "file lock storage", `UPDATE file_lock_storages SET rev=rev+1 WHERE storage_id=?`, storageID)
			if err != nil || n == 0 {
				return err
			}
			known = true
			return fn(ctx)
		})
		return known, err
	}
	known, err := try()
	if err != nil || known {
		return err
	}
	// The storage's first lock. Whoever makes the row, it is there after.
	_, ierr := p.exec(ctx, "file lock storage", `INSERT INTO file_lock_storages (storage_id, rev) VALUES (?, 0)`, storageID)
	if known, err = try(); known || err != nil {
		return err
	}
	if ierr == nil {
		ierr = errors.New("file lock storage: no row")
	}
	return ierr
}

// inTheWay answers a live lock, other than l itself, that l may not be beside.
func (p *FileLockSQL) inTheWay(ctx context.Context, l *model.FileLock, above []string, now int64) (*model.FileLock, error) {
	var there []*model.FileLock
	var err error
	if l.Infinite {
		there, err = p.FileLocksIn(ctx, l.StorageID, now)
	} else {
		there, err = p.FileLocksAt(ctx, l.StorageID, append([]string{l.PathHash}, above...), now)
	}
	for _, t := range there {
		if t.ID != l.ID && model.FileLockInTheWay(t.Rel, t.Infinite, l.Rel, l.Infinite) {
			return t, nil
		}
	}
	return nil, err
}

func (p *FileLockSQL) TakeFileLock(ctx context.Context, l *model.FileLock, now int64, above []string, maxPerUser int) (*model.FileLock, error) {
	return p.takeFileLock(ctx, 0, l, now, above, maxPerUser)
}

func (p *FileLockSQL) HandFileLock(ctx context.Context, id int64, l *model.FileLock, now int64, above []string) (*model.FileLock, error) {
	return p.takeFileLock(ctx, id, l, now, above, 0)
}

// takeFileLock writes l in place of the lock instead (0: of none).
func (p *FileLockSQL) takeFileLock(ctx context.Context, instead int64, l *model.FileLock, now int64, above []string, maxPerUser int) (*model.FileLock, error) {
	var there *model.FileLock
	err := p.alone(ctx, l.StorageID, func(ctx context.Context) (err error) {
		if instead != 0 {
			if err := p.DeleteFileLock(ctx, instead); err != nil {
				return err
			}
		}
		if there, err = p.inTheWay(ctx, l, above, now); err != nil || there != nil {
			return err
		}
		if maxPerUser > 0 && l.HolderUserID != 0 {
			var held int
			if err := Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(
				`SELECT COUNT(*) FROM file_locks WHERE holder_user_id=? AND `+liveFileLock), l.HolderUserID, now).Scan(&held); err != nil {
				return fmt.Errorf("count file locks: %w", err)
			}
			if held >= maxPerUser {
				return ErrFileLockLimit
			}
		}
		infinite := 0
		if l.Infinite {
			infinite = 1
		}
		_, err = p.exec(ctx, "insert file lock", `INSERT INTO file_locks (`+fileLockCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			l.StorageID, l.PathHash, l.Rel, infinite, 1, l.TokenHash, l.HolderUserID, l.HolderName,
			l.Client, l.Label, l.Device, l.OwnerXML, l.DurationMs, l.TakenMs, l.LeaseMs, "", "")
		return err
	})
	if err != nil {
		return nil, err
	}
	return there, nil
}

// RenewFileLocks has the storage's locks to itself, like a take: whoever
// waited here while a lock was ended, or ran out and was taken by somebody
// else, finds that and brings nothing back.
//
// One transaction for up to fileLockChunk locks. A client renews all it holds
// at once, and each transaction holds up every other lock of the storage.
func (p *FileLockSQL) RenewFileLocks(ctx context.Context, storageID int64, locks []FileLockRenewal, durationMs, leaseMs, now int64) (map[int64]bool, error) {
	renewed := make(map[int64]bool, len(locks))
	for chunk := range slices.Chunk(locks, fileLockChunk) {
		var got []int64
		err := p.alone(ctx, storageID, func(ctx context.Context) (err error) {
			got, err = p.renewFileLocks(ctx, storageID, chunk, durationMs, leaseMs, now)
			return err
		})
		if err != nil {
			return renewed, err
		}
		for _, id := range got {
			renewed[id] = true
		}
	}
	return renewed, nil
}

func (p *FileLockSQL) renewFileLocks(ctx context.Context, storageID int64, locks []FileLockRenewal, durationMs, leaseMs, now int64) ([]int64, error) {
	// What is live on the paths of all of them and above; everything in the
	// storage when one covers a folder.
	var hashes []string
	asked, infinite := map[string]bool{}, false
	for _, r := range locks {
		infinite = infinite || r.Lock.Infinite
		for _, h := range append([]string{r.Lock.PathHash}, r.Above...) {
			if !asked[h] {
				asked[h] = true
				hashes = append(hashes, h)
			}
		}
	}
	var there []*model.FileLock
	var err error
	if infinite {
		there, err = p.FileLocksIn(ctx, storageID, now)
	} else {
		there, err = p.FileLocksAt(ctx, storageID, hashes, now)
	}
	if err != nil {
		return nil, err
	}
	at := make(map[string][]*model.FileLock, len(there))
	for _, t := range there {
		at[t.PathHash] = append(at[t.PathHash], t)
	}
	free := func(r FileLockRenewal) bool {
		near := there
		if !r.Lock.Infinite {
			near = nil
			for _, h := range append([]string{r.Lock.PathHash}, r.Above...) {
				near = append(near, at[h]...)
			}
		}
		return !slices.ContainsFunc(near, func(t *model.FileLock) bool {
			return t.ID != r.Lock.ID && model.FileLockInTheWay(t.Rel, t.Infinite, r.Lock.Rel, r.Lock.Infinite)
		})
	}
	revs := make(map[int64]int64, len(there))
	for _, t := range there {
		revs[t.ID] = t.Rev
	}
	var ids []int64
	seen := map[int64]bool{}
	for _, r := range locks {
		if _, live := revs[r.Lock.ID]; live && !seen[r.Lock.ID] && free(r) {
			seen[r.Lock.ID] = true
			ids = append(ids, r.Lock.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	in := `id IN (?` + strings.Repeat(`,?`, len(ids)-1) + `)`
	args := []any{durationMs, leaseMs}
	for _, id := range ids {
		args = append(args, id)
	}
	n, err := p.exec(ctx, "renew file locks", `UPDATE file_locks SET rev=rev+1, duration_ms=?, lease_ms=? WHERE `+in+` AND `+liveFileLock, append(args, now)...)
	if err != nil || n == int64(len(ids)) {
		return ids, err
	}
	// One was ended or let go of in between: neither waits for the storage.
	// ⚠ By rev, as MySQL may still show such a row as it was before.
	rows, err := p.list(ctx, in+` AND `+liveFileLock, append(slices.Clone(args[2:]), now)...)
	if err != nil {
		return nil, err
	}
	ids = ids[:0]
	for _, l := range rows {
		if l.Rev > revs[l.ID] {
			ids = append(ids, l.ID)
		}
	}
	return ids, nil
}

func (p *FileLockSQL) EndFileLock(ctx context.Context, id int64, reason, by string, now int64) (bool, error) {
	n, err := p.exec(ctx, "end file lock", `UPDATE file_locks SET rev=rev+1, lease_ms=?, ended_reason=?, ended_by=? WHERE id=? AND `+liveFileLock,
		now, reason, by, id, now)
	return n == 1, err
}

func (p *FileLockSQL) DeleteFileLock(ctx context.Context, id int64) error {
	_, err := p.exec(ctx, "delete file lock", `DELETE FROM file_locks WHERE id=?`, id)
	return err
}

func (p *FileLockSQL) PruneFileLocks(ctx context.Context, before int64) error {
	_, err := p.exec(ctx, "prune file locks", `DELETE FROM file_locks WHERE lease_ms<?`, before)
	return err
}
