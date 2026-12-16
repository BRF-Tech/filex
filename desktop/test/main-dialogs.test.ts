// The main process's questions and refusals in the Keep and sign-in flows,
// read from main.ts (the handlers need Electron, the rules do not).
//
// Run:  node --experimental-strip-types --test desktop/test/main-dialogs.test.ts

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const main = readFileSync(path.join(here, '..', 'src', 'main.ts'), 'utf8');

/** The body of one ipcMain.handle, up to the next handler. */
function handler(channel: string): string {
  const start = main.indexOf(`ipcMain.handle('${channel}'`);
  assert.ok(start >= 0, `no handler for ${channel}`);
  const next = main.indexOf('ipcMain.handle(', start + 1);
  return main.slice(start, next < 0 ? undefined : next);
}

/** The body of one top-level function, up to the next one. */
function fn(name: string): string {
  const start = main.search(new RegExp(`\\n(?:async )?function ${name}\\(`));
  assert.ok(start >= 0, `no function ${name}`);
  const next = main.slice(start + 1).search(/\n(?:async )?function |\n\/\*\*/);
  return main.slice(start, next < 0 ? undefined : start + 1 + next);
}

/** One entry of the SYNC_STRINGS table: [en, tr]. */
function syncString(key: string): [string, string] {
  const table = main.slice(main.indexOf('const SYNC_STRINGS: Bilingual = {'));
  const m = new RegExp(`\\n  ${key}: \\[\\s*'([^']+)',\\s*'([^']+)',?\\s*\\]`).exec(table);
  assert.ok(m, `SYNC_STRINGS.${key}`);
  return [m[1]!, m[2]!];
}

test('the HTTP question is asked with the async dialog, over the window that asked, with a hook of its own (#173)', () => {
  const begin = handler('auth:begin');
  assert.doesNotMatch(begin, /showMessageBoxSync/, 'a sync dialog freezes the main process and every IPC reply');
  assert.match(begin, /ipcMain\.handle\('auth:begin', async \(e,/);
  assert.match(begin, /await askHttpConsent\(server, BrowserWindow\.fromWebContents\(e\.sender\)\)/);
  const consent = fn('askHttpConsent');
  assert.match(consent, /askChoice\(/);
  assert.match(consent, /hook: 'FILEX_TEST_HTTP_CHOICE'/, 'the unkeep answer must never approve HTTP');
  assert.match(consent, /cancelId: 0/);
  const ask = fn('askChoice');
  assert.match(ask, /dialog\.showMessageBox\(parent, opts\)/);
  assert.doesNotMatch(ask, /showMessageBoxSync/);
});

test('keeping a parent takes in a child kept under another name, as before 0.69 (#483)', () => {
  const keep = handler('sync:keep');
  assert.doesNotMatch(keep, /keepNamedChild/);
  assert.doesNotMatch(main, /keepNamedChild/);
  assert.match(keep, /for \(const child of children\) \{\s*await removePair\(child\.id\);/);
});

test('the leaf of a kept own folder comes from the engine, and a folder there is taken over, not refused (#483)', () => {
  const keep = handler('sync:keep');
  assert.match(keep, /await keepMirror\(mirror, remote, acc\)/);
  assert.match(keep, /fs\.promises\.mkdir\(isFile \? path\.dirname\(local\) : local, \{ recursive: true \}\)/);
  assert.doesNotMatch(keep, /fs\.promises\.mkdir\(local\);/, 'an exclusive mkdir refuses the folder the engine chose to take over');
});

test('a Keep overtaken during the name lookup says so instead of returning quietly (#483)', () => {
  const keep = handler('sync:keep');
  const guard = keep.slice(keep.indexOf('await keepMirror('));
  assert.match(guard, /throw new Error\(syncText\('keepRaced'\)\)/);
  const [en, tr] = syncString('keepRaced');
  assert.ok(en && tr && en !== tr);
  assert.match(tr, /[ığüşöçİ]/, 'the Turkish text is written with Turkish letters');
});
