/**
 * The Helm chart's Secret names each variable once, extraEnv winning, and
 * writes every bool value of the chart as given: `false` as "false".
 *
 * ⚠ Why (GitHub #160, task #427):
 *  - auth.ldap.protocolLogin and startTLS were written with `{{ if .x }}`.
 *    An unquoted `protocolLogin: false` is a bool, falsy to the template, so
 *    it was dropped and directory passwords stayed open on WebDAV, SFTP and
 *    FTPS for an operator who had turned them off; only the string "false"
 *    worked. Every bool value now goes through filex.triState.
 *  - A variable the chart writes and extraEnv also sets was written twice
 *    (extraEnv comes after). The workaround for a key the chart lacked was
 *    exactly that, and a strict YAML reader refuses the duplicate; the others
 *    keep either value. Only gpu.renderDevice was guarded. filex.envOnce now
 *    leaves out every chart line extraEnv names, so extraEnv wins.
 *
 * The bool values are FOUND in values.yaml (every key whose default is true,
 * false or null, except the `enabled` toggles that switch a part of the chart
 * on), never listed here: a new one is checked the day it is added.
 *
 * Rendering needs helm; without it the render tests skip with a warning (the
 * chain's web gate has none, lesson #2159) and scripts/release/gates/
 * yaml-helm.sh section 7 renders the same, with helm required.
 */
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const ROOT = path.resolve(__dirname, '../../..');
const CHART = path.join(ROOT, 'deploy/helm/filex');
const SECRET = fs.readFileSync(path.join(CHART, 'templates/secret.yaml'), 'utf8');
const VALUES = fs.readFileSync(path.join(CHART, 'values.yaml'), 'utf8');

/** Every leaf of values.yaml as dotted path → default, read by indentation (no YAML parser in the web tests). */
function leaves(): Map<string, string> {
  const out = new Map<string, string>();
  const stack: Array<{ indent: number; key: string }> = [];
  for (const line of VALUES.split('\n')) {
    const m = /^( *)([A-Za-z][\w-]*):(?:\s+(.*?))?\s*$/.exec(line.replace(/\s+#.*$/, ''));
    if (!m) continue;
    const indent = m[1]!.length;
    while (stack.length && stack[stack.length - 1]!.indent >= indent) stack.pop();
    const dotted = [...stack.map((s) => s.key), m[2]!].join('.');
    if (m[3] === undefined || m[3] === '') stack.push({ indent, key: m[2]! });
    else out.set(dotted, m[3]);
  }
  return out;
}

/** The chart's bool values: default true, false or null, but not an `enabled` toggle with a bool default. */
function switches(): string[] {
  return [...leaves()]
    .filter(([p, v]) => ['true', 'false', 'null'].includes(v) && !(p.endsWith('.enabled') && v !== 'null'))
    .map(([p]) => p)
    .sort();
}

function setPath(o: Record<string, unknown>, dotted: string, v: unknown) {
  const keys = dotted.split('.');
  let cur = o;
  for (const k of keys.slice(0, -1)) cur = (cur[k] ??= {}) as Record<string, unknown>;
  cur[keys[keys.length - 1]!] = v;
}

describe('the Secret, read as text', () => {
  it('finds the bool values in values.yaml (a scan of nothing passes everything)', () => {
    const s = switches();
    for (const p of ['auth.ldap.protocolLogin', 'auth.ldap.startTLS', 'auth.ldap.autoCreate', 'antivirus.enabled', 'storage.s3.pathStyle']) {
      expect(s, p).toContain(p);
    }
    expect(s, 'a toggle that switches a part of the chart on is not a value').not.toContain('postgresql.enabled');
  });

  it('writes the chart lines through filex.envOnce, then extraEnv, and has no guard of its own left', () => {
    expect(SECRET).toMatch(/\{\{- include "filex\.envOnce" \(dict "env" \(include "filex\.secretEnv" \.\) "extraEnv" \.Values\.extraEnv\) \}\}\n\s+\{\{- range \$k, \$v := \.Values\.extraEnv \}\}/);
    expect(SECRET).toContain('{{- define "filex.secretEnv" }}');
    expect(SECRET, 'one rule for every variable, not one guard per variable').not.toMatch(/hasKey[^\n]*extraEnv/);
  });

  it('writes no bool value with a bare if', () => {
    for (const p of switches()) {
      const leaf = p.split('.').pop()!;
      expect(SECRET, `${p}: an if drops false`).not.toMatch(new RegExp(`\\{\\{-? if \\.(?:Values\\.${p.replace(/\./g, '\\.')}|${leaf})\\s*\\}\\}`));
    }
  });
});

// ── rendered by helm ────────────────────────────────────────────────────────

const helm = spawnSync('helm', ['version', '--short'], { encoding: 'utf8' });
const HELM = !helm.error && helm.status === 0;
if (!HELM) {
  console.warn(
    `helmEnvOnce: no helm on PATH (${helm.error?.message ?? helm.stderr?.trim()}), so the render tests are skipped; ` +
      "the release's YAML gate renders the same with helm",
  );
}

/** Every block that holds a switch turned on: the three sign-in methods, an S3 storage. */
function base(): Record<string, unknown> {
  return {
    auth: {
      drivers: 'local,oidc,ldap,proxy_header',
      oidc: { issuer: 'https://id.example.test/realms/main' },
      ldap: { url: 'ldaps://ldap.example.test', baseDN: 'dc=example,dc=test' },
      headerProxy: { trustedIPs: '10.0.0.0/8' },
    },
    storage: { type: 's3', s3: { endpoint: 'https://s3.example.test' } },
    gpu: { enabled: true, renderDevice: '/dev/dri/renderD129' },
  };
}

/** templates/secret.yaml rendered with these values: its stringData lines, and NAME → value. */
function render(values: Record<string, unknown>): { lines: string[]; env: Map<string, string> } {
  const r = spawnSync('helm', ['template', 't', CHART, '-f', '-', '--show-only', 'templates/secret.yaml'], {
    input: JSON.stringify(values),
    encoding: 'utf8',
  });
  expect(r.status, `helm template failed: ${r.error?.message ?? r.stderr}`).toBe(0);
  const all = r.stdout.split('\n');
  const lines = all.slice(all.indexOf('stringData:') + 1).filter((l) => /^ {2}\S/.test(l));
  const env = new Map<string, string>();
  for (const l of lines) {
    const m = /^ {2}([A-Za-z0-9_]+): "(.*)"$/.exec(l);
    expect(m, `a quoted value: ${l}`).toBeTruthy();
    env.set(m![1]!, JSON.parse(`"${m![2]}"`) as string);
  }
  return { lines, env };
}

const names = (lines: string[]) => lines.map((l) => l.trim().split(':')[0]!);
const twice = (lines: string[]) => names(lines).filter((n, i, a) => a.indexOf(n) !== i);

describe.skipIf(!HELM)('the Secret, rendered by helm', () => {
  it('writes every bool value given false as "false", as it writes true as "true"', () => {
    const on = base();
    const off = base();
    for (const p of switches()) {
      setPath(on, p, true);
      setPath(off, p, false);
    }
    const t = render(on).env;
    const f = render(off).env;
    const flipped = [...t].filter(([k, v]) => v === 'true' && f.get(k) !== v).map(([k]) => k);
    for (const k of flipped) expect(f.get(k), `${k}: false is written, not dropped`).toBe('false');
    expect(flipped.length, `one variable for each bool value (${switches().join(', ')})`).toBe(switches().length);
    for (const k of ['FILEX_LDAP_PROTOCOL_LOGIN', 'FILEX_LDAP_START_TLS', 'FILEX_CLAMAV', 'FILEX_DEFAULT_STORAGE_S3_PATH_STYLE']) {
      expect(f.get(k), k).toBe('false');
    }
    // The string the way --set-string or a quoted value gives it, too.
    const asString = base();
    setPath(asString, 'auth.ldap.protocolLogin', 'false');
    expect(render(asString).env.get('FILEX_LDAP_PROTOCOL_LOGIN')).toBe('false');
  });

  it('names no variable twice, and extraEnv wins over the chart key for the same variable', () => {
    const values = base();
    setPath(values, 'auth.ldap.groupAttr', 'from-chart');
    setPath(values, 'auth.ldap.protocolLogin', false);
    const chart = render(values);
    expect(twice(chart.lines), 'without extraEnv').toEqual([]);

    // Every variable the chart wrote, set again in extraEnv.
    const extraEnv = Object.fromEntries([...chart.env.keys()].map((k) => [k, `extra-${k}`]));
    const both = render({ ...values, extraEnv: { ...extraEnv, FILEX_LOG_LEVEL: 'debug' } });
    expect(twice(both.lines), 'each variable once').toEqual([]);
    for (const k of chart.env.keys()) expect(both.env.get(k), k).toBe(`extra-${k}`);
    expect(both.env.get('FILEX_LOG_LEVEL')).toBe('debug');
  });
});
