// #235 — a folder (or several rows) leaves a browser as one ZIP behind a link
// the server mints. 0.69's first cut asked for that link on every selection
// change (a deep watcher), on every hover and for every folder the arrow keys
// walked over: one request per row for nobody's drag. The link is asked for
// on the PRESS that may start a drag, and nowhere else.
//
// FileExplorer.vue is never mounted whole; its wiring is pinned by reading it
// (the way dragOutEncrypted.test.ts pins the drag's refusals).
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const explorer = readFileSync(path.resolve(__dirname, '../../../packages/core/src/FileExplorer.vue'), 'utf8');

/** One top-level function of the explorer's script, whole. */
function fn(name: string): string {
  const body = explorer.match(new RegExp(`(?:async )?function ${name}\\([\\s\\S]*?\\n\\}\\n`))?.[0] ?? '';
  expect(body, `${name} was not found`).not.toBe('');
  return body;
}

describe('a drag ZIP link is asked for on the press, never before', () => {
  it('only the press handler and the palette press call the archive mint', () => {
    const calls = explorer.match(/archiveDragLinks\.warm\(/g) ?? [];
    expect(calls).toHaveLength(2);
    expect(fn('onRowPointerPress')).toMatch(/archiveDragLinks\.warm\(rows, paneInEncrypted\(pane\)\);/);
    expect(fn('onPaletteWarmHit')).toMatch(/if \(item && press && [^\n]*\) archiveDragLinks\.warm\(\[item\]\);/);
  });

  it('a hover asks for a single file’s link only', () => {
    const hover = fn('onRowPointerWarm');
    expect(hover).not.toMatch(/archiveDragLinks|warmArchiveRows/);
    expect(hover).toMatch(/if \(mayMintDragLink\(node\)\) warmDragLink\(node\.path\);/);
    // A row inside a selection of several leaves as the ZIP: no link of its own.
    expect(hover).toMatch(/if \(sel\.has\(p\) && sel\.nodes\.value\.length > 1\) return;/);
  });

  it('a selection change asks for nothing (no watcher mints)', () => {
    expect(explorer).not.toMatch(/watch\([^\n]*selected\.value[^\n]*warmArchiveRows/);
    expect(explorer).not.toMatch(/function warmArchiveRows/);
  });

  it('the press is the main button, with no modifier, not on a control inside the row', () => {
    const press = fn('onRowPointerPress');
    expect(press).toMatch(/ev\.pointerType === 'touch' \|\| ev\.button !== 0/);
    expect(press).toMatch(/ev\.ctrlKey \|\| ev\.metaKey \|\| ev\.shiftKey \|\| ev\.altKey/);
    expect(press).toMatch(/host\?\.closest\(ROW_CONTROLS\)/);
    expect(explorer).toMatch(/addEventListener\('pointerdown', onRowPointerPress, \{ capture: true, passive: true \}\)/);
    expect(explorer).toMatch(/removeEventListener\('pointerdown', onRowPointerPress, \{ capture: true \}\)/);
    // A keyboard selection presses no pointer.
    expect(explorer).not.toMatch(/addEventListener\('keydown', onRowPointerPress/);
  });

  it('asks only a server that mints one, for no more rows than it allows', () => {
    expect(explorer).toMatch(/maxPaths: \(\) => capabilitiesData\.value\?\.drag_zip\?\.max_paths,/);
    expect(fn('onRowPointerPress')).toMatch(/!archiveDragAvailable\.value/);
  });

  it('a ⌘K folder hit is draggable only where a ZIP link can be had', () => {
    const can = fn('paletteHitCan');
    expect(can).toMatch(/\(item\.type === 'dir' && archiveDragAvailable\.value\)/);
    expect(can).not.toMatch(/\|\|\s*item\.type === 'dir' \|\|/);
  });
});
