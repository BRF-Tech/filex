// afterPack: Info.plist of the Mac App Store package.
//
// The store copy does not open documents from Finder ("Open with filex"): the
// sandbox opens the one file to it, not the folder around it, and writing an
// edit back safely needs a second file beside the document. So the package
// must not offer to: the document types `mac.fileAssociations` declares are
// taken out. electron-builder has no setting for it - `mas:` inherits the
// list and lists are joined, not replaced (platformPackager.fileAssociations).
//
// ⚠ CommonJS, like every hook here (see after-pack.cjs).
'use strict';

const fs = require('node:fs');
const path = require('node:path');

/** The XML plist without those top-level keys and their values. */
function withoutKeys(xml, keys) {
  let out = xml;
  for (const key of keys) {
    const at = out.indexOf(`<key>${key}</key>`);
    if (at < 0) continue;
    const tag = /<(\/?)([a-z]+)[^>]*?(\/?)>/g;
    tag.lastIndex = at + `<key>${key}</key>`.length;
    let depth = 0;
    let end = -1;
    for (let m = tag.exec(out); m; m = tag.exec(out)) {
      if (m[1]) depth -= 1;
      else if (!m[3]) depth += 1;
      if (depth === 0) {
        end = tag.lastIndex;
        break;
      }
    }
    if (end < 0) throw new Error(`Info.plist: the value of ${key} has no end`);
    const lineStart = out.lastIndexOf('\n', at) + 1;
    const from = out.slice(lineStart, at).trim() === '' ? lineStart : at;
    out = out.slice(0, from) + out.slice(end).replace(/^[ \t]*\n/, '');
  }
  return out;
}

module.exports = async function masPlist(context) {
  if (context.electronPlatformName !== 'mas') return;
  const app = `${context.packager.appInfo.productFilename}.app`;
  const file = path.join(context.appOutDir, app, 'Contents', 'Info.plist');
  const xml = fs.readFileSync(file, 'utf8');
  if (!xml.trimStart().startsWith('<?xml')) throw new Error(`${file} is not an XML plist`);
  const next = withoutKeys(xml, ['CFBundleDocumentTypes', 'UTExportedTypeDeclarations', 'UTImportedTypeDeclarations']);
  fs.writeFileSync(file, next);
  console.log('  • Mac App Store: document types left out of Info.plist');
};
module.exports.withoutKeys = withoutKeys;
