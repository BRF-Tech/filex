#!/usr/bin/env node
// The desktop app's own texts for the language pack catalogue, read from the
// tables that draw them, English beside Turkish, in desktop/src and
// desktop/ui.
//
//   node scripts/desktop-texts.mjs           writes web/src/locales/desktop.json
//   node scripts/desktop-texts.mjs --check   exits 1 when it is not up to date
//
// Without the texts no pack may change (desktop/src/own-words.ts).
//
// A key is `desktop.<area>.<key>`, what a
// catalogue key may not hold an underscore: the
// app looks a pack's text up by the same name (desktop/src/strings.ts packKey).
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
export const TARGET = 'web/src/locales/desktop.json';

/** area → the table: its file and how it starts. */
export const TABLES = {
  window: ['desktop/ui/app.html', 'const STRINGS = {'],
  signin: ['desktop/ui/index.html', 'const STRINGS = {'],
  unlock: ['desktop/src/unlock-words.ts', 'const UNLOCK_WORDS: Bilingual = {'],
  drivenote: ['desktop/src/main.ts', 'const DRIVE_STRINGS: Bilingual = {'],
  tray: ['desktop/src/main.ts', 'const TRAY_STRINGS: Bilingual = {'],
  dialog: ['desktop/src/main.ts', 'const SYNC_STRINGS: Bilingual = {'],
  open: ['desktop/src/main.ts', 'const OPEN_WITH_STRINGS: Bilingual = {'],
  download: ['desktop/src/main.ts', 'const DOWNLOAD_STRINGS: Bilingual = {'],
  drag: ['desktop/src/strings.ts', 'const DRAG_ERROR_WORDS: Bilingual = {'],
  store: ['desktop/src/main.ts', 'const STORE_STRINGS: Bilingual = {'],
  certificate: ['desktop/src/tls-trust.ts', 'const TLS_WORDS: Bilingual = {'],
};

/** The texts no pack may change: they are not in the catalogue. */
function ownWords(root) {
  const list = fs.readFileSync(path.join(root, 'desktop/src/own-words.ts'), 'utf8').split('OWN_WORDS: readonly string[] = [')[1].split('];')[0];
  return [...list.matchAll(/'([^']+)'/g)].map((m) => m[1]);
}

/** A table's literal, key → [English, Turkish]: it ends at the first brace on the indentation it starts at. */
function table(root, file, start) {
  const text = fs.readFileSync(path.join(root, file), 'utf8').replace(/\r\n/g, '\n');
  const at = text.indexOf(start);
  if (at < 0) throw new Error(`${file}: no \`${start}\``);
  const indent = /^ */.exec(text.slice(text.lastIndexOf('\n', at) + 1))[0];
  const open = text.indexOf('{', at);
  const close = text.indexOf(`\n${indent}};`, open);
  if (close < 0) throw new Error(`${file}: the end of \`${start}\` was not found`);
  return new Function(`return ${text.slice(open, close)}\n};`)();
}

/** The texts of own-words.ts, in English. */
export function desktopOwnTexts(root = ROOT) {
  return read(root).kept;
}

/** The file's text. */
export function desktopTexts(root = ROOT) {
  const { en, tr } = read(root);
  return `${JSON.stringify({ en, tr }, null, 2)}\n`;
}

function read(root) {
  const kept = {};
  const en = {};
  const tr = {};
  const own = ownWords(root);
  const used = new Set();
  for (const [area, [file, start]] of Object.entries(TABLES)) {
    for (const [key, pair] of Object.entries(table(root, file, start))) {
      const name = `desktop.${area}.${key.replace(/[^\w.]/g, '_')}`;
      const mine = own.find((one) => (one.endsWith('*') ? name.slice(8).startsWith(one.slice(0, -1)) : name.slice(8) === one));
      if (mine) {
        used.add(mine);
        kept[name] = pair[0];
        continue;
      }
      if (name in en) throw new Error(`${name} is there twice`);
      [en[name], tr[name]] = pair;
    }
  }
  const gone = own.filter((one) => !used.has(one));
  if (gone.length) throw new Error(`desktop/src/own-words.ts: no text for ${gone.join(', ')}`);
  return { en, tr, kept };
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const file = path.join(ROOT, TARGET);
  const now = desktopTexts();
  const same = fs.existsSync(file) && fs.readFileSync(file, 'utf8').replace(/\r\n/g, '\n') === now;
  if (process.argv.includes('--check')) {
    console.log(same ? 'up to date' : `${TARGET} is not up to date: node scripts/desktop-texts.mjs`);
    process.exit(same ? 0 : 1);
  }
  if (!same) fs.writeFileSync(file, now);
  console.log(`${Object.keys(JSON.parse(now).en).length} texts in ${TARGET}`);
}
