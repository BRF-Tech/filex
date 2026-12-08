package config

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gopkg.in/yaml.v3"
)

// FILEX_DB_PASSWORD / db.password (task #425): the database password apart
// from the DSN, which filex writes into the DSN the way the driver reads it
// back.
//
// ⚠ Why: the full Compose stack wrote
// `postgres://filex:${POSTGRES_PASSWORD}@postgres:5432/filex`. Compose pastes
// a value as it is, so a '/', '?', '#', '%' or a space in the password
// (`openssl rand -base64` gives '/' and '+') left pgx unable to read the DSN
// while PostgreSQL took the same password from its own variable. Every DSN
// here is read back by the driver's own parser: pgconn.ParseConfig for
// PostgreSQL, go-sql-driver's ParseDSN for MySQL.
//
// The tests go through Load and the environment only, so they build against
// a filex without the field as well, and are red there.
//
// The passwords are made at run time around the characters under test: no
// literal that reads like a secret goes into the repository, whose public
// export is scanned for them.

// fake is a password of random hex with chars in its middle.
func fake(t *testing.T, chars string) string {
	t.Helper()
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	h := hex.EncodeToString(b)
	return h[:6] + chars + h[6:]
}

// awkward is what each password holds besides hex: every character that
// ends, opens or escapes something in one of the DSN forms.
var awkward = []struct{ why, chars string }{
	{"a slash (the one the full Compose stack broke on)", "/"},
	{"a question mark", "?"},
	{"a hash", "#"},
	{"a percent sign", "%"},
	{"a percent sign that reads as an escape", "%41"},
	{"an at sign", "@"},
	{"a colon", ":"},
	{"a space", " "},
	{"a single quote", "'"},
	{"a double quote", `"`},
	{"a backslash", `\`},
	{"a backslash before a single quote", `\'`},
	{"a plus", "+"},
	{"an ampersand and an equals sign", "&a="},
	{"parentheses", "()"},
	{"letters outside ASCII", "şğü"},
	{"all of them at once", `/?#%@: '"\+&=()ş`},
}

// passwords returns a password for every case, by what it holds.
func passwords(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, a := range awkward {
		out[a.why] = fake(t, a.chars)
	}
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	out["what openssl rand -base64 gives"] = base64.StdEncoding.EncodeToString(raw) + "/+="
	out["a space at both ends"] = " " + fake(t, "") + " "
	return out
}

// sorted is the keys of m in order, so a failure reads the same every run.
func sorted(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// pgEnv clears what pgx reads besides the DSN, so a password it reports came
// from the DSN filex wrote.
func pgEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"PGPASSWORD", "PGPASSFILE", "PGUSER", "PGHOST", "PGPORT", "PGDATABASE", "PGSERVICE", "PGSERVICEFILE", "PGSSLMODE"} {
		t.Setenv(k, "")
	}
}

func dbEnv(t *testing.T, driver, dsn, password string) {
	t.Helper()
	t.Setenv("FILEX_DB_DRIVER", driver)
	t.Setenv("FILEX_DB_DSN", dsn)
	t.Setenv("FILEX_DB_PASSWORD", password)
}

// captureLog sends slog's default logger to a buffer until the test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// readPassword is the password the driver reads from dsn.
func readPassword(t *testing.T, driver, dsn string) string {
	t.Helper()
	if driver == "mysql" {
		c, err := gomysql.ParseDSN(dsn)
		if err != nil {
			t.Fatalf("go-sql-driver cannot read the DSN filex wrote: %v", err)
		}
		return c.Passwd
	}
	c, err := pgconn.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("pgx cannot read the DSN filex wrote: %v", err)
	}
	return c.Password
}

// same says whether a password read back is the one given, without printing either.
func same(got, want string) string {
	if got == want {
		return "the one given"
	}
	if got == "" {
		return "empty"
	}
	return "another one"
}

func TestDBPassword_APostgresURLTakesAnyPassword(t *testing.T) {
	pgEnv(t)
	pws := passwords(t)
	for _, why := range sorted(pws) {
		pw := pws[why]
		dbEnv(t, "postgres", "postgres://filex@db:5432/filex?sslmode=disable", pw)
		cfg, err := Load("")
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		pc, err := pgconn.ParseConfig(cfg.DB.DSN)
		if err != nil {
			t.Errorf("%s: pgx cannot read the DSN filex wrote: %v", why, err)
			continue
		}
		if pc.Password != pw || pc.User != "filex" || pc.Host != "db" || pc.Port != 5432 || pc.Database != "filex" {
			t.Errorf("%s: pgx reads user %q, host %q, port %d, database %q and a password that is %s",
				why, pc.User, pc.Host, pc.Port, pc.Database, same(pc.Password, pw))
		}
	}
}

func TestDBPassword_APostgresKeywordValueDSNTakesAnyPassword(t *testing.T) {
	pgEnv(t)
	pws := passwords(t)
	for _, why := range sorted(pws) {
		pw := pws[why]
		dbEnv(t, "postgres", "host=db port=5432 user=filex dbname=filex sslmode=disable", pw)
		cfg, err := Load("")
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		pc, err := pgconn.ParseConfig(cfg.DB.DSN)
		if err != nil {
			t.Errorf("%s: pgx cannot read the DSN filex wrote: %v", why, err)
			continue
		}
		if pc.Password != pw || pc.User != "filex" || pc.Host != "db" || pc.Port != 5432 || pc.Database != "filex" {
			t.Errorf("%s: pgx reads user %q, host %q, port %d, database %q and a password that is %s",
				why, pc.User, pc.Host, pc.Port, pc.Database, same(pc.Password, pw))
		}
	}
}

func TestDBPassword_AMySQLDSNTakesAnyPassword(t *testing.T) {
	pws := passwords(t)
	for _, why := range sorted(pws) {
		pw := pws[why]
		dbEnv(t, "mysql", "filex@tcp(db:3306)/filex?parseTime=true&charset=utf8mb4", pw)
		cfg, err := Load("")
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		mc, err := gomysql.ParseDSN(cfg.DB.DSN)
		if err != nil {
			t.Errorf("%s: go-sql-driver cannot read the DSN filex wrote: %v", why, err)
			continue
		}
		if mc.Passwd != pw || mc.User != "filex" || mc.Net != "tcp" || mc.Addr != "db:3306" || mc.DBName != "filex" || !mc.ParseTime || mc.Params["charset"] != "utf8mb4" {
			t.Errorf("%s: go-sql-driver reads user %q, %s(%s), database %q, parseTime %v, charset %q and a password that is %s",
				why, mc.User, mc.Net, mc.Addr, mc.DBName, mc.ParseTime, mc.Params["charset"], same(mc.Passwd, pw))
		}
	}
}

// A DSN that names a password too is what an install wrote before the field:
// the field wins, the DSN's is gone from it, and the log says so without
// either value.
func TestDBPassword_TheFieldWinsOverAPasswordInTheDSN(t *testing.T) {
	pgEnv(t)
	logs := captureLog(t)
	old := fake(t, "")
	pw := fake(t, `/ '\`)
	for _, c := range []struct{ name, driver, dsn string }{
		{"the URL's userinfo", "postgres", "postgres://filex:" + old + "@db:5432/filex?sslmode=disable"},
		{"the URL's query (pgx reads it after the userinfo)", "postgres", "postgres://filex@db:5432/filex?password=" + old + "&sslmode=disable"},
		{"the URL's userinfo and query", "postgres", "postgres://filex:" + old + "@db:5432/filex?sslmode=disable&password=" + old},
		{"a key=value pair", "postgres", "host=db user=filex password=" + old + " dbname=filex sslmode=disable"},
		{"two key=value pairs, one quoted", "postgres", "password='" + old + " x' host=db user=filex dbname=filex password=" + old + " sslmode=disable"},
		{"the MySQL userinfo", "mysql", "filex:" + old + "@tcp(db:3306)/filex"},
	} {
		logs.Reset()
		dbEnv(t, c.driver, c.dsn, pw)
		cfg, err := Load("")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := readPassword(t, c.driver, cfg.DB.DSN); got != pw {
			t.Errorf("%s: the driver reads a password that is %s, not FILEX_DB_PASSWORD", c.name, same(got, pw))
		}
		if strings.Contains(cfg.DB.DSN, old) {
			t.Errorf("%s: the DSN still carries its own password", c.name)
		}
		log := logs.String()
		if !strings.Contains(log, "names a password of its own") || !strings.Contains(log, "FILEX_DB_PASSWORD") {
			t.Errorf("%s: the start does not say which password it uses: %q", c.name, log)
		}
		if strings.Contains(log, old) || strings.Contains(log, pw) {
			t.Errorf("%s: the log carries a password", c.name)
		}
	}
}

func TestDBPassword_FromTheConfigFileAndTheEnvironment(t *testing.T) {
	pgEnv(t)
	logs := captureLog(t)
	fromFile, fromEnv := fake(t, "/#"), fake(t, "?%")
	body, err := yaml.Marshal(map[string]any{"db": map[string]any{
		"driver":   "postgres",
		"dsn":      "postgres://filex@db:5432/filex?sslmode=disable",
		"password": fromFile,
	}})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, body, 0o600); err != nil {
		t.Fatal(err)
	}
	dbEnv(t, "", "", "")
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := readPassword(t, "postgres", cfg.DB.DSN); got != fromFile {
		t.Errorf("db.password: the driver reads a password that is %s", same(got, fromFile))
	}
	// The environment wins over the file, as everywhere.
	t.Setenv("FILEX_DB_PASSWORD", fromEnv)
	if cfg, err = Load(p); err != nil {
		t.Fatal(err)
	}
	if got := readPassword(t, "postgres", cfg.DB.DSN); got != fromEnv {
		t.Errorf("FILEX_DB_PASSWORD over db.password: the driver reads a password that is %s", same(got, fromEnv))
	}
	// A DSN from the environment takes the file's password just the same.
	t.Setenv("FILEX_DB_PASSWORD", "")
	t.Setenv("FILEX_DB_DSN", "host=db user=filex dbname=filex sslmode=disable")
	if cfg, err = Load(p); err != nil {
		t.Fatal(err)
	}
	if got := readPassword(t, "postgres", cfg.DB.DSN); got != fromFile {
		t.Errorf("FILEX_DB_DSN with db.password: the driver reads a password that is %s", same(got, fromFile))
	}
	if strings.Contains(logs.String(), "of its own") {
		t.Errorf("a DSN without a password of its own was reported as having one: %q", logs.String())
	}
}

// Writing the password in must not move anything else of the DSN.
func TestDBPassword_TheRestOfTheDSNStaysAsWritten(t *testing.T) {
	pgEnv(t)
	pw := fake(t, "/ ?")

	const urlRest = "@db1:5432,db2:5433/filex?sslmode=disable&application_name=filex%20web&options=-c%20search_path%3Dfx"
	dbEnv(t, "postgres", "postgres://filex"+urlRest, pw)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cfg.DB.DSN, "postgres://filex:") || !strings.HasSuffix(cfg.DB.DSN, urlRest) {
		t.Errorf("the URL around the password changed: it no longer starts with the user and ends %q", urlRest)
	}
	pc, err := pgconn.ParseConfig(cfg.DB.DSN)
	if err != nil {
		t.Fatalf("pgx cannot read the DSN filex wrote: %v", err)
	}
	if pc.Password != pw || pc.Host != "db1" || pc.Port != 5432 || len(pc.Fallbacks) != 1 ||
		pc.Fallbacks[0].Host != "db2" || pc.Fallbacks[0].Port != 5433 ||
		pc.RuntimeParams["application_name"] != "filex web" || pc.RuntimeParams["options"] != "-c search_path=fx" {
		t.Errorf("pgx reads host %q:%d, %d fallbacks, application_name %q, options %q and a password that is %s",
			pc.Host, pc.Port, len(pc.Fallbacks), pc.RuntimeParams["application_name"], pc.RuntimeParams["options"], same(pc.Password, pw))
	}

	dbEnv(t, "postgres", "host=db port=5432 user=filex dbname=filex application_name='filex web' sslmode=disable", pw)
	if cfg, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if pc, err = pgconn.ParseConfig(cfg.DB.DSN); err != nil {
		t.Fatalf("pgx cannot read the DSN filex wrote: %v", err)
	}
	if pc.Password != pw || pc.Host != "db" || pc.Database != "filex" || pc.RuntimeParams["application_name"] != "filex web" {
		t.Errorf("pgx reads host %q, database %q, application_name %q and a password that is %s",
			pc.Host, pc.Database, pc.RuntimeParams["application_name"], same(pc.Password, pw))
	}

	const myRest = "@tcp(db:3306)/filex?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27"
	dbEnv(t, "mysql", "filex"+myRest, pw)
	if cfg, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if cfg.DB.DSN != "filex:"+pw+myRest {
		t.Errorf("the MySQL DSN is not the one written with the password put in")
	}
}

// Unset, the field changes nothing: a DSN with its own password still works.
func TestDBPassword_UnsetLeavesTheDSNAsWritten(t *testing.T) {
	old := fake(t, "")
	for _, c := range []struct{ driver, dsn string }{
		{"postgres", "postgres://filex:" + old + "@db:5432/filex?sslmode=disable"},
		{"postgres", "host=db user=filex password=" + old + " dbname=filex"},
		{"mysql", "filex:" + old + "@tcp(db:3306)/filex"},
	} {
		dbEnv(t, c.driver, c.dsn, "")
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DB.DSN != c.dsn {
			t.Errorf("%s: the DSN changed with no FILEX_DB_PASSWORD", c.driver)
		}
	}
}

func TestDBPassword_SQLiteHasNoneAndTheStartSaysSo(t *testing.T) {
	logs := captureLog(t)
	dbEnv(t, "sqlite", "", fake(t, ""))
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB.DSN != filepath.Join(cfg.DataDir, "instance.sqlite") {
		t.Errorf("the SQLite DSN changed: %q", cfg.DB.DSN)
	}
	if !strings.Contains(logs.String(), "SQLite has no password") {
		t.Errorf("the start does not say the password is not used: %q", logs.String())
	}
}

// A URL or a MySQL DSN carries a password only beside a user. The start
// stops and says so, rather than connect as nobody.
func TestDBPassword_ADSNWithoutAUserIsRefused(t *testing.T) {
	pw := fake(t, "/")
	for _, c := range []struct{ driver, dsn string }{
		{"postgres", "postgres://db:5432/filex?sslmode=disable"},
		{"postgres", "postgresql://:@db:5432/filex"},
		{"mysql", "tcp(db:3306)/filex"},
		{"mysql", "@tcp(db:3306)/filex"},
	} {
		dbEnv(t, c.driver, c.dsn, pw)
		_, err := Load("")
		if err == nil {
			t.Errorf("%s: filex starts with a password and no user", c.dsn)
			continue
		}
		if !strings.Contains(err.Error(), "names no user") || !strings.Contains(err.Error(), "FILEX_DB_PASSWORD") {
			t.Errorf("%s: the error does not say what is missing: %v", c.dsn, err)
		}
		if strings.Contains(err.Error(), pw) {
			t.Errorf("%s: the error carries the password", c.dsn)
		}
	}
}

// A DSN that does not read stops the start, and the error repeats no piece
// of it: what makes a URL unreadable is often a password written in raw
// (net/url says `invalid port ":<its start>" after host`).
func TestDBPassword_AnUnreadableDSNIsNotRepeated(t *testing.T) {
	raw := "pw" + fake(t, "")
	pw := fake(t, "")
	for _, dsn := range []string{
		"postgres://filex:" + raw + "/x@db:5432/filex",
		"host=db user=filex password='" + raw,
		"host=db " + raw,
	} {
		dbEnv(t, "postgres", dsn, pw)
		_, err := Load("")
		if err == nil {
			t.Errorf("a DSN pgx cannot read was taken")
			continue
		}
		if strings.Contains(err.Error(), raw) || strings.Contains(err.Error(), pw) {
			t.Errorf("the error repeats the DSN: %v", err)
		}
	}
}
