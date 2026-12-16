// The explorer renders into its host's DOM (no shadow root), so a host page's
// global `button { … }` rule reaches every button the explorer draws. Where a
// core rule leaves a property unsaid, the host's value wins.
//
// ⚠ #53 (2026-09-25): the desktop app styles its own dialogs with
// `button { justify-content: center }`, and `.fe-sidenav__item` said nothing
// about justify-content, so every sidebar entry — Home, Trash, each storage —
// sat centred in its row, on macOS and Windows alike. Measured in a browser
// with the desktop's rule verbatim: icon 57-59px in before, 12px (the padding)
// after.

import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

// Comments out: one of them quotes the host's `button { … }` rule, braces and all.
const css = readFileSync(path.resolve(__dirname, '../../../packages/core/src/styles/base.css'), 'utf8').replace(
  /\/\*[\s\S]*?\*\//g,
  '',
);

function firstBlock(selector: string): string {
  const at = css.indexOf(`${selector} {`);
  if (at < 0) throw new Error(`base.css has no "${selector} {" rule`);
  return css.slice(at, css.indexOf('}', at));
}

describe('sidebar entries hold their own alignment', () => {
  it('.fe-sidenav__item says justify-content itself', () => {
    expect(firstBlock('.fe-sidenav__item')).toMatch(/justify-content:\s*flex-start/);
  });
});

// ⚠ 0.69: the same desktop rule, plus its `height: var(--fe-h-md)` and
// `white-space: nowrap`, squeezed the New document type tiles to 32px with the
// type name cut off, and its `h2` rule turned every dialog title into small
// grey capitals. Two guards: the core buttons whose layout a host rule breaks
// say what they depend on, and the desktop page keeps its element rules to its
// own surfaces. e2e/tests/426-host-page-button-rules.spec.ts measures both in
// a browser.
/** The rule whose WHOLE selector is `selector` (not a descendant rule ending in it). */
function ownBlock(selector: string): string {
  const at = css.indexOf(`\n${selector} {`);
  if (at < 0) throw new Error(`base.css has no "${selector} {" rule of its own`);
  return css.slice(at, css.indexOf('}', at));
}

describe('core buttons with their own layout hold it under a host button rule', () => {
  for (const sel of ['.fe-newdoc__type', '.fe-destpick__row', '.fe-choice__btn', '.fe-assistant__conv-open']) {
    it(`${sel} says justify-content and height itself`, () => {
      const block = ownBlock(sel);
      expect(block).toMatch(/justify-content:\s*flex-start/);
      expect(block).toMatch(/(^|[\s;{])height:\s*auto/);
    });
  }

  it('.fe-modal__title (an h2) inherits colour, letter spacing and case', () => {
    const block = ownBlock('.fe-modal__title');
    expect(block).toMatch(/(^|[\s;{])color:\s*inherit/);
    expect(block).toMatch(/letter-spacing:\s*inherit/);
    expect(block).toMatch(/text-transform:\s*inherit/);
  });
});

describe('the desktop page keeps its element rules to its own surfaces', () => {
  const html = readFileSync(path.resolve(__dirname, '../../../desktop/ui/app.html'), 'utf8');
  const styles = [...html.matchAll(/<style>([\s\S]*?)<\/style>/g)]
    .map((m) => m[1])
    .join('\n')
    .replace(/\/\*[\s\S]*?\*\//g, '');
  const selectors = [...styles.matchAll(/([^{}]+)\{[^{}]*\}/g)].flatMap((m) =>
    m[1].split(',').map((s) => s.trim()),
  );

  it('the stylesheet was read', () => {
    expect(selectors.length).toBeGreaterThan(20);
  });

  it('no bare button, heading, code or input rule reaches the explorer', () => {
    // A selector whose FIRST compound is one of these elements applies to
    // every such element on the page, the explorer's and its teleported
    // dialogs' included. Scope it: `:where(#titlebar, #rail, #boot,
    // #settings, #picker) button`.
    const bare = selectors.filter((s) => /^(button|h[1-6]|code|input|select|textarea|a|label|p|ul|li)(?![\w-])/.test(s));
    expect(bare, 'element rules in desktop/ui/app.html that reach the explorer').toEqual([]);
  });
});
