// #630 - the log of a text edited together, between the browser and the
// command line (lib/e2eoffice, lib/textOt; Go: backend/internal/coeditclient).
// browser-log.json is what THIS code sealed, and Go's test opens it; go-log.json
// is what Go sealed, and this opens it.
//
// Written again with FILEX_WRITE_LOG=1 (every seal has fresh random bytes, so
// the file is another one each time).
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

import {
  entryDigest,
  newSessionKey,
  deriveSessionKeys,
  OFFICE_CHAIN_START,
  OfficeLogReader,
  openSessionBlob,
  sealEntry,
  sealSessionBlob,
  TEXT_ENTRY_KINDS,
  unwrapSessionKey,
  wrapSessionKey,
  type OfficeWireEntry,
} from '@brftech/filex-core/src/lib/e2eoffice';
import { b64ToBytes, bytesToB64 } from '@brftech/filex-core/src/lib/e2ecrypto';
import { applyOp, codePoints, parseTextOp, textChange } from '@brftech/filex-core/src/lib/textOt';

interface Log {
  folder_key: string;
  sid: string;
  doc: string;
  sealed_key: string;
  base: string;
  base_text: string;
  entries: (OfficeWireEntry & Record<string, unknown>)[];
  text: string;
}
const dir = path.resolve(__dirname, '../../../backend/internal/coeditclient/testdata');
const file = (name: string) => path.join(dir, name);
const folderKey = (b64: string) =>
  crypto.subtle.importKey('raw', b64ToBytes(b64).buffer as ArrayBuffer, 'AES-GCM', false, ['encrypt', 'decrypt']);

async function write(): Promise<Log> {
  const sid = '00112233445566778899aabbccddeeff';
  const doc = 'd'.repeat(64);
  const key = bytesToB64(new Uint8Array(32).fill(9));
  const raw = newSessionKey();
  const sealed_key = await wrapSessionKey(await folderKey(key), raw, { sid, file: doc });
  const keys = await deriveSessionKeys(raw, sid);
  const u = String.fromCodePoint;
  const base_text = u(0xfeff) + '# Plan\r\n' + u(0x1f600) + ' caf' + u(0x65, 0x301) + '\r\n';
  const base = bytesToB64(await sealSessionBlob(keys.blob, { sid, name: 'base' }, new TextEncoder().encode(base_text)));
  const entries: Log['entries'] = [];
  const at = 1_800_000_000_000;
  const relay = (e: Record<string, unknown>) => entries.push({ seq: entries.length + 1, at, client: 'c1', kind: 'join', ...e });
  const member = (client: string, name: string) => ({ client, user: client + 'u', name, index_user: 1, can_edit: true });
  relay({ member: member('c1', 'Alice') });
  relay({ client: 'c2', member: member('c2', 'Bob') });
  let prev = OFFICE_CHAIN_START;
  let text = base_text;
  const ctrs: Record<string, number> = {};
  const say = async (client: string, where: number, del: number, ins: string) => {
    const op = textChange(codePoints(text), where, del, ins);
    const h = { sid, seq: entries.length + 1, client, ctr: (ctrs[client] = (ctrs[client] ?? 0) + 1), kind: 'text' as const };
    const ct = await sealEntry(keys.log, h, prev, op);
    prev = await entryDigest(ct);
    text = applyOp(op, text);
    relay({ client, kind: 'text', ctr: h.ctr, ct });
  };
  await say('c1', 7, 0, ' <1 & 2> "' + u(92) + '" ' + u(0x2028));
  await say('c2', 1, 1, '##');
  await say('c1', codePoints(text), 0, 'son' + u(0x131) + '\r\n' + u(0x1f469, 0x200d, 0x1f467));
  relay({ kind: 'saved', through: 5 });
  await say('c2', 0, 3, '');
  relay({ client: 'c2', kind: 'leave' });
  return { folder_key: key, sid, doc, sealed_key, base, base_text, entries, text };
}

async function read(log: Log): Promise<string> {
  const keys = await unwrapSessionKey(await folderKey(log.folder_key), log.sealed_key, { sid: log.sid, file: log.doc });
  if (!keys) throw new Error('the session key does not open');
  const base = await openSessionBlob(keys.blob, { sid: log.sid, name: 'base' }, b64ToBytes(log.base));
  let text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(base!);
  expect(text).toBe(log.base_text);
  const reader = new OfficeLogReader(keys.log, log.sid, 0, OFFICE_CHAIN_START, TEXT_ENTRY_KINDS);
  for (const e of log.entries) {
    const got = await reader.read(e);
    if (!got.ok) throw new Error(`${got.seq}: ${got.problem}`);
    if (got.kind === 'text') text = applyOp(parseTextOp(got.body), text);
  }
  return text;
}
const load = (name: string) => JSON.parse(readFileSync(file(name), 'utf8')) as Log;

describe('the log of a text', () => {
  it('sealed here opens here, as Go is given it', async () => {
    if (process.env.FILEX_WRITE_LOG) writeFileSync(file('browser-log.json'), JSON.stringify(await write(), null, 1) + '\n');
    const log = load('browser-log.json');
    expect(await read(log)).toBe(log.text);
  });
  it('sealed by Go opens here', async () => {
    if (process.env.FILEX_WRITE_LOG && !existsSync(file('go-log.json'))) return;
    const log = load('go-log.json');
    expect(await read(log)).toBe(log.text);
    expect(log.entries.filter((e) => e.kind === 'text').length).toBeGreaterThan(2);
  });
  it('a text entry is nothing an office session takes', async () => {
    const log = load('browser-log.json');
    const keys = await unwrapSessionKey(await folderKey(log.folder_key), log.sealed_key, { sid: log.sid, file: log.doc });
    const office = new OfficeLogReader(keys!.log, log.sid);
    await office.read(log.entries[0]);
    await office.read(log.entries[1]);
    expect(await office.read(log.entries[2])).toEqual({ ok: false, seq: 3, problem: 'kind' });
  });
});
