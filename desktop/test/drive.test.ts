// "Mount as a drive": the processes of src/drive.ts, with a stand-in for the
// bundled `filex mount`. The real one is driven by scripts/drive-e2e.mjs.
//
// Run:  node --experimental-strip-types --test desktop/test/drive.test.ts

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { DriveControlError, type ControlEvents, type DriveControl, type DriveFolder, type DriveLeft, type DriveUpload } from '../src/drive-control.ts';
import { Drives, driveId, driveRefusal, freeLetters, KEPT_NOTICES, letterOf, mountArgs, RESTARTS, type ChildProcess, type DriveView, type WantedDrive } from '../src/drive.ts';
import { driveActions } from '../src/notifications.ts';
import { appStrings } from './ui-strings.ts';

const tick = () => new Promise((r) => setTimeout(r, 5));

class Proc {
  private readonly on_ = new Map<string, ((a: never) => void)[]>();
  readonly args: string[];
  inputEnded = false;
  constructor(args: string[]) {
    this.args = args;
  }
  private add(key: string, cb: (a: never) => void) {
    this.on_.set(key, [...(this.on_.get(key) ?? []), cb]);
  }
  private emit(key: string, a: unknown) {
    for (const cb of this.on_.get(key) ?? []) cb(a as never);
  }
  as(): ChildProcess {
    return {
      stdout: { on: (_e, cb) => this.add('out', cb) },
      stderr: { on: (_e, cb) => this.add('err', cb) },
      stdin: { end: () => { this.inputEnded = true; this.exit(0); }, on: () => undefined },
      on: (e: string, cb: (a: never) => void) => this.add(e, cb),
      kill: () => undefined,
    } as ChildProcess;
  }
  say(ev: Record<string, unknown>) {
    this.emit('out', Buffer.from(`${JSON.stringify(ev)}\n`));
  }
  complain(s: string) {
    this.emit('err', Buffer.from(`${s}\n`));
  }
  exit(code: number) {
    this.emit('close', code);
  }
}

interface Rig {
  drives: Drives;
  procs: Proc[];
  wanted: WantedDrive[][];
  stopped: DriveView[];
  notices: string[];
  logged: string[];
  events: ControlEvents[];
  folders: DriveFolder[];
  waiting: string[];
  uploads: DriveUpload[];
  left: DriveLeft[];
  signedOut: string[];
  recovered: unknown[];
  /** What the drive refuses, by request. */
  refuse: Partial<Record<'unmount' | 'resolve' | 'lock' | 'recover', DriveControlError>>;
  forced: boolean[];
  /** How often the drive was asked how it stands. */
  asked: number;
}

function rig(platform: NodeJS.Platform = 'win32', onStart: (p: Proc, n: number) => void = () => {}, delay = 1, askEvery = 0): Rig {
  const r = { procs: [], wanted: [], stopped: [], notices: [], logged: [], events: [], folders: [], waiting: [], uploads: [], left: [], signedOut: [], recovered: [], refuse: {}, forced: [], asked: 0 } as unknown as Rig;
  r.drives = new Drives({
    platform,
    start: (_acc, args) => {
      const p = new Proc(args);
      r.procs.push(p);
      setImmediate(() => onStart(p, r.procs.length));
      return p.as();
    },
    connect: (_address, on) => {
      r.events.push(on);
      const mine = r.procs[r.procs.length - 1]!;
      return {
        watch: async () => {},
        status: async () => { r.asked++; return { folders: r.folders, leavesCopies: false, waiting: r.waiting, uploads: r.uploads, left: r.left.length }; },
        left: async () => r.left,
        transfers: async () => [],
        recover: async (...a: unknown[]) => { if (r.refuse.recover) throw r.refuse.recover; r.recovered.push(a); r.left = []; },
        unlock: async (folder: string) => ({ root: folder, unsaved: '' }),
        lock: async () => { if (r.refuse.lock) throw r.refuse.lock; },
        resolve: async (file: string) => {
          if (r.refuse.resolve) throw r.refuse.resolve;
          return { stored: `docs://${file.split(/[\\/]/).pop()}`, dir: false, encrypted: false };
        },
        unmount: async (force: boolean) => {
          r.forced.push(force);
          if (r.refuse.unmount && !force) throw r.refuse.unmount;
          mine.exit(0);
        },
        close: () => {},
      } as unknown as DriveControl;
    },
    onWanted: (w) => r.wanted.push(w),
    onChange: () => {},
    onNotice: (_d, n) => r.notices.push(n.text),
    onStopped: (d) => r.stopped.push(d),
    onSignedOut: (id) => r.signedOut.push(id),
    signedIn: (id) => !r.signedOut.includes(id),
    log: (step, detail) => r.logged.push(`${step} ${JSON.stringify(detail ?? '')}`),
    retryDelay: () => delay,
    askEvery,
  });
  return r;
}

const up = (letter = 'Z') => (p: Proc) =>
  p.say({ event: 'mounted', path: `${letter}:\\`, where: `${letter}:\\`, via: 'smb', leaves_copies: true, control: 'pipe' });

test('one button: `filex mount` for programs, with nothing secret among its arguments', async () => {
  const r = rig('win32', up());
  const v = await r.drives.attach('a1');
  assert.deepEqual(r.procs[0]!.args, ['mount', '--control', '--json']);
  assert.deepEqual([v.phase, v.path, v.via, v.leavesCopies], ['attached', 'Z:\\', 'smb', true]);
  // It comes back with the app, on its letter.
  assert.deepEqual(r.wanted.at(-1), [{ accountId: 'a1', letter: 'Z:' }]);
  assert.deepEqual(mountArgs({ accountId: 'a1', storage: 'docs', letter: 'Z:' }), ['mount', '--control', '--json', '--remote', 'docs://', 'Z:']);
  assert.equal(letterOf('/home/a/filex-drives/filex'), '');
  // A second press attaches no second drive.
  assert.equal(await r.drives.attach('a1'), v);
  assert.equal(r.procs.length, 1);
});

test('what a drive that does not come up says, each with its own sentence', async () => {
  for (const [code, problem] of [['no_letter', 'no-letter'], ['no_fuse', 'no-fuse'], ['auth', 'auth'], ['tls', 'tls'], ['unreachable', 'unreachable'], ['in_use', 'failed'], ['odd', 'failed']]) {
    const r = rig('linux', (p) => { p.say({ event: 'failed', code, message: 'why' }); p.exit(1); });
    const v = await r.drives.attach('a1');
    assert.deepEqual([v.phase, v.problem, v.detail], ['failed', problem, 'why'], code);
    assert.ok(appStrings()[`drive.err.${problem}`], problem);
    assert.deepEqual(r.wanted, [], 'a drive that never was does not come back');
  }
  // An older command that knows no --json still leaves its reason.
  const r = rig('linux', (p) => { p.complain('Error: unknown flag: --control'); p.exit(1); });
  assert.equal((await r.drives.attach('a1')).detail, 'Error: unknown flag: --control');
});

test('after a restart: the same drives, and another letter when theirs is taken', async () => {
  // ⚠ Red on the code before: the app showed none after a restart, and an update took the drive away.
  const r = rig('win32', (p, n) => (n === 1 ? (p.say({ event: 'failed', code: 'in_use', message: 'Z: is in use' }), p.exit(1)) : up('Y')(p)));
  r.drives.restore([{ accountId: 'a1', letter: 'Z:' }]);
  for (let i = 0; i < 40 && r.drives.list()[0]?.phase !== 'attached'; i++) await tick();
  assert.deepEqual(r.procs.map((p) => p.args.at(-1)), ['Z:', '--json']);
  assert.equal(r.drives.get(driveId('a1'))?.path, 'Y:\\');
  assert.deepEqual(r.wanted.at(-1), [{ accountId: 'a1', letter: 'Y:' }]);
});

test('a computer that starts before its network tries again, and stays wanted', async () => {
  const r = rig('linux', (p, n) => (n < 3 ? (p.say({ event: 'failed', code: 'unreachable', message: '' }), p.exit(1)) : p.say({ event: 'mounted', path: '/home/a/filex-drives/filex', control: 's' })));
  r.drives.restore([{ accountId: 'a1' }]);
  for (let i = 0; i < 40 && r.drives.list()[0]?.phase !== 'attached'; i++) await tick();
  assert.equal(r.procs.length, 3);
  assert.equal(r.drives.list()[0]?.phase, 'attached');
});

test('its process ending on its own brings it back; one that keeps ending is said, and ejecting it is neither', async () => {
  const crash = rig('linux', (p) => p.say({ event: 'mounted', path: '/m', control: 's' }));
  await crash.drives.attach('a1');
  for (let i = 0; i < RESTARTS; i++) {
    crash.procs[i]!.exit(2);
    for (let k = 0; k < 40 && crash.procs.length < i + 2; k++) await tick();
    await tick();
    assert.equal(crash.drives.list()[0]?.phase, 'attached', `after ${i + 1}`);
    assert.deepEqual(crash.stopped, []);
  }
  crash.procs[RESTARTS]!.complain('boom');
  crash.procs[RESTARTS]!.exit(2);
  await tick();
  assert.equal(crash.procs.length, RESTARTS + 1);
  assert.deepEqual(crash.stopped.map((d) => [d.problem, d.detail]), [['stopped', 'boom']]);
  assert.equal(crash.wanted.at(-1)?.length, 1, 'it comes back with the app');

  const ejected = rig('linux', (p) => p.say({ event: 'mounted', path: '/m', control: 's' }));
  await ejected.drives.attach('a1');
  ejected.procs[0]!.exit(0);
  assert.deepEqual([ejected.stopped, ejected.wanted.at(-1)], [[], []]);
});

test('a document open for writing keeps the drive, unless the person says otherwise', async () => {
  const r = rig('win32', up());
  await r.drives.attach('a1');
  r.refuse.unmount = new DriveControlError('busy', 'open', ['/A/x.docx']);
  await assert.rejects(r.drives.detach(driveId('a1')), (e) => (e as DriveControlError).code === 'busy');
  assert.equal(r.drives.get(driveId('a1'))?.phase, 'attached');
  assert.equal(r.wanted.at(-1)?.length, 1);
  assert.deepEqual(await r.drives.closeAll(), ['/A/x.docx']);
  assert.equal(r.drives.up(), true);
  // Quitting: off, and wanted again at the next start.
  assert.deepEqual(await r.drives.closeAll({ force: true }), []);
  assert.deepEqual([r.drives.up(), r.wanted.at(-1)?.length], [false, 1]);
});

test('detached right before the app quits, it is not back at the next start', async () => {
  const r = rig('win32', up());
  await r.drives.attach('a1');
  const p = r.procs[0]!;
  const exit = p.exit.bind(p);
  p.exit = (code) => { setImmediate(() => exit(code)); };
  const gone = r.drives.detach(driveId('a1'));
  await r.drives.closeAll();
  await gone;
  assert.deepEqual(r.wanted.at(-1), []);
});

test('detaching, and signing the account out, forget it', async () => {
  for (const leave of [(d: Drives) => d.detach(driveId('a1')), (d: Drives) => d.forget('a1')]) {
    const r = rig('win32', up());
    await r.drives.attach('a1');
    await leave(r.drives);
    assert.deepEqual([r.drives.list(), r.wanted.at(-1)], [[], []]);
  }
});

test('a file on the drive is the server’s own; one that cannot be asked about is never an ordinary file', async () => {
  const r = rig('win32', up());
  await r.drives.attach('a1');
  assert.deepEqual(await r.drives.resolve('z:\\Rapor.docx'), { accountId: 'a1', remote: 'docs://Rapor.docx', encrypted: false });
  assert.equal(await r.drives.resolve('C:\\Users\\a\\Rapor.docx'), null);
  // ⚠ Its working copy would put what an encrypted folder holds on the server as plain text.
  r.refuse.resolve = new DriveControlError('gone', 'gone');
  await assert.rejects(r.drives.resolve('Z:\\Rapor.docx'));
  const mute = rig('win32', (p) => p.say({ event: 'mounted', path: 'Z:\\' }));
  await mute.drives.attach('a1');
  await assert.rejects(mute.drives.resolve('Z:\\Rapor.docx'));
});

test('a storm of changes is a few questions, and the last change is among what they saw', async () => {
  const r = rig('win32', up(), 1, 60);
  await r.drives.attach('a1');
  await tick();
  const file = (id: string): DriveLeft => ({ id, name: `/${id}.bin`, folder: '', since: '', problem: '', actions: ['upload'] });
  const from = Date.now();
  for (let i = 0; i < 40; i++) {
    r.left = [file(`f${i}`)];
    r.events[0]!.changed();
    void r.drives.refresh(driveId('a1')); // the window, told that something changed
    await tick();
  }
  const most = 2 + Math.ceil((Date.now() - from) / 60);
  assert.ok(r.asked <= most, `asked ${r.asked} times, and ${most} are enough`);
  await new Promise((d) => setTimeout(d, 150));
  assert.deepEqual(r.drives.list()[0]!.left.map((l) => l.id), ['f39']);
  const quiet = r.asked;
  await new Promise((d) => setTimeout(d, 200));
  assert.equal(r.asked, quiet, 'nobody asks when nothing changes');
});

test('a file the app did not hear of yet can be decided about, and what was done shows at once', async () => {
  const r = rig('win32', up(), 1, 60_000);
  await r.drives.attach('a1');
  await tick();
  r.left = [{ id: 'f1', name: '/a.bin', folder: '', since: '', problem: '', actions: ['upload'] }];
  assert.equal((await r.drives.leftFile(driveId('a1'), 'f1'))?.name, '/a.bin');
  assert.equal(await r.drives.leftFile(driveId('a1'), 'f2'), null);
  await r.drives.recover(driveId('a1'), 'f1', 'upload');
  assert.deepEqual(r.drives.list()[0]!.left, []);
});

test('an open folder or a save that waits holds a quiet update back', async () => {
  const r = rig('win32', up());
  await r.drives.attach('a1');
  await tick();
  assert.equal(r.drives.inUse(), false);
  r.folders = [{ root: 'docs://A', state: 'unlocked' }];
  r.events[0]!.changed();
  await tick();
  assert.equal(r.drives.inUse(), true);
  r.folders = [{ root: 'docs://A', state: 'locked' }];
  r.waiting = ['/A/x.docx'];
  r.events[0]!.changed();
  await tick();
  assert.equal(r.drives.inUse(), true);
});

test('what it says stays in Settings, the latest first; opening the folder ends its question', async () => {
  const r = rig('win32', up());
  await r.drives.attach('a1');
  const say = (text: string, folder = 'docs://A') => r.events[0]!.notice({ kind: 'locked', file: 'Z:\\A\\x', folder, person: '', actions: ['unlock'], text });
  for (let i = 1; i <= KEPT_NOTICES + 2; i++) say(`n${i}`, i === 7 ? 'docs://B' : 'docs://A');
  const texts = () => r.drives.list()[0]!.notices.map((n) => n.text);
  assert.deepEqual(texts(), ['n7', 'n6', 'n5', 'n4', 'n3']);
  assert.equal(r.notices.length, 7);
  await r.drives.unlock(driveId('a1'), 'docs://A', { password: 'hunter2-SECRET' });
  assert.deepEqual(texts(), ['n7']);
  assert.ok(!r.logged.join('\n').includes('SECRET'), 'a password in the log');
});

test('a letter the person chose is that one or none', async () => {
  const r = rig('win32', (p, n) => (n === 1 ? (p.say({ event: 'failed', code: 'in_use', message: 'X: is in use' }), p.exit(1)) : up('X')(p)));
  assert.equal((await r.drives.attach('a1', undefined, 'X:')).phase, 'failed');
  assert.equal(r.procs.length, 1, 'not on another letter');
  await r.drives.attach('a1', undefined, 'X:');
  assert.equal(r.procs[1]!.args.at(-1), 'X:');
  assert.deepEqual(r.wanted.at(-1), [{ accountId: 'a1', letter: 'X:' }]);
  assert.deepEqual(freeLetters((root) => !['F:\\', 'Z:\\'].includes(root)), ['F:', 'Z:']);
});

test('after a sleep what is down is tried at once, and what is up is left alone', async () => {
  let there = false;
  const r = rig('linux', (p) => (there ? p.say({ event: 'mounted', path: '/m', control: 's' }) : (p.say({ event: 'failed', code: 'unreachable', message: '' }), p.exit(1))), 60_000);
  r.drives.restore([{ accountId: 'a1' }]);
  await tick();
  assert.deepEqual([r.procs.length, r.drives.list()[0]?.retrying], [1, true]);
  there = true;
  r.drives.wake();
  await tick();
  assert.deepEqual([r.procs.length, r.drives.list()[0]?.phase], [2, 'attached']);
  r.drives.wake();
  await tick();
  assert.equal(r.procs.length, 2);
});

test('a refused sign-in: the drive waits for the next one, and comes back with it', async () => {
  const r = rig('win32', (p, n) => (n === 1 ? (p.say({ event: 'failed', code: 'auth', message: '401' }), p.exit(1)) : up('Y')(p)));
  r.drives.restore([{ accountId: 'a1', letter: 'Y:' }]);
  await tick();
  assert.deepEqual([r.signedOut, r.drives.list()[0]?.problem], [['a1'], 'auth']);
  r.drives.wake();
  await tick();
  assert.equal(r.procs.length, 1, 'the refused token is not tried again');
  r.signedOut = [];
  await r.drives.signedIn('a1');
  await tick();
  assert.equal(r.drives.list()[0]?.phase, 'attached');

  // One that was up has the old token in its process: it is attached anew, and stays wanted meanwhile.
  await r.drives.signedIn('a1');
  await tick();
  assert.deepEqual([r.procs.length, r.procs[2]!.args.at(-1), r.drives.list()[0]?.phase], [3, 'Y:', 'attached']);
  assert.ok(r.wanted.every((w) => w.length === 1), JSON.stringify(r.wanted));

  // ⚠ A document that is open for writing is not taken away under its program.
  r.refuse.unmount = new DriveControlError('busy', 'open', ['/x.docx']);
  await r.drives.signedIn('a1');
  assert.deepEqual([r.procs.length, r.drives.list()[0]?.phase], [3, 'attached']);
  r.refuse = {};
  for (let i = 0; i < 40 && r.procs.length < 4; i++) await tick();
  await tick();
  assert.deepEqual([r.procs.length, r.drives.list()[0]?.phase], [4, 'attached']);
});

test('what is on its way, what is not on the server, and what becomes of it', async () => {
  const r = rig('win32', up());
  await r.drives.attach('a1');
  await tick();
  assert.deepEqual(r.drives.summary(), { uploading: 0, stuck: 0 });
  const u = (path: string, state: DriveUpload['state']): DriveUpload => ({ path, state, size: 10, sent: 5, error: '' });
  r.events[0]!.uploads([u('/a', 'uploading'), u('/b', 'open'), u('/c', 'failed')], 60);
  assert.deepEqual(r.drives.summary(), { uploading: 58, stuck: 1 });
  assert.equal(r.drives.inUse(), true);
  r.left = [{ id: 'i1', name: '/d', folder: '', since: '', problem: 'changed', actions: ['copy', 'save', 'discard'] }];
  r.events[0]!.uploads([], 0);
  await tick();
  assert.deepEqual(r.drives.summary(), { uploading: 0, stuck: 1 });
  r.events[0]!.notice({ kind: 'left', file: '', folder: '', person: '', actions: ['recover'], text: 'it did not arrive' });
  r.refuse.recover = new DriveControlError('changed', 'newer');
  await assert.rejects(r.drives.recover(driveId('a1'), 'i1', 'upload'));
  assert.deepEqual([r.drives.list()[0]!.left.length, r.drives.list()[0]!.notices.length], [1, 1]);
  r.refuse = {};
  await r.drives.recover(driveId('a1'), 'i1', 'save', { file: 'C:\\t', readable: false });
  assert.deepEqual(r.recovered, [['i1', 'save', { file: 'C:\\t', readable: false }]]);
  assert.deepEqual(r.drives.summary(), { uploading: 0, stuck: 0 });
  assert.deepEqual(r.drives.list()[0]!.notices, [], 'what it said about the file is over');
});

test('a notice offers what this app can do; a press on it does the first', () => {
  const n = (actions: string[], file = 'Z:\\x', folder = '') => driveActions({ actions, file, folder });
  assert.deepEqual(n(['open_in_filex', 'unlock'], 'Z:\\x', 'docs://A'), ['unlock', 'open_in_filex']);
  assert.deepEqual(n(['open_new', 'edit_together']), ['edit_together', 'open_new']);
  assert.deepEqual(n(['raise_limit', 'unlock']), [], 'no folder to unlock, and the limit needs an administrator');
  assert.deepEqual(n(['open_new'], ''), []);
  assert.deepEqual(n(['recover'], ''), ['recover']);
});

test('a copy that may attach nothing says so where the button would be', () => {
  const strings = appStrings();
  for (const c of ['snap', 'flatpak', 'mas']) assert.ok(strings[`drive.no.${driveRefusal(c)}`]?.every(Boolean), c);
  for (const c of [null, 'deb', 'appimage', 'winget', 'store']) assert.equal(driveRefusal(c), '');
});

test('the app: a drive’s document opens before any working copy, and the password names no folder of the page', () => {
  const main = readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8');
  const open = main.slice(main.indexOf('async function openDocuments('));
  assert.ok(open.indexOf('await placeOnThisComputer(doc)') > 0 && open.indexOf('await placeOnThisComputer(doc)') < open.indexOf('openOneDocument(acc, doc'));
  // ⚠ Neither the password nor its length goes near the log.
  const submit = main.slice(main.indexOf("ipcMain.handle('unlock:submit'"), main.indexOf("ipcMain.handle('unlock:close'"));
  assert.ok(submit.length > 100);
  assert.doesNotMatch(submit, /\blog\(/);
  const preload = readFileSync(new URL('../src/preload-unlock.cts', import.meta.url), 'utf8');
  assert.doesNotMatch(preload, /submit: \([^)]*folder/);
  // Signing out: the drive uploads with the token that is about to be revoked.
  const out = main.slice(main.indexOf("ipcMain.handle('auth:signOut'"));
  assert.ok(out.indexOf('drives?.forget(id)') < out.indexOf('revokeToken('));
});
