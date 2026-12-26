// The Mac App Store copy: what it is recognised by, what it leaves out, and
// the folders it keeps access to.
//
// Run:  node --experimental-strip-types --test desktop/test/mas.test.ts

import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

import { defaultHandlerRoute, engineStateDir, masSandbox, storeChannel, storePageUrl, userHome } from '../src/channel.ts';
import { FolderAccess, foldersInUse, unusedBookmarks } from '../src/mas-folders.ts';
import { assocRouteFor } from '../src/os-assoc.ts';
import { machoArch, universalBinary } from '../scripts/lib/macho.mjs';

const ROOT = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = (rel: string) => fs.readFileSync(path.join(ROOT, rel), 'utf8').replace(/\r\n/g, '\n');
const { withoutKeys } = createRequire(import.meta.url)('../scripts/mas-plist.cjs') as {
  withoutKeys: (xml: string, keys: string[]) => string;
};

test('process.mas is what makes a Mac App Store copy, on macOS only', () => {
  assert.equal(storeChannel({ platform: 'darwin', mas: true, env: {} }), 'mas');
  assert.equal(storeChannel({ platform: 'darwin', env: {} }), null);
  assert.equal(storeChannel({ platform: 'linux', mas: true, env: {} }), null);
  assert.equal(masSandbox('mas'), true);
  for (const ch of [null, 'msstore', 'snap', 'flatpak', 'aur'] as const) assert.equal(masSandbox(ch), false);
});

test('the store page is the App Store: the updates page until the app has its number', () => {
  const ids = { msstore: '', mas: '', flatpak: 'a', snap: 'b', aur: 'c' };
  assert.equal(storePageUrl('mas', ids), 'macappstore://showUpdatesPage');
  assert.equal(storePageUrl('mas', { ...ids, mas: '1234567890' }), 'macappstore://apps.apple.com/app/id1234567890');
});

test('the home the person knows is not the container; the engine keeps its state in the container', () => {
  assert.equal(userHome('mas', {}, '/Users/ada/Library/Containers/sh.brf.filex.desktop/Data', '/Users/ada'), '/Users/ada');
  assert.equal(userHome(null, {}, '/Users/ada', '/elsewhere'), '/Users/ada');
  assert.equal(engineStateDir('mas', {}), null);
});

test('no document type is declared or offered', () => {
  assert.equal(
    assocRouteFor({ platform: 'darwin', channel: 'mas', packaged: true, portable: false, testRun: false, appImage: null }),
    'none',
  );
  assert.equal(
    assocRouteFor({ platform: 'darwin', channel: null, packaged: true, portable: false, testRun: false, appImage: null }),
    'build',
  );
  assert.equal(defaultHandlerRoute('darwin', 'mas'), 'manual');
});

test('Info.plist loses the keys it is told to, nested arrays and all, and nothing else', () => {
  const xml = [
    '<plist version="1.0">',
    '  <dict>',
    '    <key>CFBundleDocumentTypes</key>',
    '    <array>',
    '      <dict><key>CFBundleTypeExtensions</key><array><string>docx</string></array></dict>',
    '      <dict><key>X</key><array/></dict>',
    '    </array>',
    '    <key>CFBundleURLTypes</key>',
    '    <array><dict><key>CFBundleURLSchemes</key><array><string>filex</string></array></dict></array>',
    '    <key>SUFlag</key>',
    '    <true/>',
    '  </dict>',
    '</plist>',
  ].join('\n');
  const out = withoutKeys(xml, ['CFBundleDocumentTypes', 'SUFlag', 'Absent']);
  assert.ok(!out.includes('docx') && !out.includes('CFBundleDocumentTypes') && !out.includes('SUFlag'));
  assert.ok(out.includes('<string>filex</string>'));
  assert.equal(out.split('<array').length, 3);
  assert.equal((out.match(/<true\/>/g) ?? []).length, 0);
});

test('a folder is opened again at the next start, and a refused one is named', () => {
  const log: string[] = [];
  const access = new FolderAccess((b) => {
    if (b === 'bad') throw new Error('stale');
    log.push(`open ${b}`);
    return () => log.push(`close ${b}`);
  });
  assert.deepEqual(access.openAll({ '/Users/ada/Work': 'w', '/Volumes/usb': 'bad' }), ['/Volumes/usb']);
  assert.equal(access.takeNews(), false, 'no watcher runs yet at start');
  access.closeAll();
  assert.deepEqual(log, ['open w', 'close w']);
});

test('a folder picked while watchers run is news once; picking it again swaps the bookmark', () => {
  const log: string[] = [];
  const access = new FolderAccess((b) => (log.push(`open ${b}`), () => log.push(`close ${b}`)));
  let marks = access.add({}, '/Users/ada/Work', 'one');
  assert.equal(access.takeNews(), true);
  assert.equal(access.takeNews(), false);
  marks = access.add(marks, '/Users/ada/Work', 'two');
  assert.deepEqual(marks, { '/Users/ada/Work': 'two' });
  assert.deepEqual(log, ['open one', 'open two', 'close one'], 'the new one is open before the old one is let go');
  assert.deepEqual(access.drop(marks, ['/Users/ada/Work']), {});
  assert.equal(log.at(-1), 'close two');
});

test('a bookmark is kept while a pair, a single file or a filex folder is at or under it', () => {
  const marks = { '/Users/ada/Work': 'w', '/Users/ada/filex': 'f', '/Users/ada/Wor': 'x' };
  assert.deepEqual(unusedBookmarks(marks, ['/Users/ada/Work/plan.docx', '/Users/ada/filex']), ['/Users/ada/Wor']);
  assert.deepEqual(unusedBookmarks(marks, []), Object.keys(marks));
});

test('signing out and moving the filex folder let go of what only they used', () => {
  const marks = { '/Users/ada/Work': 'w', '/Users/ada/Old': 'o', '/Users/ada/New': 'n', '/Users/ada/Shared': 's' };
  const pairs = [
    { local: '/Users/ada/Work', account: 'gone' },
    { local: '/Users/ada/Shared/a', account: 'gone' },
    { local: '/Users/ada/Shared/b', account: 'here' },
  ];
  const used = foldersInUse(pairs, [{ id: 'here', syncRoot: '/Users/ada/New' }]);
  assert.deepEqual(unusedBookmarks(marks, used), ['/Users/ada/Work', '/Users/ada/Old']);
});

test('two Mach-O files become one universal binary, each at an aligned offset', () => {
  const thin = (cpu: number, sub: number, size: number) => {
    const b = Buffer.alloc(size, cpu & 0xff);
    b.writeUInt32LE(0xfeedfacf, 0);
    b.writeUInt32LE(cpu, 4);
    b.writeUInt32LE(sub, 8);
    return b;
  };
  const amd = thin(0x01000007, 3, 20_000);
  const arm = thin(0x0100000c, 0, 300);
  assert.equal(machoArch(amd), 'amd64');
  assert.equal(machoArch(arm), 'arm64');
  const fat = universalBinary([amd, arm]);
  assert.equal(fat.readUInt32BE(0), 0xcafebabe);
  assert.equal(fat.readUInt32BE(4), 2);
  assert.equal(machoArch(fat), 'universal');
  [amd, arm].forEach((slice, i) => {
    const at = 8 + i * 20;
    assert.equal(fat.readUInt32BE(at), slice.readUInt32LE(4));
    const offset = fat.readUInt32BE(at + 8);
    assert.equal(offset % 0x4000, 0);
    assert.equal(fat.readUInt32BE(at + 12), slice.length);
    assert.ok(fat.subarray(offset, offset + slice.length).equals(slice));
  });
  assert.throws(() => universalBinary([amd, amd]), /same architecture/);
  assert.throws(() => universalBinary([amd, Buffer.from('not mach-o at all')]), /Mach-O/);
});

test('the entitlements: a sandboxed app, and helpers that inherit it and ask for nothing else', () => {
  const keys = (f: string) => [...read(f).replace(/<!--[\s\S]*?-->/g, '').matchAll(/<key>([^<]+)<\/key>\s*<true\/>/g)].map((m) => m[1]);
  const app = keys('build/entitlements.mas.plist');
  for (const k of [
    'com.apple.security.app-sandbox',
    'com.apple.security.network.client',
    'com.apple.security.files.user-selected.read-write',
    'com.apple.security.files.bookmarks.app-scope',
  ]) {
    assert.ok(app.includes(k), k);
  }
  assert.ok(!app.some((k) => /temporary-exception|cs\./.test(k)), 'nothing App Review refuses');
  // ⚠ macOS ends a helper that has any sandbox entitlement beside these two.
  assert.deepEqual(keys('build/entitlements.mas.inherit.plist'), ['com.apple.security.app-sandbox', 'com.apple.security.inherit']);
});

test('the engine is given the bookmarks under the name it reads', () => {
  const go = read('../backend/internal/macfolders/macfolders.go');
  const name = /const Env = "([A-Z_]+)"/.exec(go)?.[1];
  assert.ok(name);
  assert.ok(read('src/sync.ts').includes(`{ ${name}: picked.join(',') }`));
});

test('the package is built on its own and never published', () => {
  const pkg = JSON.parse(read('package.json')) as { scripts: Record<string, string> };
  for (const s of ['dist:mas', 'dist:mas:unsigned', 'dist:mas:adhoc']) {
    assert.match(pkg.scripts[s], /--arch universal/, s);
    assert.match(pkg.scripts[s], /--universal/, s);
    assert.match(pkg.scripts[s], /--publish never/, s);
  }
  assert.match(pkg.scripts['dist:mas:unsigned'], /-c\.mas\.identity=null/);
  assert.ok(!/\bmas\b/.test(pkg.scripts['dist:mac']));
  const yml = read('electron-builder.yml');
  const mac = /^mac:\n([\s\S]*?)^\S/m.exec(yml)?.[1] ?? '';
  assert.ok(!/^\s+- mas/m.test(mac), 'the dmg build must not also build the store package');
  assert.match(yml, /^mas:\n[\s\S]*?entitlements: build\/entitlements\.mas\.plist/m);
});
