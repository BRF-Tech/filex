/**
 * The Helm chart passes every sign-in variable filex reads, and passes a
 * switch's `false` as `false`.
 *
 * ⚠ Why (GitHub #160, task #427): backend/internal/config/config.go reads 41
 * FILEX_OIDC_*, FILEX_LDAP_* and FILEX_HEADER_* variables, and
 * templates/secret.yaml passed 22 of them. A value written in values.yaml for
 * the other 19 (FILEX_LDAP_GROUP_ATTR, AUTO_CREATE, SYNC_INTERVAL...) never
 * reached the pod and nothing said so: an Active Directory install synced its
 * groups but could not be told how to read people's groups. The fix offered
 * with the report had the two template mistakes this test also holds: an
 * unconditional `{{ .autoCreate | quote }}` renders `KEY:` (null) for a value
 * not given, which a Secret's stringData refuses, and `{{ if .autoCreate }}`
 * drops `false`, the very value a switch is written for.
 *
 * ROWS below is the one table: chart key, config.yaml key, variable. A
 * variable config.go starts reading turns the first test red until it has a
 * row (and a chart key and a template line), or a reason in EXEMPT. The same
 * table is in docs/INSTALLATION.md, "Sign-in settings in the chart"; the last
 * static test holds the two equal.
 *
 * Rendering needs helm. Without helm on PATH the render tests are skipped
 * with a warning (CI's web jobs and the chain's web gate have none, lesson
 * #2159); the release's YAML gate (scripts/release/gates/yaml-helm.sh)
 * requires helm and renders the same three cases. The rest reads the files
 * as text and runs everywhere.
 */
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const ROOT = path.resolve(__dirname, '../../..');
const CHART = path.join(ROOT, 'deploy/helm/filex');
const read = (rel: string) => fs.readFileSync(path.join(ROOT, rel), 'utf8');

type Block = 'oidc' | 'ldap' | 'headerProxy';
/** A switch is tri-state (null = not passed); text is passed when not empty. */
type Kind = 'text' | 'switch';
interface Row {
  block: Block;
  key: string;
  yaml: string;
  env: string;
  kind: Kind;
}

const row = (block: Block, key: string, yaml: string, env: string, kind: Kind = 'text'): Row => ({ block, key, yaml, env, kind });

const ROWS: Row[] = [
  row('oidc', 'issuer', 'issuer', 'FILEX_OIDC_ISSUER'),
  row('oidc', 'clientId', 'client_id', 'FILEX_OIDC_CLIENT_ID'),
  row('oidc', 'clientSecret', 'client_secret', 'FILEX_OIDC_CLIENT_SECRET'),
  row('oidc', 'redirectURL', 'redirect_url', 'FILEX_OIDC_REDIRECT_URL'),
  row('oidc', 'roleClaim', 'role_claim', 'FILEX_OIDC_ROLE_CLAIM'),
  row('oidc', 'adminGroup', 'admin_group', 'FILEX_OIDC_ADMIN_GROUP'),
  row('oidc', 'extraScopes', 'extra_scopes', 'FILEX_OIDC_EXTRA_SCOPES'),
  row('oidc', 'autoRedirect', 'auto_redirect', 'FILEX_OIDC_AUTO_REDIRECT', 'switch'),
  row('oidc', 'logout', 'logout', 'FILEX_OIDC_LOGOUT'),
  row('oidc', 'autoCreate', 'auto_create', 'FILEX_OIDC_AUTO_CREATE', 'switch'),
  row('oidc', 'allowedGroups', 'allowed_groups', 'FILEX_OIDC_ALLOWED_GROUPS'),
  row('oidc', 'trustEmail', 'trust_email', 'FILEX_OIDC_TRUST_EMAIL', 'switch'),

  row('ldap', 'url', 'url', 'FILEX_LDAP_URL'),
  row('ldap', 'bindDN', 'bind_dn', 'FILEX_LDAP_BIND_DN'),
  row('ldap', 'bindPassword', 'bind_password', 'FILEX_LDAP_BIND_PASSWORD'),
  row('ldap', 'baseDN', 'base_dn', 'FILEX_LDAP_BASE_DN'),
  row('ldap', 'userFilter', 'user_filter', 'FILEX_LDAP_USER_FILTER'),
  row('ldap', 'emailAttr', 'email_attr', 'FILEX_LDAP_EMAIL_ATTR'),
  // startTLS and protocolLogin were written with an `if` before 0.66: an
  // unquoted `protocolLogin: false` was dropped and directory passwords stayed
  // open on WebDAV, SFTP and FTPS. Switches now, like the rest.
  row('ldap', 'startTLS', 'start_tls', 'FILEX_LDAP_START_TLS', 'switch'),
  row('ldap', 'caFile', 'ca_file', 'FILEX_LDAP_CA_FILE'),
  row('ldap', 'protocolLogin', 'protocol_login', 'FILEX_LDAP_PROTOCOL_LOGIN', 'switch'),
  row('ldap', 'provider', 'provider', 'FILEX_LDAP_PROVIDER'),
  row('ldap', 'autoCreate', 'auto_create', 'FILEX_LDAP_AUTO_CREATE', 'switch'),
  row('ldap', 'allowedGroups', 'allowed_groups', 'FILEX_LDAP_ALLOWED_GROUPS'),
  row('ldap', 'showRefusalReason', 'show_refusal_reason', 'FILEX_LDAP_SHOW_REFUSAL_REASON', 'switch'),
  row('ldap', 'groupAttr', 'group_attr', 'FILEX_LDAP_GROUP_ATTR'),
  row('ldap', 'groupFilter', 'group_filter', 'FILEX_LDAP_GROUP_FILTER'),
  row('ldap', 'groupBaseDN', 'group_base_dn', 'FILEX_LDAP_GROUP_BASE_DN'),
  row('ldap', 'syncInterval', 'sync_interval', 'FILEX_LDAP_SYNC_INTERVAL'),
  row('ldap', 'syncFilter', 'sync_filter', 'FILEX_LDAP_SYNC_FILTER'),
  row('ldap', 'syncDisableMissing', 'sync_disable_missing', 'FILEX_LDAP_SYNC_DISABLE_MISSING', 'switch'),
  row('ldap', 'syncGroups', 'sync_groups', 'FILEX_LDAP_SYNC_GROUPS', 'switch'),
  row('ldap', 'syncGroupFilter', 'sync_group_filter', 'FILEX_LDAP_SYNC_GROUP_FILTER'),
  row('ldap', 'emailDomains', 'email_domains', 'FILEX_LDAP_EMAIL_DOMAINS'),

  row('headerProxy', 'trustedIPs', 'trusted_ips', 'FILEX_HEADER_TRUSTED_IPS'),
  row('headerProxy', 'emailHeader', 'email_header', 'FILEX_HEADER_EMAIL'),
  row('headerProxy', 'idHeader', 'id_header', 'FILEX_HEADER_ID'),
  row('headerProxy', 'groupHeader', 'group_header', 'FILEX_HEADER_GROUP'),
  row('headerProxy', 'adminGroup', 'admin_group', 'FILEX_HEADER_ADMIN_GROUP'),
  row('headerProxy', 'provider', 'provider', 'FILEX_HEADER_PROVIDER'),
  row('headerProxy', 'autoCreate', 'auto_create', 'FILEX_HEADER_AUTO_CREATE', 'switch'),
  row('headerProxy', 'allowedGroups', 'allowed_groups', 'FILEX_HEADER_ALLOWED_GROUPS'),
];

/**
 * Variables filex reads that the chart leaves out on purpose, each with why.
 * Empty today: every one of them is the operator's to set. A tenant's own
 * directory, say, is set up on its Identity providers page, not here.
 */
const EXEMPT: Record<string, string> = {};

/** What config.yaml calls each block, and the Go struct behind it. */
const YAML_BLOCK: Record<Block, { yaml: string; struct: string }> = {
  oidc: { yaml: 'oidc', struct: 'OIDCConfig' },
  ldap: { yaml: 'ldap', struct: 'LDAPConfig' },
  headerProxy: { yaml: 'header_proxy', struct: 'HeaderProxyConfig' },
};

const CONFIG_GO = read('backend/internal/config/config.go');
const SECRET = read('deploy/helm/filex/templates/secret.yaml');
const VALUES = read('deploy/helm/filex/values.yaml');
const DOC = read('docs/INSTALLATION.md');

const AUTH_VAR = /^FILEX_(?:LDAP|OIDC|HEADER)_[A-Z0-9_]+$/;

/** The FILEX_(OIDC|LDAP|HEADER)_* names config.go reads: its quoted string literals (the FILEX_AUTH_OIDC_* aliases are not these). */
function configReads(): Set<string> {
  return new Set([...CONFIG_GO.matchAll(/"(FILEX_(?:LDAP|OIDC|HEADER)_[A-Z0-9_]+)"/g)].map((m) => m[1]!));
}

/** The variables templates/secret.yaml writes from the auth blocks. */
function chartWrites(): Set<string> {
  return new Set([...SECRET.matchAll(/^\s+(FILEX_(?:LDAP|OIDC|HEADER)_[A-Z0-9_]+):/gm)].map((m) => m[1]!));
}

/** `key: default` for each key of auth.<block> in values.yaml, read as text (no YAML parser in the web tests). */
function valuesBlock(block: Block): Map<string, string> {
  const lines = VALUES.split('\n');
  const auth = lines.findIndex((l) => l === 'auth:');
  expect(auth, 'values.yaml has an auth: block').toBeGreaterThanOrEqual(0);
  const start = lines.findIndex((l, i) => i > auth && l === `  ${block}:`);
  expect(start, `values.yaml has auth.${block}`).toBeGreaterThan(auth);
  const out = new Map<string, string>();
  for (const l of lines.slice(start + 1)) {
    if (/^\S/.test(l) || /^ {2}\S/.test(l)) break; // the next top-level key or the next auth block
    const m = /^ {4}([A-Za-z][\w]*):\s*(\S*)/.exec(l);
    if (m) out.set(m[1]!, m[2]!);
  }
  return out;
}

/** The yaml tags of one Go struct in config.go. */
function structTags(name: string): Set<string> {
  const start = CONFIG_GO.indexOf(`type ${name} struct {`);
  expect(start, `config.go declares ${name}`).toBeGreaterThanOrEqual(0);
  const body = CONFIG_GO.slice(start, CONFIG_GO.indexOf('\n}', start));
  return new Set([...body.matchAll(/yaml:"([a-z_]+)"/g)].map((m) => m[1]!));
}

const sorted = (s: Iterable<string>) => [...s].sort();
const minus = (a: Iterable<string>, b: Set<string>) => sorted([...a].filter((x) => !b.has(x)));

describe('the Helm chart and the sign-in variables filex reads', () => {
  it('names a row (or a reason) for every FILEX_OIDC_*, FILEX_LDAP_* and FILEX_HEADER_* variable config.go reads, and no other', () => {
    const reads = configReads();
    expect(reads.size, 'the regex still finds the variables (a scan of nothing passes everything)').toBeGreaterThanOrEqual(30);
    for (const v of ['FILEX_OIDC_ISSUER', 'FILEX_LDAP_URL', 'FILEX_HEADER_TRUSTED_IPS']) expect(reads.has(v), v).toBe(true);

    const rows = new Set(ROWS.map((r) => r.env));
    expect(rows.size, 'one row per variable').toBe(ROWS.length);
    expect(minus(reads, new Set([...rows, ...Object.keys(EXEMPT)])), 'read by config.go, but no row in ROWS and no chart key').toEqual([]);
    expect(minus(rows, reads), 'a row config.go does not read (a typo, or a variable that is gone)').toEqual([]);
    for (const [name, why] of Object.entries(EXEMPT)) {
      expect(reads.has(name), `EXEMPT ${name}: config.go no longer reads it`).toBe(true);
      expect(rows.has(name), `EXEMPT ${name} has a row too`).toBe(false);
      expect(why.trim().length, `EXEMPT ${name} says why`).toBeGreaterThan(10);
    }
  });

  it('writes each of them from templates/secret.yaml (read as text, so it runs without helm)', () => {
    const writes = chartWrites();
    expect(minus(ROWS.map((r) => r.env), writes), 'no line in templates/secret.yaml').toEqual([]);
    expect(minus(writes, new Set(ROWS.map((r) => r.env))), 'written by the chart but in no row').toEqual([]);
    for (const name of Object.keys(EXEMPT)) expect(writes.has(name), `EXEMPT ${name} is written after all`).toBe(false);
  });

  it('declares every chart key in values.yaml under its block: a switch null, text ""', () => {
    for (const block of ['oidc', 'ldap', 'headerProxy'] as Block[]) {
      const declared = valuesBlock(block);
      const rows = ROWS.filter((r) => r.block === block);
      expect(sorted(declared.keys()), `auth.${block}: every key reaches the pod and has a row`).toEqual(sorted(rows.map((r) => r.key)));
      for (const r of rows) {
        expect(declared.get(r.key), `auth.${block}.${r.key}`).toBe(r.kind === 'switch' ? 'null' : '""');
      }
    }
  });

  it('passes a switch through filex.triState, so false is written and null is not, and writes each variable from its own key', () => {
    const lines = SECRET.split('\n');
    for (const r of ROWS) {
      const at = lines.findIndex((l) => new RegExp(`^\\s+${r.env}:`).test(l));
      expect(at, r.env).toBeGreaterThan(0);
      if (r.kind === 'switch') {
        expect(lines[at - 1]!.trim(), `${r.env}: the line before it`).toBe(`{{- with include "filex.triState" .${r.key} }}`);
        expect(lines[at]!.trim(), r.env).toBe(`${r.env}: {{ . | quote }}`);
      } else {
        expect(lines[at], `${r.env} is written from .${r.key}`).toMatch(new RegExp(`\\.${r.key}\\b`));
      }
    }
    for (const r of ROWS.filter((x) => x.kind === 'switch')) {
      for (const m of SECRET.matchAll(new RegExp(`.{0,40}\\.${r.key}\\b`, 'g'))) {
        expect(m[0], `.${r.key} is read only through filex.triState (an if drops false; a bare quote writes null)`).toContain('include "filex.triState"');
      }
    }
    expect(read('deploy/helm/filex/templates/_helpers.tpl')).toContain('{{- define "filex.triState" -}}');
  });

  it('writes groupAttr false as "off": Helm reads an unquoted `groupAttr: off` as the bool false (YAML 1.1)', () => {
    // Dropped, filex would read memberOf: the opposite of what was written.
    expect(SECRET).toMatch(/\(kindIs "bool" \.groupAttr\) \(not \.groupAttr\) \}\}\n\s+FILEX_LDAP_GROUP_ATTR: "off"\n/);
  });

  it('maps each chart key to a config.yaml key filex knows', () => {
    for (const block of ['oidc', 'ldap', 'headerProxy'] as Block[]) {
      const tags = structTags(YAML_BLOCK[block].struct);
      for (const r of ROWS.filter((x) => x.block === block)) {
        expect(tags.has(r.yaml), `auth.${YAML_BLOCK[block].yaml}.${r.yaml} is a field of ${YAML_BLOCK[block].struct}`).toBe(true);
      }
    }
  });

  it('is the table docs/INSTALLATION.md shows, row for row', () => {
    const start = DOC.indexOf('### Sign-in settings in the chart');
    expect(start, 'docs/INSTALLATION.md has the section').toBeGreaterThanOrEqual(0);
    const next = DOC.slice(start + 1).search(/\n#{2,3} /);
    const section = next < 0 ? DOC.slice(start) : DOC.slice(start, start + 1 + next);
    const tableRows = section.split('\n').filter((l) => l.startsWith('| `auth.'));
    for (const r of ROWS) {
      const cells = [`\`auth.${r.block}.${r.key}\``, `\`auth.${YAML_BLOCK[r.block].yaml}.${r.yaml}\``, `\`${r.env}\``];
      expect(
        tableRows.some((l) => cells.every((c) => l.includes(c))),
        `a row with ${cells.join(' | ')}`,
      ).toBe(true);
    }
    expect(tableRows.length, 'no row the chart does not have').toBe(ROWS.length);
  });
});

// ── rendered by helm ────────────────────────────────────────────────────────

const helm = spawnSync('helm', ['version', '--short'], { encoding: 'utf8' });
const HELM = !helm.error && helm.status === 0;
if (!HELM) {
  console.warn(
    `helmAuthEnvParity: no helm on PATH (${helm.error?.message ?? helm.stderr?.trim()}), so the render tests are skipped; ` +
      "the release's YAML gate renders the same cases with helm",
  );
}

type Values = Record<Block, Record<string, unknown>>;

/** templates/secret.yaml rendered with these auth values (stdin, so no file is left behind), as variable → value. */
function render(auth: Values): { env: Map<string, string>; raw: string[] } {
  const r = spawnSync('helm', ['template', 't', CHART, '-f', '-', '--show-only', 'templates/secret.yaml'], {
    input: JSON.stringify({ auth: { drivers: 'local,oidc,ldap,proxy_header', ...auth } }),
    encoding: 'utf8',
  });
  expect(r.status, `helm template failed: ${r.error?.message ?? r.stderr}`).toBe(0);
  const lines = r.stdout.split('\n');
  const from = lines.findIndex((l) => l === 'stringData:');
  expect(from, 'the Secret has stringData').toBeGreaterThan(0);
  const raw = lines.slice(from + 1).filter((l) => /^ {2}\S/.test(l));
  const env = new Map<string, string>();
  for (const l of raw) {
    const m = /^ {2}([A-Za-z0-9_]+): "(.*)"$/.exec(l);
    if (m) env.set(m[1]!, JSON.parse(`"${m[2]}"`) as string);
  }
  return { env, raw };
}

const authOnly = (env: Map<string, string>) => new Map([...env].filter(([k]) => AUTH_VAR.test(k)));
const placeholder = (r: Row) => `${r.block}-${r.key}-placeholder`;

/** Every key given: text a value of its own, each switch `value`. */
function everyValue(value: unknown): Values {
  const out: Values = { oidc: {}, ldap: {}, headerProxy: {} };
  for (const r of ROWS) out[r.block][r.key] = r.kind === 'switch' ? value : placeholder(r);
  return out;
}

/** What turns each block on, and nothing else. */
const MINIMAL: Values = {
  oidc: { issuer: 'https://id.example.test/realms/main' },
  ldap: { url: 'ldaps://ldap.example.test', baseDN: 'dc=example,dc=test' },
  headerProxy: { trustedIPs: '10.0.0.0/8' },
};

/** Written whenever their block is on (the OIDC client and the address it answers at, the LDAP url and base). */
const ALWAYS = ['FILEX_OIDC_ISSUER', 'FILEX_OIDC_CLIENT_ID', 'FILEX_OIDC_CLIENT_SECRET', 'FILEX_OIDC_REDIRECT_URL', 'FILEX_LDAP_URL', 'FILEX_LDAP_BASE_DN', 'FILEX_HEADER_TRUSTED_IPS'];

describe.skipIf(!HELM)('the sign-in variables, rendered by helm', () => {
  it('with every value given, writes exactly the variables filex reads, each from its own key', () => {
    const { env } = render(everyValue(true));
    const want = minus(configReads(), new Set(Object.keys(EXEMPT)));
    expect(sorted(authOnly(env).keys())).toEqual(want);
    for (const r of ROWS) expect(env.get(r.env), r.env).toBe(r.kind === 'switch' ? 'true' : placeholder(r));
  });

  it('writes a switch given false as "false"', () => {
    const { env } = render(everyValue(false));
    for (const r of ROWS.filter((x) => x.kind === 'switch')) expect(env.get(r.env), r.env).toBe('false');
    // As a string too, the way --set-string and a quoted YAML value give it.
    const asString = render(everyValue('false')).env;
    for (const r of ROWS.filter((x) => x.kind === 'switch')) expect(asString.get(r.env), r.env).toBe('false');
  });

  it('writes nothing for a value not given or given empty, and never a null', () => {
    const empty: Values = { oidc: { ...MINIMAL.oidc }, ldap: { ...MINIMAL.ldap }, headerProxy: { ...MINIMAL.headerProxy } };
    for (const r of ROWS) if (!(r.key in empty[r.block])) empty[r.block][r.key] = '';
    const nulls: Values = { oidc: { ...MINIMAL.oidc }, ldap: { ...MINIMAL.ldap }, headerProxy: { ...MINIMAL.headerProxy } };
    for (const r of ROWS) if (r.kind === 'switch') nulls[r.block][r.key] = null;
    for (const [name, values] of [['the defaults', MINIMAL], ['every value ""', empty], ['every switch null', nulls]] as const) {
      const { env, raw } = render(values);
      expect(sorted(authOnly(env).keys()), name).toEqual(sorted(ALWAYS));
      for (const l of raw) expect(l, `${name}: every stringData value is a quoted string (a bare "KEY:" is a null the Secret refuses)`).toMatch(/^ {2}[A-Za-z0-9_]+: ".*"$/);
    }
  });

  it('writes groupAttr "off" as off, an unquoted off (false) too, and nothing when blank', () => {
    for (const given of ['off', false]) {
      const { env } = render({ ...MINIMAL, ldap: { ...MINIMAL.ldap, groupAttr: given } });
      expect(env.get('FILEX_LDAP_GROUP_ATTR'), JSON.stringify(given)).toBe('off');
    }
    expect(render(MINIMAL).env.has('FILEX_LDAP_GROUP_ATTR'), 'blank: filex itself reads memberOf').toBe(false);
  });
});
