package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"fmt"
	"strings"
)

// ── A session is kept by the digest of its token ────────────────────────
//
// The browser holds a session token (64 lowercase hex characters, made by
// auth/drivers/local generateToken); `sessions.token` holds its digest since
// 0.68 - base64url(sha256(token)), 43 characters - so a copy of the
// database or of a backup carries no session anyone can sign in with. Only
// the token is ever compared, so nothing needs a key: every install gets it.
//
// A row stored before 0.68 holds the token itself, until the start's pass
// (HashLegacySessionTokens) turns it into its digest; until then a lookup
// also matches it, but only for a value shaped like a token (64 hex): a
// digest read out of the database is 43 characters and is never compared as
// it is, so it opens nothing. Every Store method that takes a session token
// asks for SessionKeys.

// SessionDigest is what `sessions.token` holds for the session token tok.
func SessionDigest(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// legacySessionToken reports whether v is shaped like a session token itself
// (64 lowercase hex): what a release before 0.68 stored.
func legacySessionToken(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, c := range v {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// SessionKeys are the two values a lookup of the session token tok compares
// `sessions.token` with: its digest, and the token itself when it is shaped
// like one (a row stored before 0.68), else the digest again.
func SessionKeys(tok string) (digest, legacy string) {
	digest = SessionDigest(tok)
	if legacySessionToken(tok) {
		return digest, tok
	}
	return digest, digest
}

// HashLegacySessionTokens turns every session row that still holds its token
// itself into the token's digest, in place, and answers how many it turned.
// Run at every start; a row already holding a digest is left as it is (a
// digest is never shaped like a token), and each row is written only while it
// still holds what was read, so a session signed out meanwhile is not
// brought back. ph turns `?` into the engine's placeholders (nil: `?`).
func HashLegacySessionTokens(ctx context.Context, pool *sql.DB, ph func(string) string) (int, error) {
	rows, err := Conn(ctx, pool).QueryContext(ctx, `SELECT id, token FROM sessions`)
	if err != nil {
		return 0, fmt.Errorf("sessions: list: %w", err)
	}
	type row struct {
		id  int64
		tok string
	}
	var legacy []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.tok); err != nil {
			rows.Close()
			return 0, fmt.Errorf("sessions: scan: %w", err)
		}
		r.tok = strings.TrimRight(r.tok, " ")
		if legacySessionToken(r.tok) {
			legacy = append(legacy, r)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	n := 0
	for _, r := range legacy {
		res, err := Conn(ctx, pool).ExecContext(ctx, rebind(ph, `UPDATE sessions SET token=? WHERE id=? AND token=?`),
			SessionDigest(r.tok), r.id, r.tok)
		if err != nil {
			return n, fmt.Errorf("sessions: digest %d: %w", r.id, err)
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	return n, nil
}

// Column names one column RewriteColumn rewrites. Read is the SQL that reads
// it as text (default: Name) and Write the placeholder that writes it
// (default: ?): a JSON column is read and compared as text and written back
// as JSON (JSONColumn).
type Column struct {
	Table, Key, Name string
	Read, Write      string
}

// JSONColumn is the Column of a JSON column on the engine whose goose dialect
// is dialect (PostgreSQL jsonb, MySQL JSON, SQLite text).
func JSONColumn(dialect, table, key, name string) Column {
	switch dialect {
	case "postgres":
		return Column{Table: table, Key: key, Name: name, Read: name + "::text", Write: "?::jsonb"}
	case "mysql":
		return Column{Table: table, Key: key, Name: name, Read: "CAST(" + name + " AS CHAR)"}
	}
	return Column{Table: table, Key: key, Name: name}
}

// RewriteColumn rewrites, in place, the values of one column that fn says
// should change: fn gets each row's key (the Key column's value, as the
// driver scanned it) and value, and answers the new value and whether to
// write it. Each row is written only while it still holds what was read. It
// answers how many rows it wrote. For the passes a start makes over secrets
// kept in the database (internal/sealstore SealAtRest); the names are the
// caller's constants, never input.
func RewriteColumn(ctx context.Context, pool *sql.DB, ph func(string) string, c Column,
	fn func(key any, value string) (string, bool, error)) (int, error) {
	read, write := c.Read, c.Write
	if read == "" {
		read = c.Name
	}
	if write == "" {
		write = "?"
	}
	rows, err := Conn(ctx, pool).QueryContext(ctx,
		`SELECT `+c.Key+`, COALESCE(`+read+`,'') FROM `+c.Table)
	if err != nil {
		return 0, fmt.Errorf("%s.%s: list: %w", c.Table, c.Name, err)
	}
	type change struct {
		key      any
		old, new string
	}
	var todo []change
	for rows.Next() {
		var key any
		var v string
		if err := rows.Scan(&key, &v); err != nil {
			rows.Close()
			return 0, fmt.Errorf("%s.%s: scan: %w", c.Table, c.Name, err)
		}
		if b, ok := key.([]byte); ok {
			key = string(b)
		}
		next, ok, err := fn(key, v)
		if err != nil {
			rows.Close()
			return 0, err
		}
		if ok && next != v {
			todo = append(todo, change{key, v, next})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	n := 0
	for _, ch := range todo {
		res, err := Conn(ctx, pool).ExecContext(ctx,
			rebind(ph, `UPDATE `+c.Table+` SET `+c.Name+`=`+write+` WHERE `+c.Key+`=? AND `+read+`=?`), ch.new, ch.key, ch.old)
		if err != nil {
			return n, fmt.Errorf("%s.%s: write: %w", c.Table, c.Name, err)
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	return n, nil
}
