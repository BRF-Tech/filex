// The app's own texts from the server's language packs.
//
// Run:  node --experimental-strip-types --test desktop/test/pack-language.test.ts

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { desktopOwnTexts } from '../../scripts/desktop-texts.mjs';
import { OWN_LANGUAGES, ownTexts, withOwnTexts } from '../src/own-texts.ts';
import { OWN_WORDS, isOwnWord } from '../src/own-words.ts';
import { asLanguage, chooseLanguage, fits, readPackLanguage } from '../src/pack-language.ts';

const server = (packs: { code: string; rtl?: boolean }[], strings: Record<string, unknown> = {}) => {
  const asked: string[] = [];
  const read = async (path: string) => {
    asked.push(path);
    return path === '/api/public/branding' ? { ui_locales: packs } : { code: 'x', strings };
  };
  return { read, asked };
};

test('the account’s language, else the first of the computer’s the server has, else English', () => {
  assert.equal(chooseLanguage('de', ['tr-TR'], ['de']), 'de');
  assert.equal(chooseLanguage('', ['de-AT', 'en-US'], ['de']), 'de');
  assert.equal(chooseLanguage('', ['de-DE', 'tr-TR'], []), 'tr');
  assert.equal(chooseLanguage('', ['pt-PT'], ['pt-br']), 'pt-br');
  assert.equal(chooseLanguage('ja', ['ja-JP'], ['de']), 'en');
  // A language no pack carries any more: the computer's.
  assert.equal(chooseLanguage('de', ['tr-TR'], []), 'tr');
});

test('only the app’s own texts are kept, and only the ones that are translated', async () => {
  const { read, asked } = server([{ code: 'AR', rtl: true }], {
    'desktop.tray.quit': 'خروج', 'desktop.tray.open': '  ', 'desktop.window.x': 7, 'mobile.offline': 'x', 'common.save': 'x',
  });
  assert.deepEqual((await readPackLanguage(read, 'ar', ['en-US']))?.app, { code: 'ar', rtl: true, strings: { 'desktop.tray.quit': 'خروج' } });
  assert.deepEqual(asked, ['/api/public/branding', '/api/public/ui-locales/ar']);
});

test('a built-in language asks for no pack; a server that does not answer leaves the app as it is', async () => {
  const { read, asked } = server([{ code: 'de' }]);
  assert.deepEqual((await readPackLanguage(read, 'tr', []))?.app, { code: 'tr', rtl: false, strings: {} });
  assert.deepEqual(asked, ['/api/public/branding']);
  assert.equal(await readPackLanguage(async () => null, 'de', []), null);
  assert.equal(await readPackLanguage(async (p) => (p.endsWith('/de') ? null : { ui_locales: [{ code: 'de' }] }), 'de', []), null);
  // A server older than packs.
  assert.deepEqual((await readPackLanguage(async () => ({}), 'de', ['en-GB']))?.app, { code: 'en', rtl: false, strings: {} });
});

test('a kept language is read with the same care', () => {
  assert.deepEqual(asLanguage({ code: 'de', strings: { 'desktop.tray.quit': 'Beenden', evil: '<b>' } }), {
    code: 'de', rtl: false, strings: { 'desktop.tray.quit': 'Beenden' },
  });
  for (const bad of [null, undefined, {}, { code: 7 }, 'de']) assert.equal(asLanguage(bad), null);
});

test('every table of the main process is read with its area, and the windows get the pack', () => {
  const main = readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8');
  // ⚠ Red on the code before: the app's own texts were English or Turkish only.
  const areas = [...main.matchAll(/\bbilingual\('(\w+)', (\w+),/g)].map((m) => `${m[1]}=${m[2]}`);
  assert.deepEqual([...new Set(areas)].sort(), [
    'certificate=TLS_WORDS', 'dialog=SYNC_STRINGS', 'download=DOWNLOAD_STRINGS', 'drag=DRAG_ERROR_WORDS', 'drivenote=DRIVE_STRINGS', 'open=OPEN_WITH_STRINGS', 'store=STORE_STRINGS', 'tray=TRAY_STRINGS', 'unlock=UNLOCK_WORDS',
  ]);
  assert.match(main, /packStrings: spoken\(\)\.pack\?\.strings \?\? \{\}/);
  for (const [page, area] of [['app', 'window'], ['index', 'signin']]) {
    const html = readFileSync(new URL(`../ui/${page}.html`, import.meta.url), 'utf8');
    assert.ok(html.includes(`'desktop.${area}.' + key`), page);
    assert.match(html, /state\.packStrings/);
  }
});

test('a text without the names of the English one, or far longer, is not used', () => {
  assert.equal(fits('Weg', 'Move {name}'), false);
  assert.equal(fits('{name} weg', 'Move {name}'), true);
  assert.equal(fits('Eine Datei', '{n} files', 'one'), true);
  assert.equal(fits('Einige Dateien', '{n} files', 'few'), false);
  assert.equal(fits('x'.repeat(125), 'Cancel'), false);
  assert.equal(fits('x'.repeat(124), 'Cancel'), true);
});

test('no pack says what a person agrees to, nor hands over more than the app has to say', async () => {
  const own = ['desktop.dialog.httpAllow', 'desktop.dialog.discardButton', 'desktop.certificate.risk', 'desktop.open.cancel', 'desktop.window.sync.held_discard', 'desktop.window.set.signout_one'];
  for (const key of own) assert.equal(isOwnWord(key), true, key);
  const { read } = server([{ code: 'de' }, { code: 'x y' }], { ...Object.fromEntries(own.map((key) => [key, 'OK'])), 'desktop.tray.quit': 'Beenden' });
  assert.deepEqual((await readPackLanguage(read, 'de', []))?.app.strings, { 'desktop.tray.quit': 'Beenden' });
  const huge = server([{ code: 'de' }], Object.fromEntries(Array.from({ length: 300 }, (_, i) => [`desktop.tray.k${i}`, 'x'.repeat(1000)])));
  assert.deepEqual((await readPackLanguage(huge.read, 'de', []))?.app.strings, {});
  assert.equal(asLanguage({ code: 'x y', strings: {} }), null);
});

test('a new text that asks, deletes or warns is decided on: a pack’s, or the app’s own', () => {
  // Looked at, and a pack may say them: they report, explain, or lose nothing.
  const reports = ['window.boot.signed_out', 'window.set.signed_out', 'window.drive.err.tls', 'window.drive.note', 'window.drive.folders', 'window.drive.up.locked', 'window.drive.left.locked', 'window.drive.no.mas', 'drivenote.locked', 'drivenote.heldDetail', 'drivenote.syncHere', 'window.set.sync_note', 'window.set.other_copy_sub', 'window.set.other_copy_snap_sub',
    'window.set.portable_sub', 'window.set.portable_stuck', 'signin.wait.url_label', 'signin.wait.code_label',
    'tray.signedOutSuffix', 'dialog.signedOutTitle', 'dialog.odWhich', 'open.signedOutTitle', 'open.chooseMessage', 'open.draftLeaveMessage'].map((key) => `desktop.${key}`);
  const { en } = JSON.parse(readFileSync(new URL('../../web/src/locales/desktop.json', import.meta.url), 'utf8')) as { en: Record<string, string> };
  for (const [key, text] of Object.entries(en)) {
    assert.equal(isOwnWord(key), false, key);
    if (!/\?|sign(ed|ing)? out|delet|remov|discard|encrypt|certificate|verif/i.test(text)) continue;
    assert.ok(reports.includes(key), `${key} ("${text}"): a question or a warning a person acts on goes into src/own-words.ts; anything else into this test's list`);
  }
  assert.ok(OWN_WORDS.length > 10);
});

test('the app has every text of its own in each language it has them in, with the same names', () => {
  const en = desktopOwnTexts() as Record<string, string>;
  const names = (text: string): string[] => [...text.matchAll(/\{(\w+)\}/g)].map((m) => m[1]!).sort();
  assert.deepEqual([...OWN_LANGUAGES], ['de', 'es', 'fr']);
  for (const code of OWN_LANGUAGES) {
    const texts = ownTexts(code);
    assert.deepEqual(Object.keys(texts).sort(), Object.keys(en).sort(), code);
    for (const [key, text] of Object.entries(texts)) {
      assert.deepEqual(names(text), names(en[key]!), `${code} ${key}`);
      assert.equal(fits(text, en[key]!), true, `${code} ${key}`);
      assert.doesNotMatch(text, /[\u2013\u2014]/, `${code} ${key}`);
      assert.equal(text.split('\n').length, en[key]!.split('\n').length, `${code} ${key}`);
      if (key !== 'desktop.open.ok') assert.notEqual(text, en[key], `${code} ${key}`);
    }
  }
  for (const none of ['en', 'tr', 'pl', 'constructor']) assert.deepEqual(ownTexts(none), {}, none);
});

test('the app’s own texts stand over a pack’s, whatever it has', () => {
  const strings = { 'desktop.dialog.discardButton': 'Abbrechen', 'desktop.tray.quit': 'Beenden' };
  const german = withOwnTexts({ code: 'de-at', rtl: false, strings });
  assert.equal(german.strings['desktop.dialog.discardButton'], 'Von diesem Computer löschen');
  assert.equal(german.strings['desktop.tray.quit'], 'Beenden');
  assert.deepEqual(withOwnTexts({ code: 'pl', rtl: false, strings }).strings, strings);
  assert.match(readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8'), /pack: withOwnTexts\(pack\)/);
});
