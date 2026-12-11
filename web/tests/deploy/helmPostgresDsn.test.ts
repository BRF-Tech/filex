/**
 * The bundled PostgreSQL's password reaches filex whole, whatever it holds.
 *
 * ⚠ Why (task #420, found while reviewing PR #153): templates/secret.yaml put
 * `postgresql.password` into FILEX_DB_DSN raw. pgx reads a postgres:// DSN
 * with Go's net/url, and in a URL a '/', '?' or '#' ends the host part, a
 * '%' starts an escape and a space is no userinfo character. With `Ab/c+d=e`
 * the host became `filex:Ab` and its "port" `Ab`. Postgres took the same
 * password from its own Secret, so the database came up and only filex could
 * not reach it; `openssl rand -base64` gives '/' and '+'. A '"' or a
 * backslash broke the Secret's YAML outright.
 *
 * The DSN is read the way filex reads it. pgx v5 (backend/go.mod) hands a
 * string that starts with postgres:// to parseURLSettings (pgconn/config.go):
 * url.Parse, then User.Username(), User.Password(), the host split with
 * net.SplitHostPort, the path without its slash and Query(). goURL below
 * follows Go's net/url for the parts that path reads, and its own tests pin it
 * to Go's answers for the DSNs the old template wrote.
 *
 * Rendering needs helm. Without helm on PATH the render tests are skipped
 * with a warning (CI's web jobs have none); the release's YAML gate
 * (scripts/release/gates/yaml-helm.sh) requires helm and renders such a
 * password too. The rest runs everywhere.
 */
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const CHART = path.resolve(__dirname, '../../../deploy/helm/filex');
const BACKSLASH = String.fromCharCode(92);

/** What pgx's parseURLSettings makes of a DSN (the keys it sets, nothing else). */
type Settings = Record<string, string>;

// ── Go's net/url, as far as pgx's URL path reads it ─────────────────────────

const isHex = (c: number) => (c >= 0x30 && c <= 0x39) || (c >= 0x41 && c <= 0x46) || (c >= 0x61 && c <= 0x66);
const isAlnum = (c: number) => (c >= 0x30 && c <= 0x39) || (c >= 0x41 && c <= 0x5a) || (c >= 0x61 && c <= 0x7a);

/**
 * net/url's unescape: every %XX becomes its byte, '+' a space only in a query
 * component; a '%' without two hex digits is Go's EscapeError.
 */
function goUnescape(s: string, mode: 'userinfo' | 'path' | 'query' | 'fragment'): string {
  const raw = Buffer.from(s, 'utf8');
  const out: number[] = [];
  for (let i = 0; i < raw.length; i++) {
    const c = raw[i]!;
    if (c === 0x25) {
      if (i + 2 >= raw.length || !isHex(raw[i + 1]!) || !isHex(raw[i + 2]!)) {
        throw new Error(`invalid URL escape ${JSON.stringify(raw.subarray(i, i + 3).toString('latin1'))}`);
      }
      out.push(parseInt(raw.subarray(i + 1, i + 3).toString('latin1'), 16));
      i += 2;
    } else if (c === 0x2b && mode === 'query') out.push(0x20);
    else out.push(c);
  }
  return Buffer.from(out).toString('utf8');
}

/** net/url's validUserinfo: the characters a userinfo may hold before unescaping. */
function validUserinfo(s: string): boolean {
  for (const ch of s) {
    const c = ch.codePointAt(0)!;
    if (c < 0x80 && isAlnum(c)) continue;
    if ("-._:~!$&'()*+,;=%@".includes(ch)) continue;
    return false;
  }
  return true;
}

/** net/url's parseHost for a host that is not an IP literal: what follows the last ':' is digits. */
function parseHost(host: string): string {
  if (host.includes('[')) throw new Error(`goURL does not follow IP literals (${host})`);
  const colon = host.lastIndexOf(':');
  if (colon >= 0 && !/^:\d*$/.test(host.slice(colon))) throw new Error(`invalid port ${JSON.stringify(host.slice(colon))} after host`);
  if (host.includes('%')) throw new Error(`goURL does not follow escapes in a host (${host})`);
  return host;
}

/** url.Parse, for an absolute URL with an authority. Throws where Go returns an error, with Go's message. */
function goURL(rawURL: string) {
  // eslint-disable-next-line no-control-regex -- Go's url.Parse refuses exactly these bytes (stringContainsCTLByte)
  if (/[\x00-\x1f\x7f]/.test(rawURL)) throw new Error('net/url: invalid control character in URL');
  const hash = rawURL.indexOf('#');
  const u = hash >= 0 ? rawURL.slice(0, hash) : rawURL;
  const scheme = /^([A-Za-z][A-Za-z0-9+.-]*):/.exec(u);
  if (!scheme) throw new Error(`goURL reads only absolute URLs (${rawURL})`);
  let rest = u.slice(scheme[0].length);
  let rawQuery = '';
  if (rest.endsWith('?') && rest.split('?').length === 2) rest = rest.slice(0, -1);
  else if (rest.includes('?')) [rest, rawQuery] = [rest.slice(0, rest.indexOf('?')), rest.slice(rest.indexOf('?') + 1)];
  if (!rest.startsWith('//')) throw new Error(`goURL reads only URLs with an authority (${rawURL})`);
  let authority = rest.slice(2);
  let pathPart = '';
  const slash = authority.indexOf('/');
  if (slash >= 0) [authority, pathPart] = [authority.slice(0, slash), authority.slice(slash)];
  const at = authority.lastIndexOf('@');
  const host = parseHost(at < 0 ? authority : authority.slice(at + 1));
  let username: string | undefined;
  let password: string | undefined;
  if (at >= 0) {
    const userinfo = authority.slice(0, at);
    if (!validUserinfo(userinfo)) throw new Error('net/url: invalid userinfo');
    const colon = userinfo.indexOf(':');
    username = goUnescape(colon < 0 ? userinfo : userinfo.slice(0, colon), 'userinfo');
    if (colon >= 0) password = goUnescape(userinfo.slice(colon + 1), 'userinfo');
  }
  const decodedPath = goUnescape(pathPart, 'path');
  // Go reads the fragment last (url.Parse: parse, then setFragment).
  if (hash >= 0) goUnescape(rawURL.slice(hash + 1), 'fragment');
  return { scheme: scheme[1]!.toLowerCase(), username, password, host, path: decodedPath, rawQuery };
}

/** URL.Query(): the pairs that parse, the first value of each key. */
function goQuery(rawQuery: string): Settings {
  const out: Settings = {};
  for (const pair of rawQuery.split('&')) {
    if (!pair || pair.includes(';')) continue;
    const eq = pair.indexOf('=');
    try {
      const k = goUnescape(eq < 0 ? pair : pair.slice(0, eq), 'query');
      const v = goUnescape(eq < 0 ? '' : pair.slice(eq + 1), 'query');
      if (!(k in out)) out[k] = v;
    } catch {
      // Go's ParseQuery skips a pair it cannot unescape; Query() drops the error.
    }
  }
  return out;
}

/** pgx v5's parseURLSettings (pgconn/config.go) over goURL. */
function pgxURLSettings(dsn: string): Settings {
  const u = goURL(dsn);
  const s: Settings = {};
  if (u.username !== undefined) s.user = u.username;
  if (u.password !== undefined) s.password = u.password;
  const hosts: string[] = [];
  const ports: string[] = [];
  for (const h of u.host.split(',')) {
    if (!h) continue;
    if (!h.includes(':')) {
      hosts.push(h);
      continue;
    }
    const colon = h.lastIndexOf(':');
    if (h.slice(0, colon).includes(':')) throw new Error(`failed to split host:port in '${h}', err: too many colons`);
    if (h.slice(0, colon)) hosts.push(h.slice(0, colon));
    if (h.slice(colon + 1)) ports.push(h.slice(colon + 1));
  }
  if (hosts.length) s.host = hosts.join(',');
  if (ports.length) s.port = ports.join(',');
  const database = u.path.replace(/^\/+/, '');
  if (database) s.database = database;
  for (const [k, v] of Object.entries(goQuery(u.rawQuery))) s[k === 'dbname' ? 'database' : k] = v;
  return s;
}

/** url.QueryEscape, which Go's template function urlquery is. */
function queryEscape(s: string): string {
  let out = '';
  for (const c of Buffer.from(s, 'utf8')) {
    if (isAlnum(c) || c === 0x2d || c === 0x5f || c === 0x2e || c === 0x7e) out += String.fromCharCode(c);
    else if (c === 0x20) out += '+';
    else out += '%' + c.toString(16).toUpperCase().padStart(2, '0');
  }
  return out;
}

// ── the passwords ───────────────────────────────────────────────────────────

/** Each breaks a DSN that carries it raw, or would break one escaped the wrong way. */
const PASSWORDS: Array<{ why: string; value: string }> = [
  { why: "a '/' (the one the task measured)", value: 'Ab/c+d=e' },
  { why: "a '?'", value: 'who?me' },
  { why: "a '#'", value: 'no#1' },
  { why: "a '%'", value: '50%off' },
  { why: "a '%' that reads as an escape", value: 'x%41y' },
  { why: "an '@'", value: 'me@home' },
  { why: "a ':'", value: 'a:b:c' },
  { why: 'a space', value: 'two words' },
  { why: 'a single quote', value: "it's" },
  { why: 'a backslash', value: `C:${BACKSLASH}dir` },
  { why: 'a double quote', value: 'say "hi"' },
  { why: "a '+'", value: 'a+b' },
  { why: 'letters outside ASCII', value: 'şifreğü' },
  { why: 'the characters of openssl rand -base64', value: 'q3/Zx+9w==' },
  { why: 'all of them at once', value: `a/b?c#d%e@f:g h'i${BACKSLASH}j"k+lş` },
];

const WANT = (password: string): Settings => ({
  user: 'filex',
  password,
  host: 't-filex-postgres',
  port: '5432',
  database: 'filex',
  sslmode: 'disable',
});

// ── tests ───────────────────────────────────────────────────────────────────

describe("goURL reads a DSN the way Go's net/url and pgx do", () => {
  it('the DSN the old template wrote for Ab/c+d=e: the host ends at the slash', () => {
    expect(() => pgxURLSettings('postgres://filex:Ab/c+d=e@t-filex-postgres:5432/filex?sslmode=disable')).toThrow('invalid port ":Ab" after host');
  });

  it("a raw '?' or '#' ends the host part too", () => {
    expect(() => pgxURLSettings('postgres://filex:who?me@t-filex-postgres:5432/filex?sslmode=disable')).toThrow('invalid port ":who" after host');
    expect(() => pgxURLSettings('postgres://filex:no#1@t-filex-postgres:5432/filex?sslmode=disable')).toThrow('invalid port ":no" after host');
  });

  it("a raw space or letter outside ASCII is no userinfo character; a stray '%' is a bad escape", () => {
    expect(() => pgxURLSettings('postgres://filex:two words@t-filex-postgres:5432/filex')).toThrow('net/url: invalid userinfo');
    expect(() => pgxURLSettings('postgres://filex:şifre@t-filex-postgres:5432/filex')).toThrow('net/url: invalid userinfo');
    expect(() => pgxURLSettings('postgres://filex:50%off@t-filex-postgres:5432/filex')).toThrow('invalid URL escape "%of"');
  });

  it("in the userinfo '+' stays a plus and %20 is a space; '@' and ':' raw still parse", () => {
    expect(pgxURLSettings('postgres://filex:a+b@h:5432/db').password).toBe('a+b');
    expect(pgxURLSettings('postgres://filex:a%20b@h:5432/db').password).toBe('a b');
    expect(pgxURLSettings('postgres://filex:me@home@h:5432/db')).toEqual({ user: 'filex', password: 'me@home', host: 'h', port: '5432', database: 'db' });
    expect(pgxURLSettings('postgres://filex:a:b:c@h:5432/db').password).toBe('a:b:c');
  });

  it('reads host, port, database and the query as pgx sets them', () => {
    expect(pgxURLSettings('postgres://filex:pw@t-filex-postgres:5432/filex?sslmode=disable')).toEqual(WANT('pw'));
    expect(pgxURLSettings('postgres://u@a:1,b:2/x?dbname=y')).toEqual({ user: 'u', host: 'a,b', port: '1,2', database: 'y' });
  });
});

describe("the bundled PostgreSQL's DSN in the Helm chart", () => {
  const secret = fs.readFileSync(path.join(CHART, 'templates', 'secret.yaml'), 'utf8');

  it("puts the password through urlquery and turns its '+' into %20 (read as text, so it runs without helm)", () => {
    const line = secret.split('\n').find((l) => /^\s*FILEX_DB_DSN:.*postgres:\/\//.test(l));
    expect(line, 'templates/secret.yaml writes the bundled DSN').toBeTruthy();
    expect(line).toContain('.Values.postgresql.password | urlquery | replace "+" "%20"');
    expect(line, 'the password is never put into the URL raw').not.toMatch(/\{\{-?\s*\.Values\.postgresql\.password\s*-?\}\}/);
  });

  it.each(PASSWORDS)("the chart's encoding gives pgx back a password with $why", ({ value }) => {
    const encoded = queryEscape(value).replaceAll('+', '%20');
    expect(encoded, 'only unreserved characters and escapes are left').toMatch(/^[A-Za-z0-9._~%-]*$/);
    expect(pgxURLSettings(`postgres://filex:${encoded}@t-filex-postgres:5432/filex?sslmode=disable`)).toEqual(WANT(value));
  });
});

const helm = spawnSync('helm', ['version', '--short'], { encoding: 'utf8' });
const HELM = !helm.error && helm.status === 0;
if (!HELM) {
  console.warn(
    `helmPostgresDsn: no helm on PATH (${helm.error?.message ?? helm.stderr?.trim()}), so the rendered-DSN tests are skipped; ` +
      "the release's YAML gate renders the chart with such a password",
  );
}

/** A stringData value the chart writes double-quoted (Sprig's quote, Go's %q), decoded. */
function quoted(render: string, key: string): string {
  const m = render.match(new RegExp(`^ +${key}: (.*)$`, 'm'));
  expect(m, `${key} in the render`).toBeTruthy();
  expect(m![1], `${key} is written double-quoted`).toMatch(/^".*"$/);
  return JSON.parse(m![1]!) as string;
}

/** The chart rendered with the bundled Postgres on and this password, values on stdin (no file to leave behind). */
function render(password: string): { dsn: string; postgresPassword: string } {
  const r = spawnSync(
    'helm',
    ['template', 't', CHART, '-f', '-', '--show-only', 'templates/secret.yaml', '--show-only', 'templates/postgres.yaml'],
    { input: JSON.stringify({ postgresql: { enabled: true, password } }), encoding: 'utf8' },
  );
  expect(r.status, `helm template failed: ${r.error?.message ?? r.stderr}`).toBe(0);
  return { dsn: quoted(r.stdout, 'FILEX_DB_DSN'), postgresPassword: quoted(r.stdout, 'POSTGRES_PASSWORD') };
}

describe.skipIf(!HELM)("the bundled PostgreSQL's DSN, rendered by helm", () => {
  it.each(PASSWORDS)('a password with $why reaches filex whole', ({ value }) => {
    const { dsn, postgresPassword } = render(value);
    expect(postgresPassword, 'the password PostgreSQL is created with').toBe(value);
    expect(pgxURLSettings(dsn), dsn).toEqual(WANT(value));
  });
});
