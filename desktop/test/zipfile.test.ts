// A folder kept on this computer, packed here (src/zipfile.ts).
//
// Run:  node --experimental-strip-types --test desktop/test/zipfile.test.ts

import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import zlib from 'node:zlib';

import { localTree, treeSignature, zipNames, zipOf } from '../src/zipfile.ts';

/** Every member of a ZIP by its own header, written apart from the reader in
 *  src/zipfile.ts on purpose: this checks the writer. */
function members(zip: Buffer): Record<string, string> {
  const out: Record<string, string> = {};
  const end = zip.lastIndexOf(Buffer.from([0x50, 0x4b, 5, 6]));
  let p = zip.readUInt32LE(end + 16);
  for (let i = 0; i < zip.readUInt16LE(end + 10); i++) {
    const [method, crc, packed, size] = [zip.readUInt16LE(p + 10), zip.readUInt32LE(p + 16), zip.readUInt32LE(p + 20), zip.readUInt32LE(p + 24)];
    const [n, x, c, at] = [zip.readUInt16LE(p + 28), zip.readUInt16LE(p + 30), zip.readUInt16LE(p + 32), zip.readUInt32LE(p + 42)];
    const name = zip.toString('utf8', p + 46, p + 46 + n);
    assert.equal(zip.toString('utf8', at + 30, at + 30 + zip.readUInt16LE(at + 26)), name, 'both headers name it');
    const from = at + 30 + zip.readUInt16LE(at + 26) + zip.readUInt16LE(at + 28);
    const raw = zip.subarray(from, from + packed);
    const body = method === 8 ? zlib.inflateRawSync(raw) : raw;
    assert.equal(body.length, size, name);
    assert.equal(zlib.crc32(body), crc, name);
    out[name] = body.toString('utf8');
    p += 46 + n + x + c;
  }
  return out;
}

function folder(): string {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-zip-'));
  fs.mkdirSync(path.join(root, 'alt', 'boş'), { recursive: true });
  fs.mkdirSync(path.join(root, '.filex-sync'));
  fs.writeFileSync(path.join(root, 'Türkçe adlı.txt'), 'içerik');
  fs.writeFileSync(path.join(root, 'alt', 'big.txt'), 'x'.repeat(300_000));
  fs.writeFileSync(path.join(root, 'alt', 'none.txt'), '');
  fs.writeFileSync(path.join(root, '.filex-sync', 'state.json'), '{}');
  fs.writeFileSync(path.join(root, '.filex-part-123'), 'half');
  fs.writeFileSync(path.join(root, '.DS_Store'), 'junk');
  return root;
}

test('the folder whole: names, an empty file, an empty folder, and nothing of the sync engine\'s', async () => {
  const root = folder();
  const link = path.join(root, 'out');
  try {
    fs.symlinkSync(os.tmpdir(), link);
  } catch {
    /* Windows without the right to make links */
  }
  try {
    const chunks: Buffer[] = [];
    for await (const c of zipOf(await localTree(root), 'Rapor')) chunks.push(c);
    const file = path.join(root, 'made.zip');
    fs.writeFileSync(file, Buffer.concat(chunks));
    const got = members(fs.readFileSync(file));
    assert.deepEqual(Object.keys(got).sort(), ['Rapor/alt/big.txt', 'Rapor/alt/boş/', 'Rapor/alt/none.txt', 'Rapor/Türkçe adlı.txt'].sort());
    assert.equal(got['Rapor/Türkçe adlı.txt'], 'içerik');
    assert.equal(got['Rapor/alt/big.txt'], 'x'.repeat(300_000));
    assert.deepEqual((await zipNames(file)).sort(), Object.keys(got).sort());
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test('a file that cannot be read ends it, and half a file is not a ZIP', async () => {
  const root = folder();
  try {
    const tree = await localTree(root);
    fs.rmSync(tree.files[0]!.abs);
    await assert.rejects(async () => {
      for await (const _ of zipOf(tree, 'x')) void _;
    });
    fs.writeFileSync(path.join(root, 'half.zip'), 'PK');
    await assert.rejects(zipNames(path.join(root, 'half.zip')));
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

// The server's test holds the same value (backend/internal/sharezip).
test('the content is called what the server calls it', () => {
  const at = (rel: string, size: number, s: number) => ({ abs: '', rel, size, mtimeMs: s * 1000 + 999 });
  assert.equal(treeSignature({ files: [at('ş.txt', 5, 1700000001), at('b.txt', 3, 1700000000)], empty: ['e'], bytes: 8 }, 'a'), 'c89a0bfa642f2851');
});
