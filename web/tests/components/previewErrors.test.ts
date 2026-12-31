// The viewer says a failure in words — not "404 Not Found", not
// "save failed: 500 {…}", not "Monaco mount fail: …" (QA, 2026-09-21).
// An administrator gets the raw words as a second line; nobody else does.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';

import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import { wordsIn } from '@brftech/filex-core/src/lib/errorWords';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const tr = wordsIn('tr');
const json = {
  path: 'depo://ayarlar.json',
  basename: 'ayarlar.json',
  type: 'file',
  extension: 'json',
  size: 120,
  last_modified: 1_757_376_000,
} as FileNode;

const settle = async () => {
  for (let i = 0; i < 4; i++) {
    await new Promise((r) => setTimeout(r, 0));
    await flushPromises();
  }
};

function viewer(canConfigure: boolean) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response('{"error":"open /var/lib/filex/x: permission denied"}', { status: 500, statusText: 'Internal Server Error' })),
  );
  return mount(PreviewModal, {
    props: {
      open: true,
      locale: 'tr',
      file: json,
      openMode: 'view',
      canConfigure,
      previewUrl: (p: string) => `/preview?path=${p}`,
      downloadUrl: (p: string) => `/download?path=${p}`,
    },
  });
}

afterEach(() => vi.unstubAllGlobals());

describe('a file that cannot be loaded', () => {
  it('a person reads the sentence, and nothing of the server’s plumbing', async () => {
    const w = viewer(false);
    await settle();
    const text = w.text();
    expect(text).toContain(tr('err.status.500'));
    expect(text).not.toMatch(/\b500\b|Internal Server Error|permission denied|\{/);
    expect(w.find('[data-testid="preview-error-detail"]').exists()).toBe(false);
  });

  it('an administrator also reads the raw words, as a second line', async () => {
    const w = viewer(true);
    await settle();
    expect(w.text()).toContain(tr('err.status.500'));
    expect(w.get('[data-testid="preview-error-detail"]').text()).toContain('permission denied');
  });
});

// What the server sends for a file that never reached the storage and whose
// temporary copy is gone; the same way for any refusal with a sentence.
const gone = 'Bu dosya depoya ulaşmadı, geçici kopya da silinmiş.';
const goneBody = JSON.stringify({ code: 'STAGING_GONE', error: 'staging_gone', message: gone });

function open(name: string, props: Record<string, unknown> = {}) {
  vi.stubGlobal('fetch', vi.fn(async () => new Response(goneBody, { status: 503 })));
  return mount(PreviewModal, {
    props: {
      open: true,
      locale: 'tr',
      file: { ...json, path: `depo://${name}`, basename: name, extension: name.split('.').pop() } as FileNode,
      openMode: 'view',
      canConfigure: false,
      previewUrl: (p: string) => `/preview?path=${p}`,
      downloadUrl: (p: string) => `/download?path=${p}`,
      ...props,
    },
  });
}

describe('a refusal with its own sentence', () => {
  it.each([
    ['foto.png', 'img.fe-preview__image'],
    ['ses.mp3', 'audio.fe-preview__audio'],
    ['belge.pdf', 'object.fe-preview__iframe'],
  ])('%s: the sentence takes the place of the broken element', async (name, element) => {
    const w = open(name);
    await settle();
    await w.get(element).trigger('error');
    await settle();
    expect(w.find(element).exists()).toBe(false);
    expect(w.get('[data-testid="preview-media-error"]').text()).toContain(gone);
    expect(w.text()).not.toMatch(/STAGING_GONE|\{/);
    expect(w.find('.fe-viewer__zoom').exists(), 'nothing to zoom').toBe(false);
    w.unmount();
  });

  it('a picture the browser cannot decode stays the element’s own business', async () => {
    const w = open('foto.png');
    vi.stubGlobal('fetch', vi.fn(async () => new Response('bytes')));
    await settle();
    await w.get('img.fe-preview__image').trigger('error');
    await settle();
    expect(w.find('[data-testid="preview-media-error"]').exists()).toBe(false);
    w.unmount();
  });

  it('a text file: the sentence, and words for an administrator too', async () => {
    const w = open('not.txt', { canConfigure: true });
    await settle();
    expect(w.text()).toContain(gone);
    expect(w.text()).not.toContain('{');
    w.unmount();
  });
});
