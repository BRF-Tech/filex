// An app's viewer on a share link (filex 0.63, core PublicShareBody +
// lib/shareAppApi): where the administrator lets an app run on links, the
// shared file opens in its viewer right on the page, in the frame's share
// link mode; with none, the page is what it always was. The viewer's reads
// and calls go to the link's own doors, with this visit's id.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';

import PublicLink from '@/views/public/PublicLink.vue';
import { resetLocales } from '@brftech/filex-core';
import { newVisitId, shareAppApi } from '@brftech/filex-core/src/lib/shareAppApi';
import { BridgeFailure } from '@brftech/filex-core/src/lib/appBridge';
import { isPublicStrings, publicStringsAnswer, publicTable } from '../helpers/publicStrings';

function answer(status: number, body: unknown) {
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: '',
    headers: new Headers(),
    json: async () => body,
    text: async () => JSON.stringify(body),
  };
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
  try {
    localStorage.clear();
  } catch {
    /* jsdom always has it */
  }
});
afterEach(() => vi.unstubAllGlobals());

const open = () => mount(PublicLink, { props: { kind: 'share', token: 'tok123' }, attachTo: document.body });

const PLAYER = {
  plugin: 'video',
  id: 'player',
  placement: 'viewer',
  label: { en: 'Video player' },
  applies: { kind: 'file', ext: ['mp4'] },
  ui: { url: '/_appui/video/0123456789abcdef/index.html', grants: ['files:read', 'ui', 'ui:media-stream'], engine: true, version: '1.0.0' },
};

describe('a shared file on its link page', () => {
  it('opens in the viewer the administrator let run on links, and keeps its download', async () => {
    fetchMock.mockImplementation(
      router({
        '/api/public/s/tok123': { kind: 'file', needs_pin: false, unlocked: true, node: { name: 'clip.mp4', size: 4, mime: 'video/mp4' } },
        '/api/public/s/tok123/viewers': { views: [PLAYER] },
      }),
    );
    const w = open();
    await vi.waitFor(() => expect(w.find('[data-testid="public-share-viewer"]').exists()).toBe(true));
    await vi.waitFor(() => expect(document.querySelector('[data-testid="public-share-viewer"] iframe')).toBeTruthy());
    const f = document.querySelector('[data-testid="public-share-viewer"] iframe')!;
    expect(f.getAttribute('sandbox')).toBe('allow-scripts');
    expect(f.getAttribute('src')).toBe('/_appui/video/0123456789abcdef/index.html');
    expect(w.find('[data-testid="public-share-download"]').exists()).toBe(true);
    w.unmount();
  });

  it('is the page it always was with no viewer for its kind, or none at all', async () => {
    fetchMock.mockImplementation(
      router({
        '/api/public/s/tok123': { kind: 'file', needs_pin: false, unlocked: true, node: { name: 'a.pdf', size: 1, mime: 'application/pdf' } },
        '/api/public/s/tok123/viewers': { views: [PLAYER] },
      }),
    );
    const pdf = open();
    await vi.waitFor(() => expect(pdf.find('[data-testid="public-share-download"]').exists()).toBe(true));
    await flushPromises();
    expect(pdf.find('[data-testid="public-share-viewer"]').exists()).toBe(false);
    pdf.unmount();

    fetchMock.mockImplementation(
      router({
        '/api/public/s/tok123': { kind: 'file', needs_pin: false, unlocked: true, node: { name: 'clip.mp4', size: 4, mime: 'video/mp4' } },
      }),
    );
    const none = open();
    await vi.waitFor(() => expect(none.find('[data-testid="public-share-download"]').exists()).toBe(true));
    await flushPromises();
    expect(none.find('[data-testid="public-share-viewer"]').exists()).toBe(false);
    none.unmount();
  });

  it('asks nothing about viewers before the PIN', async () => {
    fetchMock.mockImplementation(
      router({
        '/api/public/s/tok123': { kind: 'file', needs_pin: true, unlocked: false },
        '/api/public/s/tok123/viewers': { views: [PLAYER] },
      }),
    );
    const w = open();
    await vi.waitFor(() => expect(w.find('[data-testid="public-page-pin"]').exists()).toBe(true));
    await flushPromises();
    expect(fetchMock.mock.calls.map((c) => String(c[0]))).not.toContain('/api/public/s/tok123/viewers');
    w.unmount();
  });

  it('a folder: Open beside a file the viewer opens, and back to the list', async () => {
    fetchMock.mockImplementation(
      router({
        '/api/public/s/tok123': {
          kind: 'folder',
          needs_pin: false,
          unlocked: true,
          node: { name: 'Films' },
          path: '',
          entries: [
            { name: 'clip.mp4', path: 'clip.mp4', is_dir: false, size: 4, mime: 'video/mp4' },
            { name: 'notes.txt', path: 'notes.txt', is_dir: false, size: 2 },
          ],
        },
        '/api/public/s/tok123/viewers': { views: [PLAYER] },
      }),
    );
    const w = open();
    await vi.waitFor(() => expect(w.find('[data-testid="public-entry-open-clip.mp4"]').exists()).toBe(true));
    expect(w.find('[data-testid="public-entry-open-clip.mp4"]').text()).toBe(publicTable('en').view_open);
    expect(w.find('[data-testid="public-entry-open-notes.txt"]').exists()).toBe(false);

    await w.find('[data-testid="public-entry-open-clip.mp4"]').trigger('click');
    await vi.waitFor(() => expect(w.find('[data-testid="public-share-viewer"]').exists()).toBe(true));
    expect(w.find('[data-testid="public-share-viewer-close"]').text()).toBe(publicTable('en').view_close);
    await w.find('[data-testid="public-share-viewer-close"]').trigger('click');
    expect(w.find('[data-testid="public-share-viewer"]').exists()).toBe(false);
    expect(w.find('[data-testid="public-share-entries"]').exists()).toBe(true);
    w.unmount();
  });
});

describe('the link doors a viewer uses (lib/shareAppApi)', () => {
  const root = (tail = '') => `/api/public/s/tok123${tail}`;

  it('reads and calls under the link, with one visit id, and says a refusal by its kind only', async () => {
    const seen: Array<{ url: string; init?: RequestInit }> = [];
    const fetchImpl = vi.fn(async (url: string, init?: RequestInit) => {
      seen.push({ url, init });
      if (url.includes('/read')) return new Response('film', { status: 200 });
      if (url.endsWith('/call')) return new Response(JSON.stringify({ result: 7 }), { status: 200 });
      return new Response('{}', { status: 404 });
    }) as unknown as typeof fetch;
    const api = shareAppApi(root, { locale: () => 'tr', fetchImpl, visit: 'v'.repeat(20) });

    expect(await (await api.pluginUIRead('video', 'player', 'sub/clip.mp4')).text()).toBe('film');
    expect(seen[0].url).toBe('/api/public/s/tok123/app/video/player/read?path=sub%2Fclip.mp4');
    expect((seen[0].init?.headers as Record<string, string>)['Accept-Language']).toBe('tr');
    expect(seen[0].init?.credentials).toBe('same-origin');

    expect(await api.pluginUICall('video', 'player', { method: 'open', params: { a: 1 }, paths: ['sub/clip.mp4'] })).toEqual({ result: 7 });
    expect(seen[1].url).toBe('/api/public/s/tok123/app/video/player/call');
    expect(JSON.parse(String(seen[1].init?.body))).toEqual({ method: 'open', params: { a: 1 }, path: 'sub/clip.mp4', visit: 'v'.repeat(20) });
    expect(api.appUIUrl('/_appui/video/x/index.html')).toBe('/_appui/video/x/index.html');
  });

  it('a refusal is a bridge code, never the server text', async () => {
    const cases: Array<[number, unknown, string]> = [
      [401, { error: 'pin_required' }, 'unavailable'],
      [403, { error: 'not_granted' }, 'not_granted'],
      [404, { error: 'not_found' }, 'not_found'],
      [410, { error: 'gone', secret: 'x' }, 'unavailable'],
      [502, { error: 'plugin_error', message: 'the app said no' }, 'failed'],
      [500, { error: 'internal_error', detail: '/srv/storage/path' }, 'failed'],
    ];
    for (const [status, body, code] of cases) {
      const fetchImpl = (async () => new Response(JSON.stringify(body), { status })) as unknown as typeof fetch;
      const api = shareAppApi(root, { locale: () => 'en', fetchImpl });
      const err = await api.pluginUIRead('video', 'player', '').catch((e: unknown) => e);
      expect(err, String(status)).toBeInstanceOf(BridgeFailure);
      expect((err as BridgeFailure).code, String(status)).toBe(code);
      expect((err as BridgeFailure).message).not.toContain('/srv/');
    }
    const fetchImpl = (async () => new Response(JSON.stringify({ error: 'plugin_error', message: 'the app said no' }), { status: 502 })) as unknown as typeof fetch;
    const err = await shareAppApi(root, { locale: () => 'en', fetchImpl }).pluginUICall('video', 'player', { method: 'x', paths: [] }).catch((e: unknown) => e);
    expect((err as BridgeFailure).message).toBe('the app said no');
  });

  it('no viewers when the server has none to give or cannot answer', async () => {
    const broken = (async () => {
      throw new Error('offline');
    }) as unknown as typeof fetch;
    expect(await shareAppApi(root, { locale: () => 'en', fetchImpl: broken }).viewers()).toEqual({ views: [] });
    const refused = (async () => new Response('{}', { status: 401 })) as unknown as typeof fetch;
    expect(await shareAppApi(root, { locale: () => 'en', fetchImpl: refused }).viewers()).toEqual({ views: [] });
  });

  it('a visit id is random and fits the server rule', () => {
    const a = newVisitId();
    const b = newVisitId();
    expect(a).not.toBe(b);
    expect(a).toMatch(/^[A-Za-z0-9_-]{16,64}$/);
  });
});
