package db

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
)

// NodeGoneSQL implements Store.HardDeleteNode, written ONCE for every engine:
// each driver embeds a *NodeGoneSQL in its Store (the arrangement of
// NodeDeletedBySQL).
type NodeGoneSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
	// LockFirst: MySQL has no DELETE ... RETURNING; the row is read with a
	// lock, and then deleted.
	LockFirst bool
}

// GoneRow is a node row as it was when it was deleted.
type GoneRow struct {
	ID    int64
	Type  model.NodeType
	Size  int64
	Owner *int64
}

type rowGoneKey struct{}

// WithRowGone makes HardDeleteNode say each row it really deleted, in the
// transaction that deletes it: what is written with fn's context is there if,
// and only if, the row is gone. A row somebody else deleted first is said to
// them alone. An error of fn keeps the row.
//
// The rows still below a folder are said too, each on its own: the parent_id
// cascade would take them without a word.
func WithRowGone(ctx context.Context, fn func(ctx context.Context, row GoneRow) error) context.Context {
	return context.WithValue(ctx, rowGoneKey{}, fn)
}

// LockOwnedBytes answers how many bytes each account owns on a storage, the
// trash included, and holds the storage and those rows until the transaction
// in ctx ends: nothing is added, resized or deleted in between.
//
// ⚠ The files first, then the storage, then the files that came meanwhile: who
// deletes or changes a file has its row when its journal line asks for the
// storage's, and would wait for us while we wait for them.
func (o *NodeGoneSQL) LockOwnedBytes(ctx context.Context, storageID int64) (map[int64]int64, error) {
	if !o.LockFirst && o.Placeholders == nil {
		// SQLite locks the database, by the first write.
		if _, err := Conn(ctx, o.Pool).ExecContext(ctx, `UPDATE storages SET id=id WHERE id=?`, storageID); err != nil {
			return nil, err
		}
		return o.ownedBytes(ctx, storageID, "")
	}
	const hold = ` FOR UPDATE`
	if err := o.holdFiles(ctx, storageID, hold); err != nil {
		return nil, err
	}
	var id int64
	err := Conn(ctx, o.Pool).QueryRowContext(ctx, rebind(o.Placeholders, `SELECT id FROM storages WHERE id=?`+hold), storageID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return o.ownedBytes(ctx, storageID, hold)
}

// holdFiles locks a storage's rows by their ids. ⚠ Not by storage_id: MySQL
// locks an index before the row it leads to, and who deletes the row the other
// way round.
func (o *NodeGoneSQL) holdFiles(ctx context.Context, storageID int64, hold string) error {
	ids, err := o.ids(ctx, `SELECT id FROM nodes WHERE storage_id=? ORDER BY id DESC`, storageID)
	if err != nil {
		return err
	}
	by := ""
	if o.LockFirst {
		by = ` FORCE INDEX (PRIMARY)`
	}
	for part := range slices.Chunk(ids, 500) {
		q := `SELECT id FROM nodes` + by + ` WHERE id IN (?` + strings.Repeat(`,?`, len(part)-1) + `) ORDER BY id DESC` + hold
		if _, err := o.ids(ctx, q, part...); err != nil {
			return err
		}
	}
	return nil
}

func (o *NodeGoneSQL) ids(ctx context.Context, q string, args ...any) ([]any, error) {
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, rebind(o.Placeholders, q), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []any
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (o *NodeGoneSQL) ownedBytes(ctx context.Context, storageID int64, hold string) (map[int64]int64, error) {
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, rebind(o.Placeholders,
		`SELECT owner_id, type, size FROM nodes WHERE storage_id=? ORDER BY id DESC`+hold), storageID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	owned := map[int64]int64{}
	for rows.Next() {
		var owner sql.NullInt64
		var kind model.NodeType
		var size int64
		if err := rows.Scan(&owner, &kind, &size); err != nil {
			return nil, err
		}
		if owner.Valid && kind == model.NodeTypeFile {
			owned[owner.Int64] += size
		}
	}
	return owned, rows.Err()
}

// HardDeleteNode deletes a node's row for good.
func (o *NodeGoneSQL) HardDeleteNode(ctx context.Context, id int64) error {
	say, ok := ctx.Value(rowGoneKey{}).(func(context.Context, GoneRow) error)
	if !ok {
		_, err := Conn(ctx, o.Pool).ExecContext(ctx, rebind(o.Placeholders, `DELETE FROM nodes WHERE id=?`), id)
		return err
	}
	file := false
	if n := RowRead(ctx, id); n != nil {
		file = n.Type != model.NodeTypeDirectory
	}
	return RunInTx(OnlySQL(ctx), o.Pool, func(ctx context.Context) error {
		return o.drop(ctx, id, file, map[int64]bool{}, say)
	})
}

// drop deletes one row, and before it the rows below it. leaf: there are none.
func (o *NodeGoneSQL) drop(ctx context.Context, id int64, leaf bool, seen map[int64]bool, say func(context.Context, GoneRow) error) error {
	if seen[id] {
		return nil
	}
	seen[id] = true
	if !leaf {
		below, err := o.below(ctx, id)
		if err != nil {
			return err
		}
		for _, c := range below {
			if err := o.drop(ctx, c.ID, c.Type != model.NodeTypeDirectory, seen, say); err != nil {
				return err
			}
		}
	}
	row := GoneRow{ID: id}
	c := Conn(ctx, o.Pool)
	q := `DELETE FROM nodes WHERE id=? RETURNING type, size, owner_id`
	if o.LockFirst {
		q = `SELECT type, size, owner_id FROM nodes WHERE id=? FOR UPDATE`
	}
	var owner sql.NullInt64
	err := c.QueryRowContext(ctx, rebind(o.Placeholders, q), id).Scan(&row.Type, &row.Size, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if o.LockFirst {
		if _, err := c.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, id); err != nil {
			return err
		}
	}
	if owner.Valid {
		row.Owner = &owner.Int64
	}
	return say(ctx, row)
}

// below lists the rows right below a folder, in the order a scan drops them.
func (o *NodeGoneSQL) below(ctx context.Context, id int64) ([]GoneRow, error) {
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx,
		rebind(o.Placeholders, `SELECT id, type FROM nodes WHERE parent_id=? ORDER BY id DESC`), id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []GoneRow
	for rows.Next() {
		var r GoneRow
		if err := rows.Scan(&r.ID, &r.Type); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
