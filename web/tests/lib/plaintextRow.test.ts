// #630 - a file that lies in an encrypted folder and is not encrypted.
//
// WebDAV, SFTP, FTP, NFS and S3 store what they are sent. The server marks such
// a file (`plaintext: true`); the explorer says it on the row in every view and
// in the details panel, with what to do about it.
import { describe, expect, it } from 'vitest';
import { mount } from '@vue/test-utils';

import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import ListView from '@brftech/filex-core/src/components/ListView.vue';
import GridView from '@brftech/filex-core/src/components/GridView.vue';
import GalleryView from '@brftech/filex-core/src/components/GalleryView.vue';
import InspectorPanel from '@brftech/filex-core/src/components/InspectorPanel.vue';
import { nodeRowToFileNode } from '@brftech/filex-core/src/lib/nodeRow';
import { plaintextWordsFor } from '@brftech/filex-core/src/lib/plaintextRow';
import { thumbNoteOf } from '@brftech/filex-core/src/lib/thumbNote';
import { hitToNode } from '@brftech/filex-core/src/lib/searchHit';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const BADGE = '[data-testid="plaintext-badge"]';

function row(extra: Record<string, unknown> = {}): FileNode {
  return {
    id: 7,
    type: 'file',
    path: 'depo://Gizli/teklif.docx',
    basename: 'teklif.docx',
    extension: 'docx',
    size: 1200,
    last_modified: Date.UTC(2026, 11, 27, 9),
    storage: 'depo',
    encrypted: 'folder',
    ...extra,
  } as unknown as FileNode;
}

describe('every view marks it', () => {
  for (const [name, View] of [
    ['list', ListView],
    ['grid', GridView],
    ['gallery', GalleryView],
  ] as const) {
    for (const [locale, words] of [
      ['en', en],
      ['tr', tr],
    ] as const) {
      it(`${name}, ${locale}: the word, and the sentence behind it`, () => {
        const w = mount(View as never, {
          props: { selected: new Set<string>(), locale, files: [row({ plaintext: true })] },
        });
        const badge = w.find(BADGE);
        expect(badge.exists(), `${name} draws no badge`).toBe(true);
        expect(badge.text()).toContain(words['plaintext.badge']);
        expect(badge.attributes('title')).toBe(words['plaintext.why']);
        expect(badge.attributes('aria-label')).toBe(words['plaintext.why']);
      });
    }

    it(`${name}: an encrypted file carries nothing`, () => {
      const w = mount(View as never, { props: { selected: new Set<string>(), locale: 'en', files: [row()] } });
      expect(w.find(BADGE).exists()).toBe(false);
    });
  }

  it('grid: the badge takes the caption line, which the tooltip keeps', () => {
    const at = (extra: Record<string, unknown>) =>
      mount(GridView as never, { props: { selected: new Set<string>(), locale: 'en', files: [row(extra)] } }).find('.fe-grid__meta');
    expect(at({}).text()).toContain('KB');
    expect(at({ plaintext: true }).text()).not.toContain('KB');
    expect(at({ plaintext: true }).attributes('title')).toContain('KB');
  });

  it('the badge is outside the name', () => {
    const w = mount(ListView, {
      props: { selected: new Set<string>(), locale: 'en', files: [row({ plaintext: true })] },
    });
    expect(w.find('.fe-list__name').text()).toBe('teklif.docx');
  });
});

it('the details panel says it', () => {
  const none = async () => [];
  const w = mount(InspectorPanel, {
    props: {
      api: { listShares: none, listVersions: none, listPermissions: none, listComments: none } as never,
      nodes: [row({ plaintext: true })] as never,
      dirLabel: 'Gizli',
      dirCount: 1,
      locale: 'tr',
    },
  });
  const note = w.find('[data-testid="inspector-plaintext"]');
  expect(note.exists()).toBe(true);
  expect(note.text()).toContain('Şifresiz');
  expect(note.text()).toContain(tr['plaintext.why']);
});

describe('only what the server says', () => {
  const host = { t: (k: string) => en[k] ?? k };

  it('is marked by `true` and nothing else, and never on a folder', () => {
    expect(plaintextWordsFor(row({ plaintext: true }), host)?.badge).toBe('Not encrypted');
    expect(plaintextWordsFor(row({ plaintext: false }), host)).toBeNull();
    expect(plaintextWordsFor(row({ plaintext: 'yes' }), host)).toBeNull();
    expect(plaintextWordsFor(row({ type: 'dir', plaintext: true }), host)).toBeNull();
    expect(plaintextWordsFor(null, host)).toBeNull();
  });

  it('it wears no padlock: the encrypted note is left out for it alone', () => {
    expect(thumbNoteOf(row({ thumb_note: 'encrypted' }))).toBe('encrypted');
    expect(thumbNoteOf(row({ thumb_note: 'encrypted', plaintext: true }))).toBeNull();
    expect(thumbNoteOf(row({ thumb_note: 'corrupt', plaintext: true }))).toBe('corrupt');
  });

  it('Recent, Starred and a search hit keep it', () => {
    const raw = { id: 9, path: 'Gizli/a.docx', name: 'a.docx', type: 'file', storage: 'depo' };
    const ctx = { storages: [{ name: 'depo' }], multiStorageRoot: false };
    expect(nodeRowToFileNode({ ...raw, plaintext: true }, ctx)?.plaintext).toBe(true);
    expect(nodeRowToFileNode(raw, ctx)).not.toHaveProperty('plaintext');
    expect(hitToNode({ ...raw, plaintext: true } as never, 'depo').plaintext).toBe(true);
    expect(hitToNode(raw as never, 'depo')).not.toHaveProperty('plaintext');
  });
});
