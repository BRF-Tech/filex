package activity

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
)

// Query is one page of the log (Recorder.List) or the whole of a filter
// (Recorder.Each).
//
// ⚠⚠ TenantID is a condition of the query, never a filter applied after it:
// a tenant administrator's page is cut in SQL, so its pages are full and its
// total counts the tenant's rows (the audit log learnt this the hard way,
// GitHub #191). nil reads every row - the platform operator, a single-tenant
// install.
type Query struct {
	TenantID  *int64
	From, To  *time.Time
	UserID    *int64
	User      string // part of the account's address
	StorageID *int64
	Path      string // part of the path or the destination
	Actions   []string
	Protocols []string
	Result    string
	Limit     int
	Offset    int
}

func (r *Recorder) where(q Query) (string, []any) {
	cond := []string{"1=1"}
	args := []any{}
	if q.TenantID != nil {
		cond = append(cond, "tenant_id = ?")
		args = append(args, *q.TenantID)
	}
	if q.From != nil {
		cond = append(cond, "at >= ?")
		args = append(args, q.From.UnixMilli())
	}
	if q.To != nil {
		cond = append(cond, "at <= ?")
		args = append(args, q.To.UnixMilli())
	}
	if q.UserID != nil {
		cond = append(cond, "user_id = ?")
		args = append(args, *q.UserID)
	}
	if s := strings.TrimSpace(q.User); s != "" {
		cond = append(cond, "LOWER(user_label) "+r.like())
		args = append(args, "%"+likeEscape(strings.ToLower(s))+"%")
	}
	if q.StorageID != nil {
		cond = append(cond, "storage_id = ?")
		args = append(args, *q.StorageID)
	}
	if s := strings.TrimSpace(q.Path); s != "" {
		cond = append(cond, "(LOWER(path) "+r.like()+" OR LOWER(COALESCE(dest_path,'')) "+r.like()+")")
		like := "%" + likeEscape(strings.ToLower(s)) + "%"
		args = append(args, like, like)
	}
	if in, a := inList("action", q.Actions); in != "" {
		cond = append(cond, in)
		args = append(args, a...)
	}
	if in, a := inList("protocol", q.Protocols); in != "" {
		cond = append(cond, in)
		args = append(args, a...)
	}
	if q.Result != "" {
		cond = append(cond, "result = ?")
		args = append(args, q.Result)
	}
	return strings.Join(cond, " AND "), args
}

func inList(col string, vals []string) (string, []any) {
	var args []any
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			args = append(args, v)
		}
	}
	if len(args) == 0 {
		return "", nil
	}
	return col + " IN (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ")", args
}

// like is a LIKE whose escape is the backslash. ⚠ Not on MySQL: `'\'` is an
// unterminated string literal in its dialect, and the backslash is LIKE's
// escape there already.
func (r *Recorder) like() string {
	if r.dialect == "mysql" {
		return "LIKE ?"
	}
	return `LIKE ? ESCAPE '\'`
}

// likeEscape makes s match itself in a LIKE ... ESCAPE '\' pattern.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (r *Recorder) q(s string) string {
	if r.dialect == "postgres" {
		return db.DollarPlaceholders(s)
	}
	return s
}

const selectCols = `SELECT id, at, tenant_id, storage_id, user_id, user_label, credential, ip, protocol, action, path, COALESCE(dest_path,''), size_before, size_after, COALESCE(version,''), result, COALESCE(detail,'') FROM file_activity`

// List is one page of q's rows, newest first, and how many rows match.
func (r *Recorder) List(ctx context.Context, q Query) ([]Entry, int64, error) {
	if r == nil || r.db == nil {
		return []Entry{}, 0, nil
	}
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 50
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	cond, args := r.where(q)
	var total int64
	if err := r.db.QueryRowContext(ctx, r.q(`SELECT COUNT(*) FROM file_activity WHERE `+cond), args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.db.QueryContext(ctx, r.q(selectCols+` WHERE `+cond+` ORDER BY id DESC LIMIT ? OFFSET ?`), append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// Each calls fn for every row of q, newest first, at most max of them (0: no
// limit), reading the rows as it goes - the CSV export streams through it and
// never holds the log in memory. q's Limit and Offset are ignored.
func (r *Recorder) Each(ctx context.Context, q Query, max int, fn func(Entry) error) error {
	if r == nil || r.db == nil {
		return nil
	}
	cond, args := r.where(q)
	query := selectCols + ` WHERE ` + cond + ` ORDER BY id DESC`
	if max > 0 {
		query += ` LIMIT ?`
		args = append(args, max)
	}
	rows, err := r.db.QueryContext(ctx, r.q(query), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

func scan(rows *sql.Rows) (Entry, error) {
	var (
		e                                    Entry
		at                                   int64
		tenant, storage, user, before, after sql.NullInt64
		detail                               string
	)
	if err := rows.Scan(&e.ID, &at, &tenant, &storage, &user, &e.User, &e.Credential, &e.IP, &e.Protocol,
		&e.Action, &e.Path, &e.DestPath, &before, &after, &e.Version, &e.Result, &detail); err != nil {
		return e, err
	}
	e.At = time.UnixMilli(at).UTC()
	e.TenantID = ptr(tenant)
	e.StorageID = ptr(storage)
	e.UserID = ptr(user)
	e.SizeBefore = ptr(before)
	e.SizeAfter = ptr(after)
	if detail != "" {
		_ = json.Unmarshal([]byte(detail), &e.Detail)
	}
	return e, nil
}

func ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}
