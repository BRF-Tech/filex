// Regenerate the live-note test vectors with an INDEPENDENT implementation:
// Node's `node:crypto`, which is neither the WebCrypto code the browser runs
// (packages/core/src/lib/e2enote.ts) nor the Go code a mount runs
// (backend/internal/e2enote). Both are tested against what this writes, byte
// for byte. The format is in docs/E2E-ENCRYPTION.md, "Live notes".
//
//     node backend/internal/e2enote/testdata/gen_note_vectors.mjs
//
// Node 18 or later, no packages; the output is the same every time.
import crypto from 'node:crypto';
import fs from 'node:fs';
import { fileURLToPath } from 'node:url';

const LABEL = Buffer.from('filex-e2e-live-v1');
const seq = (from, n) => Buffer.from(Array.from({ length: n }, (_, i) => (from + i) & 0xff));
const hkdf = (key, info, n) => Buffer.from(crypto.hkdfSync('sha256', key, Buffer.alloc(0), info, n));
const be64 = (n) => {
  const b = Buffer.alloc(8);
  b.writeBigUInt64BE(BigInt(n));
  return b;
};

function seal(folderKey, sn, ctr, plain) {
  const text = Buffer.from(plain);
  const padded = Buffer.concat([text, Buffer.alloc(Math.ceil(text.length / 256) * 256 - text.length, 0x20)]);
  const c = crypto.createCipheriv('aes-256-gcm', hkdf(folderKey, Buffer.concat([LABEL, sn]), 32), Buffer.concat([Buffer.alloc(4), be64(ctr)]));
  c.setAAD(Buffer.concat([LABEL, sn, be64(ctr)]));
  return Buffer.concat([c.update(padded), c.final(), c.getAuthTag()]);
}

const AT = 1798365600000;
const notes = [
  { name: 'editing', ctr: 1, note: { action: 'editing', path: 'Plan.docx', host: 'AYSE-PC', at: AT } },
  { name: 'saved, Turkish and emoji names', ctr: 2, note: { action: 'saved', path: 'Bütçe/Şubat 📊.xlsx', version: '18342-1798365599', host: 'Ayşe’nin bilgisayarı', at: AT } },
  { name: 'renamed, characters Go escapes', ctr: 3, note: { action: 'renamed', path: 'a <b> & c.txt', new_path: 'Arşiv/a <b> & c.txt', at: AT } },
  { name: 'rekeyed, nothing but the action', ctr: 4, note: { action: 'rekeyed', at: AT } },
  { name: 'a counter over 32 bits', ctr: 2 ** 40 + 5, note: { action: 'closed', path: 'Plan.docx', at: AT } },
  { name: 'two blocks of padding', ctr: 2 ** 40 + 6, note: { action: 'deleted', path: `${'uzun-ad-'.repeat(35)}.txt`, at: AT } },
];
// The two spellings of one note: what JSON.stringify writes and what Go's
// encoding/json writes.
const asGo = (s) => s.replace(/</g, '\\u003c').replace(/>/g, '\\u003e').replace(/&/g, '\\u0026');

const folderKey = seq(0x40, 32);
const otherKey = seq(0x80, 32);
const sn = seq(0x10, 16);
const keyId = (k) => hkdf(k, Buffer.from('filex-e2e-keyid-v1'), 8).toString('base64url');
const out = {
  about: 'Written by gen_note_vectors.mjs. Do not edit by hand.',
  folder_key: folderKey.toString('hex'),
  key_id: keyId(folderKey),
  other_folder_key: otherKey.toString('hex'),
  other_key_id: keyId(otherKey),
  sn: sn.toString('base64url'),
  notes: notes.map(({ name, ctr, note }) => {
    const js = JSON.stringify(note);
    const go = asGo(js);
    return {
      name,
      ctr,
      note,
      browser: { plain: js, ct: seal(folderKey, sn, ctr, js).toString('base64url') },
      go: { plain: go, ct: seal(folderKey, sn, ctr, go).toString('base64url') },
    };
  }),
};
fs.writeFileSync(fileURLToPath(new URL('./note-vectors.json', import.meta.url)), `${JSON.stringify(out, null, 2)}\n`);
