// The app's own texts in a language the server's language packs add.
//
// The window, the tray, the dialogs and the notifications carry English and
// Turkish in their own tables. A pack translates them too (`desktop.*`, filex's
// catalogue web/src/locales/desktop.json): the main process reads the pack of
// the language the app speaks, keeps it on this computer for a start without
// the server, and hands it to the windows with their state.
//
// The language is the account's (src/account-locale.ts); an account without
// one follows this computer's list, as the file list in the window does.
//
// A pack is the server's word, not the app's: what a person agrees to is never
// taken from it (own-words.ts), and a text that leaves out a `{name}` the
// English one gives, or is far longer, is not used (`fits`).
//
// ⚠ No `electron` import, so node:test can drive it.

import { isOwnWord } from './own-words.ts';

/** A language as a server's pack says it. No strings: the app draws its own two. */
export interface PackLanguage {
  code: string;
  rtl: boolean;
  /** `desktop.<area>.<key>` → text. */
  strings: Readonly<Record<string, string>>;
}

const BUILT_IN = ['en', 'tr'];
/** All of a pack's texts for the app together, in characters: several times what the app has to say. */
const MOST = 256 * 1024;

/** The offered language that serves this tag, or '' ("de-AT" by "de", "pt" by "pt-br"). */
function served(tag: string, offered: readonly string[]): string {
  const want = tag.trim().toLowerCase().replaceAll('_', '-');
  if (!want) return '';
  const primary = want.split('-')[0]!;
  if (offered.includes(want)) return want;
  if (offered.includes(primary)) return primary;
  return offered.find((code) => code.startsWith(`${primary}-`)) ?? '';
}

/** The first of the account's language and this computer's that is offered, else English. */
export function chooseLanguage(account: string, system: readonly string[], packs: readonly string[]): string {
  for (const tag of [account, ...system]) {
    const code = served(tag, [...BUILT_IN, ...packs]);
    if (code) return code;
  }
  return 'en';
}

/** The app's own texts among a pack's; an empty one is not translated yet. */
function ownTexts(all: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  let size = 0;
  for (const [key, text] of Object.entries((all ?? {}) as Record<string, unknown>)) {
    if (!/^desktop(\.\w+)+$/.test(key) || typeof text !== 'string' || !text.trim() || isOwnWord(key)) continue;
    size += key.length + text.length;
    if (size > MOST) return {};
    out[key] = text;
  }
  return out;
}

/** The tag in small letters, '' when it is none: Intl throws on such a one. */
export function languageTag(code: unknown): string {
  if (typeof code !== 'string') return '';
  try {
    return Intl.getCanonicalLocales(code.trim().replaceAll('_', '-'))[0]?.toLowerCase() ?? '';
  } catch {
    return '';
  }
}

/**
 * Whether a pack's text may stand for this English one. `form` is its plural
 * form: "one file" and "two files" may say the number in words. ⚠ ui/app.html
 * and ui/index.html have the same rule for their own tables.
 */
export function fits(text: string, english: string, form = ''): boolean {
  if (text.length > english.length * 4 + 100) return false;
  const inWords = ['zero', 'one', 'two'].includes(form);
  return [...english.matchAll(/\{(\w+)\}/g)].every(([name]) => text.includes(name) || (inWords && name === '{n}'));
}

/** A stored language as it can be used; null for anything else. */
export function asLanguage(kept: unknown): PackLanguage | null {
  const one = kept as Partial<PackLanguage> | null | undefined;
  const code = languageTag(one?.code);
  if (!one || !code) return null;
  return { code, rtl: one.rtl === true, strings: ownTexts(one.strings) };
}

/** A server's answer: what the app says itself, and the pack's row and whole table for the explorer (null: it has the language). */
export interface ServerLanguage {
  app: PackLanguage;
  pack: { code: string; label: unknown; rtl: boolean; strings: unknown } | null;
}

/**
 * The language to speak with an account, with the pack's texts for the app.
 * `read` answers a path's JSON, null when the server did not: the answer is
 * null too then, and the app goes on with what it has.
 */
export async function readPackLanguage(
  read: (path: string) => Promise<unknown>,
  account: string,
  system: readonly string[],
): Promise<ServerLanguage | null> {
  const branding = (await read('/api/public/branding')) as { ui_locales?: unknown } | null;
  if (!branding) return null;
  const packs = (Array.isArray(branding.ui_locales) ? (branding.ui_locales as { code?: unknown; label?: unknown; rtl?: unknown }[]) : [])
    .map((row) => ({ code: languageTag(row?.code), label: row?.label, rtl: row?.rtl === true }))
    .filter((row) => row.code);
  const code = chooseLanguage(account, system, packs.map((p) => p.code));
  const pack = packs.find((p) => p.code === code);
  if (!pack) return { app: { code, rtl: false, strings: {} }, pack: null };
  const answer = (await read(`/api/public/ui-locales/${encodeURIComponent(code)}`)) as { strings?: unknown } | null;
  if (!answer) return null;
  return { app: { code, rtl: pack.rtl, strings: ownTexts(answer.strings) }, pack: { ...pack, strings: answer.strings } };
}
