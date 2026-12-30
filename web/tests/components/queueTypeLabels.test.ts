// Admin → Queue names a job's type in words (`queue.type.*`), but only the
// types listed in Queue.vue's QUEUE_TYPES; any other type is printed as the
// handler's id. The 0.69 text recognition job (`content_ocr`) shipped in the
// backend without a line there, so the Turkish panel showed `content_ocr`.
// This file reads the queue package's job types and fails when one has no
// place in the list or no words in either language.
import { describe, expect, it } from 'vitest';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const here = path.dirname(fileURLToPath(import.meta.url));
const QUEUE_DIR = path.resolve(here, '../../../backend/internal/queue');
const QUEUE_VIEW = path.resolve(here, '../../src/views/Queue.vue');

/** Every `Type<Name> = "<type>"` the queue package declares outside its tests. */
function backendTypes(): string[] {
  const out = new Set<string>();
  for (const f of fs.readdirSync(QUEUE_DIR)) {
    if (!f.endsWith('.go') || f.endsWith('_test.go')) continue;
    const src = fs.readFileSync(path.join(QUEUE_DIR, f), 'utf8');
    const re = /\bType[A-Z][A-Za-z]*\s*=\s*"([a-z0-9_]+)"/g;
    for (let m = re.exec(src); m; m = re.exec(src)) out.add(m[1]);
  }
  return [...out].sort();
}

/** The names in Queue.vue's `const QUEUE_TYPES = [ ... ]`. */
function viewTypes(): string[] {
  const src = fs.readFileSync(QUEUE_VIEW, 'utf8');
  const block = /const QUEUE_TYPES = \[([\s\S]*?)\]/.exec(src);
  if (!block) return [];
  return [...block[1].matchAll(/'([a-z0-9_]+)'/g)].map((m) => m[1]);
}

const typeWords: Record<'en' | 'tr', Record<string, string>> = {
  en: en.queue.type,
  tr: tr.queue.type,
};

describe('queue job types in Admin → Background jobs', () => {
  const backend = backendTypes();
  const listed = viewTypes();

  it('reads both sides (a parse that finds nothing proves nothing)', () => {
    expect(backend.length).toBeGreaterThan(5);
    expect(listed.length).toBeGreaterThan(5);
    expect(backend).toContain('content_ocr');
  });

  it('lists every job type the queue package declares', () => {
    expect(backend.filter((type) => !listed.includes(type))).toEqual([]);
  });

  for (const lang of ['en', 'tr'] as const) {
    it(`names every listed type in ${lang}`, () => {
      const missing = listed.filter((type) => typeof typeWords[lang][type] !== 'string' || typeWords[lang][type] === '');
      expect(missing).toEqual([]);
    });
  }

  it('says the text recognition job in words', () => {
    expect(typeWords.en.content_ocr).toBe('Text recognition (OCR)');
    expect(typeWords.tr.content_ocr).toBe('Metin tanıma (OCR)');
  });
});
