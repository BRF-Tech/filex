// The copies a drag hands out (src/drag-cache.ts): whose they are, which
// version, and what is said of them.
//
// Run:  node --experimental-strip-types --test desktop/test/drag-cache.test.ts

import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Readable } from 'node:stream';
import test from 'node:test';

import { DragOutCache, createPlaceholders, fulfilDrop, type DragItem, type DragProgress, type PrepareContext } from '../src/drag-cache.ts';
import { DragError, type ServerSays } from '../src/drag-policy.ts';
import { localTree, treeSignature, zipNames, zipOf } from '../src/zipfile.ts';

const file: DragItem = { path: 'docs://rapor.txt', basename: 'rapor.txt', type: 'file' };
const dir: DragItem = { path: 'docs://Klasör', basename: 'Klasör', type: 'dir' };

/** A cache, a server that answers what it is told to, and a kept folder. */
async function rig(run: (r: {
  root: string;
  cache: DragOutCache;
  server: { says: ServerSays; body: () => NodeJS.ReadableStream; fetched: number };
  ctx: PrepareContext;
  said: DragProgress[];
  kept: string;
}) => Promise<void>): Promise<void> {
  const base = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-drag-'));
  const root = path.join(base, 'cache');
  const server = { says: there({ size: 2, modified: 100 }), body: () => Readable.from([Buffer.from('v1')]) as NodeJS.ReadableStream, fetched: 0 };
  const said: DragProgress[] = [];
  const ctx: PrepareContext = {
    accountId: 'ada',
    remote: {
      ask: async () => server.says,
      open: async () => {
        server.fetched++;
        return server.body();
      },
    },
    onProgress: (p) => void said.push(p),
  };
  try {
    await run({ root, cache: new DragOutCache(root), server, ctx, said, kept: path.join(base, 'kept') });
  } finally {
    fs.rmSync(base, { recursive: true, force: true });
  }
}

function there(version: { size?: number; modified?: number; signature?: string }, more: { withheld?: number; empty?: boolean } = {}): ServerSays {
  return { kind: 'there', version, ...more };
}

const read = (p?: string) => fs.readFileSync(p ?? '', 'utf8');

test('a copy is used again, until the server has another version', () => rig(async ({ cache, server, ctx }) => {
  const one = await cache.prepare([file], ctx);
  assert.equal(read(one.paths[0]), 'v1');
  assert.deepEqual((await cache.prepare([file], ctx)).paths, one.paths);
  assert.equal(server.fetched, 1);
  server.says = there({ size: 2, modified: 101 });
  server.body = () => Readable.from([Buffer.from('v2')]);
  assert.equal(read((await cache.prepare([file], ctx)).paths[0]), 'v2');
}));

test('a copy that a program saved into is not handed out as the server\'s file', () => rig(async ({ cache, server, ctx }) => {
  const one = await cache.prepare([file], ctx);
  const was = fs.statSync(one.paths[0]!);
  fs.writeFileSync(one.paths[0]!, 'XX');
  const two = await cache.prepare([file], ctx);
  assert.equal(read(two.paths[0]), 'v1', 'as long as the file was');
  assert.equal(server.fetched, 2);
  fs.writeFileSync(two.paths[0]!, 'longer');
  fs.utimesSync(two.paths[0]!, was.atime, was.mtime);
  assert.equal(read((await cache.prepare([file], ctx)).paths[0]), 'v1', 'or of the same time');
}));

test('permission taken away: the copy is refused, and goes', () => rig(async ({ root, cache, server, ctx, said }) => {
  await cache.prepare([file], ctx);
  server.says = { kind: 'refused', error: 'no_access' };
  const res = await cache.prepare([file], ctx);
  assert.deepEqual([res.ready, res.paths, res.error], [false, [], 'no_access']);
  assert.equal(said.at(-1)?.error, 'no_access');
  assert.equal(said.at(-1)?.finished, true);
  assert.deepEqual(fs.readdirSync(path.join(root, 'ada')), []);
}));

test('no server: a copy of an earlier drag stays, what is kept here goes out and says so', () => rig(async ({ cache, server, ctx, kept }) => {
  await cache.prepare([file], ctx);
  server.says = { kind: 'away' };
  assert.equal((await cache.prepare([file], ctx)).error, 'unreachable');
  fs.writeFileSync(kept, 'kept here');
  const mine = { ...ctx, mirrorFor: () => kept };
  const res = await cache.prepare([file], mine);
  assert.deepEqual([read(res.paths[0]), res.offline, server.fetched], ['kept here', true, 1]);
  assert.notEqual(res.paths[0], kept, 'a copy of it, never the kept file');
  const { size, mtimeMs } = fs.statSync(kept);
  server.says = there({ size, modified: Math.floor(mtimeMs / 1000) });
  assert.equal((await cache.prepare([file], mine)).offline, undefined, 'and not once the server has answered');
}));

test('a kept folder is packed here: the same on the server, or no server at all', () => rig(async ({ cache, server, ctx, kept }) => {
  fs.mkdirSync(path.join(kept, 'boş'), { recursive: true });
  fs.mkdirSync(path.join(kept, 'gizli'));
  fs.writeFileSync(path.join(kept, 'a.txt'), 'A');
  const mine = { ...ctx, mirrorFor: () => kept };
  server.says = there({ size: 1, signature: treeSignature(await localTree(kept), dir.basename) });
  let res = await cache.prepare([dir], mine);
  assert.equal(path.basename(res.paths[0]!), 'Klasör.zip');
  assert.deepEqual((await zipNames(res.paths[0]!)).sort(), ['Klasör/a.txt', 'Klasör/boş/', 'Klasör/gizli/']);
  assert.equal(server.fetched, 0);

  fs.writeFileSync(path.join(kept, 'gizli', '.filex-e2e.json'), '{}');
  server.says = { kind: 'away' };
  res = await cache.prepare([dir], mine);
  assert.deepEqual([res.ready, res.offline, res.locked, server.fetched], [true, true, true, 0], 'an encrypted folder in it is said');
}));

test('a ZIP that lacks something says so; an empty folder is one', () => rig(async ({ cache, server, ctx, kept }) => {
  fs.mkdirSync(kept);
  fs.writeFileSync(path.join(kept, 'a.txt'), 'A');
  const tree = await localTree(kept);
  server.body = () => Readable.from(zipOf(tree, 'Klasör'), { objectMode: false });
  server.says = there({ size: 1, signature: 'one' });
  assert.equal((await cache.prepare([dir], ctx)).incomplete, undefined);
  server.says = there({ size: 1, signature: 'two' }, { withheld: 1 });
  assert.equal((await cache.prepare([dir], ctx)).incomplete, true, 'files the person may not download');
  assert.equal((await cache.prepare([dir], ctx)).incomplete, true, 'and the copy still does');

  server.says = there({ size: 1, signature: 'three' });
  server.body = () => Readable.from(zipOf({ files: [{ ...tree.files[0]!, rel: '' }], empty: [], bytes: 1 }, '_FILEX-INCOMPLETE.txt'), { objectMode: false });
  assert.equal((await cache.prepare([dir], ctx)).incomplete, true, 'the note the server left in it');

  server.says = there({}, { empty: true });
  const res = await cache.prepare([dir], ctx);
  assert.deepEqual(await zipNames(res.paths[0]!), ['Klasör/']);
}));

test('a sign-out takes the account\'s copies, and a sweep those not used for a week', () => rig(async ({ root, cache, server, ctx }) => {
  const other = { ...file, path: 'docs://other.txt', basename: 'other.txt' };
  const [used] = (await cache.prepare([file], ctx)).paths;
  await cache.prepare([other], ctx);
  await cache.prepare([file], { ...ctx, accountId: 'bob' });
  const day = 24 * 60 * 60_000;
  // Made nine days ago, one of them dragged since.
  const old = new Date(Date.now() - 9 * day);
  const ada = path.join(root, 'ada');
  const age = (p: string) => fs.utimesSync(path.join(ada, p), old, old);
  fs.readdirSync(ada, { recursive: true, encoding: 'utf8' }).forEach(age);
  for (const n of fs.readdirSync(ada).filter((e) => e.endsWith('.json'))) {
    // The note says the copy's time: without it the copy counts as saved into.
    const note = JSON.parse(read(path.join(ada, n))) as { file: string; mtimeMs: number };
    note.mtimeMs = fs.statSync(path.join(ada, note.file)).mtimeMs;
    fs.writeFileSync(path.join(ada, n), JSON.stringify(note));
    age(n);
  }
  const fetched = server.fetched;
  assert.deepEqual((await cache.prepare([file], ctx)).paths, [used]);
  assert.equal(server.fetched, fetched, 'the copy of nine days ago, not a new one');
  await cache.sweep(['ada']);
  assert.ok(fs.existsSync(used!), 'the one in use stays, however old it is');
  assert.equal(fs.readdirSync(path.join(root, 'ada')).length, 2, 'the other is gone');
  assert.ok(!fs.existsSync(path.join(root, 'bob')), 'and all of an account that is not here');
  await cache.forget('ada');
  assert.ok(!fs.existsSync(path.join(root, 'ada')));
  assert.equal((await cache.prepare([file], ctx)).ready, false, 'one still on its way is not kept');
}));

test('a drop that could not be filled in leaves no empty file under a real name', () => rig(async ({ root, cache, server, ctx, said }) => {
  const items = [file, { ...file, path: 'docs://b.txt', basename: 'b.txt' }, { ...file, path: 'docs://c.txt', basename: 'c.txt' }];
  const laid = await createPlaceholders(root, 'ada', items);
  const drop = path.join(root, '..', 'drop');
  fs.mkdirSync(drop);
  for (const p of laid.paths) fs.copyFileSync(p, path.join(drop, path.basename(p)));
  const open = ctx.remote.open;
  const failing = { ...ctx, remote: { ...ctx.remote, open: async (i: DragItem, s: ServerSays) => {
    if (i.basename === 'b.txt') throw new DragError('gone');
    return open(i, s);
  } } };
  assert.deepEqual(await fulfilDrop(cache, drop, items, failing), { ok: false, written: [path.join(drop, 'rapor.txt')], error: 'gone' });
  assert.deepEqual(fs.readdirSync(drop), ['rapor.txt']);
  assert.equal(said.at(-1)?.error, 'gone');

  server.says = there({ size: 1 }, { withheld: 2 });
  fs.mkdirSync(path.join(root, '..', 'k'));
  server.body = () => Readable.from(zipOf({ files: [], empty: [''], bytes: 0 }, 'Klasör'), { objectMode: false });
  assert.equal((await fulfilDrop(cache, drop, [dir], ctx)).ok, true);
  assert.equal(said.at(-1)?.incomplete, true, 'never just "finished"');
}));
