package db

import (
	"context"
	"database/sql"
	"strings"
)

// NodeE2EHeadSQL implements Store.SetNodeE2EHead and Store.NodeE2EHeads
// (migration 00166), written ONCE for every engine and embedded by each
// driver's Store, as NodeLinkStateSQL is.
//
// It keeps what the first bytes of a file in an end-to-end encrypted folder
// said (internal/plainmark): encrypted, or not. The column is read only for the
// rows a listing is about to return, never in the common node column list, for
// the reason NodeLinkStateSQL gives.
type NodeE2EHeadSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

func (o *NodeE2EHeadSQL) q(query string) string { return rebind(o.Placeholders, query) }

// E2EHead is what was found at the start of a file.
type E2EHead struct {
	// Fingerprint is the content that was looked at
	// (model.Node.ContentFingerprint). A row whose content is another one has
	// not been looked at.
	Fingerprint string
	// Plain: the file is not encrypted.
	Plain bool
}

const (
	e2eHeadPlain  = "p:"
	e2eHeadCipher = "c:"
)

// SetNodeE2EHead records h on row id.
func (o *NodeE2EHeadSQL) SetNodeE2EHead(ctx context.Context, id int64, h E2EHead) error {
	v := e2eHeadCipher + h.Fingerprint
	if h.Plain {
		v = e2eHeadPlain + h.Fingerprint
	}
	_, err := Conn(ctx, o.Pool).ExecContext(ctx, o.q(`UPDATE nodes SET e2e_head=? WHERE id=?`), v, id)
	return err
}

// e2eHeadBatch keeps one NodeE2EHeads query under every engine's bind
// parameter limit (SQLite's oldest is 999).
const e2eHeadBatch = 500

// NodeE2EHeads returns what is recorded for every row in ids. A row nobody
// looked at is absent from the map.
func (o *NodeE2EHeadSQL) NodeE2EHeads(ctx context.Context, ids []int64) (map[int64]E2EHead, error) {
	out := map[int64]E2EHead{}
	for len(ids) > 0 {
		n := min(len(ids), e2eHeadBatch)
		if err := o.heads(ctx, ids[:n], out); err != nil {
			return nil, err
		}
		ids = ids[n:]
	}
	return out, nil
}

func (o *NodeE2EHeadSQL) heads(ctx context.Context, ids []int64, out map[int64]E2EHead) error {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, o.q(`
		SELECT id, e2e_head FROM nodes
		 WHERE id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) AND e2e_head IS NOT NULL`), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var v string
		if err := rows.Scan(&id, &v); err != nil {
			return err
		}
		if fp, ok := strings.CutPrefix(v, e2eHeadPlain); ok {
			out[id] = E2EHead{Fingerprint: fp, Plain: true}
		} else if fp, ok := strings.CutPrefix(v, e2eHeadCipher); ok {
			out[id] = E2EHead{Fingerprint: fp}
		}
	}
	return rows.Err()
}
