// The mark is drawn once (core LogoMark.vue) and copied by a script into the
// places that cannot import it. ⚠ Red on the code before: the app's icon said
// "fx" while the sign-in page, the server's pages, the desktop window and the
// site still showed the folder with a tick.
import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

import { HOME, copiesIn, shapes, syncMark, withMark } from '../../../scripts/sync-brand-mark.mjs';

const ROOT = path.resolve(__dirname, '../../..');
const drawn = shapes(fs.readFileSync(path.join(ROOT, HOME), 'utf8').replace(/\r\n/g, '\n'));

describe('the filex mark', () => {
  it('is the same drawing everywhere it is copied to', () => {
    expect(syncMark(ROOT)).toEqual([]);
  });

  it('is the folder with "fx", nowhere the old one with a tick', () => {
    for (const file of [HOME, ...copiesIn(ROOT)]) {
      expect(fs.readFileSync(path.join(ROOT, file), 'utf8'), file).not.toContain('11.5 17.5l3 2.5');
    }
  });

  it('is found however a copy is written, and its rect stays', () => {
    const rect = '<rect width="32" height="32" rx="6" fill="red" />';
    const old = '<path d="M1 1"/><path d="M2 2"/>';
    expect(withMark(`<svg>${rect}\n  ${old}</svg>`, drawn)).toEqual({ out: `<svg>${rect}${drawn}</svg>`, count: 1 });
    expect(withMark(`<svg>${old}</svg>`, drawn).count).toBe(0);
  });
});
