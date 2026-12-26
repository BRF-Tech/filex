package db

import (
	"context"
	"database/sql"

	"github.com/brf-tech/filex/backend/internal/model"
)

// FileDamageSQL implements the file check's store (internal/filecheck,
// migration 00158), written ONCE for every engine: each driver embeds a
// *FileDamageSQL in its Store (the arrangement of VanishedSQL).
type FileDamageSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

// FileDamage is one file whose bytes are not the ones its digest was recorded
// for.
type FileDamage struct {
	NodeID    int64
	StorageID int64
	Path      string
	Name      string
	Size      int64
	// Expected is the SHA-256 on record, Found the one of the bytes read.
	Expected, Found string
	// Fingerprint is the content (model.Node.ContentFingerprint) the
	// expected digest belongs to.
	Fingerprint string
	// FoundAt is when the damage was first seen, CheckedAt the last time;
	// unix seconds.
	FoundAt, CheckedAt int64
}

func (o *FileDamageSQL) exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return Conn(ctx, o.Pool).ExecContext(ctx, rebind(o.Placeholders, q), args...)
}

// ListNodeIDsToCheck pages, in id order above afterID, through the live files
// whose bytes are on their storage.
func (o *FileDamageSQL) ListNodeIDsToCheck(ctx context.Context, afterID int64, limit int) ([]int64, error) {
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, rebind(o.Placeholders,
		`SELECT id FROM nodes
		  WHERE deleted_at IS NULL AND type='file' AND COALESCE(transfer_state,'stored')='stored' AND id > ?
		  ORDER BY id LIMIT ?`), afterID, limit)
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

// RecordNodeDigest records digest for the content n describes, when the row
// still describes it and has no digest for it yet.
//
// ⚠ Never through UpdateNodeMeta: that writes the size, etag and time too, so
// a write that landed while the file was being read would be undone. Here a
// row that moved on keeps its own values, and a digest that lost the race is
// ignored on read, because its fingerprint is not the row's.
func (o *FileDamageSQL) RecordNodeDigest(ctx context.Context, n *model.Node, digest string) error {
	fp := n.ContentFingerprint()
	_, err := o.exec(ctx,
		`UPDATE nodes SET sha256=?, hashed_etag=?
		  WHERE id=? AND deleted_at IS NULL AND size=? AND COALESCE(etag,'')=?
		    AND (COALESCE(sha256,'')='' OR COALESCE(hashed_etag,'')<>?)`,
		digest, fp, n.ID, n.Size, n.Etag, fp)
	return err
}

// MarkFileDamaged records a finding. Finding the same damage again only moves
// its checked_at, so it is not told twice.
func (o *FileDamageSQL) MarkFileDamaged(ctx context.Context, d FileDamage) error {
	var n int
	if err := Conn(ctx, o.Pool).QueryRowContext(ctx, rebind(o.Placeholders,
		`SELECT COUNT(*) FROM file_damage WHERE node_id=? AND expected=? AND fingerprint=?`),
		d.NodeID, d.Expected, d.Fingerprint).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		_, err := o.exec(ctx, `UPDATE file_damage SET found=?, checked_at=? WHERE node_id=?`,
			d.Found, d.CheckedAt, d.NodeID)
		return err
	}
	if err := o.ClearFileDamage(ctx, d.NodeID); err != nil {
		return err
	}
	_, err := o.exec(ctx,
		`INSERT INTO file_damage (node_id, expected, found, fingerprint, found_at, checked_at, told) VALUES (?,?,?,?,?,?,0)`,
		d.NodeID, d.Expected, d.Found, d.Fingerprint, d.CheckedAt, d.CheckedAt)
	return err
}

// ClearFileDamage drops the finding about a file: it reads right again.
func (o *FileDamageSQL) ClearFileDamage(ctx context.Context, nodeID int64) error {
	_, err := o.exec(ctx, `DELETE FROM file_damage WHERE node_id=?`, nodeID)
	return err
}

// ForgetSettledFileDamage drops the findings about content that is no longer
// the file's: replaced, deleted or gone.
func (o *FileDamageSQL) ForgetSettledFileDamage(ctx context.Context) error {
	_, err := o.exec(ctx,
		`DELETE FROM file_damage WHERE NOT EXISTS (
		   SELECT 1 FROM nodes n WHERE n.id=file_damage.node_id AND n.deleted_at IS NULL
		      AND n.sha256=file_damage.expected AND n.hashed_etag=file_damage.fingerprint)`)
	return err
}

// ClaimUntoldFileDamage marks every finding nobody was told about as told, and
// answers how many there were.
func (o *FileDamageSQL) ClaimUntoldFileDamage(ctx context.Context) (int, error) {
	res, err := o.exec(ctx, `UPDATE file_damage SET told=1 WHERE told=0`)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

const fileDamageLive = ` FROM file_damage d JOIN nodes n ON n.id=d.node_id
	WHERE n.deleted_at IS NULL AND n.sha256=d.expected AND n.hashed_etag=d.fingerprint`

// ListFileDamage returns the newest findings that are still about the file's
// content, up to limit, and how many there are in all.
func (o *FileDamageSQL) ListFileDamage(ctx context.Context, limit int) ([]FileDamage, int, error) {
	var total int
	if err := Conn(ctx, o.Pool).QueryRowContext(ctx, `SELECT COUNT(*)`+fileDamageLive).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, rebind(o.Placeholders,
		`SELECT d.node_id, n.storage_id, n.path, n.name, n.size, d.expected, d.found, d.fingerprint, d.found_at, d.checked_at`+
			fileDamageLive+` ORDER BY d.found_at DESC, d.node_id LIMIT ?`), limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []FileDamage
	for rows.Next() {
		var d FileDamage
		if err := rows.Scan(&d.NodeID, &d.StorageID, &d.Path, &d.Name, &d.Size, &d.Expected, &d.Found,
			&d.Fingerprint, &d.FoundAt, &d.CheckedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}
