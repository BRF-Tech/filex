/**
 * The filex Deployment's update strategy, the startup probes and the bundled
 * ClamAV, as helm renders them (GitHub #178/#179, #176/#177, #181).
 *
 * Recreate is the default and RollingUpdate is taken only where two filex pods
 * can run side by side (filex.updateStrategy in _helpers.tpl): a database
 * other than SQLite, a /data both pods mount with the search index off or one
 * of each pod's own, and a local storage's files on a volume both mount. Every
 * other combination must stop the render with the reason - an upgrade that
 * never finishes (the search index's file lock) or two processes on one
 * SQLite file is what the refusal is for.
 *
 * Rendering needs helm. Without helm on PATH these tests are skipped with a
 * warning (CI's web jobs have none); the release's YAML gate
 * (scripts/release/gates/yaml-helm.sh) requires helm and renders the same
 * cases.
 */
import { spawnSync } from 'node:child_process';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

const chart = resolve(__dirname, '../../../deploy/helm/filex');

const helm = spawnSync('helm', ['version', '--short'], { encoding: 'utf8' });
const HELM = !helm.error && helm.status === 0;
if (!HELM) {
  console.warn(
    `helmUpdateStrategy: no helm on PATH (${helm.error?.message ?? helm.stderr?.trim()}), so the render tests are skipped; ` +
      "the release's YAML gate renders the update strategy, the startup probes and the bundled ClamAV with helm",
  );
}

type Values = Record<string, unknown>;

function template(values: Values) {
  return spawnSync('helm', ['template', 'check', chart, '-f', '-'], {
    input: JSON.stringify(values),
    encoding: 'utf8',
  });
}

function docs(values: Values, source: string) {
  const result = template(values);
  expect(result.status, result.stderr).toBe(0);
  return result.stdout.split(/^---$/m).filter(doc => doc.includes(`# Source: filex/templates/${source}`));
}

function refused(values: Values) {
  const result = template(values);
  expect(result.status, 'the render was expected to fail').not.toBe(0);
  return result.stderr;
}

function filexDeployment(values: Values = {}) {
  const doc = docs(values, 'deployment.yaml').find(d => d.includes('kind: Deployment'));
  expect(doc).toBeDefined();
  return doc!;
}

/**
 * The lines of the block that `header` (a whole line, indent included) opens
 * in doc, without their indent: the lines below it indented deeper than it.
 */
function block(doc: string, header: string) {
  const lines = doc.split('\n');
  const start = lines.indexOf(header);
  expect(start, `${header.trim()} in the rendered object`).toBeGreaterThan(-1);
  const inner = ' '.repeat(header.length - header.trimStart().length + 2);
  const out: string[] = [];
  for (const line of lines.slice(start + 1)) {
    if (!line.startsWith(inner)) break;
    out.push(line.trim());
  }
  return out;
}

/** The lines of the Deployment's `strategy:` block, without their indent. */
function strategy(values: Values = {}) {
  return block(filexDeployment(values), '  strategy:');
}

function env(values: Values = {}) {
  const secret = docs(values, 'secret.yaml').find(d => d.includes('kind: Secret'));
  expect(secret).toBeDefined();
  const out: Record<string, string> = {};
  for (const line of secret!.split('\n')) {
    const m = line.match(/^ {2}(FILEX_[A-Z0-9_]+): (.*)$/);
    if (m) out[m[1]] = JSON.parse(m[2]);
  }
  return out;
}

// Two pods can run side by side: PostgreSQL, a /data of each pod's own and an
// S3 storage. Each refusal below takes one of these away.
const rollingOK: Values = {
  updateStrategy: { type: 'RollingUpdate' },
  postgresql: { enabled: true },
  persistence: { enabled: false },
  storage: { type: 's3' },
};

describe.skipIf(!HELM)('the filex Deployment update strategy', () => {
  it('is Recreate by default, with no rollingUpdate block', () => {
    expect(strategy()).toEqual(['type: Recreate']);
  });

  it('is Recreate when a values file has no updateStrategy at all', () => {
    expect(strategy({ updateStrategy: null })).toEqual(['type: Recreate']);
  });

  it('renders RollingUpdate with maxUnavailable 0 and maxSurge 1 where two pods can run', () => {
    const lines = strategy(rollingOK);
    expect(lines).toContain('type: RollingUpdate');
    expect(lines).toContain('rollingUpdate:');
    expect(lines).toContain('maxUnavailable: 0');
    expect(lines).toContain('maxSurge: 1');
  });

  it('passes the rollingUpdate numbers through as given', () => {
    const lines = strategy({ ...rollingOK, updateStrategy: { type: 'RollingUpdate', rollingUpdate: { maxUnavailable: 0, maxSurge: '25%' } } });
    expect(lines).toContain('maxSurge: 25%');
    expect(lines).toContain('maxUnavailable: 0');
  });

  it('accepts an external MySQL or PostgreSQL named by database.driver', () => {
    for (const driver of ['mysql', 'postgres']) {
      const lines = strategy({ ...rollingOK, postgresql: { enabled: false }, database: { driver, dsn: 'x' } });
      expect(lines).toContain('type: RollingUpdate');
    }
  });

  it('refuses RollingUpdate with SQLite', () => {
    expect(refused({ ...rollingOK, postgresql: { enabled: false } })).toContain('needs PostgreSQL or MySQL, and the database here is sqlite');
  });

  it('refuses RollingUpdate when extraEnv turns the database back to SQLite', () => {
    expect(refused({ ...rollingOK, extraEnv: { FILEX_DB_DRIVER: 'sqlite' } })).toContain('the database here is sqlite');
  });

  it('refuses RollingUpdate on a ReadWriteOnce /data', () => {
    const err = refused({ ...rollingOK, persistence: { enabled: true, accessMode: 'ReadWriteOnce' } });
    expect(err).toContain('persistence.accessMode=ReadWriteMany');
    expect(err).toContain('not a ReadWriteOnce volume');
  });

  it('refuses RollingUpdate on a shared /data while the search index is on, and takes it with search off', () => {
    const shared = { ...rollingOK, persistence: { enabled: true, accessMode: 'ReadWriteMany' } };
    expect(refused(shared)).toContain('needs the search index off');
    expect(refused({ ...shared, extraEnv: { FILEX_SEARCH_ENABLED: 'true' } })).toContain('needs the search index off');
    expect(strategy({ ...shared, extraEnv: { FILEX_SEARCH_ENABLED: 'false' } })).toContain('type: RollingUpdate');
    expect(strategy({ ...shared, extraEnv: { FILEX_SEARCH_ENABLED: false } })).toContain('type: RollingUpdate');
  });

  it('refuses RollingUpdate with the local storage files on a /data of each pod own', () => {
    const err = refused({ ...rollingOK, storage: { type: 'local', local: { volume: { type: 'data' } } } });
    expect(err).toContain('storage.local.volume.type=data');
  });

  it('refuses RollingUpdate with the local storage on a pvc only one node can mount', () => {
    const err = refused({ ...rollingOK, storage: { type: 'local', local: { volume: { type: 'pvc' } } } });
    expect(err).toContain('storage.local.volume.type=pvc needs persistence.accessMode=ReadWriteMany');
  });

  it('takes RollingUpdate with the local storage on nfs', () => {
    const lines = strategy({
      ...rollingOK,
      storage: { type: 'local', local: { volume: { type: 'nfs', nfsServer: 'nas.example.test', nfsPath: '/export/files' } } },
    });
    expect(lines).toContain('type: RollingUpdate');
  });

  it('refuses an update strategy type it does not know', () => {
    expect(refused({ updateStrategy: { type: 'Rolling' } })).toContain('updateStrategy.type must be Recreate or RollingUpdate, not "Rolling"');
  });
});

describe.skipIf(!HELM)('the startup probes', () => {
  it('give filex a startup probe on /healthz before the liveness probe counts', () => {
    const doc = filexDeployment();
    const probe = doc.slice(doc.indexOf('startupProbe:'));
    expect(doc).toContain('startupProbe:');
    expect(probe).toContain('httpGet: { path: /healthz, port: http }');
    expect(probe).toContain('failureThreshold: 30');
  });

  it('give the bundled PostgreSQL fifteen minutes by default, and take the two values', () => {
    const postgres = (values: Values) => {
      const doc = docs({ postgresql: { enabled: true, ...values } }, 'postgres.yaml').find(d => d.includes('kind: Deployment'));
      expect(doc).toBeDefined();
      const start = doc!.indexOf('startupProbe:');
      return doc!.slice(start, doc!.indexOf('livenessProbe:', start));
    };
    const byDefault = postgres({});
    expect(byDefault).toContain('timeoutSeconds: 5');
    expect(byDefault).toContain('failureThreshold: 90');
    const tuned = postgres({ startupProbeTimeoutSeconds: 15, startupFailureThreshold: 180 });
    expect(tuned).toContain('timeoutSeconds: 15');
    expect(tuned).toContain('failureThreshold: 180');
  });
});

describe.skipIf(!HELM)('the bundled ClamAV', () => {
  it('renders nothing and seeds no clamd address when off', () => {
    expect(docs({}, 'clamav.yaml').filter(d => d.includes('kind:'))).toEqual([]);
    const e = env();
    expect(e.FILEX_CLAMAV_ADDR).toBeUndefined();
    expect(e.FILEX_CLAMAV_MODE).toBeUndefined();
  });

  it('runs clamd behind a Service and seeds daemon mode at that Service', () => {
    const rendered = docs({ clamav: { enabled: true } }, 'clamav.yaml');
    const service = rendered.find(d => d.includes('kind: Service'));
    const deployment = rendered.find(d => d.includes('kind: Deployment'));
    expect(service).toContain('name: check-filex-clamav');
    expect(service).toContain('port: 3310');
    expect(service).toContain('app.kubernetes.io/component: clamav');
    expect(deployment).toContain('image: clamav/clamav:');
    expect(deployment).toContain('containerPort: 3310');
    expect(deployment).toContain('app.kubernetes.io/component: clamav');
    const e = env({ clamav: { enabled: true } });
    expect(e.FILEX_CLAMAV_MODE).toBe('daemon');
    expect(e.FILEX_CLAMAV_ADDR).toBe('check-filex-clamav:3310');
    // null: the switch keeps filex's own default (on) and is not seeded.
    expect(e.FILEX_CLAMAV).toBeUndefined();
  });

  it('leaves an address and a mode the antivirus block names alone', () => {
    const e = env({ clamav: { enabled: true }, antivirus: { mode: 'binary', address: 'clamd.security:3310' } });
    expect(e.FILEX_CLAMAV_MODE).toBe('binary');
    expect(e.FILEX_CLAMAV_ADDR).toBe('clamd.security:3310');
  });

  it('keeps the antivirus block as it was without the bundled ClamAV', () => {
    const e = env({ antivirus: { enabled: false, address: 'clamav:3310' } });
    expect(e.FILEX_CLAMAV).toBe('false');
    expect(e.FILEX_CLAMAV_ADDR).toBe('clamav:3310');
    expect(e.FILEX_CLAMAV_MODE).toBeUndefined();
  });

  it('does not select the filex pod with its Service, nor clamd with filex', () => {
    const service = docs({ clamav: { enabled: true } }, 'clamav.yaml').find(d => d.includes('kind: Service'));
    expect(service).toBeDefined();
    // What a Service selects is its selector, not its own labels: those carry
    // the chart's common labels (app.kubernetes.io/name: filex) like every
    // object the chart makes.
    const selector = block(service!, '  selector:');
    expect(selector).toEqual(['app.kubernetes.io/instance: check', 'app.kubernetes.io/component: clamav']);
    const clamd = docs({ clamav: { enabled: true } }, 'clamav.yaml').find(d => d.includes('kind: Deployment'));
    expect(clamd).toBeDefined();
    expect(block(clamd!, '      labels:')).toEqual(['app.kubernetes.io/instance: check', 'app.kubernetes.io/component: clamav']);
    const filex = filexDeployment({ clamav: { enabled: true } });
    const own = ['app.kubernetes.io/name: filex', 'app.kubernetes.io/instance: check'];
    expect(block(filex, '    matchLabels:')).toEqual(own);
    expect(block(filex, '      labels:')).toEqual(own);
  });
});
