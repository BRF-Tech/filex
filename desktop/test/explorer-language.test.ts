// The explorer's language, kept for a start without the server.
//
// Run:  node --experimental-strip-types --test desktop/test/explorer-language.test.ts

import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import {
  asExplorerLanguage, forgetExplorerLanguage, forgetOtherLanguages, keepExplorerLanguage, keptExplorerLanguage,
} from '../src/explorer-language.ts';

const german = { code: 'de', label: 'Deutsch', rtl: false, strings: { 'offline.away': 'Weg' } };
const dana = { id: 'a1', serverUrl: 'https://one.test' };
const sam = { id: '../a2', serverUrl: 'https://one.test' };
const fresh = (): string => path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'filex-xlang-')), 'languages');

test('each account has its own, and it is the server’s it came from', () => {
  const dir = fresh();
  assert.equal(keptExplorerLanguage(dir, dana), null);
  keepExplorerLanguage(dir, dana, german);
  keepExplorerLanguage(dir, sam, { ...german, code: 'fr' });
  assert.deepEqual(keptExplorerLanguage(dir, dana), german);
  assert.equal(keptExplorerLanguage(dir, sam)?.code, 'fr');
  assert.equal(keptExplorerLanguage(dir, { ...dana, serverUrl: 'https://two.test' }), null);
  // An id is a name in no way: nothing is written beside the directory.
  assert.deepEqual(fs.readdirSync(path.dirname(dir)), ['languages']);
  assert.equal(fs.readdirSync(dir).length, 2);
});

test('a new answer replaces it, a language the explorer has itself drops it, and so does signing out', () => {
  const dir = fresh();
  keepExplorerLanguage(dir, dana, german);
  keepExplorerLanguage(dir, dana, { ...german, strings: { 'offline.away': 'Fort' } });
  assert.equal(keptExplorerLanguage(dir, dana)?.strings['offline.away'], 'Fort');
  keepExplorerLanguage(dir, dana, null);
  assert.deepEqual(fs.readdirSync(dir), []);
  forgetExplorerLanguage(dir, dana.id);
  keepExplorerLanguage(dir, dana, german);
  keepExplorerLanguage(dir, sam, german);
  forgetOtherLanguages(dir, [sam.id]);
  assert.equal(keptExplorerLanguage(dir, dana), null);
  assert.ok(keptExplorerLanguage(dir, sam));
  forgetOtherLanguages(path.join(dir, 'none'), []);
});

test('a file that cannot be used is no language', () => {
  const dir = fresh();
  keepExplorerLanguage(dir, dana, german);
  const file = path.join(dir, fs.readdirSync(dir)[0]!);
  for (const bad of ['', '{"server":', 'null', '[]', '7', '{"server":"https://one.test"}', '{"server":"https://one.test","code":"x y","strings":{"a":"b"}}', '{"server":"https://one.test","code":"de","strings":{"a":7}}']) {
    fs.writeFileSync(file, bad);
    assert.equal(keptExplorerLanguage(dir, dana), null, bad);
  }
  keepExplorerLanguage(dir, dana, german);
  assert.deepEqual(keptExplorerLanguage(dir, dana), german);
});

test('the window’s own words are not among them, nor a table far too large', () => {
  const strings = { 'offline.away': 'Weg', 'desktop.window.set.signout': 'OK', empty: ' ', n: 7 };
  assert.deepEqual(asExplorerLanguage({ code: 'DE', label: 7, rtl: 'yes', strings }), { code: 'de', label: '', rtl: false, strings: { 'offline.away': 'Weg' } });
  assert.equal(asExplorerLanguage({ code: 'de', strings: { a: 'x'.repeat(9 * 1024 * 1024) } }), null);
  assert.equal(asExplorerLanguage(null), null);
});
