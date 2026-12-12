// The explorer's folder trail is the browser's history (PR #169 by @mgarmash,
// GitHub #168; task #480).
//
// In the hash persistence modes a folder the person opens is a Back/Forward
// entry of its own, and the explorer's own corrections replace the entry they
// stand on. e2e/tests/75-navigation.spec.ts walks it in a browser; this pins
// the rules in FileExplorer.vue, which is too large to mount here (the
// convention of listingTickets.test.ts and folderSelection.test.ts).
//
// ⚠ And one rule the pull request's CI run found broken (e2e 180): the mount's
// canonicalisation (`/home` gets `#.home`) wrote localStorage too, so the
// opening folder became the remembered one and a later hashless `/explore`
// opened Home instead of the last folder the person had opened.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const explorer = readFileSync(path.resolve(__dirname, '../../../packages/core/src/FileExplorer.vue'), 'utf8');

/** One top-level function of the explorer's script, whole (ends at a line
 *  that is exactly `}`). */
function fn(name: string): string {
  const body = explorer.match(new RegExp(`(?:async )?function ${name}\\([\\s\\S]*?\\n\\}\\n`))?.[0] ?? '';
  expect(body, `${name} was not found`).not.toBe('');
  return body;
}

describe('a folder the person opens is a history entry; a correction is not', () => {
  it('a push goes through the browser’s hash navigation, a correction replaces with the router’s state kept', () => {
    const hash = fn('writeHashPath');
    expect(hash).toMatch(/if \(historyWrite === 'push'\) \{[\s\S]*?window\.location\.hash = encoded;\s*return;\s*\}/);
    // ⚠⚠ history.state, never null (vue-router's bookkeeping, 2026-09-13).
    expect(hash).toMatch(/history\.replaceState\(history\.state, '', target\);/);
    // pushState would fork vue-router's bookkeeping: no call anywhere.
    expect(explorer).not.toMatch(/history\.pushState\(/);
    // The root has an address of its own.
    expect(hash).toMatch(/const encoded = encodeHashPath\(path\) \|\| '\/';/);
  });

  it('the watcher writes the address the way its commit asked for, and every commit says how', () => {
    expect(explorer).toMatch(/watch\(currentPath, \(p\) => \{\s*const kept = persistedPathFor\(p\);\s*writePersistedPath\(kept, consumePendingPathWrite\(\)\);/);
    expect(fn('commitCurrentPath')).toMatch(/pendingPathWrite = mode;\s*currentPath\.value = path;/);
    // commitCurrentPath is the one writer of currentPath.
    expect(explorer.match(/\bcurrentPath\.value = /g) ?? []).toHaveLength(1);
  });

  it('the answer to Back/Forward, a tab switch, the first load and a dead link replace', () => {
    expect(fn('onHashChange')).toMatch(/void load\(p, \{ history: 'replace' \}\);/);
    const tab = fn('applyTabLocation');
    expect(tab).toMatch(/void loadTrash\(\{ history: 'replace' \}\)/);
    expect(tab).toMatch(/void load\(tb\.path, \{ history: 'replace' \}\)/);
    expect(explorer).toMatch(/await load\(initialTarget, \{ history: 'replace' \}\);/);
    const dead = fn('leaveNotFound');
    expect(dead).toMatch(/writePersistedPath\('', 'replace'\);\s*void load\('', \{ history: 'replace' \}\);/);
  });
});

describe('the folder localStorage remembers is one the person opened', () => {
  it('writePersistedPath writes localStorage, then the hash through writeHashPath', () => {
    const write = fn('writePersistedPath');
    expect(write).toMatch(/localStorage\.setItem\(PATH_LS_KEY, path\)/);
    expect(write).toMatch(/writeHashPath\(path, historyWrite\);/);
    // No localStorage call (its comments may name it: the hashless URL is
    // where localStorage chooses).
    expect(fn('writeHashPath')).not.toMatch(/localStorage\.\w+\(/);
  });

  it('the mount canonicalises the opening folder into the hash alone', () => {
    const mount = explorer.match(/await load\(initialTarget, \{ history: 'replace' \}\);([\s\S]*?)\} finally \{/)?.[1] ?? '';
    expect(mount, 'the mount’s first load is gone').not.toBe('');
    expect(mount).toMatch(/writeHashPath\(persistedPathFor\(currentPath\.value\), 'replace'\);/);
    expect(mount).not.toMatch(/writePersistedPath\(/);
  });
});
