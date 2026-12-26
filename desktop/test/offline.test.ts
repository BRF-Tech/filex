// The window without a server (src/offline.ts): what this computer keeps, under
// the server's names, and which file a double click may open.
//
// Run:  node --experimental-strip-types --test desktop/test/offline.test.ts

import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import { reallyInside } from '../src/local-name.ts';
import { below, nobodyBehind, offlineFile, offlineListing, opensAsDocument, type OfflineListing, type OfflinePair } from '../src/offline.ts';

function disk(): { root: string; put: (rel: string, body?: string) => string } {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-offline-'));
  return {
    root,
    put(rel, body = 'x') {
      const p = path.join(root, rel);
      fs.mkdirSync(path.dirname(p), { recursive: true });
      fs.writeFileSync(p, body);
      return p;
    },
  };
}
const names = (l: OfflineListing) => (l.kind === 'here' ? l.items.map((i) => `${i.type} ${i.path}`).sort() : l.kind);
const pair = (local: string, remote: string, over: Partial<OfflinePair> = {}): OfflinePair => ({ local, remote, names: {}, ...over });

test('a kept folder is listed from the disk, without the engine\'s own files', async () => {
  const d = disk();
  try {
    d.put('Rapor/a.txt', 'hello');
    d.put('Rapor/alt/b.txt');
    d.put('Rapor/.filex-part-1');
    d.put('Rapor/.DS_Store');
    const pairs = [pair(path.join(d.root, 'Rapor'), 'docs://Rapor')];
    const l = await offlineListing(pairs, 'docs://Rapor');
    assert.deepEqual(names(l), ['dir docs://Rapor/alt', 'file docs://Rapor/a.txt']);
    assert.equal(l.kind === 'here' && l.items.find((i) => i.type === 'file')?.size, 5);
    assert.deepEqual(names(await offlineListing(pairs, 'docs://Rapor/alt')), ['file docs://Rapor/alt/b.txt']);
    assert.equal(names(await offlineListing(pairs, 'docs://Rapor/yok')), 'not_here');
    assert.equal(names(await offlineListing(pairs, 'docs://Raporlar')), 'not_here', 'a name that only begins alike');
  } finally {
    fs.rmSync(d.root, { recursive: true, force: true });
  }
});

test('above a kept folder there is the way to it, and nothing else', async () => {
  const d = disk();
  try {
    d.put('k/a.txt');
    const one = d.put('one.pdf', 'pdf');
    const pairs = [pair(path.join(d.root, 'k'), 'docs://x/y/k'), pair(one, 'docs://x/one.pdf', { file: true })];
    assert.deepEqual(names(await offlineListing(pairs, 'docs://')), ['dir docs://x']);
    assert.deepEqual(names(await offlineListing(pairs, 'docs://x')), ['dir docs://x/y', 'file docs://x/one.pdf']);
    assert.equal(names(await offlineListing(pairs, 'other://')), 'not_here');
    assert.deepEqual(await offlineFile(pairs, 'docs://x/one.pdf'), { kind: 'file', local: one });
  } finally {
    fs.rmSync(d.root, { recursive: true, force: true });
  }
});

test('an item the engine keeps under another name is called what the server calls it, and found again', async () => {
  const d = disk();
  try {
    const here = d.put('s/klasor_1/rapor_2024.txt');
    const pairs = [pair(path.join(d.root, 's'), 'docs://', { names: { klasor: 'klasor_1', 'klasor/rapor-2024.txt': 'klasor_1/rapor_2024.txt' } })];
    assert.deepEqual(names(await offlineListing(pairs, 'docs://')), ['dir docs://klasor']);
    assert.deepEqual(names(await offlineListing(pairs, 'docs://klasor')), ['file docs://klasor/rapor-2024.txt']);
    assert.deepEqual(await offlineFile(pairs, 'docs://klasor/rapor-2024.txt'), { kind: 'file', local: here });
  } finally {
    fs.rmSync(d.root, { recursive: true, force: true });
  }
});

test('ciphertext is neither listed nor opened', async () => {
  const d = disk();
  try {
    d.put('s/gizli/.filex-e2e.json', '{}');
    d.put('s/gizli/alt/a.txt');
    d.put('s/kilitli.pdf', 'filexfxe-and-more');
    d.put('s/acik.pdf', 'filex');
    const pairs = [pair(path.join(d.root, 's'), 'docs://')];
    const top = await offlineListing(pairs, 'docs://');
    assert.equal(top.kind === 'here' && top.items.find((i) => i.basename === 'gizli')?.encrypted, true);
    assert.equal(names(await offlineListing(pairs, 'docs://gizli')), 'encrypted');
    assert.equal(names(await offlineListing(pairs, 'docs://gizli/alt')), 'encrypted', 'nor below it');
    assert.equal((await offlineFile(pairs, 'docs://gizli/alt/a.txt')).kind, 'encrypted');
    assert.equal((await offlineFile(pairs, 'docs://kilitli.pdf')).kind, 'encrypted');
    assert.equal((await offlineFile(pairs, 'docs://acik.pdf')).kind, 'file');
  } finally {
    fs.rmSync(d.root, { recursive: true, force: true });
  }
});

test('no path leads out of the kept folder', async () => {
  const d = disk();
  try {
    d.put('s/a.txt');
    const outside = d.put('secret.txt');
    try {
      fs.symlinkSync(outside, path.join(d.root, 's', 'link.txt'));
    } catch {
      /* Windows without the right to make links */
    }
    const pairs = [pair(path.join(d.root, 's'), 'docs://s')];
    assert.equal((await offlineFile(pairs, 'docs://s/../secret.txt')).kind, 'not_here');
    assert.equal((await offlineFile(pairs, 'docs://s/link.txt')).kind, 'not_here');
    assert.deepEqual(names(await offlineListing(pairs, 'docs://s')), ['file docs://s/a.txt']);
  } finally {
    fs.rmSync(d.root, { recursive: true, force: true });
  }
});

test('a folder on the way that is a link leads nowhere', async () => {
  const d = disk();
  try {
    d.put('s/a.txt');
    d.put('else/secret.txt');
    // A junction on Windows: no right to make links is needed for it.
    fs.symlinkSync(path.join(d.root, 'else'), path.join(d.root, 's', 'way'), 'junction');
    const pairs = [pair(path.join(d.root, 's'), 'docs://s')];
    assert.equal((await offlineFile(pairs, 'docs://s/way/secret.txt')).kind, 'not_here');
    assert.equal(names(await offlineListing(pairs, 'docs://s/way')), 'not_here');
    assert.equal(reallyInside(path.join(d.root, 's'), path.join(d.root, 's', 'way', 'secret.txt')), false);
    // The kept folder itself may be reached through one: the person chose it.
    fs.symlinkSync(path.join(d.root, 's'), path.join(d.root, 'mine'), 'junction');
    assert.equal((await offlineFile([pair(path.join(d.root, 'mine'), 'docs://s')], 'docs://s/a.txt')).kind, 'file');
  } finally {
    fs.rmSync(d.root, { recursive: true, force: true });
  }
});

test('only a proxy with nobody behind it counts as no server', () => {
  for (const s of [502, 503, 504, 520, 530]) assert.ok(nobodyBehind(s), String(s));
  for (const s of [200, 401, 403, 404, 500, 501, 505]) assert.ok(!nobodyBehind(s), String(s));
});

test('a double click opens a document and never runs a program', () => {
  for (const n of ['a.docx', 'Rapor.PDF', 'x.tar.gz', 'foto.jpeg']) assert.ok(opensAsDocument(n), n);
  for (const n of ['a.exe', 'rapor.pdf.exe', 'a.bat', 'a.js', 'a.sh', 'a.command', 'a.desktop', 'a.lnk', 'a.html', 'Makefile', '.pdf']) assert.ok(!opensAsDocument(n), n);
});

test('below', () => {
  assert.equal(below('docs://a/b', 'docs://'), 'a/b');
  assert.equal(below('docs://a/b', 'docs://a'), 'b');
  assert.equal(below('docs://ab', 'docs://a'), null);
  assert.equal(below('docs://a', 'docs://a'), '');
});
