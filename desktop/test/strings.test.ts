// The main process's own two-language strings: tray, native dialogs,
// notifications.
//
// Run:  node --experimental-strip-types --test desktop/test/strings.test.ts

import assert from 'node:assert/strict';
import test from 'node:test';

import { bilingual } from '../src/strings.ts';

const TABLE = {
  moved: ['Moved {name} to {where}', '{name}, {where} konumuna taşındı'],
  twice: ['{n} of {n}', '{n} / {n}'],
} as const;

// ⚠ This was written four times in main.ts — trayText, syncText, openText and
// a downloadText that PR #68 added — one per table, identical but for it.
test('one string, in the chosen language, with its placeholders filled', () => {
  assert.equal(bilingual('demo', TABLE, 'moved', { own: 'en' }, { name: 'a.txt', where: 'D:' }), 'Moved a.txt to D:');
  assert.equal(bilingual('demo', TABLE, 'moved', { own: 'tr' }, { name: 'a.txt', where: 'D:' }), 'a.txt, D: konumuna taşındı');
  assert.equal(bilingual('demo', TABLE, 'twice', { own: 'en' }, { n: '3' }), '3 of 3', 'every occurrence is filled');
  assert.equal(bilingual('demo', TABLE, 'moved', { own: 'en' }), 'Moved {name} to {where}', 'no values: the template as it is');
});

test('a key the table does not have is said as the key, not a crash in the middle of a menu', () => {
  assert.equal(bilingual('demo', TABLE, 'nope', { own: 'tr' }), 'nope');
});

test('a language pack’s text comes first; what it lacks is English, not the last language', () => {
  const pack = {
    code: 'pl',
    rtl: false,
    strings: { 'desktop.demo.twice': '{n} z {n}', 'desktop.demo.twice_few': '{n} (kilka)', 'desktop.demo.os_storage': 'magazyn' },
  };
  const lang = { own: 'en', pack } as const;
  assert.equal(bilingual('demo', TABLE, 'twice', lang, { n: '7' }), '7 z 7');
  assert.equal(bilingual('demo', TABLE, 'twice', lang, { n: '3' }), '3 (kilka)', 'the plural form of the number');
  assert.equal(bilingual('demo', TABLE, 'moved', lang, { name: 'a', where: 'b' }), 'Moved a to b');
  assert.equal(bilingual('demo', { 'os-storage': ['storage', 'depo'] }, 'os-storage', lang), 'magazyn');
  assert.equal(bilingual('other', TABLE, 'twice', lang, { n: '7' }), '7 of 7', 'another table’s key');
});
