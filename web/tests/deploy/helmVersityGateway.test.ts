/**
 * The bundled S3 gateway as helm renders it: no resources when off, the secret
 * only in its Secret, and a pod that restarts exactly when its environment
 * changes (checksum/versitygw-env is the hash of the rendered ConfigMap and
 * Secret, as deployment.yaml's checksum/env is of secret.yaml).
 *
 * Rendering needs helm. Without helm on PATH these tests are skipped with a
 * warning (CI's web jobs have none); the release's YAML gate
 * (scripts/release/gates/yaml-helm.sh) requires helm and renders the gateway.
 */
import { spawnSync } from 'node:child_process';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

const chart = resolve(__dirname, '../../../deploy/helm/filex');
const defaults = { enabled: true, bucket: 'test-files', accessKey: 'test-user', secretKey: 'fixture-only', storage: '10Gi', image: 'versity/versitygw:v1.0.0' };

const helm = spawnSync('helm', ['version', '--short'], { encoding: 'utf8' });
const HELM = !helm.error && helm.status === 0;
if (!HELM) {
  console.warn(
    `helmVersityGateway: no helm on PATH (${helm.error?.message ?? helm.stderr?.trim()}), so the render tests are skipped; ` +
      "the release's YAML gate renders the bundled gateway with helm",
  );
}

function render(values: Partial<typeof defaults> = {}) {
  const result = spawnSync('helm', ['template', 'check', chart, '-f', '-'], {
    input: JSON.stringify({ versitygw: { ...defaults, ...values } }),
    encoding: 'utf8',
  });
  expect(result.status, result.stderr).toBe(0);
  return result.stdout.split(/^---$/m).filter(doc => doc.includes('/templates/versitygw.yaml'));
}

function deployment(values: Partial<typeof defaults> = {}) {
  const doc = render(values).find(d => d.includes('kind: Deployment'));
  expect(doc).toBeDefined();
  return doc!;
}

describe.skipIf(!HELM)('bundled VersityGW', () => {
  it('does not create gateway resources when disabled', () => {
    expect(render({ enabled: false })).toEqual([]);
  });
  it('keeps the secret out of the configuration and workload', () => {
    const docs = render();
    const config = docs.find(d => d.includes('kind: ConfigMap'))!;
    const secret = docs.find(d => d.includes('kind: Secret'))!;
    const workload = deployment();
    expect(config).toContain('S3_BUCKET: "test-files"');
    expect(config).toContain('ROOT_ACCESS_KEY: "test-user"');
    expect(secret).toContain('ROOT_SECRET_KEY: "fixture-only"');
    expect(config + workload).not.toContain(defaults.secretKey);
    for (const doc of [config, secret]) {
      const name = doc.match(/^ {2}name: (.+)$/m)?.[1];
      expect(name).toBeTruthy();
      expect(workload).toContain(`name: ${name}`);
    }
  });
  it('changes the pod template only when the environment changes', () => {
    const checksum = (values = {}) => deployment(values).match(/checksum\/versitygw-env: "([a-f0-9]{64})"/)?.[1];
    const original = checksum();
    expect(original).toBeTruthy();
    expect(checksum()).toBe(original);
    for (const key of ['bucket', 'accessKey', 'secretKey']) {
      const changed = checksum({ [key]: 'changed' });
      expect(changed).toBeTruthy();
      expect(changed).not.toBe(original);
    }
    // What the gateway does not read from that environment rolls nothing.
    expect(checksum({ storage: '20Gi' })).toBe(original);
    expect(checksum({ image: 'versity/versitygw:v1.0.1' })).toBe(original);
  });
  it('renders the ConfigMap and the Secret once each', () => {
    const docs = render();
    expect(docs.filter(d => d.includes('kind: ConfigMap'))).toHaveLength(1);
    expect(docs.filter(d => d.includes('kind: Secret'))).toHaveLength(1);
  });
});
