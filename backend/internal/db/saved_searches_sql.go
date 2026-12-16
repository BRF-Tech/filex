package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// SavedSearch stores the request, never its results or an authority to access them.
type SavedSearch struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Query   string          `json:"query"`
	Scope   string          `json:"scope"`
	Target  string          `json:"target"`
	Filters json.RawMessage `json:"filters"`
}

// RecentSearchSQL already supplies tenant-bound connections on all three engines.
type SavedSearchStore interface {
	SavedSearchList(context.Context, int64) ([]SavedSearch, error)
	SavedSearchWrite(context.Context, int64, SavedSearch, bool) error
	SavedSearchDelete(context.Context, int64, string) error
}

func (p *RecentSearchSQL) SavedSearchList(ctx context.Context, user int64) ([]SavedSearch, error) {
	rows, err := Conn(ctx, p.Pool).QueryContext(ctx, p.q(`SELECT id,name,query_text,scope,target,filters FROM saved_searches WHERE user_id=? ORDER BY created_at DESC,id DESC`), user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SavedSearch{}
	for rows.Next() {
		var s SavedSearch
		var raw string
		if err := rows.Scan(&s.ID, &s.Name, &s.Query, &s.Scope, &s.Target, &raw); err != nil {
			return nil, err
		}
		s.Filters = json.RawMessage(raw)
		out = append(out, s)
	}
	return out, rows.Err()
}

var ErrSavedSearchFull = errors.New("saved search limit")

func (p *RecentSearchSQL) SavedSearchWrite(ctx context.Context, user int64, s SavedSearch, create bool) error {
	conn := Conn(ctx, p.Pool)
	if create {
		res, err := conn.ExecContext(ctx, p.q(`INSERT INTO saved_searches (id,user_id,name,query_text,scope,target,filters) SELECT ?,?,?,?,?,?,? FROM (SELECT COUNT(*) AS used_count FROM saved_searches WHERE user_id=?) AS tally WHERE used_count < 100`), s.ID, user, s.Name, s.Query, s.Scope, s.Target, string(s.Filters), user)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return ErrSavedSearchFull
		}
		return err
	}
	res, err := conn.ExecContext(ctx, p.q(`UPDATE saved_searches SET name=?,query_text=?,scope=?,target=?,filters=? WHERE user_id=? AND id=?`), s.Name, s.Query, s.Scope, s.Target, string(s.Filters), user, s.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 0 {
		return err
	}
	// MySQL reports no changed rows for an idempotent replacement.
	var id string
	return conn.QueryRowContext(ctx, p.q(`SELECT id FROM saved_searches WHERE user_id=? AND id=?`), user, s.ID).Scan(&id)
}
func (p *RecentSearchSQL) SavedSearchDelete(ctx context.Context, user int64, id string) error {
	res, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(`DELETE FROM saved_searches WHERE user_id=? AND id=?`), user, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
