// The explorer's language, kept for a start without the server.
//
// The explorer draws what a language pack says, and reads it from the server.
// With the server away the window opens on the folders kept on this computer,
// and would say so in English to somebody whose filex is in German. So each
// account's last table is kept here: one file an account, replaced whole when
// the server says another, gone with the account or its language.
//
// ⚠ Nothing here may stop the window from opening: a file that is missing,
// damaged or another server's is no language, and the explorer opens in the
// two it draws itself.

import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

import { languageTag } from './pack-language.ts';

/** A language as the explorer registers it (core lib/uiLocales registerLocale). */
export interface ExplorerLanguage {
  code: string;
  label: string;
  rtl: boolean;
  strings: Record<string, string>;
}

/** What names an account's file and what must still be true of it. */
export interface LanguageOwner {
  id: string;
  serverUrl: string;
}

/** All of a table together, in characters: several times a complete language. */
const MOST = 8 * 1024 * 1024;

const nameOf = (id: string): string => `${createHash('sha256').update(id).digest('hex').slice(0, 32)}.json`;

/** A table as it can be used; null for anything else. */
export function asExplorerLanguage(raw: unknown): ExplorerLanguage | null {
  const one = raw as Partial<ExplorerLanguage> | null | undefined;
  const code = languageTag(one?.code);
  if (!one || !code || !one.strings || typeof one.strings !== 'object') return null;
  const strings: Record<string, string> = {};
  let size = 0;
  for (const [key, text] of Object.entries(one.strings as Record<string, unknown>)) {
    // The window's own words are the app's to keep (pack-language.ts).
    if (typeof text !== 'string' || !text.trim() || key.startsWith('desktop.')) continue;
    size += key.length + text.length;
    if (size > MOST) return null;
    strings[key] = text;
  }
  if (!Object.keys(strings).length) return null;
  return { code, label: typeof one.label === 'string' ? one.label : '', rtl: one.rtl === true, strings };
}

/** What was kept for this account on this server, or null. */
export function keptExplorerLanguage(dir: string, acc: LanguageOwner): ExplorerLanguage | null {
  try {
    const kept = JSON.parse(fs.readFileSync(path.join(dir, nameOf(acc.id)), 'utf8')) as { server?: unknown } | null;
    return kept?.server === acc.serverUrl ? asExplorerLanguage(kept) : null;
  } catch {
    return null;
  }
}

/** Keep the account's table; null (a language the explorer has itself) drops the one there. */
export function keepExplorerLanguage(dir: string, acc: LanguageOwner, language: ExplorerLanguage | null): void {
  if (!language) return forgetExplorerLanguage(dir, acc.id);
  const file = path.join(dir, nameOf(acc.id));
  const body = JSON.stringify({ server: acc.serverUrl, ...language });
  let before = '';
  try {
    before = fs.readFileSync(file, 'utf8');
  } catch {
    /* none yet */
  }
  if (before === body) return;
  fs.mkdirSync(dir, { recursive: true });
  // Beside it and then over it: a stop in between leaves the old one whole.
  const next = `${file}.new`;
  fs.writeFileSync(next, body);
  fs.renameSync(next, file);
}

export function forgetExplorerLanguage(dir: string, id: string): void {
  fs.rmSync(path.join(dir, nameOf(id)), { force: true });
}

/** At start: the files of accounts that are not on this computer any more. */
export function forgetOtherLanguages(dir: string, ids: readonly string[]): void {
  const ours = new Set(ids.map(nameOf));
  let there: string[] = [];
  try {
    there = fs.readdirSync(dir);
  } catch {
    return;
  }
  for (const name of there) {
    if (/^[0-9a-f]{32}\.json(\.new)?$/.test(name) && !ours.has(name)) fs.rmSync(path.join(dir, name), { force: true });
  }
}
