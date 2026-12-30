package db

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// FileChangeSQL implements file_changes and kept_versions (migration 00170,
// internal/history and internal/versioning), written ONCE for every engine:
// each driver embeds a *FileChangeSQL in its Store (the arrangement of
// VanishedSQL).
type FileChangeSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

func (o *FileChangeSQL) exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return Conn(ctx, o.Pool).ExecContext(ctx, rebind(o.Placeholders, q), args...)
}

func (o *FileChangeSQL) query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return Conn(ctx, o.Pool).QueryContext(ctx, rebind(o.Placeholders, q), args...)
}

func (o *FileChangeSQL) row(ctx context.Context, q string, args ...any) *sql.Row {
	return Conn(ctx, o.Pool).QueryRowContext(ctx, rebind(o.Placeholders, q), args...)
}

// AppendFileChange adds one row to the journal.
func (o *FileChangeSQL) AppendFileChange(ctx context.Context, c *model.FileChange) error {
	_, err := o.exec(ctx,
		`INSERT INTO file_changes (at_ms, storage_id, node_id, kind, node_type, path, dest_path, size, etag, source, actor_id, rule_id, rule_run_id)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.AtMs, c.StorageID, c.NodeID, c.Kind, string(c.NodeType), c.Path, c.DestPath, c.Size, c.Etag, c.Source, c.ActorID, c.RuleID, c.RuleRunID)
	return err
}

const fileChangeSelect = `SELECT id, at_ms, storage_id, node_id, kind, node_type, path, dest_path, size, etag, source, actor_id, rule_id, rule_run_id FROM file_changes`

// ListFileChanges pages, in id order above afterID, through what happened on a
// storage at sinceMs and later.
func (o *FileChangeSQL) ListFileChanges(ctx context.Context, storageID, sinceMs, afterID int64, limit int) ([]*model.FileChange, error) {
	return o.changes(ctx, fileChangeSelect+` WHERE storage_id=? AND at_ms>=? AND id>? ORDER BY id LIMIT ?`,
		storageID, sinceMs, afterID, limit)
}

// ListRuleRunChanges returns what one run of a rule changed, the oldest first.
func (o *FileChangeSQL) ListRuleRunChanges(ctx context.Context, runID int64) ([]*model.FileChange, error) {
	return o.changes(ctx, fileChangeSelect+` WHERE rule_run_id=? ORDER BY id`, runID)
}

func (o *FileChangeSQL) changes(ctx context.Context, q string, args ...any) ([]*model.FileChange, error) {
	rows, err := o.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.FileChange
	for rows.Next() {
		c := &model.FileChange{}
		var typ string
		if err := rows.Scan(&c.ID, &c.AtMs, &c.StorageID, &c.NodeID, &c.Kind, &typ, &c.Path, &c.DestPath,
			&c.Size, &c.Etag, &c.Source, &c.ActorID, &c.RuleID, &c.RuleRunID); err != nil {
			return nil, err
		}
		c.NodeType = model.NodeType(typ)
		out = append(out, c)
	}
	return out, rows.Err()
}

// PruneFileChanges deletes up to about chunk of the oldest rows from before
// beforeMs, and reports whether there may be more. By id range: rows are added
// in time order, so the oldest are the lowest ids and no index on the time
// alone is needed.
func (o *FileChangeSQL) PruneFileChanges(ctx context.Context, beforeMs int64, chunk int) (deleted int64, more bool, err error) {
	var lo, at int64
	err = o.row(ctx, `SELECT id, at_ms FROM file_changes ORDER BY id LIMIT 1`).Scan(&lo, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if at >= beforeMs {
		return 0, false, nil
	}
	hi := lo + int64(chunk) - 1
	res, err := o.exec(ctx, `DELETE FROM file_changes WHERE id BETWEEN ? AND ? AND at_ms<?`, lo, hi, beforeMs)
	if err != nil {
		return 0, false, err
	}
	deleted, err = res.RowsAffected()
	return deleted, deleted > 0, err
}

// KeepNodeVersions moves the versions of n, a file about to lose its row, to
// kept_versions, and answers how many. Run it in one transaction with the
// row's delete. droppedAt is unix seconds.
func (o *FileChangeSQL) KeepNodeVersions(ctx context.Context, n *model.Node, droppedAt int64) (int, error) {
	kept := 0
	err := RunInTx(ctx, o.Pool, func(ctx context.Context) error {
		res, err := o.exec(ctx,
			`INSERT INTO kept_versions (storage_id, node_id, owner_id, path, path_hash, version_n, storage_key, size, etag, sha256, created_at, hold_until, dropped_at)
			 SELECT n.storage_id, n.id, n.owner_id, n.path, n.path_hash, v.version_n, v.storage_key, v.size, v.etag, v.sha256, v.created_at, v.hold_until, `+intLiteral(droppedAt)+`
			   FROM node_versions v JOIN nodes n ON n.id=v.node_id
			  WHERE v.node_id=? AND COALESCE(v.storage_key,'')<>''`, n.ID)
		if err != nil {
			return err
		}
		moved, err := res.RowsAffected()
		if err != nil || moved == 0 {
			return err
		}
		kept = int(moved)
		_, err = o.exec(ctx, `DELETE FROM node_versions WHERE node_id=?`, n.ID)
		return err
	})
	if err != nil {
		return 0, err
	}
	return kept, nil
}

// AttachKeptVersions makes the kept versions of the files that were at a path
// the versions of nodeID, the file that is there now, the oldest first. Their
// dates and their contents' keys stay.
func (o *FileChangeSQL) AttachKeptVersions(ctx context.Context, storageID int64, pathHash string, nodeID int64) (int, error) {
	attached := 0
	err := RunInTx(ctx, o.Pool, func(ctx context.Context) error {
		var last int64
		if err := o.row(ctx, `SELECT COALESCE(MAX(version_n),0) FROM node_versions WHERE node_id=?`, nodeID).Scan(&last); err != nil {
			return err
		}
		var upTo sql.NullInt64
		if err := o.row(ctx, `SELECT MAX(id) FROM kept_versions WHERE storage_id=? AND path_hash=?`, storageID, pathHash).Scan(&upTo); err != nil {
			return err
		}
		if !upTo.Valid {
			return nil
		}
		res, err := o.exec(ctx,
			`INSERT INTO node_versions (node_id, version_n, storage_key, size, etag, sha256, created_at, hold_until)
			 SELECT `+intLiteral(nodeID)+`, `+intLiteral(last)+` + ROW_NUMBER() OVER (ORDER BY k.created_at, k.id), k.storage_key, k.size, k.etag, k.sha256, k.created_at, k.hold_until
			   FROM kept_versions k WHERE k.storage_id=? AND k.path_hash=? AND k.id<=?`, storageID, pathHash, upTo.Int64)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		attached = int(n)
		_, err = o.exec(ctx, `DELETE FROM kept_versions WHERE storage_id=? AND path_hash=? AND id<=?`, storageID, pathHash, upTo.Int64)
		return err
	})
	if err != nil {
		return 0, err
	}
	return attached, nil
}

// HasKeptVersions reports whether a storage has any.
func (o *FileChangeSQL) HasKeptVersions(ctx context.Context, storageID int64) (bool, error) {
	var one int
	err := o.row(ctx, `SELECT 1 FROM kept_versions WHERE storage_id=? LIMIT 1`, storageID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

const keptColumns = `SELECT id, storage_id, node_id, owner_id, path, version_n, storage_key, size, created_at, dropped_at FROM kept_versions`

func (o *FileChangeSQL) kept(ctx context.Context, q string, args ...any) ([]*model.KeptVersion, error) {
	rows, err := o.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.KeptVersion
	for rows.Next() {
		k := &model.KeptVersion{}
		if err := rows.Scan(&k.ID, &k.StorageID, &k.NodeID, &k.OwnerID, &k.Path, &k.VersionN, &k.StorageKey,
			&k.Size, &k.CreatedAt, &k.DroppedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// ListExpiredKeptVersions pages, in id order above afterID, through the kept
// versions whose file went before droppedBefore (unix seconds).
func (o *FileChangeSQL) ListExpiredKeptVersions(ctx context.Context, droppedBefore, afterID int64, limit int) ([]*model.KeptVersion, error) {
	return o.kept(ctx, keptColumns+` WHERE dropped_at<? AND id>? AND COALESCE(hold_until,0)<`+intLiteral(time.Now().Unix())+` ORDER BY id LIMIT ?`, droppedBefore, afterID, limit)
}

// ListKeptVersionsUnder returns the kept versions of files that were below dir,
// byte for byte, with or without the leading slash.
func (o *FileChangeSQL) ListKeptVersionsUnder(ctx context.Context, storageID int64, dir string) ([]*model.KeptVersion, error) {
	var out []*model.KeptVersion
	for _, prefix := range SubtreePrefixVariants([]string{dir}) {
		some, err := o.kept(ctx, keptColumns+` WHERE storage_id=? AND SUBSTR(path,1,`+intLiteral(int64(PrefixChars(prefix)))+`)=? ORDER BY id`,
			storageID, prefix)
		if err != nil {
			return nil, err
		}
		out = append(out, some...)
	}
	return out, nil
}

// ListKeptVersionsAt returns the kept versions of the files that were at one
// path, the oldest first.
func (o *FileChangeSQL) ListKeptVersionsAt(ctx context.Context, storageID int64, pathHash string) ([]*model.KeptVersion, error) {
	return o.kept(ctx, keptColumns+` WHERE storage_id=? AND path_hash=? ORDER BY id`, storageID, pathHash)
}

// DeleteKeptVersion drops one row and reports whether it was still there. The
// caller deletes the content only then: a row that is gone was given back to a
// file.
func (o *FileChangeSQL) DeleteKeptVersion(ctx context.Context, id int64) (bool, error) {
	res, err := o.exec(ctx, `DELETE FROM kept_versions WHERE id=?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ListNodeIDsWithVersionsOver returns the files that have more than n versions.
func (o *FileChangeSQL) ListNodeIDsWithVersionsOver(ctx context.Context, n int) ([]int64, error) {
	rows, err := o.query(ctx, `SELECT node_id FROM node_versions GROUP BY node_id HAVING COUNT(*)>? ORDER BY node_id`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// intLiteral writes a number into a statement: PostgreSQL cannot tell the type
// of a bare placeholder in a SELECT list, and wants an integer for SUBSTR.
func intLiteral(n int64) string { return strconv.FormatInt(n, 10) }
