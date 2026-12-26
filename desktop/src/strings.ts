// The main process's own two-language strings — the tray menu, native dialogs,
// notifications: what the window's catalogue cannot draw. Each table lives
// beside the code that says it (main.ts TRAY_STRINGS, SYNC_STRINGS, …); the
// one way of reading them is here.
//
// ⚠ No `electron` import, so node:test can drive it.

import { fits, type PackLanguage } from './pack-language.ts';

/** key → [English, Turkish] */
export type Bilingual = Readonly<Record<string, readonly [en: string, tr: string]>>;

/**
 * The key a pack translates an own text by. The tables' keys may hold a dash
 * or a colon (`keychain.os-storage`); a catalogue key may not.
 */
export function packKey(area: string, key: string): string {
  return `desktop.${area}.${key.replace(/[^\w.]/g, '_')}`;
}

/** A pack's text for a catalogue key, where it fits the English one: in the plural form of its number, `<key>_few`, where the pack has one. */
function packText(pack: PackLanguage, key: string, english: string, vars: Readonly<Record<string, string>>): string | undefined {
  const n = vars.n === undefined || vars.n.trim() === '' ? NaN : Number(vars.n);
  const form = Number.isNaN(n) ? '' : new Intl.PluralRules(pack.code).select(n);
  const own = form ? pack.strings[`${key}_${form}`] : undefined;
  if (own && fits(own, english, form)) return own;
  const plain = pack.strings[key];
  return plain && fits(plain, english) ? plain : undefined;
}

/**
 * One string of `table` in `locale`, every `{name}` filled from `vars`.
 *
 * ⚠ One reader for every table: main.ts had it four times over — trayText,
 * syncText, openText and a downloadText — identical but for the table. A key
 * the table lacks is said as the key rather than thrown in the middle of
 * building a menu.
 *
 * `area` names the table in filex's catalogue (`desktop.<area>.<key>`,
 * scripts/desktop-texts.mjs): a language pack's text for it comes first, and a
 * pack that has some of the app's texts leaves the others in English.
 */
export function bilingual(
  area: string,
  table: Bilingual,
  key: string,
  lang: { own: 'en' | 'tr'; pack?: PackLanguage | null },
  vars: Readonly<Record<string, string>> = {},
): string {
  const pair = table[key];
  const raw = (lang.pack && pair ? packText(lang.pack, packKey(area, key), pair[0], vars) : undefined) ?? (pair ? (lang.own === 'tr' ? pair[1] : pair[0]) : key);
  return Object.entries(vars).reduce<string>((acc, [k, v]) => acc.replaceAll(`{${k}}`, v), raw);
}

/** Why dragged files could not be put where they were dropped, by code
 *  (drag-policy.ts DRAG_ERROR_CODES), for a notification. The explorer words
 *  the same codes for its own line (core `dragout.error.*`). */
export const DRAG_ERROR_WORDS: Bilingual = {
  too_large: ['it is larger than 4 GB', '4 GB\'tan büyük'],
  too_many_files: ['the folder holds too many files for one ZIP', 'klasörde tek bir ZIP için fazla dosya var'],
  unreachable: ['the server could not be reached', 'sunucuya ulaşılamadı'],
  no_access: ['you may not download it', 'indirme izniniz yok'],
  gone: ['it is no longer on the server', 'artık sunucuda değil'],
  busy: ['the server is still preparing it; try again in a moment', 'sunucu dosyayı hâlâ hazırlıyor; birazdan yeniden deneyin'],
  disk_full: ['this computer\'s disk is full', 'bu bilgisayarın diski dolu'],
  not_written: ['it could not be written there', 'oraya yazılamadı'],
  failed: ['the download did not complete', 'indirme tamamlanmadı'],
};
