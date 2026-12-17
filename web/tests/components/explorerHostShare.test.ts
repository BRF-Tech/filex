// Task #493: a host's share sheet behind the explorer's Share.
//
// Red before: on the filex phone app Share opened filex's link dialog; the
// person expected Android's share sheet (phone round, 2026-12-16).
//
// The explorer is not mounted here (14,000 lines and its own server); what is
// checked is the wiring on the source the build ships, and the viewer, which
// mounts. Which rows go to the host is measured in tests/lib/hostShare.test.ts.
import { describe, expect, it } from 'vitest';
import { mount } from '@vue/test-utils';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';

const root = path.resolve(__dirname, '../../..');
const read = (p: string) => readFileSync(path.join(root, p), 'utf8');
const fe = read('packages/core/src/FileExplorer.vue');
const between = (src: string, from: string, to: string) => src.slice(src.indexOf(from), src.indexOf(to, src.indexOf(from)));

describe('the menu: Share goes to the host, the dialog is "Share by link…"', () => {
  const rows = between(fe, 'function selectionActionListAll(sel: FileNode[]): ContextAction[] {', '\n}\n');

  it('asks lib/hostShare which rows the host takes, with the explorer’s own rows skipped', () => {
    const asks = between(fe, 'function hostSharesFile(sel: FileNode[]): boolean {', '\n}\n');
    expect(asks).toContain('hostTakesShare(sel, props.config.shareFile, {');
    expect(asks).toContain('insideEncrypted: e2eActive.value,');
    expect(asks).toContain('skip: (n) => isStorageRow(n) || vault.isVaultRow(n),');
  });

  it('keeps Share’s own rule without the hook, and lifts it only for the file the host takes', () => {
    const access = between(rows, "key: 'access',", '\n    },');
    expect(access).toContain('hidden: !any || !w || publicLinksOff(sel, e2eActive.value)');
    expect(access).toMatch(/\.\.\.\(hostShare \? \{ hidden: false \} : \{\}\),\s*$/);
    expect(rows).toContain('const hostShare = hostSharesFile(sel);');
  });

  it('draws "Share by link…" only beside a Share the host takes, on the dialog’s own rule', () => {
    const link = between(rows, "key: 'share-link',", '\n    },');
    expect(link).toContain("label: t('ctx.share_link'),");
    expect(link).toContain("icon: 'link',");
    expect(link).toContain('hidden: !hostShare || !w || publicLinksOff(sel, e2eActive.value),');
    // Right after Share, so the two read as one choice.
    expect(rows.indexOf("key: 'share-link'")).toBeGreaterThan(rows.indexOf("key: 'access'"));
    expect(rows.indexOf("key: 'share-link'")).toBeLessThan(rows.indexOf("key: 'details'"));
  });

  it('dispatches Share through shareNode and "Share by link…" to the dialog', () => {
    const dispatch = between(fe, 'async function dispatchItemAction(key: string, targets: FileNode[]) {', '\n}\n');
    const access = between(dispatch, "case 'access':", 'break;');
    expect(access).toContain('if (targets.length === 1) shareNode(targets[0]);');
    expect(access).toContain('else if (targets[0]) openShareDialog(targets[0]);');
    expect(between(dispatch, "case 'share-link':", 'break;')).toContain('openShareDialog(targets[0]);');
  });

  it('asks the host first, and falls back to the dialog on no, on a throw, and without a hook', () => {
    const share = between(fe, 'function shareNode(n: FileNode) {', '\n}\n');
    expect(share).toMatch(/if \(!hostSharesFile\(\[n\]\)\) \{\s*openShareDialog\(n\);\s*return;\s*\}/);
    expect(share).toContain('startFileShare(');
    expect(share).toContain('props.config.shareFile,');
    expect(share).toContain('() => openShareDialog(n),');
    expect(share).toContain("reportHookFailure('share'),");
    expect(share).toContain('url: api.downloadUrl(n.path),');
  });

  it('keeps the Share shortcut on the menu’s answer', () => {
    expect(fe).toMatch(/onShare: \(\) => \{[\s\S]{0,120}offeredOn\('access', targets\)/);
  });
});

describe('the viewer', () => {
  function node(over: Partial<FileNode> = {}): FileNode {
    return {
      path: 'qldemo://photos/beach.jpg',
      basename: 'beach.jpg',
      type: 'file',
      extension: 'jpg',
      size: 252_211,
      last_modified: 1_757_376_000,
      ...over,
    } as FileNode;
  }
  const mountViewer = (props: Record<string, unknown> = {}) =>
    mount(PreviewModal, {
      props: {
        open: true,
        locale: 'en',
        file: node(),
        previewUrl: (p: string) => `/preview?path=${p}`,
        downloadUrl: (p: string) => `/download?path=${p}`,
        ...props,
      },
    });

  it('draws "Share by link…" only beside a Share the host takes', () => {
    expect(mountViewer({ shareEnabled: true }).find('[data-testid="viewer-share-link"]').exists()).toBe(false);
    expect(mountViewer({ shareLinkEnabled: true }).find('[data-testid="viewer-share-link"]').exists()).toBe(false);
    const w = mountViewer({ shareEnabled: true, shareLinkEnabled: true });
    const link = w.find('[data-testid="viewer-share-link"]');
    expect(link.attributes('title')).toBe('Share by link…');
    link.trigger('click');
    expect(w.emitted('share-link')?.[0]?.[0]).toMatchObject({ path: 'qldemo://photos/beach.jpg' });
    expect(w.emitted('share')).toBeFalsy();
    w.find('[data-testid="viewer-share"]').trigger('click');
    expect(w.emitted('share')).toBeTruthy();
  });

  it('is wired to the explorer: Share through shareNode, the link to the dialog', () => {
    expect(fe).toContain(':share-link-enabled="!!props.config.shareFile');
    expect(fe).toContain('@share="onViewerShare"');
    expect(fe).toContain('@share-link="onViewerShareLink"');
    expect(between(fe, 'function onViewerShare(', '\n}\n')).toMatch(/const n = f \?\? previewTarget\.value;\s*if \(n\) shareNode\(n\);/);
    expect(between(fe, 'function onViewerShareLink(', '\n}\n')).toContain('if (n) openShareDialog(n);');
  });
});

describe('the element and React', () => {
  it('pass config.shareFile through and export the types a shell types it with', () => {
    const wc = read('packages/webcomponent/src/index.ts');
    const react = read('packages/react/src/index.ts');
    // A shallow merge: a function in `config` reaches the explorer as itself.
    expect(wc).toContain('return { ...base, ...(override ?? {}) };');
    expect(wc).toMatch(/export type \{[^}]*ExplorerShareFile, ShareFileHook \} from '@brftech\/filex-core';/);
    expect(react).toMatch(/ExplorerShareFile,\s*ShareFileHook,\s*\} from '@brftech\/filex-core';/);
    expect(read('packages/core/src/index.ts')).toContain(
      "export type { ExplorerShareFile, ShareFileHook } from './lib/hostShare';",
    );
  });
});

describe('words', () => {
  it('says "Share by link…" in English and Turkish', () => {
    expect(en['ctx.share_link']).toBe('Share by link…');
    expect(tr['ctx.share_link']).toBe('Bağlantıyla paylaş…');
  });
});
