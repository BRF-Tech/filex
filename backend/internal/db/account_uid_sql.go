package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
)

// AccountUIDSQL is an account's identifier that never changes and whether
// the account is still owed its own folder (migration 00141, task #400: the
// New accounts setting's own folder), written ONCE for every engine. Each
// driver embeds a *AccountUIDSQL in its Store.
type AccountUIDSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

func (a *AccountUIDSQL) q(query string) string { return rebind(a.Placeholders, query) }

// EnsureUserUID is the account's uid, assigned (a v4 uuid) the first time it
// is asked for and never changed afterwards. sql.ErrNoRows for an account
// that does not exist.
//
// ⚠ Not the username, not the address, not the row id: the folder the New
// accounts setting gives is named after it, and it has to stay right through
// a rename, an address change and two tenants holding the same username. Two
// callers racing on an account with none both write only where it is still
// empty, so they read back the same one.
func (a *AccountUIDSQL) EnsureUserUID(ctx context.Context, userID int64) (string, error) {
	read := func() (string, error) {
		var uid sql.NullString
		err := Conn(ctx, a.Pool).QueryRowContext(ctx, a.q(`SELECT uid FROM users WHERE id=?`), userID).Scan(&uid)
		return uid.String, err
	}
	uid, err := read()
	if err != nil || uid != "" {
		return uid, err
	}
	if _, err := Conn(ctx, a.Pool).ExecContext(ctx, a.q(
		`UPDATE users SET uid=? WHERE id=? AND (uid IS NULL OR uid='')`), uuid.NewString(), userID); err != nil {
		return "", err
	}
	uid, err = read()
	if err == nil && uid == "" {
		err = errors.New("db: the account's uid was not written")
	}
	return uid, err
}

// SetUserHomeFolderDue records whether the account is still owed its own
// folder: set when the account is opened with the setting on, cleared once
// the folder is made (or no longer can be).
func (a *AccountUIDSQL) SetUserHomeFolderDue(ctx context.Context, userID int64, due bool) error {
	// TRUE and FALSE are keywords all three engines read (SQLite and MySQL as
	// 1 and 0); a bound Go bool is not.
	lit := "FALSE"
	if due {
		lit = "TRUE"
	}
	_, err := Conn(ctx, a.Pool).ExecContext(ctx, a.q(`UPDATE users SET home_folder_due=`+lit+` WHERE id=?`), userID)
	return err
}

// UserHomeFolderDue reports whether the account is still owed its own
// folder. false for an account that does not exist.
func (a *AccountUIDSQL) UserHomeFolderDue(ctx context.Context, userID int64) (bool, error) {
	var due bool
	err := Conn(ctx, a.Pool).QueryRowContext(ctx, a.q(`SELECT home_folder_due FROM users WHERE id=?`), userID).Scan(&due)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return due, err
}

// UserNodeLink is one account's flag on one live node: the account, the node,
// and where the node is (its storage and stored path).
type UserNodeLink struct {
	UserID    int64
	NodeID    int64
	StorageID int64
	Path      string
}

// ListUserNodeLinks is every live node any account flagged with key in
// user_node_meta, with where it is - for the New accounts setting's own
// folders (key "home_folder"), which the explorer names after their owners.
// A deleted account's rows went with it (ON DELETE CASCADE), and a node in
// the trash is left out.
func (a *AccountUIDSQL) ListUserNodeLinks(ctx context.Context, key string) ([]UserNodeLink, error) {
	rows, err := Conn(ctx, a.Pool).QueryContext(ctx, a.q(
		`SELECT m.user_id, n.id, n.storage_id, n.path
		 FROM user_node_meta m
		 INNER JOIN nodes n ON n.id = m.node_id
		 WHERE m.meta_key=? AND n.deleted_at IS NULL
		 ORDER BY m.user_id, n.id`), key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserNodeLink
	for rows.Next() {
		var l UserNodeLink
		if err := rows.Scan(&l.UserID, &l.NodeID, &l.StorageID, &l.Path); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
