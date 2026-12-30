// The camera: for filex's own page, never for a frame in it.
//
// Run:  node --experimental-strip-types --test desktop/test/permissions.test.ts

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

import { mayUseCamera } from '../src/permissions.ts';

const ROOT = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = (rel: string) => fs.readFileSync(path.join(ROOT, rel), 'utf8').replace(/\r\n/g, '\n');

const OWN = 'app://filex';
const SERVERS = ['https://files.example.com', 'http://10.0.0.5:5212/filex'];
const may = (url: string | undefined, mainFrame = true, media: string[] = ['video']) => mayUseCamera({ url, mainFrame, media }, OWN, SERVERS);

test('the window and a document window of a signed-in server', () => {
  assert.equal(may('app://filex/'), true);
  assert.equal(may('app://filex'), true, 'a check may carry the origin alone');
  assert.equal(may('https://files.example.com/files/edit?path=a'), true);
  assert.equal(may('http://10.0.0.5:5212/files/edit'), true);
});

test('never a frame, whatever address it says', () => {
  for (const url of ['app://filex/', 'https://files.example.com/api/plugins/x/ui/index.html', 'about:srcdoc', 'null', '']) {
    assert.equal(may(url, false), false, url);
  }
});

test('no other page, and no page that cannot be named', () => {
  for (const url of [
    'app://shell/', 'app://filex.example.com/', 'https://files.example.com.evil.test/', 'http://files.example.com/',
    'https://files.example.com:8443/', 'http://10.0.0.5/', 'data:text/html,x', 'about:blank', '', undefined,
  ]) {
    assert.equal(may(url), false, String(url));
  }
});

test('pictures only: no sound, and nothing unsaid', () => {
  for (const media of [['audio'], ['video', 'audio'], ['unknown'], []]) assert.equal(may('app://filex/', true, media), false, media.join());
});

test('both questions of Chromium are answered here, before a window opens', () => {
  const main = read('src/main.ts');
  assert.match(main, /setPermissionCheckHandler\(/);
  assert.match(main, /setPermissionRequestHandler\(/);
  assert.ok(main.indexOf('    installPermissions();\n') > 0, 'called at start');
});

test('macOS: the reason in both languages, and the entitlement in both packages', () => {
  const yml = read('electron-builder.yml');
  const mac = /^mac:\n([\s\S]*?)^\S/m.exec(yml)?.[1] ?? '';
  assert.match(mac, /^ {2}extendInfo:\n {4}NSCameraUsageDescription: \S.+$/m);
  // The drive filex attaches is a network volume to macOS: unexplained, the question names no reason.
  assert.match(mac, /^ {4}NSNetworkVolumesUsageDescription: \S.+$/m);
  assert.match(read('build/mac/tr.lproj/InfoPlist.strings'), /^"NSNetworkVolumesUsageDescription" = "[^"]+";$/m);
  assert.match(mac, /from: build\/mac\/tr\.lproj\n\s+to: tr\.lproj/);
  assert.match(read('build/mac/tr.lproj/InfoPlist.strings'), /^"NSCameraUsageDescription" = "[^"]+";$/m);
  assert.match(mac, /entitlements: build\/entitlements\.mac\.plist/);
  for (const f of ['build/entitlements.mac.plist', 'build/entitlements.mas.plist']) {
    assert.match(read(f), /<key>com\.apple\.security\.device\.camera<\/key>\s*<true\/>/, f);
    assert.doesNotMatch(read(f), /audio-input|microphone/, f);
  }
});
