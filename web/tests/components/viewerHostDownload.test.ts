// Task #491: the viewer's Download links ask the host (`takeDownload`, which
// the explorer sets from `config.downloadFile`).
//
// Red before: the viewer's Download is `<a :href="download">`, followed by the
// browser with the session cookie only. A host signed in with a key in a
// header (the filex phone app) had no way to take it, and its WebView left
// the app for the system browser. Measured here on the mounted viewer: the
// host that says `true` keeps the link from being followed; without the prop,
// or with a host that says no, the click is the plain link it always was.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, type VueWrapper } from '@vue/test-utils';

import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const file = {
  path: 'docs://reports/q4.bin',
  basename: 'q4.bin',
  type: 'file',
  extension: 'bin',
  size: 2048,
  last_modified: 1_757_376_000,
} as FileNode;

const mounted: VueWrapper[] = [];

function mountViewer(props: Record<string, unknown> = {}) {
  const w = mount(PreviewModal, {
    attachTo: document.body,
    props: {
      open: true,
      locale: 'en',
      file,
      previewUrl: (p: string) => `/preview?path=${p}`,
      downloadUrl: (p: string) => `/download?path=${p}`,
      ...props,
    },
  });
  mounted.push(w);
  return w;
}

/** Click `el`; true when the click left the viewer still to be followed.
 *  Read on the dialog's card, the last ancestor a click reaches (the card
 *  stops it, modals/Modal `@click.stop`); the listener there then keeps the
 *  test page from going anywhere. */
function clickThrough(el: Element): boolean {
  const card = el.closest('.fe-modal__card');
  expect(card).not.toBeNull();
  let seen = false;
  let through = false;
  const stop = (e: Event) => {
    seen = true;
    through = !e.defaultPrevented;
    e.preventDefault();
  };
  card!.addEventListener('click', stop);
  try {
    el.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
  } finally {
    card!.removeEventListener('click', stop);
  }
  expect(seen).toBe(true);
  return through;
}

/** Click the bar's Download link. */
function clickDownload(w: VueWrapper): boolean {
  const a = w.find('.fe-viewer__acts a[href]');
  expect(a.attributes('href')).toBe('/download?path=docs://reports/q4.bin');
  return clickThrough(a.element);
}

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
});

beforeEach(() => {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue({ ok: true, status: 200, statusText: 'OK', text: async () => '' }),
  );
});

describe('the viewer’s Download asks the host', () => {
  it('is a plain link without a host hook', () => {
    expect(clickDownload(mountViewer())).toBe(true);
  });

  it('is taken by a host that says true: the link is not followed', () => {
    const take = vi.fn(() => true);
    expect(clickDownload(mountViewer({ takeDownload: take }))).toBe(false);
    expect(take).toHaveBeenCalledWith('docs://reports/q4.bin');
  });

  it('stays a link when the host says no', () => {
    const take = vi.fn(() => false);
    expect(clickDownload(mountViewer({ takeDownload: take }))).toBe(true);
    expect(take).toHaveBeenCalledTimes(1);
  });

  it('leaves every other link of the viewer alone', () => {
    const take = vi.fn(() => true);
    const w = mountViewer({ takeDownload: take });
    const viewer = w.find('.fe-viewer').element;
    const other = document.createElement('a');
    other.href = '/elsewhere';
    viewer.appendChild(other);
    expect(clickThrough(other)).toBe(true);
    expect(take).not.toHaveBeenCalled();
  });
});
