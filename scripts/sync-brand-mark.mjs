#!/usr/bin/env node
// The filex mark, copied from its one home (packages/core LogoMark.vue) into
// the places that cannot import it: the server's own pages, the desktop
// window, the site, the favicon.
//
//   node scripts/sync-brand-mark.mjs           writes the copies
//   node scripts/sync-brand-mark.mjs --check   exits 1 when one differs
//
// A copy is the two <path>s after the mark's <rect> in a 32 x 32 viewBox; the
// rect, its colour and its corners stay the place's own. docs/logo.png and
// site/assets/social-preview.png are pictures of it: take them again after a
// change (docs/CONTRIBUTING.md, "The mark").
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
export const HOME = 'packages/core/src/components/LogoMark.vue';
export const COPIES = [
  'backend/internal/templates/render.go',
  'desktop/ui/app.html',
  'desktop/ui/index.html',
  'site/index.html',
  'site/social-preview.src.html',
  'web/public/favicon.svg',
];

/** The copies this checkout has: the public repository is without `site/`. */
export function copiesIn(root = ROOT) {
  return COPIES.filter((file) => !file.startsWith('site/') || fs.existsSync(path.join(root, 'site')));
}

/** The mark's two shapes, one line each. */
export function shapes(vue) {
  const found = [...vue.matchAll(/<path\s([\s\S]*?)\/>/g)].map((m) => `<path ${m[1].trim().replace(/\s*\n\s*/g, ' ')}/>`);
  if (found.length !== 2) throw new Error(`${HOME}: ${found.length} <path>s, not 2`);
  return found.join('');
}

// The rect of a 32 x 32 mark, in the three ways a copy is written: markup, a
// quoted JavaScript string per line, a data: address.
const MARKUP = /(<rect width="32" height="32"[^>]*>)(\s*<path [^>]*>){2}/g;
const SCRIPT = /('<rect width="32" height="32"[^\n]*' \+\n)(\s*)'<path [\s\S]*?<\/svg>';/g;
const ADDRESS = /(%3Crect width='32' height='32'.*?%3E)(%3Cpath .*?%3E){2}/g;

/** `text` with every mark in it drawn as `drawn`, and how many there were. */
export function withMark(text, drawn) {
  let count = 0;
  const [folder, letters] = drawn.split(/(?<=\/>)/);
  const out = text
    .replace(SCRIPT, (_, rect, indent) => {
      count += 1;
      return `${rect}${indent}'${folder}' +\n${indent}'${letters}</svg>';`;
    })
    .replace(MARKUP, (_, rect) => {
      count += 1;
      return `${rect}${drawn}`;
    })
    .replace(ADDRESS, (_, rect) => {
      count += 1;
      return `${rect}${drawn.replaceAll('"', "'").replaceAll('<', '%3C').replaceAll('>', '%3E').replaceAll('#', '%23')}`;
    });
  return { out, count };
}

/** The copies that differ from the home; written when `write`. */
export function syncMark(root = ROOT, { write = false } = {}) {
  const drawn = shapes(fs.readFileSync(path.join(root, HOME), 'utf8').replace(/\r\n/g, '\n'));
  const differ = [];
  for (const file of copiesIn(root)) {
    const at = path.join(root, file);
    const text = fs.readFileSync(at, 'utf8');
    const { out, count } = withMark(text, drawn);
    if (!count) throw new Error(`${file}: no mark in it`);
    if (out === text) continue;
    differ.push(file);
    if (write) fs.writeFileSync(at, out);
  }
  return differ;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const check = process.argv.includes('--check');
  const differ = syncMark(ROOT, { write: !check });
  console.log(differ.length ? `${check ? 'differ' : 'written'}: ${differ.join(', ')}` : 'every copy is the mark');
  if (check && differ.length) process.exit(1);
}
