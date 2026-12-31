// A file filex received and did not get onto the storage.
//
// The server marks it (`transfer_state: 'failed'`); it lists and opens like any
// other, so the explorer says it on the row in every view and in the details
// panel, with what to do about it.
import { describe, expect, it } from 'vitest';
import { mount } from '@vue/test-utils';

import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import ListView from '@brftech/filex-core/src/components/ListView.vue';
import GridView from '@brftech/filex-core/src/components/GridView.vue';
import GalleryView from '@brftech/filex-core/src/components/GalleryView.vue';
import InspectorPanel from '@brftech/filex-core/src/components/InspectorPanel.vue';
import { nodeRowToFileNode } from '@brftech/filex-core/src/lib/nodeRow';
import { notSavedWordsFor } from '@brftech/filex-core/src/lib/notSaved';
import { hitToNode } from '@brftech/filex-core/src/lib/searchHit';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const BADGE = '[data-testid="not-saved-badge"]';

function row(extra: Record<string, unknown> = {}): FileNode {
  return {
    id: 7,
    type: 'file',
    path: 'depo://Teklif/plan.docx',
    basename: 'plan.docx',
    extension: 'docx',
    size: 1200,
    last_modified: Date.UTC(2026, 11, 27, 9),
    storage: 'depo',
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
          props: { selected: new Set<string>(), locale, files: [row({ transfer_state: 'failed' })] },
        });
        const badge = w.find(BADGE);
        expect(badge.exists(), `${name} draws no badge`).toBe(true);
        expect(badge.text()).toContain(words['notSaved.badge']);
        expect(badge.attributes('title')).toBe(words['notSaved.why']);
        expect(badge.attributes('aria-label')).toBe(words['notSaved.why']);
      });
    }

    it(`${name}: a stored file, and one on its way, carry nothing`, () => {
      const files = [row(), row({ id: 8, path: 'depo://Teklif/b.docx', transfer_state: 'staged' })];
      const w = mount(View as never, { props: { selected: new Set<string>(), locale: 'en', files } });
      expect(w.find(BADGE).exists()).toBe(false);
    });
  }

  it('grid: the badge takes the caption line, which the tooltip keeps', () => {
    const w = mount(GridView as never, {
      props: { selected: new Set<string>(), locale: 'en', files: [row({ transfer_state: 'failed' })] },
    });
    const line = w.find('.fe-grid__meta');
    expect(line.text()).not.toContain('KB');
    expect(line.attributes('title')).toContain('KB');
  });

  it('the badge is outside the name', () => {
    const w = mount(ListView, {
      props: { selected: new Set<string>(), locale: 'en', files: [row({ transfer_state: 'failed' })] },
    });
    expect(w.find('.fe-list__name').text()).toBe('plan.docx');
  });
});

it('the details panel says it', () => {
  const none = async () => [];
  const w = mount(InspectorPanel, {
    props: {
      api: { listShares: none, listVersions: none, listPermissions: none, listComments: none } as never,
      nodes: [row({ transfer_state: 'failed' })] as never,
      dirLabel: 'Teklif',
      dirCount: 1,
      locale: 'tr',
    },
  });
  const note = w.find('[data-testid="inspector-not-saved"]');
  expect(note.exists()).toBe(true);
  expect(note.text()).toContain('Kaydedilmedi');
  expect(note.text()).toContain(tr['notSaved.why']);
});

describe('only what the server says', () => {
  const host = { t: (k: string) => en[k] ?? k };

  it('is marked by `failed` and nothing else, and never on a folder', () => {
    expect(notSavedWordsFor(row({ transfer_state: 'failed' }), host)?.badge).toBe('Not saved');
    for (const state of ['staged', 'stored', '', undefined]) {
      expect(notSavedWordsFor(row({ transfer_state: state }), host)).toBeNull();
    }
    expect(notSavedWordsFor(row({ type: 'dir', transfer_state: 'failed' }), host)).toBeNull();
    expect(notSavedWordsFor(null, host)).toBeNull();
  });

  it('Recent, Starred and a search hit keep it', () => {
    const raw = { id: 9, path: 'Teklif/a.docx', name: 'a.docx', type: 'file', storage: 'depo' };
    const ctx = { storages: [{ name: 'depo' }], multiStorageRoot: false };
    expect(nodeRowToFileNode({ ...raw, transfer_state: 'failed' }, ctx)?.transfer_state).toBe('failed');
    expect(nodeRowToFileNode({ ...raw, transfer_state: 'stored' }, ctx)).not.toHaveProperty('transfer_state');
    expect(hitToNode({ ...raw, transfer_state: 'failed' } as never, 'depo').transfer_state).toBe('failed');
    expect(hitToNode(raw as never, 'depo')).not.toHaveProperty('transfer_state');
  });
});
