// A drag out of the window (src/drag-policy.ts, src/dropwatch.ts): how long it
// waits for the whole files, which copies may go out, and where a drop is
// looked for - never the whole disk.
//
// Run:  node --experimental-strip-types --test desktop/test/drag-policy.test.ts

import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import {
  DRAG_ERROR_CODES,
  WAIT_MAX_BYTES,
  dragErrorCode,
  dragWaitMs,
  finerVersion,
  pickSource,
  refusalOf,
  type ServerSays,
  type Version,
} from '../src/drag-policy.ts';
import { bornMs, dropRoots, watchForDrop } from '../src/dropwatch.ts';
import { DRAG_ERROR_WORDS } from '../src/strings.ts';

const file = (size?: number, modified?: number) => ({ path: 'docs://a.pdf', basename: 'a.pdf', type: 'file' as const, size, modified });
const dir = (size?: number) => ({ path: 'docs://d', basename: 'd', type: 'dir' as const, size });

test('a small file is waited for, a large one never, a folder of unknown size only briefly', () => {
  assert.ok(dragWaitMs([file(1000)]) >= 1000);
  assert.ok(dragWaitMs([file(0)]) >= 1000, 'an empty file has a size');
  assert.equal(dragWaitMs([file(WAIT_MAX_BYTES + 1)]), 0);
  assert.equal(dragWaitMs([file(WAIT_MAX_BYTES), file(1)]), 0, 'the selection counts, not each file');
  assert.ok(dragWaitMs([dir(0)]) > 0 && dragWaitMs([dir(0)]) < dragWaitMs([file(1)]));
  assert.equal(dragWaitMs([dir(WAIT_MAX_BYTES * 2)]), 0);
});

test('what lies here goes out on the server\'s word only', () => {
  const now: ServerSays = { kind: 'there', version: { size: 5, modified: 100 } };
  const copy = (version: Version, ageMs = 0) => ({ copy: { version, ageMs } });
  assert.equal(pickSource(now, copy({ size: 5, modified: 100 })), 'copy');
  assert.equal(pickSource(now, copy({ size: 5, modified: 99 })), 'server', 'saved again, as long as before');
  assert.equal(pickSource(now, { mirror: { size: 5, modified: 100 } }), 'mirror');
  assert.equal(pickSource(now, { mirror: { size: 6, modified: 101 } }), 'server', 'the kept one is not what the window shows');
  assert.equal(pickSource({ kind: 'refused', error: 'no_access' }, { ...copy({ size: 5, modified: 100 }), mirror: { size: 5, modified: 100 } }), 'no_access');
  assert.equal(pickSource({ kind: 'away' }, copy({ size: 5, modified: 100 })), 'unreachable', 'nobody can say that they may still have it');
  assert.equal(pickSource({ kind: 'away' }, { mirror: { size: 1, modified: 1 } }), 'mirror', 'what is kept here is there for that');
  const folder: ServerSays = { kind: 'there', version: { size: 5, signature: 'b' } };
  assert.equal(pickSource(folder, copy({ size: 5, signature: 'a' })), 'server');
  assert.equal(pickSource(folder, copy({ size: 5, signature: 'b' }, 1e12)), 'copy', 'however old');
  const old: ServerSays = { kind: 'there', version: { size: 5 } };
  assert.equal(pickSource(old, copy({ size: 5 }, 60_000)), 'copy', 'a server that names no version');
  assert.equal(pickSource(old, copy({ size: 5 }, 24 * 60 * 60_000)), 'server');
  assert.equal(pickSource(old, { mirror: { size: 5 } }), 'server');
});

test('two saves of one length within one second are two versions', () => {
  const was = { size: 2, modified: 100, ...finerVersion('2:100120', '') };
  const now: ServerSays = { kind: 'there', version: { size: 2, modified: 100, ...finerVersion('2:100480', '') } };
  assert.equal(pickSource(now, { copy: { version: was, ageMs: 0 } }), 'server');
  assert.equal(pickSource(now, { mirror: was }), 'server', 'the kept file as well');
  assert.equal(pickSource(now, { copy: { version: now.version, ageMs: 0 } }), 'copy');
  // An object store dates in whole seconds and names the bytes.
  const tagged = (tag: string) => ({ size: 2, modified: 100, ...finerVersion('2:100000', tag) });
  assert.equal(pickSource({ kind: 'there', version: tagged('b') }, { copy: { version: tagged('a'), ageMs: 0 } }), 'server');
  assert.equal(pickSource({ kind: 'there', version: tagged('a') }, { copy: { version: tagged('a'), ageMs: 0 } }), 'copy');
  assert.deepEqual(finerVersion('', ''), { modifiedMs: undefined, content: undefined }, 'a server that says neither');
});

test('every reason has words for a notification, in both languages', () => {
  assert.deepEqual(Object.keys(DRAG_ERROR_WORDS).sort(), [...DRAG_ERROR_CODES].sort());
  for (const [en, tr] of Object.values(DRAG_ERROR_WORDS)) assert.ok(en && tr && en !== tr);
  assert.equal(dragErrorCode(Object.assign(new Error('x'), { code: 'ENOSPC' })), 'disk_full');
  assert.equal(dragErrorCode(new Error('net::ERR_FAILED')), 'failed');
  assert.equal(refusalOf(403), 'no_access');
  assert.equal(refusalOf(502), 'away');
  assert.equal(refusalOf(206), null);
});

test('a disk that knows no birth time does not make every empty file the stand-in', () => {
  assert.equal(bornMs({ birthtimeMs: 0, ctimeMs: 5 }), 5);
  assert.equal(bornMs({ birthtimeMs: 3, ctimeMs: 5 }), 3);
});

test('a drop is looked for in the home and the mounted drives, never from the root of the disk', () => {
  for (const platform of ['linux', 'darwin'] as const) {
    const roots = dropRoots(platform, '/home/alice');
    assert.equal(roots[0], '/home/alice');
    assert.ok(roots.every((r) => r !== '/' && r !== path.parse(process.cwd()).root), roots.join(' '));
  }
});

test('where nothing can be watched, the stand-in is found by looking; a file with content of its own is not it', async () => {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-drop-'));
  const at = (...p: string[]) => path.join(home, ...p);
  try {
    fs.mkdirSync(at('Desktop', 'Şubat', 'in'), { recursive: true });
    fs.mkdirSync(at('.hidden'));
    fs.mkdirSync(at('cache'));
    fs.writeFileSync(at('Desktop', 'big.bin'), 'somebody else\'s');
    const watch = watchForDrop({ names: ['big.bin'], ignoreDirs: [at('cache')], roots: [home], walk: true, timeoutMs: 20_000 });
    await watch.ready;
    fs.writeFileSync(at('cache', 'big.bin'), '');
    fs.writeFileSync(at('.hidden', 'big.bin'), '');
    await new Promise((r) => setTimeout(r, 400));
    fs.writeFileSync(at('Desktop', 'Şubat', 'in', 'big.bin'), '');
    assert.equal((await watch.promise)?.dir, at('Desktop', 'Şubat', 'in'));

    const none = watchForDrop({ names: ['x'], ignoreDirs: [], roots: [home], walk: true, timeoutMs: 20_000 });
    await none.ready;
    none.cancel();
    assert.equal(await none.promise, null, 'a cancelled look ends at once');
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
  }
});
