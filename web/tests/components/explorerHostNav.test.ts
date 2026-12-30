// Task #491: a host's Download and Back, on the explorer and on the element.
//
// Red before: the filex phone app could not download a file (its key is in a
// header a new window does not carry) and its Back guessed: it pressed
// Alt+Up on the element, waited 350 ms and compared the breadcrumb's text to
// learn whether the explorer had moved (filex-mobile src/main.ts, save.ts).
//
// The explorer is not mounted here (14,000 lines and its own server); what is
// checked is the wiring on the source the build ships. The rules themselves
// are measured in tests/lib/hostDownload.test.ts and hostLayers.test.ts.
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';

const root = path.resolve(__dirname, '../../..');
const read = (p: string) => readFileSync(path.join(root, p), 'utf8');
const fe = read('packages/core/src/FileExplorer.vue');
const wc = read('packages/webcomponent/src/index.ts');
const react = read('packages/react/src/index.ts');
const between = (src: string, from: string, to: string) => src.slice(src.indexOf(from), src.indexOf(to, src.indexOf(from)));

describe('one file’s download goes through the host’s hook', () => {
  const open = between(fe, 'function openFileDownload(', '\n}\n');

  it('asks config.downloadFile first and keeps the new window as the fallback', () => {
    expect(open).toMatch(/startFileDownload\(/);
    expect(open).toContain('props.config.downloadFile');
    expect(open).toContain("(link) => window.open(link, '_blank')");
    expect(open).toContain("reportHookFailure('download')");
    expect(open).toContain('const url = api.downloadUrl(n.path);');
  });

  it('is the only way a single file’s link is opened', () => {
    expect(fe).not.toMatch(/window\.open\(api\.downloadUrl\(/);
    const plain = between(fe, 'function downloadFile(n: FileNode)', '\n}\n');
    expect(plain).toMatch(/openFileDownload\(n\);\s*$/);
    // The vault and an unlocked encrypted folder still decrypt in the page.
    expect(plain.indexOf('vault.download([n])')).toBeLessThan(plain.indexOf('openFileDownload(n)'));
    expect(plain.indexOf('e2eDownload(n)')).toBeLessThan(plain.indexOf('openFileDownload(n)'));
    const selection = between(fe, 'async function downloadSelection(', '\n}\n');
    expect(selection).toContain('openFileDownload(targets[0], { encrypted: true });');
    const raw = between(fe, 'function e2eDownloadEncryptedInstead', '\n}\n');
    expect(raw).toContain('openFileDownload({ path: info.encrypted.path }, { encrypted: true });');
  });

  it('is asked by the viewer’s Download links too, except for bytes this tab decrypts', () => {
    const pm = read('packages/core/src/modals/PreviewModal.vue');
    expect(pm).toMatch(/<div ref="viewerEl" class="fe-viewer"[^>]*@click="onViewerClick">/);
    const click = between(pm, 'function onViewerClick(', '\n}\n');
    expect(click).toContain("a.getAttribute('href') !== download.value");
    expect(click).toContain('if (props.takeDownload(livePath.value)) e.preventDefault();');
    expect(fe).toContain(':take-download="props.config.downloadFile ? previewTakesDownload : null');
    const take = between(fe, 'function previewTakesDownload(', '\n}\n');
    // The same three cases `:download-url` serves a decrypted copy for.
    expect(take).toContain('e2eUnlocked.value || fxePreviewing.value || vault.rootOf(path)');
    expect(take).toContain("=== 'host'");
    // The viewer's click follows its own link: nothing is opened for it.
    expect(take).toContain('() => undefined,');
  });
});

describe('a host’s Back', () => {
  it('has one answer for "up": the button, the keys and the host', () => {
    const up = between(fe, 'function upTarget(): string | null', '\n}\n');
    expect(up).toContain('if (trashMode.value) return trashOrigin.value;');
    expect(up).toContain('if (navView.value) return navViewOrigin.value;');
    expect(up).toContain('if (!cur || cur === rootFloor) return null;');
    expect(between(fe, 'function goUp()', '\n}\n')).toContain('const target = upTarget();');
    expect(between(fe, 'async function goUpFromHost()', '\n}\n')).toMatch(
      /if \(target === null\) return false;\s*await load\(target\);\s*return true;/,
    );
  });

  it('closes the layer in front before the explorer’s own panels', () => {
    const close = between(fe, 'function closeTopLayer(): boolean', '\n}\n');
    const order = ['topLayerElement(rootEl.value)', 'anyOverlayOpen.value', 'navDrawerOpen.value', 'closeInspector()'];
    const at = order.map((s) => close.indexOf(s));
    expect(at.every((i) => i > -1)).toBe(true);
    expect([...at].sort((a, b) => a - b)).toEqual(at);
    expect(close).toContain('pressEscape(front);');
    expect(close).toMatch(/return false;\s*$/);
  });

  it('leaves an open document to its own dialog, which asks when something in it is not saved', () => {
    // Red up to 0.75.2: Back (and Escape on a computer) closed an app's document
    // from under its question, and what was typed in it was gone.
    const esc = between(fe, '  onClose: () => {', '  onFocusSearch:').replace(/\/\*[\s\S]*?\*\//g, '');
    expect(esc).toContain('showRename.value = false;');
    expect(esc).not.toContain('showPreview');
    const pm = read('packages/core/src/modals/PreviewModal.vue');
    expect(pm).toMatch(/<Modal\s[^>]*@close="requestClose"/);
    const ask = between(pm, 'async function requestClose()', '\n}\n');
    for (const s of ['draftActive.value', 'appFrameRef.value.confirmClose()', 'togetherRef.value.confirmClose()']) {
      expect(ask.indexOf(s)).toBeGreaterThan(-1);
      expect(ask.indexOf(s)).toBeLessThan(ask.indexOf("emit('close')"));
    }
  });

  it('is on the explorer', () => {
    const exposed = between(fe, 'defineExpose({', '});');
    expect(exposed).toContain('canGoUp: () => upTarget() !== null,');
    expect(exposed).toContain('goUp: goUpFromHost,');
    expect(exposed).toContain('closeTopLayer,');
  });

  it('is on the element, and does not wait for a mount that may never come', () => {
    const exposed = between(wc, '    expose({', '    });');
    expect(exposed).toContain('canGoUp: () => inner.value?.canGoUp?.() ?? false,');
    expect(exposed).toContain('goUp: async () => (inner.value?.goUp ? inner.value.goUp() : false),');
    expect(exposed).toContain('closeTopLayer: () => inner.value?.closeTopLayer?.() ?? false,');
    expect(exposed).not.toMatch(/(canGoUp|goUp|closeTopLayer)[^\n]*ready\(\)/);
  });

  it('hears the folder change on the element and in React', () => {
    expect(wc).toMatch(/emits: \[[\s\S]*'navigate',[\s\S]*\]/);
    expect(wc).toContain("onNavigate: (p: unknown) => emit('navigate', p),");
    expect(react).toContain("onNavigate: 'navigate',");
    // The explorer has said it all along; it was not forwarded.
    expect(fe).toContain("emit('navigate', { path: kept });");
  });
});
