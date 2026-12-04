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
import { describe, expect, it } from 'vitest';

import { DIR, REPO } from '../helpers/releaseWorkflow';

const read = (rel: string) => fs.readFileSync(path.join(REPO, rel), 'utf8');

/** backend/go.mod's go line as major.minor ("1.26"). */
function goModMinor(): string {
  const v = /^go (\d+\.\d+)/m.exec(read('backend/go.mod'))?.[1];
  expect(v, 'backend/go.mod has a go line').toBeTruthy();
  return v!;
}

const atLeast = (have: string, want: string) => {
  const [a, b] = have.split('.').map(Number);
  const [c, d] = want.split('.').map(Number);
  return a > c || (a === c && b >= d);
};

describe('the Go every build sets up', () => {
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

  it.skipIf(!DIR)("no workflow sets up a Go older than go.mod's", () => {
    const want = goModMinor();
    for (const f of fs.readdirSync(DIR!).filter((n) => /\.ya?ml$/.test(n))) {
      const text = fs.readFileSync(path.join(DIR!, f), 'utf8');
      for (const m of text.matchAll(/^\s*go-version:\s*["']?(\d+\.\d+)/gm)) {
        expect(atLeast(m[1], want), `${f} sets up Go ${m[1]}, backend/go.mod says go ${want}`).toBe(true);
      }
    }
  });
});
