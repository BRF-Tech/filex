// Task #494: under a sign-in an element cannot carry, the viewer fetches a
// picture, a PDF, a sound or a film itself and shows it from memory.
//
// Red before: the viewer handed `<img>`, `<audio>`, the video player and the
// PDF `<object>` the preview address. On the filex phone app (bearer) the
// request went out without its header and came back 401: photo.jpg opened to
// a broken picture and its name (phone round, 2026-12-16). Which files are
// fetched is measured in tests/lib/mediaSource.test.ts; here the mounted
// viewer, and the wiring on the source the build ships.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { readFileSync } from 'node:fs';
import path from 'node:path';

import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import VideoPreview from '@brftech/filex-core/src/components/VideoPreview.vue';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import { MEDIA_FETCH_MAX_BYTES } from '@brftech/filex-core/src/lib/mediaSource';

const root = path.resolve(__dirname, '../../..');
const read = (p: string) => readFileSync(path.join(root, p), 'utf8');

const node = (name: string, size = 2048): FileNode =>
  ({
    path: `docs://photos/${name}`,
    basename: name,
    type: 'file',
    extension: name.split('.').pop(),
    size,
    last_modified: 1_757_376_000,
  }) as FileNode;

const previewOf = (p: string) => `/preview?path=${p}`;
const SIGN_IN = { Accept: 'application/json', Authorization: 'Bearer k', 'Content-Type': 'application/json' };

const mounted: VueWrapper[] = [];
let made: Blob[];
let revoked: string[];

function mountViewer(file: FileNode, props: Record<string, unknown> = {}) {
  const w = mount(PreviewModal, {
    attachTo: document.body,
    props: {
      open: true,
      locale: 'en',
      file,
      previewUrl: previewOf,
      downloadUrl: (p: string) => `/download?path=${p}`,
      authHeaders: async () => ({ ...SIGN_IN }),
      authCredentials: 'same-origin',
      fetchMedia: true,
      ...props,
    },
  });
  mounted.push(w);
  return w;
}

/** The fetch stub: the preview of a file answers `answer`, anything else an
 *  empty 200. */
function serve(answer: { status?: number; type?: string; body?: string } = {}) {
  const fn = vi.fn(async (url: string) => {
    if (!String(url).startsWith('/preview?')) {
      return { ok: true, status: 200, headers: new Headers(), text: async () => '', json: async () => ({}), blob: async () => new Blob([]) };
    }
    const status = answer.status ?? 200;
    const type = answer.type ?? 'image/png';
    return {
      ok: status < 400,
      status,
      statusText: status < 400 ? 'OK' : 'Unauthorized',
      headers: new Headers({ 'content-type': type }),
      text: async () => (status < 400 ? '' : '{"error":"unauthorized"}'),
      blob: async () => new Blob([answer.body ?? 'bytes'], { type }),
    };
  });
  vi.stubGlobal('fetch', fn);
  return fn;
}

const previewCalls = (fn: ReturnType<typeof serve>) => fn.mock.calls.filter(([u]) => String(u).startsWith('/preview?'));

beforeEach(() => {
  made = [];
  revoked = [];
  URL.createObjectURL = vi.fn((b: Blob) => {
    made.push(b);
    return `blob:test/${made.length}`;
  });
  URL.revokeObjectURL = vi.fn((u: string) => {
    revoked.push(u);
  });
});

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
  vi.unstubAllGlobals();
});

describe('a picture under a header sign-in', () => {
  it('is fetched with the sign-in and shown from memory', async () => {
    const fetchFn = serve();
    const w = mountViewer(node('photo.png'));
    expect(w.find('[data-testid="preview-media-loading"]').exists(), 'it waits for its bytes').toBe(true);
    expect(w.find('img.fe-preview__image').exists(), 'no element before them').toBe(false);
    await flushPromises();

    const [url, init] = previewCalls(fetchFn)[0]!;
    expect(url).toBe('/preview?path=docs://photos/photo.png');
    const headers = (init as RequestInit).headers as Record<string, string>;
    expect(headers.Authorization).toBe('Bearer k');
    expect(headers['Content-Type'], 'a GET carries no body type').toBeUndefined();
    expect(w.find('img.fe-preview__image').attributes('src')).toBe('blob:test/1');
  });

  it('says why it could not be shown, and offers the Download', async () => {
    serve({ status: 401 });
    const w = mountViewer(node('photo.png'));
    await flushPromises();
    expect(w.find('img.fe-preview__image').exists()).toBe(false);
    const err = w.find('[data-testid="preview-media-error"]');
    expect(err.exists()).toBe(true);
    expect(err.find('a').attributes('href')).toBe('/download?path=docs://photos/photo.png');
  });

  it('does not show a login page a proxy answered as the picture', async () => {
    serve({ type: 'text/html; charset=utf-8', body: '<html>sign in</html>' });
    const w = mountViewer(node('photo.png'));
    await flushPromises();
    expect(made).toHaveLength(0);
    expect(w.find('img.fe-preview__image').exists()).toBe(false);
    expect(w.find('[data-testid="preview-media-error"]').exists()).toBe(true);
  });

  it('gives back the memory when the viewer closes or the file changes', async () => {
    serve();
    const w = mountViewer(node('photo.png'));
    await flushPromises();
    await w.setProps({ file: node('other.png') });
    await flushPromises();
    expect(revoked).toContain('blob:test/1');
    expect(w.find('img.fe-preview__image').attributes('src')).toBe('blob:test/2');
    await w.setProps({ open: false });
    expect(revoked).toContain('blob:test/2');
  });
});

describe('without a header sign-in', () => {
  it('hands the element the preview address and fetches nothing', async () => {
    const fetchFn = serve();
    const w = mountViewer(node('photo.png'), { fetchMedia: false });
    await flushPromises();
    expect(previewCalls(fetchFn)).toHaveLength(0);
    expect(w.find('img.fe-preview__image').attributes('src')).toBe('/preview?path=docs://photos/photo.png');
  });

  it('never fetches a copy already in memory (an encrypted folder)', async () => {
    const fetchFn = serve();
    const w = mountViewer(node('photo.png'), { previewUrl: () => 'blob:decrypted/1' });
    await flushPromises();
    expect(previewCalls(fetchFn)).toHaveLength(0);
    expect(w.find('img.fe-preview__image').attributes('src')).toBe('blob:decrypted/1');
  });
});

describe('a sound, a film, a PDF', () => {
  it('fetches a sound up to the limit', async () => {
    serve({ type: 'audio/mpeg' });
    const w = mountViewer(node('song.mp3', 5_000_000));
    await flushPromises();
    expect(w.find('audio.fe-preview__audio').attributes('src')).toBe('blob:test/1');
  });

  it('leaves a film past the limit to the player, which says it could not load it', async () => {
    const fetchFn = serve({ type: 'video/mp4' });
    const w = mountViewer(node('film.mp4', MEDIA_FETCH_MAX_BYTES + 1));
    await flushPromises();
    expect(previewCalls(fetchFn).length, 'not pulled whole into the page').toBeLessThanOrEqual(1);
    expect(made).toHaveLength(0);
    expect(w.findComponent(VideoPreview).props('src')).toBe('/preview?path=docs://photos/film.mp4');
  });

  it('shows a PDF by its own type even when the answer names none', async () => {
    serve({ type: 'application/octet-stream' });
    const w = mountViewer(node('report.pdf'));
    await flushPromises();
    expect(w.find('object.fe-preview__iframe').attributes('data')).toBe('blob:test/1');
    expect(made[0]!.type).toBe('application/pdf');
  });

  it('does not fetch a PDF where the page cannot draw one (a phone’s WebView)', async () => {
    const fetchFn = serve({ type: 'application/pdf' });
    Object.defineProperty(navigator, 'pdfViewerEnabled', { value: false, configurable: true });
    try {
      const w = mountViewer(node('report.pdf'));
      await flushPromises();
      expect(previewCalls(fetchFn)).toHaveLength(0);
      expect(w.find('object.fe-preview__iframe').attributes('data')).toBe('/preview?path=docs://photos/report.pdf');
    } finally {
      delete (navigator as { pdfViewerEnabled?: boolean }).pdfViewerEnabled;
    }
  });
});

describe('the wiring', () => {
  const fe = read('packages/core/src/FileExplorer.vue');

  it('asks lib/mediaSource with the sign-in and the host’s word', () => {
    expect(fe).toContain(
      'const viewerFetchesMedia = computed(() => mediaNeedsFetch(props.config.auth, props.config.mediaRequestsSigned));',
    );
  });

  it('hands it to the viewer and to quick look', () => {
    expect(fe.match(/:fetch-media="viewerFetchesMedia /g)).toHaveLength(2);
    expect(read('packages/core/src/components/QuickLook.vue')).toContain(':fetch-media="fetchMedia"');
  });

  it('the web app says its session cookie signs them', () => {
    const explore = read('web/src/views/Explore.vue');
    const config = explore.slice(explore.indexOf('const explorerConfig = computed<ExplorerConfig | null>(() => {'));
    expect(config.slice(0, 1500)).toContain('mediaRequestsSigned: true,');
  });

  it('the desktop app says its main process signs the elements’ requests', () => {
    const app = read('desktop/ui/app.html');
    const explorerConfig = app.slice(app.indexOf("explorer = document.createElement('filex-explorer');"));
    expect(explorerConfig.slice(0, 1200)).toContain('mediaRequestsSigned: true,');
  });
});
