// Task #501: an explorer that is the page. What it looks like is measured in
// a browser (e2e/tests/501-embed-fills-the-phone.spec.ts); this holds the
// wiring from the element and the React component down to the explorer, which
// a new config key needs in three places.
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';

const root = path.resolve(__dirname, '../../..');
const read = (p: string) => readFileSync(path.join(root, p), 'utf8');
const fe = read('packages/core/src/FileExplorer.vue');
const css = read('packages/core/src/styles/base.css');
const wc = read('packages/webcomponent/src/index.ts');
const react = read('packages/react/src/index.ts');

describe('fill', () => {
  it('is a config key, an attribute and a React prop', () => {
    expect(read('packages/core/src/types/ExplorerConfig.ts')).toMatch(/\n {2}fill\?: boolean;/);
    expect(fe).toContain("'fe--fill'");
    expect(wc).toMatch(/\n\s+fill: /);
    expect(/const FALLBACK_PROPS = \[([^\]]*)\]/.exec(react)![1]).toContain("'fill'");
  });

  it('takes the frame off, and a framed box is no taller than the window', () => {
    const rule = /\.fe\.fe--fill\s*\{([^}]*)\}/.exec(css);
    expect(rule).not.toBeNull();
    for (const d of ['min-height: 0', 'border: 0', 'border-radius: 0']) expect(rule![1]).toContain(d);
    expect(css).toMatch(/min-height: min\(420px, 100vh\);\s*min-height: min\(420px, 100dvh\);/);
  });
});

describe('theme-change', () => {
  it('is said at the start and heard on the element and in React', () => {
    expect(fe).toContain("emit('theme-change',");
    expect(wc).toMatch(/emits: \[[\s\S]*'theme-change',[\s\S]*\]/);
    expect(react).toContain("onThemeChange: 'theme-change',");
  });
});
