// How much of the machine `pnpm release` takes (lesson #2074).
//
// ⚠ What went wrong: on 2026-12-02 0.63.0's pretag ran in the release
// workspace on the build host with nothing to hold it back. `go vet` and the
// builds took all 20 cores for four minutes, the load went past 80, and the
// other sessions' ssh and memory watchers on that host dropped. The release
// train's settings now say how much it may take: FILEX_RELEASE_CPUS (the Go and
// libuv variables every command the release starts inherits) and
// FILEX_RELEASE_NICE (its niceness). Unset, nothing changes.
import fs from 'node:fs';
import path from 'node:path';

import { describe, expect, it } from 'vitest';

import { cpuLimits, cpuLimitsWords } from '../../../scripts/release/cpu-limits.mjs';

const REPO = path.resolve(__dirname, '..', '..', '..');

describe('release CPU limits (lesson #2074)', () => {
  it('changes nothing when the settings say nothing', () => {
    expect(cpuLimits({}, {})).toEqual({ vars: {}, nice: 0 });
    expect(cpuLimitsWords({ vars: {}, nice: 0 }, { GOMAXPROCS: '2' })).toBe('');
  });

  it('gives every command the release starts the cores it may use', () => {
    expect(cpuLimits({ FILEX_RELEASE_CPUS: '4' }, {})).toEqual({
      vars: { GOMAXPROCS: '4', GOFLAGS: '-p=2', UV_THREADPOOL_SIZE: '4' },
      nice: 0,
    });
    expect(cpuLimits({ FILEX_RELEASE_CPUS: '1' }, {}).vars.GOFLAGS).toBe('-p=1');
    expect(cpuLimits({ FILEX_RELEASE_NICE: '10' }, {})).toEqual({ vars: {}, nice: 10 });
  });

  it('keeps what the environment already says, and adds -p to the GOFLAGS it has', () => {
    const env = { GOMAXPROCS: '2', GOFLAGS: '-buildvcs=false' };
    const limits = cpuLimits({ FILEX_RELEASE_CPUS: '4', FILEX_RELEASE_NICE: '10' }, env);
    expect(limits.vars).toEqual({ GOFLAGS: '-buildvcs=false -p=2', UV_THREADPOOL_SIZE: '4' });
    expect(cpuLimits({ FILEX_RELEASE_CPUS: '4' }, { GOFLAGS: '-p=1' }).vars).not.toHaveProperty('GOFLAGS');
    expect(cpuLimitsWords(limits, env)).toBe('GOMAXPROCS=2 (kept), GOFLAGS=-buildvcs=false -p=2, UV_THREADPOOL_SIZE=4, nice 10');
  });

  it('refuses a value that is no whole number in range, rather than ignoring it', () => {
    for (const [k, v] of [
      ['FILEX_RELEASE_CPUS', '0'],
      ['FILEX_RELEASE_CPUS', 'four'],
      ['FILEX_RELEASE_NICE', '20'],
      ['FILEX_RELEASE_NICE', '-5'],
    ]) {
      expect(() => cpuLimits({ [k]: v }, {}), `${k}=${v}`).toThrow(new RegExp(`${k}=${v}: a whole number from`));
    }
  });

  it('is applied by release.mjs before any stage runs, and documented where the settings are', () => {
    const release = fs.readFileSync(path.join(REPO, 'scripts', 'release.mjs'), 'utf8');
    const run = release.indexOf('// ── run ──');
    expect(run).toBeGreaterThan(0);
    const applied = release.indexOf('Object.assign(process.env, limits.vars);');
    expect(applied).toBeGreaterThan(run);
    expect(applied).toBeLessThan(release.indexOf('console.log(`  repo    '));
    const example = fs.readFileSync(path.join(REPO, 'scripts', 'train', 'train.env.example'), 'utf8');
    expect(example).toContain('# FILEX_RELEASE_CPUS=4');
    expect(example).toContain('# FILEX_RELEASE_NICE=10');
  });
});
