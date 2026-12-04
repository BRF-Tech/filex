// The Go every build of filex sets up is backend/go.mod's, or newer (#328).
//
// extism go-sdk's upstream main asks for go 1.26.0, so backend/go.mod moved
// from 1.25.0 to 1.26.0 with it (2026-12-04). The official golang images set
// GOTOOLCHAIN=local: a Dockerfile left on golang:1.25 stops at "go.mod
// requires go >= 1.26.0" in the release's image build, hours after the
// change landed. CircleCI's image is held to go.mod in circleciConfig.test.ts;
// this holds the Dockerfiles, and the GitHub workflows' setup-go where the
// public checkout is at hand (FILEX_WORKFLOWS_DIR; the change reaches it as
// packaging/ci/go-1.26.patch).
//
// Not held here: backend/internal/templates/sandbox/build.sh pins its own
// golang image by digest, and that pin is part of the engine's source digest
// (TestEngineIsBuiltFromTheseSources): moving it means rebuilding
// engine.wasm.gz.
import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { describe, expect, it } from 'vitest';
import { goModToolchain } from '../../../scripts/lib/go-build.mjs';

import { DIR, REPO } from '../helpers/releaseWorkflow';

const read = (rel: string) => fs.readFileSync(path.join(REPO, rel), 'utf8');

/** backend/go.mod's go line as major.minor ("1.26"). */
function goModMinor(): string {
  const v = /^go (\d+\.\d+)/m.exec(read('backend/go.mod'))?.[1];
  expect(v, 'backend/go.mod has a go line').toBeTruthy();
  return v!;
}

/** backend/go.mod's toolchain line as a version ("1.26.11"). */
function goModToolchainVersion(): string {
  const v = /^toolchain go(\d+\.\d+\.\d+)\s*$/m.exec(read('backend/go.mod'))?.[1];
  expect(v, 'backend/go.mod has a toolchain line').toBeTruthy();
  return v!;
}

/** a < b: negative, a == b: 0, a > b: positive ("1.26.11" against "1.26.5"). */
const compareVersions = (a: string, b: string) => {
  const x = a.split('.').map(Number);
  const y = b.split('.').map(Number);
  for (let i = 0; i < 3; i++) if ((x[i] ?? 0) !== (y[i] ?? 0)) return (x[i] ?? 0) - (y[i] ?? 0);
  return 0;
};

/**
 * The Go inside each golang image pinned by digest, as the image says itself
 * (GOLANG_VERSION in `docker buildx imagetools inspect <image> --format
 * '{{json .Image}}'`). A digest not written down here is red: a pin the
 * toolchain line cannot be compared with.
 */
const PINNED_GO: Record<string, string> = {
  'sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab': '1.26.11',
};

const atLeast = (have: string, want: string) => {
  const [a, b] = have.split('.').map(Number);
  const [c, d] = want.split('.').map(Number);
  return a > c || (a === c && b >= d);
};

describe('the Go every build sets up', () => {
  // ⚠ 0.64.0's gate: go 1.26.0 builds a wasip1 module that starts with 36 MiB
  // of memory, over the 32 MB a thumbnail app may be given; 1.26.5 and later
  // start with 4. CI's setup-go installs go.mod's go line and the go command
  // then switches to its toolchain line; the release's and the queue's Go
  // gates are pinned to the same (goModToolchain).
  it("the gates' Go is go.mod's toolchain line, and it is past go 1.26.0's wasm memory", () => {
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'gomod-'));
    try {
      fs.writeFileSync(path.join(tmp, 'go.mod'), 'module x\n\ngo 1.26.0\n');
      expect(goModToolchain(tmp)).toBe('go1.26.0');
      fs.writeFileSync(path.join(tmp, 'go.mod'), 'module x\n\ngo 1.26.0\n\ntoolchain go1.26.11\n');
      expect(goModToolchain(tmp)).toBe('go1.26.11');
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
    const tc = goModToolchain(path.join(REPO, 'backend'));
    const [, minor, patch] = /^go1\.(\d+)\.(\d+)$/.exec(String(tc)) ?? [];
    expect(tc, 'backend/go.mod names a toolchain').toMatch(/^go1\.\d+\.\d+$/);
    expect(Number(minor) > 26 || Number(patch) >= 5, `${tc} builds wasip1 modules that start over 32 MB`).toBe(true);
  });

  it("each Dockerfile builds on go.mod's golang image", () => {
    const want = goModMinor();
    const seen: string[] = [];
    for (const f of fs.readdirSync(path.join(REPO, 'docker')).filter((n) => n.startsWith('Dockerfile'))) {
      for (const m of read(`docker/${f}`).matchAll(/^FROM\s+(?:--platform=\S+\s+)?golang:(\d+\.\d+)/gm)) {
        seen.push(f);
        expect(m[1], `docker/${f} builds on golang:${m[1]}, backend/go.mod says go ${want}`).toBe(want);
      }
    }
    // Dockerfile, .local, .slim and .filex-watch build Go.
    expect(seen.length, 'the Dockerfiles that build Go were found').toBeGreaterThanOrEqual(4);
  });

  // ⚠ The toolchain line and the pins move together (0.64.0). Every image
  // filex is built in sets GOTOOLCHAIN=local: a toolchain line newer than its
  // Go is ignored there, so the release would be built with an older Go than
  // the gates tested, and nothing would say so. The tags (golang:<minor>,
  // cimg/go:<minor>) bring the newest patch of the toolchain's minor; the
  // sandbox engine's image is pinned by digest, so its Go is written down
  // above and held to be the toolchain's, or newer. (GitHub's test jobs read
  // go-version-file, install the go line and switch to the toolchain line;
  // the release's builds set up "1.26", the newest patch.)
  it("every image filex is built in holds go.mod's toolchain line, or newer", () => {
    const tc = goModToolchainVersion();
    const minor = tc.split('.').slice(0, 2).join('.');
    for (const f of fs.readdirSync(path.join(REPO, 'docker')).filter((n) => n.startsWith('Dockerfile'))) {
      for (const m of read(`docker/${f}`).matchAll(/^FROM\s+(?:--platform=\S+\s+)?golang:(\d+\.\d+)/gm)) {
        expect(m[1], `docker/${f} builds on golang:${m[1]}, go.mod's toolchain is go${tc}`).toBe(minor);
      }
    }
    const pin = /^IMAGE=golang:(\d+\.\d+)[^@\s]*@(sha256:[0-9a-f]{64})\s*$/m.exec(read('backend/internal/templates/sandbox/build.sh'));
    expect(pin, 'the sandbox engine builds in a golang image pinned by digest').toBeTruthy();
    const have = PINNED_GO[pin![2]];
    expect(have, `the Go inside ${pin![2]} is written down in PINNED_GO`).toBeTruthy();
    expect(have.startsWith(`${pin![1]}.`), `${pin![2]} is golang:${pin![1]} but holds Go ${have}`).toBe(true);
    expect(compareVersions(have, tc) >= 0, `build.sh's image holds Go ${have}, below go.mod's toolchain go${tc}`).toBe(true);
    const circle = [...read('.circleci/config.yml').matchAll(/cimg\/go:(\d+\.\d+)/g)].map((m) => m[1]);
    expect(circle.length, 'CircleCI builds on cimg/go').toBeGreaterThan(0);
    for (const m of circle) expect(m, `CircleCI's cimg/go:${m}, go.mod's toolchain is go${tc}`).toBe(minor);
  });

  it.skipIf(!DIR)("no workflow sets up a Go older than go.mod's", () => {
    const want = goModMinor();
    for (const f of fs.readdirSync(DIR!).filter((n) => /\.ya?ml$/.test(n))) {
      const text = fs.readFileSync(path.join(DIR!, f), 'utf8');
      for (const m of text.matchAll(/^\s*go-version:\s*["']?(\d+\.\d+)/gm)) {
        expect(atLeast(m[1], want), `${f} sets up Go ${m[1]}, backend/go.mod says go ${want}`).toBe(true);
        expect(atLeast(m[1], goModToolchainVersion().split('.').slice(0, 2).join('.')), `${f} sets up Go ${m[1]}, below go.mod's toolchain line`).toBe(true);
      }
    }
  });
});
