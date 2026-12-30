// The line to a mounted drive (src/drive-control.ts), over a real socket with
// the wire format of backend/internal/mountctl.
//
// Run:  node --experimental-strip-types --test desktop/test/drive-control.test.ts

import assert from 'node:assert/strict';
import { mkdtempSync } from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import test, { type TestContext } from 'node:test';

import { DriveControl, DriveControlError, type DriveNotice, type DriveUpload } from '../src/drive-control.ts';

type Answer = (q: Record<string, unknown>, socket: net.Socket) => Record<string, unknown> | null;

async function channel(t: TestContext, answer: Answer) {
  const asked: Record<string, unknown>[] = [];
  const address = process.platform === 'win32'
    ? `\\\\.\\pipe\\filex-test-${process.pid}-${Math.random().toString(16).slice(2)}`
    : path.join(mkdtempSync(path.join(os.tmpdir(), 'fxc-')), 's');
  const server = net.createServer((socket) => {
    let rest = '';
    socket.on('error', () => {});
    socket.on('data', (d) => {
      rest += d.toString('utf8');
      for (let i = rest.indexOf('\n'); i >= 0; i = rest.indexOf('\n')) {
        const q = JSON.parse(rest.slice(0, i)) as Record<string, unknown>;
        rest = rest.slice(i + 1);
        asked.push(q);
        const a = answer(q, socket);
        if (a) socket.write(`${JSON.stringify({ id: q.id, ...a })}\n`);
      }
    });
  });
  await new Promise<void>((r) => server.listen(address, r));
  const notices: DriveNotice[] = [];
  let changed = 0;
  const uploads: [DriveUpload[], number][] = [];
  const control = new DriveControl(address, { notice: (n) => notices.push(n), changed: () => changed++, uploads: (u, count) => uploads.push([u, count]) });
  t.after(() => {
    control.close();
    server.close();
  });
  return { control, asked, notices, uploads, changes: () => changed };
}

const code = (c: string) => (err: unknown) => err instanceof DriveControlError && err.code === c;

test('the questions, as the drive reads them', async (t) => {
  const { control, asked } = await channel(t, (q) => ({
    ok: true,
    result: q.op === 'status'
      ? { folders: [{ root: 'docs://A', state: 'unlocked' }, { root: 'docs://B', state: 'new-state' }, { state: 'locked' }], leaves_copies: true, waiting: ['/A/x.docx'] }
      : q.op === 'resolve' ? { remote: 'docs://A/Bütçe.docx', stored: 'docs://A/q8.fxe', dir: false, encrypted: true }
      : { root: 'docs://A', unsaved: 'x.docx is not saved' },
  }));
  assert.deepEqual(await control.status(), {
    // A state this app does not know is not called open.
    folders: [{ root: 'docs://A', state: 'unlocked' }, { root: 'docs://B', state: 'locked' }], leavesCopies: true, waiting: ['/A/x.docx'], uploads: [], left: 0,
  });
  assert.deepEqual(await control.unlock('docs://A/sub', { password: 'p' }), { root: 'docs://A', unsaved: 'x.docx is not saved' });
  await control.unlock('docs://A', { recoveryKey: 'r' });
  await control.lock('docs://A');
  // ⚠ The address in the window takes the stored name, not the one seen.
  assert.deepEqual(await control.resolve('Z:\\A\\Bütçe.docx'), { stored: 'docs://A/q8.fxe', dir: false, encrypted: true });
  await control.unmount(true);
  assert.deepEqual(asked.map(({ id: _id, ...q }) => q), [
    { op: 'status' },
    { op: 'unlock', folder: 'docs://A/sub', password: 'p' },
    { op: 'unlock', folder: 'docs://A', recovery_key: 'r' },
    { op: 'lock', folder: 'docs://A' },
    { op: 'resolve', path: 'Z:\\A\\Bütçe.docx' },
    { op: 'unmount', force: true },
  ]);
});

test('uploads, and the files that are not on the server', async (t) => {
  const { control, asked, uploads } = await channel(t, (q, socket) => {
    if (q.op === 'watch') socket.write('{"event":"uploads","uploads":[{"path":"/a","state":"uploading","size":9,"sent":3},{"path":"/b","state":"new"}],"count":70}\n{"event":"uploads"}\n');
    return { ok: true, result: q.op === 'left'
      ? [{ id: 'i', path: '/d', since: 's', problem: 'changed', actions: ['copy', 'shred', 'save'] }, { path: 'no id' }]
      : q.op === 'transfers' ? [{ path: '/a', state: 'uploaded', at: 't', size: 9 }, { path: '/b', state: 'odd' }] : {} };
  });
  await control.watch();
  // ⚠ The drive goes no further than the person's choice: what this app does not know it does not offer.
  assert.deepEqual(await control.left(), [{ id: 'i', name: '/d', folder: '', since: 's', problem: 'changed', actions: ['copy', 'save'] }]);
  assert.deepEqual(await control.transfers(), [{ path: '/a', state: 'uploaded', at: 't', size: 9 }]);
  await control.recover('i', 'copy');
  await control.recover('i', 'save', { file: '/t', readable: true });
  assert.deepEqual(uploads, [[[{ path: '/a', state: 'uploading', size: 9, sent: 3, error: '' }, { path: '/b', state: 'queued', size: 0, sent: 0, error: '' }], 70], [[], 0]]);
  assert.deepEqual(asked.slice(1).map(({ id: _id, ...q }) => q), [
    { op: 'left', check: true }, { op: 'transfers' },
    { op: 'recover', item: 'i', action: 'copy' }, { op: 'recover', item: 'i', action: 'save', to: '/t', readable: true },
  ]);
});

test('a refusal keeps its code and paths; one it does not know is a failure', async (t) => {
  const { control } = await channel(t, (q) => ({
    ok: false, message: 'no', ...(q.op === 'lock' ? { code: 'busy', paths: ['/A/x.docx'] } : q.op === 'resolve' ? { code: 'outside' } : { code: 'brand_new' }),
  }));
  await assert.rejects(control.lock('docs://A'), (e) => code('busy')(e) && (e as DriveControlError).paths[0] === '/A/x.docx');
  await assert.rejects(control.unlock('docs://A', { password: 'p' }), code('failed'));
  assert.equal(await control.resolve('/tmp/x'), null);
});

test('answers out of order find their questions, and events come in between', async (t) => {
  const held: (() => void)[] = [];
  const { control, notices, changes } = await channel(t, (q, socket) => {
    if (q.op === 'watch') {
      socket.write('not json\n{"event":"later"}\n{"event":"changed"}\n');
      socket.write('{"event":"notice","kind":"locked","path":"/A/x","file":"Z:\\\\A\\\\x","folder":"docs://A","actions":["unlock",7],"text":"T"}\n');
      return { ok: true };
    }
    if (q.op === 'lock') {
      held.push(() => socket.write(`${JSON.stringify({ id: q.id, ok: true })}\n`));
      return null;
    }
    setImmediate(() => held[0]?.());
    return { ok: true, result: { folders: [] } };
  });
  await control.watch();
  const lock = control.lock('docs://A');
  await control.status();
  await lock;
  assert.equal(changes(), 1);
  assert.deepEqual(notices, [{ kind: 'locked', file: 'Z:\\A\\x', folder: 'docs://A', person: '', actions: ['unlock'], text: 'T' }]);
});

test('a drive that ends answers what is still asked of it', async (t) => {
  const { control } = await channel(t, (_q, socket) => {
    socket.destroy();
    return null;
  });
  await assert.rejects(control.status(), code('gone'));
  await assert.rejects(control.status(), code('gone'));
});
