package db

import (
	"context"
	"database/sql"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
)

// sharedStorages are the storages linked to more than one tenant: outside
// every tenant's ceiling (TenantUsage), inside the owner's personal quota.
const sharedStorages = `SELECT storage_id FROM provider_storages GROUP BY storage_id HAVING COUNT(*)>1`

// openReservation is a staged upload whose declared size is held against a
// quota: not yet a file, and not failed. TenantUsage and
// SumOpenStagedUploadBytes count the same rows.
const openReservation = `a.state IN ('staging','committing') AND a.node_id IS NULL`

// QuotaBreakdown splits what TenantUsage reports into its parts. providerID 0
// is the whole server: every account, on every storage.
//
// ⚠ One statement: read apart, a file published between two of the sums would
// be in neither part or in both, and the parts would not add up to the total.
func (s *TenantQuotaSQL) QuotaBreakdown(ctx context.Context, providerID int64) (*model.QuotaBreakdown, error) {
	of := func(expr string) string { return s.sum(`COALESCE(SUM(` + expr + `),0)`) }
	var accounts, nodes, uploads string
	var args []any
	if providerID > 0 {
		accounts = `SELECT ` + of(`u.usage_bytes`) + ` AS used FROM users u WHERE u.provider_id=?`
		nodes = `SELECT ` +
			of(`CASE WHEN sh.storage_id IS NULL AND n.deleted_at IS NULL THEN n.size ELSE 0 END`) + ` AS live, ` +
			of(`CASE WHEN sh.storage_id IS NULL AND n.deleted_at IS NOT NULL THEN n.size ELSE 0 END`) + ` AS trash, ` +
			of(`CASE WHEN sh.storage_id IS NOT NULL THEN n.size ELSE 0 END`) + ` AS shared, ` +
			of(`0`) + ` AS unowned
 FROM users u JOIN nodes n ON n.owner_id=u.id LEFT JOIN (` + sharedStorages + `) sh ON sh.storage_id=n.storage_id
 WHERE u.provider_id=? AND n.type='file'`
		uploads = `SELECT ` + of(`a.total_size`) + ` AS pending FROM staged_uploads a JOIN users u ON a.user_id=u.id
 WHERE u.provider_id=? AND ` + openReservation + ` AND a.storage_id NOT IN (` + sharedStorages + `)`
		args = []any{providerID, providerID, providerID}
	} else {
		accounts = `SELECT ` + of(`u.usage_bytes`) + ` AS used FROM users u`
		nodes = `SELECT ` +
			of(`CASE WHEN u.id IS NOT NULL AND n.deleted_at IS NULL THEN n.size ELSE 0 END`) + ` AS live, ` +
			of(`CASE WHEN u.id IS NOT NULL AND n.deleted_at IS NOT NULL THEN n.size ELSE 0 END`) + ` AS trash, ` +
			of(`0`) + ` AS shared, ` +
			of(`CASE WHEN u.id IS NULL THEN n.size ELSE 0 END`) + ` AS unowned
 FROM nodes n LEFT JOIN users u ON n.owner_id=u.id WHERE n.type='file'`
		uploads = `SELECT ` + of(`a.total_size`) + ` AS pending FROM staged_uploads a JOIN users u ON a.user_id=u.id WHERE ` + openReservation
	}
	b := &model.QuotaBreakdown{}
	err := Conn(ctx, s.Pool).QueryRowContext(ctx, rebind(s.Placeholders,
		`SELECT acc.used, nod.live, nod.trash, nod.shared, nod.unowned, upl.pending
 FROM (`+accounts+`) acc CROSS JOIN (`+nodes+`) nod CROSS JOIN (`+uploads+`) upl`), args...).
		Scan(&b.UsedBytes, &b.LiveBytes, &b.TrashBytes, &b.SharedStorageBytes, &b.UnownedBytes, &b.PendingBytes)
	if err != nil {
		return nil, err
	}
	// As TenantUsage: the counter less the owner's files on shared storages.
	b.UsedBytes = max(0, b.UsedBytes-b.SharedStorageBytes)
	b.UnmatchedBytes = b.UsedBytes - b.LiveBytes - b.TrashBytes
	return b, nil
}

// VersionUsage is the version history: what is kept beside the files, and what
// is kept of files that are gone from the storage itself (kept_versions). No
// quota counts it. providerID 0 is every file's; a tenant's is that of the
// files QuotaBreakdown counts for it.
//
// ⚠ One statement: a file that goes takes its versions from one table to the
// other (KeepNodeVersions), and read apart they would be in neither or in both.
func (s *TenantQuotaSQL) VersionUsage(ctx context.Context, providerID int64) (*model.VersionUsage, error) {
	const of = `, COUNT(*) AS n FROM `
	size := func(col string) string { return `SELECT ` + s.sum(`COALESCE(SUM(`+col+`),0)`) + ` AS b` }
	live, kept := size(`v.size`)+of+`node_versions v`, size(`k.size`)+of+`kept_versions k`
	var args []any
	if providerID > 0 {
		live += ` JOIN nodes n ON v.node_id=n.id JOIN users u ON n.owner_id=u.id
 WHERE u.provider_id=? AND n.storage_id NOT IN (` + sharedStorages + `)`
		kept += ` JOIN users u ON k.owner_id=u.id
 WHERE u.provider_id=? AND k.storage_id NOT IN (` + sharedStorages + `)`
		args = []any{providerID, providerID}
	}
	u := &model.VersionUsage{}
	err := Conn(ctx, s.Pool).QueryRowContext(ctx, rebind(s.Placeholders,
		`SELECT l.b, l.n, g.b, g.n FROM (`+live+`) l CROSS JOIN (`+kept+`) g`), args...).
		Scan(&u.Bytes, &u.Count, &u.GoneBytes, &u.GoneCount)
	if err != nil {
		return nil, err
	}
	u.Bytes += u.GoneBytes
	u.Count += u.GoneCount
	return u, nil
}

// openUploadSorts are the columns ListOpenUploads orders by. A closed list:
// the column goes into the statement as text.
var openUploadSorts = map[string]string{
	"last_activity":  "a.updated_at",
	"total_bytes":    "a.total_size",
	"received_bytes": "a.received_bytes",
}

// ListOpenUploads pages through the staged uploads that hold server space,
// the longest idle first unless f says otherwise, with how many there are.
// ProviderID 0 is every account's; a tenant's is what its accounts began.
func (s *TenantQuotaSQL) ListOpenUploads(ctx context.Context, f model.OpenUploadFilter) ([]*model.OpenUpload, int64, error) {
	c := Conn(ctx, s.Pool)
	where, reserved := ``, `u.id IS NOT NULL AND `+openReservation
	var args []any
	if f.ProviderID > 0 {
		where = ` WHERE u.provider_id=?`
		reserved += ` AND a.storage_id NOT IN (` + sharedStorages + `)`
		args = append(args, f.ProviderID)
	}
	var total int64
	if err := c.QueryRowContext(ctx, rebind(s.Placeholders,
		`SELECT COUNT(*) FROM staged_uploads a LEFT JOIN users u ON a.user_id=u.id`+where), args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	by := openUploadSorts[f.Sort]
	if by == "" {
		by = openUploadSorts["last_activity"]
	}
	dir := ` ASC`
	if f.Desc {
		dir = ` DESC`
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := c.QueryContext(ctx, rebind(s.Placeholders,
		`SELECT a.id, a.storage_id, COALESCE(st.name,''), a.storage_key, COALESCE(u.id,0),
 COALESCE(u.display_name,''), COALESCE(u.username,''), COALESCE(u.email,''),
 a.total_size, a.received_bytes, CASE WHEN `+reserved+` THEN a.total_size ELSE 0 END,
 a.state, a.node_id, a.created_at, a.updated_at
 FROM staged_uploads a LEFT JOIN users u ON a.user_id=u.id LEFT JOIN storages st ON st.id=a.storage_id`+
			where+` ORDER BY `+by+dir+`, a.id`+dir+` LIMIT ? OFFSET ?`), append(args, limit, max(0, f.Offset))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*model.OpenUpload{}
	for rows.Next() {
		u := &model.OpenUpload{}
		var display, username, email string
		var node sql.NullInt64
		if err := rows.Scan(&u.ID, &u.StorageID, &u.StorageName, &u.Path, &u.OwnerID, &display, &username, &email,
			&u.TotalBytes, &u.ReceivedBytes, &u.ReservedBytes, &u.State, &node, &u.StartedAt, &u.LastActivityAt); err != nil {
			return nil, 0, err
		}
		u.OwnerName = model.PersonLabel(display, username, email)
		u.Path = "/" + strings.TrimPrefix(u.Path, "/")
		u.Cancellable = u.State == model.StagedUploadStaging && !node.Valid
		out = append(out, u)
	}
	return out, total, rows.Err()
}

// CancelStagedUpload removes the row of an upload that is not a file yet, and
// says whether it did: false when it was committed, or removed, meanwhile.
//
// ⚠⚠ The condition is in the statement, not in a read before it: another
// instance on this database may be committing the upload right now, and its
// lock is not this process's. PublishStagedUpload is the other half.
func (s *TenantQuotaSQL) CancelStagedUpload(ctx context.Context, id string) (bool, error) {
	res, err := Conn(ctx, s.Pool).ExecContext(ctx, rebind(s.Placeholders,
		`DELETE FROM staged_uploads WHERE id=? AND state='staging' AND node_id IS NULL`), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// PublishStagedUpload ties an upload to the file it becomes, in the
// transaction that writes that file. false: the upload is gone (cancelled),
// and the transaction has to be rolled back.
//
// Meant for an upload that has no file yet: that is the only one a cancel
// takes, and for it the update always changes the row (MySQL counts changed
// rows, not matched ones).
func (s *TenantQuotaSQL) PublishStagedUpload(ctx context.Context, id string, nodeID int64) (bool, error) {
	res, err := Conn(ctx, s.Pool).ExecContext(ctx, rebind(s.Placeholders,
		`UPDATE staged_uploads SET node_id=?, op_id=0, updated_at=CURRENT_TIMESTAMP WHERE id=?`), nodeID, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
