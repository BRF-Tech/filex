package db

import (
	"context"
	"database/sql"
	"errors"
)

// TenantQuotaSQL uses the account's live membership, not the request host:
// background jobs, links and protocol writes have no tenant in their context.
type TenantQuotaSQL struct {
	Pool         *sql.DB
	Placeholders func(string) string
	// CastSums casts each SUM back to BIGINT: Postgres sums a bigint column
	// as NUMERIC, which does not scan into an int64. (MySQL's DECIMAL does,
	// and MySQL has no CAST(... AS BIGINT); SQLite sums integers as such.)
	CastSums bool
}

// sum is expr as an integer every engine scans into an int64.
func (s *TenantQuotaSQL) sum(expr string) string {
	if s.CastSums {
		return "CAST(" + expr + " AS BIGINT)"
	}
	return expr
}

// TenantUsage charges owned bytes (trash included), plus open reservations
// not yet published as nodes. Storage linked to several providers is outside
// this ceiling, but not outside the owner's personal quota.
func (s *TenantQuotaSQL) TenantUsage(ctx context.Context, userID, storageID int64, includeUnlimited bool) (used, pending, limit int64, err error) {
	c := Conn(ctx, s.Pool)
	q := func(query string, args ...any) *sql.Row {
		return c.QueryRowContext(ctx, rebind(s.Placeholders, query), args...)
	}
	var provider int64
	err = q(`SELECT p.id,p.quota_bytes FROM users u JOIN providers p ON p.id=u.provider_id WHERE u.id=?`, userID).Scan(&provider, &limit)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, nil
	}
	if err != nil || limit == 0 && !includeUnlimited {
		return
	}
	if storageID > 0 {
		var links int
		if err = q(`SELECT COUNT(*) FROM provider_storages WHERE storage_id=?`, storageID).Scan(&links); err != nil {
			return
		}
		if links > 1 {
			return 0, 0, 0, nil
		}
	}
	const shared = `SELECT storage_id FROM provider_storages GROUP BY storage_id HAVING COUNT(*)>1`
	err = q(`SELECT
 (SELECT `+s.sum(`COALESCE(SUM(u.usage_bytes),0)`)+` FROM users u WHERE u.provider_id=?) -
 (SELECT `+s.sum(`COALESCE(SUM(n.size),0)`)+` FROM nodes n JOIN users u ON n.owner_id=u.id WHERE u.provider_id=? AND n.type='file' AND n.storage_id IN (`+shared+`)),
 (SELECT `+s.sum(`COALESCE(SUM(a.total_size),0)`)+` FROM staged_uploads a JOIN users u ON a.user_id=u.id WHERE u.provider_id=? AND a.state IN ('staging','committing') AND a.node_id IS NULL AND a.storage_id NOT IN (`+shared+`))`, provider, provider, provider).Scan(&used, &pending)
	if used < 0 {
		used = 0
	}
	return
}
