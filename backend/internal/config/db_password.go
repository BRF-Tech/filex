package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
)

// applyDBPassword writes DB.Password (FILEX_DB_PASSWORD, `db.password`) into
// DB.DSN, task #425.
//
// ⚠ Why: a deploy file can only paste a variable into a DSN as it is.
// Compose's `postgres://filex:${POSTGRES_PASSWORD}@postgres:5432/filex`, and
// the Helm chart's DSN up to task #420, broke on a password with a '/', '?',
// '#', '%' or a space: pgx reads a postgres:// DSN with Go's net/url, the host
// part ended early or the escape was bad, and only filex failed while
// PostgreSQL took the same password from its own variable (`openssl rand
// -base64` gives '/' and '+'). Compose cannot escape a value; filex can. So
// the password may come on its own, and filex writes it into the DSN the way
// the driver reads it back:
//
//   - postgres, a URL (pgx's test: the DSN starts with postgres:// or
//     postgresql://): the userinfo, percent-encoded by net/url. pgx reads the
//     query after the userinfo, so a `password` in the query would win; it is
//     dropped. The URL must name its user: a userinfo cannot carry a password
//     without one, and pgx does not hide a password in the query when it
//     quotes a DSN in an error.
//   - postgres, key=value pairs: `password='…'` first, a backslash and a quote
//     escaped as pgx unescapes them, and every `password` pair of the DSN
//     dropped. First, so a password with a space cannot read as a later
//     host= or dbname= to a reader that splits on spaces (appdata's
//     same-database check).
//   - mysql (`user:pass@tcp(host:3306)/db`): go-sql-driver takes the password
//     raw, between the first ':' and the last '@' before the last '/', so any
//     character fits; it goes in as it is. The DSN must name its user.
//   - sqlite has no password: the start says so, and nothing changes.
//
// ⚠ Both set: the separate field wins, and the start says so in its log -
// never the value. A DSN that names a password is what an install wrote
// before the field existed; keeping the DSN's would make the new field do
// nothing exactly where it was set to replace the old one.
//
// An empty DSN stays empty, so the driver's "empty DSN" says what is missing
// (a DSN of the password alone would connect to libpq's defaults instead). No
// error repeats the DSN or a piece of it: a password written into it raw is
// what tends to make it unreadable.
func applyDBPassword(db *DBConfig) error {
	if db.Password == "" {
		return nil
	}
	from := "db.password"
	if os.Getenv("FILEX_DB_PASSWORD") != "" {
		from = "FILEX_DB_PASSWORD"
	}
	switch db.Driver {
	case "postgres", "mysql":
	case "sqlite":
		slog.Warn("config: " + from + " is set, but SQLite has no password; it is not used")
		return nil
	default:
		// An unknown driver stops the start where the database is opened.
		return nil
	}
	if strings.TrimSpace(db.DSN) == "" {
		return nil
	}
	dsn, had, err := dsnWithPassword(db.Driver, db.DSN, db.Password)
	if err != nil {
		return fmt.Errorf("config: %s: %w", from, err)
	}
	if had {
		slog.Warn("config: the database DSN names a password of its own; "+from+" is used instead",
			slog.String("driver", db.Driver))
	}
	db.DSN = dsn
	return nil
}

// dsnWithPassword returns dsn with password in it for driver, and whether dsn
// named a password of its own.
func dsnWithPassword(driver, dsn, password string) (string, bool, error) {
	switch driver {
	case "postgres":
		// pgx's own test (pgconn.ParseConfigWithOptions): a prefix, as written.
		if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
			return pgURLWithPassword(dsn, password)
		}
		return pgKeywordValueWithPassword(dsn, password)
	case "mysql":
		return mysqlWithPassword(dsn, password)
	}
	return dsn, false, nil
}

func pgURLWithPassword(dsn, password string) (string, bool, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		// Neither url.Error nor what it wraps is repeated: both quote the DSN
		// ("invalid port \":Ab\" after host"), a raw password in it included.
		return "", false, errors.New("the database DSN is not a URL Go can read: check its host and port, and keep the password out of it")
	}
	if u.User == nil || u.User.Username() == "" {
		return "", false, errors.New("the database DSN names no user for the password: postgres://<user>@<host>:5432/<database>")
	}
	_, had := u.User.Password()
	u.User = url.UserPassword(u.User.Username(), password)
	if q, dropped := withoutQueryKey(u.RawQuery, "password"); dropped {
		u.RawQuery, had = q, true
	}
	return u.String(), had, nil
}

// withoutQueryKey drops every pair of a raw query whose key reads as key the
// way url.ParseQuery reads it (a pair with a ';' it skips, so does this); the
// other pairs stay as written.
func withoutQueryKey(raw, key string) (string, bool) {
	if raw == "" {
		return raw, false
	}
	parts := strings.Split(raw, "&")
	kept := make([]string, 0, len(parts))
	dropped := false
	for _, p := range parts {
		if !strings.Contains(p, ";") {
			k, _, _ := strings.Cut(p, "=")
			if uk, err := url.QueryUnescape(k); err == nil && uk == key {
				dropped = true
				continue
			}
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, "&"), dropped
}

// pgQuote escapes a value for a quoted key=value setting the way pgx's
// parseKeywordValueSettings unescapes it.
var pgQuote = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

const pgSpaces = " \t\n\r\v\f"

func pgKeywordValueWithPassword(dsn, password string) (string, bool, error) {
	pairs, err := pgKeywordValuePairs(dsn)
	if err != nil {
		return "", false, err
	}
	var rest strings.Builder
	had := false
	at := 0
	for _, p := range pairs {
		if p.key != "password" {
			continue
		}
		had = true
		rest.WriteString(dsn[at:p.start])
		at = p.end
	}
	rest.WriteString(dsn[at:])
	out := "password='" + pgQuote.Replace(password) + "'"
	if r := strings.TrimLeft(rest.String(), pgSpaces); r != "" {
		out += " " + r
	}
	return out, had, nil
}

// pgPair is one setting of a key=value DSN: its key, and the bytes it takes,
// [start, end), from the space before its key to the end of its value.
type pgPair struct {
	key        string
	start, end int
}

// pgKeywordValuePairs walks a key=value DSN as pgx v5's
// parseKeywordValueSettings does (pgconn/config.go), keeping where each pair
// stands so a pair can be cut out and the rest left as written.
func pgKeywordValuePairs(s string) ([]pgPair, error) {
	unreadable := errors.New("the database DSN is neither a postgres:// URL nor key=value pairs pgx can read")
	var pairs []pgPair
	pos := 0
	for pos < len(s) {
		start := pos
		eq := strings.IndexByte(s[pos:], '=')
		if eq < 0 {
			return nil, unreadable
		}
		key := strings.Trim(s[pos:pos+eq], pgSpaces)
		pos += eq + 1
		for pos < len(s) && strings.IndexByte(pgSpaces, s[pos]) >= 0 {
			pos++
		}
		switch {
		case pos == len(s):
			// An empty value at the end.
		case s[pos] != '\'':
			end := pos
			for ; end < len(s); end++ {
				if strings.IndexByte(pgSpaces, s[end]) >= 0 {
					break
				}
				if s[end] == '\\' {
					end++
					if end == len(s) {
						return nil, unreadable
					}
				}
			}
			pos = end
			if pos < len(s) {
				pos++ // the space that ended the value
			}
		default:
			end := pos + 1
			for ; end < len(s); end++ {
				if s[end] == '\'' {
					break
				}
				if s[end] == '\\' {
					end++
				}
			}
			if end >= len(s) {
				return nil, unreadable
			}
			pos = end + 1
		}
		if key == "" {
			return nil, unreadable
		}
		pairs = append(pairs, pgPair{key: key, start: start, end: pos})
	}
	return pairs, nil
}

// mysqlWithPassword puts password between the user and the '@' the way
// go-sql-driver's ParseDSN finds them: the last '/' starts the database name,
// the last '@' before it ends the userinfo, and the first ':' in that splits
// the user from the password. A password goes in raw: ParseDSN unescapes nothing
// there, and the separators it looks for all lie after it.
func mysqlWithPassword(dsn, password string) (string, bool, error) {
	noUser := errors.New("the database DSN names no user for the password: <user>@tcp(<host>:3306)/<database>")
	slash := strings.LastIndexByte(dsn, '/')
	if slash < 0 {
		return "", false, errors.New("the database DSN has no '/' before its database name")
	}
	at := strings.LastIndexByte(dsn[:slash], '@')
	if at < 0 {
		return "", false, noUser
	}
	user, _, had := strings.Cut(dsn[:at], ":")
	if user == "" {
		return "", false, noUser
	}
	return user + ":" + password + dsn[at:], had, nil
}
