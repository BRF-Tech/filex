// "Send to filex" (src/send.ts, src/send-menu.ts): what a command line asks
// to send, how one selection stays one question, what a picked folder turns
// into, and the entries themselves - written, and taken back by the
// uninstallers.
//
// Run:  node --experimental-strip-types --test desktop/test/send.test.ts

import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

import { SEND_FLAG, SendTray, describeSend, mayBeCut, planSend, sendPathsFrom, stillInside } from '../src/send.ts';
import {
  SEND_LABEL,
  linuxMenuFiles,
  linuxMenuPaths,
  macAppBundle,
  macServiceFiles,
  macServiceScript,
  sendMenuRouteFor,
  type FileManager,
} from '../src/send-menu.ts';

const ROOT = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = (rel: string) => fs.readFileSync(path.join(ROOT, rel), 'utf8');
const posix = { cwd: '/home/alice', platform: 'linux' } as const;

// ── the command line ─────────────────────────────────────────────────

test('a command line sends only with the switch, wherever the switch stands', () => {
  assert.equal(sendPathsFrom(['filex', '/a.txt'], posix), null, 'an ordinary "open with"');
  assert.deepEqual(sendPathsFrom(['filex', SEND_FLAG, '/a.txt', '/b'], posix), ['/a.txt', '/b']);
  assert.deepEqual(sendPathsFrom(['filex', '--lang=tr', '/a.txt', SEND_FLAG], posix), ['/a.txt'], 'Chromium reorders switches');
  assert.deepEqual(sendPathsFrom(['filex', SEND_FLAG], posix), [], '"Send to" with nothing');
});

test('run from source, the project folder is never sent, wherever the switches ended up', () => {
  const dev = { ...posix, defaultApp: true };
  assert.deepEqual(sendPathsFrom(['electron', '/src/desktop', '--lang=en', SEND_FLAG, '/a.txt'], dev), ['/a.txt']);
  assert.deepEqual(sendPathsFrom(['electron', '--lang=en', SEND_FLAG, '/src/desktop', '/a.txt'], dev), ['/a.txt']);
});

test('a filex:// link never sends anything, whatever rides on the line with it', () => {
  for (const argv of [
    ['filex', SEND_FLAG, '/home/alice/.ssh/id_ed25519', 'filex://auth?code=x'],
    ['filex', 'filex://send?path=/etc/passwd', SEND_FLAG],
    ['filex', 'FILEX://x', SEND_FLAG, '/a'],
  ]) assert.deepEqual(sendPathsFrom(argv, posix), []);
  assert.equal(sendPathsFrom(['filex', 'filex://send?path=/etc/passwd'], posix), null);
});

test('a relative path is resolved against the folder the menu was opened in', () => {
  assert.deepEqual(sendPathsFrom(['filex', SEND_FLAG, 'rapor.pdf'], posix), ['/home/alice/rapor.pdf']);
  assert.deepEqual(
    sendPathsFrom(['filex.exe', SEND_FLAG, 'C:\\Belgeler\\Şirket'], { cwd: 'C:\\Users\\alice', platform: 'win32' }),
    ['C:\\Belgeler\\Şirket'],
  );
});

// ── one selection, one question ──────────────────────────────────────

test('forty starts of the app are one batch until the folder is chosen, and the next one after', () => {
  const tray = new SendTray('win32');
  for (let i = 0; i < 40; i++) tray.add([`C:\\d\\${i}.txt`]);
  tray.add(['c:\\D\\7.TXT']);
  const b = tray.pending()!;
  assert.equal(b.paths.length, 40, 'the same file in other letters is not a second one');
  assert.equal(tray.take(b.id), b);
  assert.equal(tray.take(b.id), null, 'one batch is sent once');
  assert.equal(tray.pending(), null);
  const next = tray.add(['C:\\d\\late.txt'])!;
  assert.notEqual(next.id, b.id);
  tray.drop(b.id);
  assert.equal(tray.pending(), next, 'ending the first leaves the second waiting');
  assert.equal(tray.take(b.id), null);
  tray.drop(next.id);
  assert.equal(tray.pending(), null);
});

test('a window that closes leaves nothing for the next one to ask about', () => {
  const tray = new SendTray('darwin');
  const b = tray.add(['/a.txt'])!;
  tray.take(b.id);
  tray.add(['/b.txt']);
  tray.clear();
  assert.equal(tray.pending(), null);
  assert.deepEqual(tray.add(['/c.txt'])!.paths, ['/c.txt']);
  // Hidden to the tray the page is told; closed for good there is no page.
  assert.match(read('src/main.ts'), /mainWindow\.on\('closed', \(\) => \{[^}]*sendTray\.clear\(\);/);
});

// ── the walk ─────────────────────────────────────────────────────────

/** A folder of this test's own, by its real path (macOS: /var is a link). */
async function withDir(run: (at: (...p: string[]) => string) => Promise<void>): Promise<void> {
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'filex-send-')));
  try {
    await run((...p) => path.join(dir, ...p));
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}
/** False on a Windows without the right to make links. */
function link(target: string, at: string, type: 'dir' | 'file'): boolean {
  try {
    fs.symlinkSync(target, at, type);
    return true;
  } catch {
    return false;
  }
}

test('a picked folder is every folder and file below it, empty ones too', () =>
  withDir(async (at) => {
    fs.mkdirSync(at('Proje', 'boş'), { recursive: true });
    fs.mkdirSync(at('Proje', 'alt'));
    fs.writeFileSync(at('Proje', 'alt', 'b.txt'), 'b');
    fs.writeFileSync(at('Proje', 'a.txt'), 'a');
    fs.writeFileSync(at('tek.txt'), 't');
    const { items, missing } = await describeSend([at('Proje'), at('tek.txt'), at('yok.txt')]);
    assert.deepEqual(items.map((i) => [i.name, i.dir]), [['Proje', true], ['tek.txt', false]]);
    assert.deepEqual(missing, [at('yok.txt')]);
    const plan = await planSend(items);
    assert.deepEqual(plan.dirs, ['Proje', 'Proje/alt', 'Proje/boş']);
    assert.deepEqual(plan.files, [
      { path: at('Proje', 'a.txt'), name: 'a.txt', dir: 'Proje', root: at('Proje') },
      { path: at('Proje', 'alt', 'b.txt'), name: 'b.txt', dir: 'Proje/alt', root: at('Proje') },
      { path: at('tek.txt'), name: 'tek.txt', dir: '' },
    ]);
    assert.deepEqual(plan.unreadable, []);
    // The root of a disk has no name to be sent under.
    assert.deepEqual((await describeSend([path.parse(at()).root])).items, []);
  }));

test('a link inside a picked folder never brings a file from outside it, and is said', () =>
  withDir(async (at) => {
    fs.mkdirSync(at('Proje', 'alt'), { recursive: true });
    fs.mkdirSync(at('Proje-2'));
    fs.writeFileSync(at('id_ed25519'), 'a private key');
    fs.writeFileSync(at('Proje-2', 'x.txt'), 'the folder next to it');
    fs.writeFileSync(at('Proje', 'a.txt'), 'a');
    if (!link(at('id_ed25519'), at('Proje', 'notes.txt'), 'file')) return;
    link('../Proje-2/x.txt', at('Proje', 'next.txt'), 'file');
    link(at(), at('Proje', 'up'), 'dir');
    link(at('nowhere'), at('Proje', 'broken'), 'file');
    link('../a.txt', at('Proje', 'alt', 'same.txt'), 'file');
    const plan = await planSend((await describeSend([at('Proje')])).items);
    assert.deepEqual(plan.unreadable, ['Proje/broken', 'Proje/next.txt', 'Proje/notes.txt', 'Proje/up']);
    assert.deepEqual(plan.files.map((f) => [f.path, f.name, f.dir]), [
      [at('Proje', 'a.txt'), 'a.txt', 'Proje'],
      [at('Proje', 'a.txt'), 'same.txt', 'Proje/alt'],
    ], 'a link within the folder is its file, under its own name');
    // Picked itself, a link is what the person asked for: a file and a folder.
    link(at('Proje-2'), at('kısayol'), 'dir');
    const own = await planSend((await describeSend([at('Proje', 'notes.txt'), at('kısayol')])).items);
    assert.deepEqual(own.files.map((f) => [f.name, f.dir]), [['notes.txt', ''], ['x.txt', 'kısayol']]);
    assert.deepEqual(own.unreadable, []);
  }));

test('a file that became a link after the walk is not handed over', () =>
  withDir(async (at) => {
    fs.mkdirSync(at('Proje', 'alt'), { recursive: true });
    fs.mkdirSync(at('else'));
    for (const p of [at('id_ed25519'), at('else', 'c.txt'), at('Proje', 'a.txt'), at('Proje', 'b.txt'), at('Proje', 'alt', 'c.txt')]) fs.writeFileSync(p, p);
    const plan = await planSend((await describeSend([at('Proje')])).items);
    assert.deepEqual(await Promise.all(plan.files.map(stillInside)), [true, true, true]);
    fs.rmSync(at('Proje', 'a.txt'));
    if (!link(at('id_ed25519'), at('Proje', 'a.txt'), 'file')) return;
    // A folder on the way is enough.
    fs.rmSync(at('Proje', 'alt'), { recursive: true });
    link(at('else'), at('Proje', 'alt'), 'dir');
    fs.rmSync(at('Proje', 'b.txt'));
    const after = Object.fromEntries(await Promise.all(plan.files.map(async (f) => [f.name, await stillInside(f)] as const)));
    assert.deepEqual(after, { 'a.txt': false, 'b.txt': false, 'c.txt': false });
  }));

test('a socket or a pipe is not sent, and is said', { skip: process.platform === 'win32' }, () =>
  withDir(async (at) => {
    fs.mkdirSync(at('Proje'));
    if (spawnSync('mkfifo', [at('Proje', 'boru')]).status !== 0) return;
    assert.deepEqual((await planSend((await describeSend([at('Proje')])).items)).unreadable, ['Proje/boru']);
    assert.deepEqual((await describeSend([at('Proje', 'boru')])).missing, [at('Proje', 'boru')]);
  }));

test('a Windows command line at its limit is known to be one', () => {
  const line = (n: number) => ['filex.exe', SEND_FLAG, ...Array.from({ length: n }, (_, i) => `C:\\Belgeler\\${'n'.repeat(80)}-${i}.txt`)];
  assert.equal(mayBeCut(line(200), 'win32'), false);
  assert.equal(mayBeCut(line(330), 'win32'), true);
  assert.equal(mayBeCut(line(5000), 'linux'), false);
});

// ── who has an entry ─────────────────────────────────────────────────

test('the installer, the running app on Linux, a switch on macOS, and nobody in a store or portable copy', () => {
  const base = { packaged: true, portable: false, testRun: false, channel: null } as const;
  assert.equal(sendMenuRouteFor({ ...base, platform: 'win32' }), 'installer');
  assert.equal(sendMenuRouteFor({ ...base, platform: 'linux' }), 'linux');
  assert.equal(sendMenuRouteFor({ ...base, platform: 'linux', channel: 'aur' }), 'linux');
  assert.equal(sendMenuRouteFor({ ...base, platform: 'darwin' }), 'mac');
  for (const no of [
    { platform: 'win32', channel: 'msstore' }, { platform: 'win32', portable: true }, { platform: 'linux', channel: 'snap' },
    { platform: 'linux', channel: 'flatpak' }, { platform: 'linux', testRun: true }, { platform: 'linux', packaged: false },
  ] as const) assert.equal(sendMenuRouteFor({ ...base, ...no }), 'none');
});

test('Windows: the installer writes the entry and "Send to", and the uninstaller removes both', () => {
  const nsh = read('build/installer.nsh');
  const install = nsh.slice(nsh.indexOf('!macro customInstall'), nsh.indexOf('!macro customUnInstall'));
  const uninstall = nsh.slice(nsh.indexOf('!macro customUnInstall'));
  const key = 'Software\\Classes\\AllFilesystemObjects\\shell\\${FILEX_SEND_VERB}';
  assert.ok(install.includes(`"${key}\\command" "" '"$INSTDIR\\\${APP_EXECUTABLE_FILENAME}" ${SEND_FLAG} "%1"'`));
  assert.ok(install.includes(`"MUIVerb" "${SEND_LABEL.en}"`));
  assert.ok(install.includes(`"MUIVerb" "${SEND_LABEL.tr}"`));
  assert.ok(install.includes(`CreateShortCut "$SENDTO\\filex.lnk" "$INSTDIR\\\${APP_EXECUTABLE_FILENAME}" "${SEND_FLAG}"`));
  assert.ok(uninstall.includes(`DeleteRegKey SHELL_CONTEXT "${key}"`));
  assert.ok(uninstall.includes('Delete "$SENDTO\\filex.lnk"'));
});

const ALL: FileManager[] = ['nautilus', 'nemo', 'thunar', 'kde', 'pcmanfm'];

test('Linux: one file per file manager, each hiding itself when the app is gone, all of them removed with the package', () => {
  const program = '/opt/filex File Manager/filex-app';
  const files = linuxMenuFiles(program, ALL, 'tr');
  assert.equal(files.length, 5);
  for (const f of files) {
    assert.ok(linuxMenuPaths().includes(f.rel), f.rel);
    assert.ok(f.body.includes(SEND_FLAG));
    assert.match(f.body, /^TryExec=|^Dependencies=|^\[ -x /m);
  }
  const kde = files.find((f) => f.rel.startsWith('kio/'))!;
  assert.equal(kde.mode & 0o111, 0o111, 'KDE runs only an executable one');
  assert.ok(kde.body.includes(`Exec="${program}" ${SEND_FLAG} %F`));
  assert.ok(kde.body.includes("Name[tr]=filex'e gönder"));
  assert.deepEqual(linuxMenuFiles(program, ['thunar'], 'en').map((f) => f.rel), ['Thunar/sendto/filex-send.desktop']);
  const tpl = read('build/linux/after-remove.tpl');
  for (const rel of linuxMenuPaths()) assert.ok(tpl.includes(rel), rel);
});

const hasSh = process.platform !== 'win32' && spawnSync('sh', ['-c', 'exit 0']).status === 0;

test('Linux: the GNOME Files script hands every name over whole, a relative one with its folder', { skip: !hasSh }, () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "filex-send-sh it's "));
  try {
    const program = path.join(dir, 'filex app');
    fs.writeFileSync(program, '#!/bin/sh\nfor a do printf "%s\\n" "$a"; done\n', { mode: 0o755 });
    const script = path.join(dir, 'menu');
    fs.writeFileSync(script, linuxMenuFiles(program, ['nautilus'], 'en')[0]!.body, { mode: 0o755 });
    const cwd = fs.realpathSync(dir);
    const out = execFileSync(script, ['-rf', 'iki kelime.txt', '/abs/x'], { cwd, encoding: 'utf8' });
    assert.deepEqual(out.trim().split('\n'), [SEND_FLAG, `${cwd}/-rf`, `${cwd}/iki kelime.txt`, '/abs/x']);
    fs.rmSync(program);
    assert.equal(spawnSync(script, ['x'], { cwd }).status, 0, 'nothing happens when the app is gone');
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('macOS: the Quick Action names the app it was written by, and removes only itself once that is gone', { skip: !hasSh }, () => {
  assert.equal(macAppBundle('/Applications/filex.app/Contents/MacOS/filex'), '/Applications/filex.app');
  assert.equal(macAppBundle('/usr/bin/filex'), null);
  const files = macServiceFiles("/Applications/A & B's.app", 'tr');
  assert.deepEqual(files.map((f) => f.rel), ['Contents/Info.plist', 'Contents/document.wflow']);
  assert.ok(files[0]!.body.includes("<string>filex'e gönder</string>"));
  assert.ok(files[1]!.body.includes('A &amp; B'));
  assert.ok(!/&(?!amp;|lt;|gt;)/.test(files[1]!.body), 'every ampersand is escaped');
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-send-mac-'));
  try {
    const services = path.join(home, 'Library', 'Services');
    fs.mkdirSync(path.join(services, 'Send to filex.workflow', 'Contents'), { recursive: true });
    fs.mkdirSync(path.join(services, 'Other.workflow'));
    const r = spawnSync('sh', ['-c', macServiceScript('/no/such/filex.app'), 'x', '/a'], { env: { ...process.env, HOME: home } });
    assert.equal(r.status, 0);
    assert.deepEqual(fs.readdirSync(services), ['Other.workflow']);
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
  }
});
