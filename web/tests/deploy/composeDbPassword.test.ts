/**
 * No compose file pastes a password into a database DSN: filex gets it in
 * FILEX_DB_PASSWORD and writes it into the DSN itself (task #425).
 *
 * ⚠ Why: the full stack wrote
 * `postgres://filex:${POSTGRES_PASSWORD}@postgres:5432/filex`. Compose pastes
 * a variable in as it is, so a password with '/', '?', '#', '%' or a space
 * (`openssl rand -base64` gives '/' and '+') left pgx unable to read the DSN
 * while the postgres container started with the same password from its own
 * variable: the database came up, filex did not. Compose cannot escape a
 * value; filex can (backend/internal/config/db_password.go, where the Go tests
 * read every DSN back with the driver's own parser).
 *
 * Read as text, like documentServerOptional: no YAML parser in the web tests.
 */
import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const ROOT = path.resolve(__dirname, '../../..');
const read = (rel: string) => fs.readFileSync(path.join(ROOT, rel), 'utf8');

/** The compose files a person runs as they ship (the private demo deploy is not one). */
const COMPOSE = [
  'docker-compose.yml',
  'deploy/compose/docker-compose.full.yml',
  'deploy/compose/docker-compose.minimal.yml',
  'deploy/compose/docker-compose.multi-tenant.yml',
  'deploy/casaos/docker-compose.yml',
  'deploy/umbrel/filex/docker-compose.yml',
];

/** Store listings, and the .env examples a person copies (their commented lines included). */
const OTHERS = [
  'deploy/runtipi/filex/docker-compose.json',
  'deploy/portainer/template.json',
  'deploy/unraid/filex.xml',
  '.env.example',
  'deploy/compose/.env.example',
];

/**
 * A variable inside the userinfo of a DSN: `scheme://user:${VAR}@`, or the
 * MySQL `user:${VAR}@tcp(`. Either breaks on the first password with a
 * character the DSN gives a meaning to.
 */
const PASTED = [/:\/\/[^\s@/'"]*\$\{?[A-Za-z_][\w]*[^\s@/'"]*@/, /[\w-]+:\$\{?[A-Za-z_][\w]*[^\s@'"]*@tcp\(/];

/** A postgres DSN with a password in it, a literal one included. */
const WITH_PASSWORD = /postgres(?:ql)?:\/\/[^\s@/'"]*:[^\s@/'"]*@/;

/** The lines that are not comments, each with its line number. */
function codeLines(src: string): Array<{ n: number; text: string }> {
  return src
    .split('\n')
    .map((text, i) => ({ n: i + 1, text }))
    .filter((l) => l.text.trim() !== '' && !l.text.trim().startsWith('#'));
}

/** A service's own lines: its header (two spaces in) and what is indented under it. */
function service(lines: Array<{ n: number; text: string }>, name: string): string[] {
  const start = lines.findIndex((l) => l.text === `  ${name}:`);
  if (start < 0) return [];
  const body: string[] = [];
  for (let i = start + 1; i < lines.length && /^ {3,}/.test(lines[i]!.text); i++) body.push(lines[i]!.text);
  return body;
}

/** The value of `KEY: value` among a service's lines, quotes taken off. */
function setting(body: string[], key: string): string | undefined {
  const line = body.find((l) => new RegExp(`^\\s+${key}:`).test(l));
  return line?.replace(new RegExp(`^\\s+${key}:\\s*`), '').trim().replace(/^["']|["']$/g, '');
}

/** The variable a `${VAR}`, `${VAR:-x}` or `${VAR:?msg}` reads. */
const variable = (v: string | undefined) => v?.match(/^\$\{([A-Za-z_]\w*)(?:[:?-][^}]*)?\}$/)?.[1];

describe('no deploy file pastes a password into a database DSN', () => {
  it.each(COMPOSE)('%s', (file) => {
    for (const l of codeLines(read(file))) {
      for (const re of PASTED) {
        expect(re.test(l.text), `${file}:${l.n} pastes a variable into a DSN's password: ${l.text.trim()}`).toBe(false);
      }
    }
  });

  it.each(OTHERS)('%s, commented lines included', (file) => {
    read(file)
      .split('\n')
      .forEach((text, i) => {
        for (const re of PASTED) {
          expect(re.test(text), `${file}:${i + 1} pastes a variable into a DSN's password: ${text.trim()}`).toBe(false);
        }
        expect(WITH_PASSWORD.test(text), `${file}:${i + 1} shows a postgres DSN with a password in it; give it in FILEX_DB_PASSWORD`).toBe(false);
      });
  });
});

describe('the full stack hands filex the postgres password apart from the DSN', () => {
  const lines = codeLines(read('deploy/compose/docker-compose.full.yml'));
  const filex = service(lines, 'filex');
  const postgres = service(lines, 'postgres');

  it('filex reaches the bundled postgres with a DSN that holds no password', () => {
    const dsn = setting(filex, 'FILEX_DB_DSN');
    expect(setting(filex, 'FILEX_DB_DRIVER')).toBe('postgres');
    expect(dsn, 'the filex service names no FILEX_DB_DSN').toBeTruthy();
    expect(WITH_PASSWORD.test(dsn!), `FILEX_DB_DSN carries a password: ${dsn}`).toBe(false);
    const m = dsn!.match(/^postgres:\/\/([^@:/]+)@postgres:5432\/([^?]+)(\?|$)/);
    expect(m, `FILEX_DB_DSN does not name a user, the postgres service and a database: ${dsn}`).toBeTruthy();
    expect(m![1]).toBe(setting(postgres, 'POSTGRES_USER'));
    expect(m![2]).toBe(setting(postgres, 'POSTGRES_DB'));
  });

  it('FILEX_DB_PASSWORD is the variable the postgres service takes its password from', () => {
    const fromFilex = variable(setting(filex, 'FILEX_DB_PASSWORD'));
    const fromPostgres = variable(setting(postgres, 'POSTGRES_PASSWORD'));
    expect(fromFilex, 'the filex service names no FILEX_DB_PASSWORD from a variable').toBeTruthy();
    expect(fromFilex).toBe(fromPostgres);
  });
});

describe('the root compose file passes FILEX_DB_PASSWORD through', () => {
  // The DSN comes from .env there (SQLite by default), so the password does
  // too: without the line a FILEX_DB_PASSWORD in .env never reaches filex.
  const lines = codeLines(read('docker-compose.yml'));
  const services = lines.filter((l) => /^\s+FILEX_DB_DSN:/.test(l.text));

  it('every service that sets FILEX_DB_DSN sets FILEX_DB_PASSWORD from .env beside it', () => {
    expect(services.length).toBeGreaterThan(0);
    for (const dsn of services) {
      const at = lines.indexOf(dsn);
      const near = lines.slice(Math.max(0, at - 3), at + 4).map((l) => l.text);
      const pw = near.find((t) => /^\s+FILEX_DB_PASSWORD:/.test(t));
      expect(pw, `docker-compose.yml:${dsn.n} sets FILEX_DB_DSN with no FILEX_DB_PASSWORD beside it`).toBeTruthy();
      // An empty default: unset, the DSN is used as written.
      expect(variable(pw!.replace(/^\s+FILEX_DB_PASSWORD:\s*/, '').trim())).toBe('FILEX_DB_PASSWORD');
    }
  });
});
