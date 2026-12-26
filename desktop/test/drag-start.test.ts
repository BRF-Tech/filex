// From the press to the hand-over (src/drag-start.ts): a drag let go at any
// moment before the OS has it is not handed over, the line on screen ends, and
// what could not be had is not dragged as an empty file.
//
// Run:  node --experimental-strip-types --test desktop/test/drag-start.test.ts

import assert from 'node:assert/strict';
import test from 'node:test';

import { startDrag, type DragParts, type Gesture } from '../src/drag-start.ts';
import type { DragProgress, Prepared } from '../src/drag-cache.ts';

const never = new Promise<never>(() => undefined);
const later = <T>(ms: number, v: T) => new Promise<T>((r) => setTimeout(() => r(v), ms));
const tick = () => later(0, null);
const small = [{ path: 'docs://a.pdf', basename: 'a.pdf', type: 'file' as const, size: 1000 }];
const large = [{ path: 'docs://b.iso', basename: 'b.iso', type: 'file' as const, size: 60_000_000 }];

function rig(over: { asked?: Promise<boolean>; done?: Promise<Prepared>; ready?: Promise<unknown>; standIns?: () => Promise<void> }) {
  const seen = { handed: [] as string[], said: [] as DragProgress[], laid: 0, discarded: 0 };
  const parts: DragParts = {
    prepare: () => ({ asked: over.asked ?? Promise.resolve(false), done: over.done ?? never }),
    async standIns() {
      seen.laid++;
      await over.standIns?.();
      return { paths: ['stand-in'], ready: over.ready ?? Promise.resolve(), discard: () => void seen.discarded++ };
    },
    hand: (paths, kind) => void seen.handed.push(`${kind}: ${paths.join(',')}`),
    say: (p) => void seen.said.push(p),
  };
  return { seen, parts };
}

test('files that came in time are handed over, and the line that said "getting ready" ends', async () => {
  const { seen, parts } = rig({ done: later(20, { ready: true, paths: ['a.pdf'], locked: true }) });
  assert.equal(await startDrag(small, { released: false }, parts), 'files');
  assert.deepEqual(seen.handed, ['files: a.pdf']);
  assert.equal(seen.said.length, 1);
  assert.equal(seen.said[0]!.finished, true);
  assert.equal(seen.said[0]!.locked, true, 'with what there is to say of them');
});

test('a large file let go while the watch is being armed is not handed over', async () => {
  let armed: () => void = () => undefined;
  const { seen, parts } = rig({ ready: new Promise<void>((r) => (armed = r)) });
  const gesture: Gesture = { released: false };
  const run = startDrag(large, gesture, parts);
  while (!seen.laid) await tick();
  await tick();
  gesture.released = true;
  armed();
  assert.equal(await run, 'released');
  assert.deepEqual(seen.handed, []);
  assert.equal(seen.discarded, 1, 'the stand-ins and their watch go');
});

test('nor one let go while its stand-ins are being written', async () => {
  const gesture: Gesture = { released: false };
  const { seen, parts } = rig({ standIns: async () => void (gesture.released = true), ready: never });
  assert.equal(await startDrag(large, gesture, parts), 'released');
  assert.deepEqual([seen.handed, seen.discarded], [[], 1]);
});

test('a large file already here is handed over whole; one that is not does not hold the drag up', async () => {
  const here = rig({ asked: Promise.resolve(true), done: later(150, { ready: true, paths: ['b.iso'] }) });
  assert.equal(await startDrag(large, { released: false }, here.parts), 'files');
  const away = rig({});
  const began = Date.now();
  assert.equal(await startDrag(large, { released: false }, away.parts), 'placeholder');
  assert.ok(Date.now() - began < 400);
  assert.deepEqual(away.seen.handed, ['stand-ins: stand-in']);
});

test('what could not be had is not dragged as an empty file', async () => {
  for (const items of [small, large]) {
    const { seen, parts } = rig({ asked: never, done: later(20, { ready: false, paths: [], error: 'no_access' }) });
    assert.equal(await startDrag(items, { released: false }, parts), 'failed');
    assert.deepEqual([seen.handed, seen.laid], [[], 0]);
  }
  const huge = rig({ asked: never, done: Promise.resolve({ ready: false, paths: [], error: 'too_large' }) });
  assert.equal(await startDrag(large, { released: false }, huge.parts), 'placeholder', 'only too large to keep a copy of');
});

test('a copy that cannot find a stand-in lays none: the files are for the next drag', async () => {
  const { seen, parts } = rig({ done: later(50, { ready: true, paths: ['b.iso'] }) });
  assert.equal(await startDrag(large, { released: false }, { ...parts, standIns: null }), 'failed');
  await later(100, null);
  assert.deepEqual([seen.handed, seen.said.at(-1)?.ready], [[], true]);
  const huge = rig({ done: Promise.resolve({ ready: false, paths: [], error: 'too_large' }) });
  assert.equal(await startDrag(large, { released: false }, { ...huge.parts, standIns: null }), 'failed');
  assert.equal(huge.seen.said.at(-1)?.error, 'too_large_to_drag', 'and one that no drag will ever have is said');
});

test('what the drag went without says when it is here', async () => {
  const { seen, parts } = rig({ done: later(300, { ready: true, paths: ['b.iso'], incomplete: true }) });
  assert.equal(await startDrag(large, { released: false }, parts), 'placeholder');
  assert.deepEqual(seen.said, []);
  await later(400, null);
  assert.equal(seen.said[0]?.ready, true);
  assert.equal(seen.said[0]?.incomplete, true);
});
