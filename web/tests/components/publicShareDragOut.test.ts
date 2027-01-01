// #240 (GitHub Discussion #112): a file dragged from a share link's page to
// the desktop arrives as the file.
//
// Chromium reads `DownloadURL` (`<mime>:<name>:<absolute url>`) off the drag,
// fetches the address at the drop and saves the answer under the name. What
// is pinned here is the address the page hands over:
//   1. a file of a shared folder, the folder's archive and the one document
//      each drag the address that DOWNLOADS them, through the door a click
//      uses (`/s/<token>/f/<path>?download=1`, `/s/<token>?download=1`), so a
//      drop counts against the link's limit like a click;
//   2. the archive is `?zip=wait` (the archive itself), never `?zip=1` (a
//      "preparing" page a drop would save as the zip);
//   3. `drag=1`, so a link whose unlock is gone answers an error rather than
//      its PIN form (handlers/share.go);
//   4. the PIN is never in it;
//   5. the administrator's preview of the page drags nothing.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';

import PublicLink from '@/views/public/PublicLink.vue';
import PublicLinkPreview from '@brftech/filex-core/src/components/public/PublicLinkPreview.vue';
import { resetLocales } from '@brftech/filex-core';
import { shareDownloadUrl, shareDragUrl } from '@brftech/filex-core/src/composables/usePublicLink';
import { dragOutDownload } from '@brftech/filex-core/src/lib/dragOut';
import { isPublicStrings, publicStringsAnswer } from '../helpers/publicStrings';

function answer(status: number, body: unknown) {
  return { ok: status >= 200 && status < 300, status, statusText: '', json: async () => body, text: async () => JSON.stringify(body) };
}

function router(routes: Record<string, unknown>) {
  return vi.fn(async (url: string) => {
    for (const [key, body] of Object.entries(routes)) {
      if (url === key) return answer(200, body);
    }
    if (isPublicStrings(url)) return answer(200, publicStringsAnswer('en'));
    return answer(404, { error: 'not_found' });
  });
}

const fetchMock = vi.fn();
beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal('fetch', fetchMock);
  resetLocales();
});
afterEach(() => vi.unstubAllGlobals());

/** A drag starting on `el`, the way a browser hands it to the page; what it carries after. */
function dragFrom(el: Element): Map<string, string> {
  const data = new Map<string, string>();
  const dt = {
    types: [] as string[],
    setData: (t: string, v: string) => {
      data.set(t, v);
    },
    getData: (t: string) => data.get(t) ?? '',
    effectAllowed: 'all',
    dropEffect: 'none',
  };
  const ev = new Event('dragstart', { bubbles: true, cancelable: true });
  Object.defineProperty(ev, 'dataTransfer', { value: dt });
  el.dispatchEvent(ev);
  return data;
}

/** `<mime>:<name>:<url>` split at the first two colons, the url made relative to the page. */
function parse(v: string | undefined) {
  expect(v, 'the drag carries a DownloadURL').toBeTruthy();
  const s = v as string;
  const a = s.indexOf(':');
  const b = s.indexOf(':', a + 1);
  const url = new URL(s.slice(b + 1));
  expect(url.origin, 'absolute, on the page origin').toBe(location.origin);
  return { mime: s.slice(0, a), name: s.slice(a + 1, b), url: url.pathname + url.search };
}

const open = () => mount(PublicLink, { props: { kind: 'share', token: 'tok123' }, attachTo: document.body });

describe('the addresses', () => {
  it('a drag downloads through the click\'s door, the archive waited for, and says it is a drag', () => {
    expect(shareDragUrl('', 'tok')).toBe('/s/tok?download=1&drag=1');
    expect(shareDragUrl('', 'tok', { zip: true })).toBe('/s/tok?zip=wait&drag=1');
    expect(shareDragUrl('/filex/', 'tok', { path: 'a b/c#d.txt' })).toBe('/filex/s/tok/f/a%20b/c%23d.txt?download=1&drag=1');
    // The click's own addresses are what they were.
    expect(shareDownloadUrl('', 'tok')).toBe('/s/tok?download=1');
    expect(shareDownloadUrl('', 'tok', { zip: true })).toBe('/s/tok?zip=1');
    // A refusal answers with a page: in the language the visitor chose.
    expect(shareDownloadUrl('', 'tok', { path: 'x.txt', lang: 'tr' })).toBe('/s/tok/f/x.txt?download=1&lang=tr');
    expect(shareDownloadUrl('', 'tok', { path: 'x.txt' })).toBe('/s/tok/f/x.txt?download=1');
  });

  it('dragOutDownload: an absolute http(s) address only, the name kept to one field', () => {
    const el = document.createElement('a');
    document.body.appendChild(el);
    el.addEventListener('dragstart', (ev) => {
      dragOutDownload(ev as DragEvent, 'a:b.txt', '/s/t?download=1&drag=1', 'text/plain');
    });
    const got = dragFrom(el);
    const p = parse(got.get('DownloadURL'));
    expect(p).toEqual({ mime: 'text/plain', name: 'a_b.txt', url: '/s/t?download=1&drag=1' });
    const noDt = new Event('dragstart') as DragEvent;
    expect(dragOutDownload(noDt, 'a.txt', '/s/t')).toBe(false);
    el.remove();
  });
});

describe('the share page', () => {
  it('a folder: each file and the archive drag their download, and no PIN rides along', async () => {
    fetchMock.mockImplementation(
      router({
        '/api/public/s/tok123': {
          kind: 'folder',
          needs_pin: true,
          unlocked: true,
          node: { name: 'Films' },
          path: '',
          entries: [
            { name: 'sub', path: 'sub', is_dir: true },
            { name: 'notes.txt', path: 'notes.txt', is_dir: false, size: 2, mime: 'text/plain' },
          ],
        },
      }),
    );
    const w = open();
    await vi.waitFor(() => expect(w.find('[data-testid="public-entry-notes.txt"]').exists()).toBe(true));

    const file = parse(dragFrom(w.get('[data-testid="public-entry-notes.txt"]').element).get('DownloadURL'));
    expect(file).toEqual({ mime: 'text/plain', name: 'notes.txt', url: '/s/tok123/f/notes.txt?download=1&drag=1' });

    const zip = parse(dragFrom(w.get('[data-testid="public-share-zip"]').element).get('DownloadURL'));
    expect(zip).toEqual({ mime: 'application/zip', name: 'Films.zip', url: '/s/tok123?zip=wait&drag=1' });

    for (const u of [file.url, zip.url]) expect(u).not.toMatch(/pin/i);
    // The links a click follows are unchanged.
    expect(w.get('[data-testid="public-share-zip"]').attributes('href')).toBe('/s/tok123?zip=1&lang=en');
    w.unmount();
  });

  it('one document: its Download button drags the file', async () => {
    fetchMock.mockImplementation(
      router({ '/api/public/s/tok123': { kind: 'file', needs_pin: false, unlocked: true, node: { name: 'a.pdf', size: 1, mime: 'application/pdf' } } }),
    );
    const w = open();
    await vi.waitFor(() => expect(w.find('[data-testid="public-share-download"]').exists()).toBe(true));
    const p = parse(dragFrom(w.get('[data-testid="public-share-download"]').element).get('DownloadURL'));
    expect(p).toEqual({ mime: 'application/pdf', name: 'a.pdf', url: '/s/tok123?download=1&drag=1' });
    w.unmount();
  });

  it('the administrator\'s preview of the page drags nothing', async () => {
    fetchMock.mockImplementation(router({}));
    const w = mount(PublicLinkPreview, { props: { locale: 'en' }, attachTo: document.body });
    await flushPromises();
    const btn = w.find('[data-testid="public-share-download"]');
    expect(btn.exists()).toBe(true);
    expect(dragFrom(btn.element).has('DownloadURL')).toBe(false);
    w.unmount();
  });
});
