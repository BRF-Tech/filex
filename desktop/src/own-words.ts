// The texts a language pack never changes: what a person agrees to (HTTP
// without encryption, a certificate nobody checked, deleting, which version of
// a document stays, a command to run in a terminal, where to type the password
// of an encrypted folder), with the buttons under it. A pack is a server's word: it must not be able to say "Cancel" on the
// button that deletes. The app has them in some languages itself
// (own-texts.ts); in any other they are in English.
//
// One list: pack-language.ts leaves them out of every pack, and
// scripts/desktop-texts.mjs out of the catalogue; a test asks for a decision
// when a text that looks like a question is new.

/** Catalogue keys without `desktop.`; `area.*` is every text of a table, `area.key*` every one that starts so. */
export const OWN_WORDS: readonly string[] = [
  'certificate.*',
  'dialog.cancel', 'open.cancel', 'open.ok',
  'dialog.http*',
  'dialog.unkeep*', 'dialog.discard*', 'dialog.odOff*',
  'dialog.media*', 'signin.keychain.snap*',
  'open.outside*', 'open.unsavedLeave*', 'open.draftStay',
  'unlock.*', 'drivenote.quit*', 'drivenote.send*', 'drivenote.syncAsk*',
  'drivenote.discard*', 'drivenote.readable*', 'window.drive.do.*',
  'window.set.signout', 'window.sync.held_*', 'window.sync.allow', 'window.od.remove',
];

export function isOwnWord(key: string): boolean {
  const name = key.replace(/^desktop\./, '');
  return OWN_WORDS.some((one) => (one.endsWith('*') ? name.startsWith(one.slice(0, -1)) : name.replace(/_(zero|one|two|few|many)$/, '') === one));
}
