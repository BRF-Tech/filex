// A video this browser cannot play says so (GitHub #145, the core half).
//
// ⚠ The report: a phone's .mov (HEVC) opened in the preview as the browser's
// own player with no picture - a black box, or a play button that did nothing
// - and the preview looked broken. Whether the browser can play it is
// measured by PLAYING it (lib/videoPlayability): a media error, metadata with
// no picture, or a play that brings no frame. Then the viewer says "This
// browser cannot play this video", why (the codec - never the size), and
// offers the download and "Open with <app>" for each installed app that opens
// it. No app, no such button.
//
// Task #384 sharpened what is NOT the codec: a file with sound and no video
// track is an audio file (it plays, as sound); a file that could not be loaded
// (404, a server error, no connection) says "could not be loaded" with Try
// again; and the Space peek (QuickLook) offers the same buttons as the viewer.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import QuickLook from '@brftech/filex-core/src/components/QuickLook.vue';
import SurfacePreview from '@brftech/filex-core/src/components/plugin/nodes/SurfacePreview.vue';
import { FRAME_WAIT_MS, readMediaError, watchFrames } from '@brftech/filex-core/src/lib/videoPlayability';
import { BUILTIN_VIEWER, openHandlerId, type OpenHandler } from '@brftech/filex-core/src/lib/appViewer';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import type { PluginViewRow } from '@brftech/filex-core/src/types/Plugins';

const REPO = resolve(__dirname, '../../..');

const film = {
  path: 'arsiv://tatil/IMG_0412.mov',
  basename: 'IMG_0412.mov',
  type: 'file',
  extension: 'mov',
  size: 734_003_200,
  last_modified: 1_757_376_000,
} as FileNode;

const player = {
  plugin: 'videoplayer',
  id: 'play',
  label: 'Video Player',
  placement: 'viewer',
  ui: 'ui/index.html',
  applies: { extensions: ['mov', 'mp4', 'mkv'] },
} as unknown as PluginViewRow;

const appHandler: OpenHandler = { id: openHandlerId(player), view: player };
const builtin: OpenHandler = { id: BUILTIN_VIEWER, view: null };

enableAutoUnmount(afterEach);
beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 200 })));
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function viewer(props: Record<string, unknown> = {}) {
  return mount(PreviewModal, {
    props: {
      open: true,
      locale: 'en',
      file: film,
      openMode: 'view',
      previewUrl: (p: string) => `/preview?path=${p}`,
      downloadUrl: (p: string) => `/download?path=${p}`,
      ...props,
    },
  });
}

/** The `<video>`, its read-only state set the way a browser would. */
function videoOf(w: VueWrapper, state: Record<string, unknown> = {}) {
  const v = w.get('video');
  for (const [k, value] of Object.entries(state)) {
    Object.defineProperty(v.element, k, { value, configurable: true, writable: true });
  }
  return v;
}

const verdict = (w: VueWrapper) => w.find('[data-testid="video-unplayable"]');
const loadFailure = (w: VueWrapper) => w.find('[data-testid="video-load-failed"]');

/** An ISO box: size, type, content. */
function box(type: string, ...parts: Uint8Array[]): Uint8Array {
  const len = 8 + parts.reduce((n, p) => n + p.length, 0);
  const out = new Uint8Array(len);
  new DataView(out.buffer).setUint32(0, len);
  out.set(new TextEncoder().encode(type), 4);
  let at = 8;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}
/** A track whose handler is `kind` ('vide', 'soun'). */
const trak = (kind: string) =>
  box('trak', box('tkhd', new Uint8Array(84)), box('mdia', box('mdhd', new Uint8Array(24)), box('hdlr', new Uint8Array(8), new TextEncoder().encode(kind), new Uint8Array(13))));
/** A small MP4 holding these tracks. */
const mp4 = (...kinds: string[]) => {
  const parts = [box('ftyp', new TextEncoder().encode('isom\0\0\0\0isommp41')), box('moov', box('mvhd', new Uint8Array(100)), ...kinds.map(trak)), box('mdat', new Uint8Array(64))];
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
};

/** A server that answers byte ranges of `bytes` - and, for anything else, 404. */
function rangeServer(bytes: Uint8Array) {
  return vi.fn(async (_url: unknown, init?: RequestInit) => {
    const range = new Headers(init?.headers).get('Range');
    const m = range ? /bytes=(\d+)-(\d+)/.exec(range) : null;
    if (!m) return new Response(bytes, { status: 200 });
    const from = Number(m[1]);
    const to = Math.min(Number(m[2]), bytes.length - 1);
    return new Response(bytes.slice(from, to + 1), { status: 206, headers: { 'Content-Range': `bytes ${from}-${to}/${bytes.length}` } });
  });
}

describe('a video the browser reports it cannot decode', () => {
  it('says so, says why, and offers the download', async () => {
    const w = viewer();
    await videoOf(w, { error: { code: 3 } }).trigger('error');
    expect(verdict(w).exists()).toBe(true);
    expect(verdict(w).text()).toContain(en['viewer.video.unplayable']);
    expect(w.get('[data-testid="video-unplayable-reason"]').text()).toBe(en['viewer.video.reason.codec']);
    expect(w.get('[data-testid="video-download"]').attributes('href')).toBe(`/download?path=${film.path}`);
    expect(w.find('video').exists(), 'the dead player is gone').toBe(false);
  });

  it('names an unsupported format or codec as such, once the address answers', async () => {
    const w = viewer();
    await videoOf(w, { error: { code: 4 } }).trigger('error');
    await flushPromises();
    expect(verdict(w).attributes('data-reason')).toBe('format');
    expect(w.get('[data-testid="video-unplayable-reason"]').text()).toBe(en['viewer.video.reason.format']);
  });

  it('never blames the size', () => {
    for (const key of Object.keys(en).filter((k) => k.startsWith('viewer.video.'))) {
      expect(en[key], key).not.toMatch(/\b(size|large|big|MB|GB)\b/i);
    }
  });

  it('says it in Turkish', async () => {
    const w = viewer({ locale: 'tr' });
    await videoOf(w, { error: { code: 3 } }).trigger('error');
    expect(verdict(w).text()).toContain('Bu tarayıcı bu videoyu oynatamıyor');
    expect(verdict(w).text()).toContain(tr['viewer.video.reason.codec']);
  });
});

describe('a video that could not be loaded', () => {
  it('a server error is a failed load, not a format: it says so and offers Try again', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('gone', { status: 404 })));
    const w = viewer();
    await videoOf(w, { error: { code: 4 } }).trigger('error');
    await flushPromises();
    expect(verdict(w).exists(), 'not "this browser does not support its format"').toBe(false);
    expect(loadFailure(w).attributes('data-reason')).toBe('server');
    expect(loadFailure(w).text()).toContain(en['viewer.video.load_failed']);
    expect(w.get('[data-testid="video-load-failed-reason"]').text()).toBe('The server could not send it (error 404).');
    expect(w.find('[data-testid="video-download"]').exists()).toBe(true);
  });

  it('Try again loads the video afresh', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('busy', { status: 503 })));
    const w = viewer();
    await videoOf(w, { error: { code: 4 } }).trigger('error');
    await flushPromises();
    await w.get('[data-testid="video-retry"]').trigger('click');
    expect(loadFailure(w).exists()).toBe(false);
    expect(w.find('video').exists(), 'a new player, a new load').toBe(true);
  });

  it('a dropped connection is a failed load', async () => {
    const w = viewer();
    await videoOf(w, { error: { code: 2 } }).trigger('error');
    expect(loadFailure(w).attributes('data-reason')).toBe('network');
    expect(w.get('[data-testid="video-load-failed-reason"]').text()).toBe(en['viewer.video.reason.network']);
  });

  it('offline, the same media error is the connection too', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))));
    Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => false });
    try {
      const w = viewer();
      await videoOf(w, { error: { code: 4 } }).trigger('error');
      await flushPromises();
      expect(loadFailure(w).attributes('data-reason')).toBe('network');
    } finally {
      delete (navigator as unknown as { onLine?: unknown }).onLine;
    }
  });

  it('an address that could not be asked leaves the format verdict', async () => {
    // A refused cross-origin read fails like a dropped connection: no grounds
    // to call it a failed load.
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))));
    const w = viewer();
    await videoOf(w, { error: { code: 4 } }).trigger('error');
    await flushPromises();
    expect(verdict(w).attributes('data-reason')).toBe('format');
  });

  it('says it in Turkish', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('gone', { status: 404 })));
    const w = viewer({ locale: 'tr' });
    await videoOf(w, { error: { code: 4 } }).trigger('error');
    await flushPromises();
    expect(loadFailure(w).text()).toContain('Bu video yüklenemedi');
    expect(loadFailure(w).text()).toContain('Sunucu videoyu gönderemedi (hata 404).');
    expect(loadFailure(w).text()).toContain(tr['error.retry']);
  });
});

describe('a file with sound and no picture', () => {
  it('no video track at all: an audio file, played as sound', async () => {
    const w = viewer();
    await videoOf(w, { videoWidth: 0, videoHeight: 0, videoTracks: { length: 0 } }).trigger('loadedmetadata');
    await flushPromises();
    expect(verdict(w).exists()).toBe(false);
    expect(w.get('video').attributes('data-mode')).toBe('audio');
    expect(w.get('video').classes()).toContain('fe-vpreview__sound');
    expect(w.find('[data-testid="video-sound-only"]').exists(), 'nothing to warn about').toBe(false);
  });

  it('plays on: no frame is waited for in a file that has none', async () => {
    const w = viewer();
    const v = videoOf(w, { videoWidth: 0, videoHeight: 0, videoTracks: { length: 0 }, paused: false, requestVideoFrameCallback: vi.fn(() => 1) });
    await v.trigger('loadedmetadata');
    await flushPromises();
    await v.trigger('playing');
    vi.advanceTimersByTime(FRAME_WAIT_MS * 2);
    await flushPromises();
    expect(verdict(w).exists()).toBe(false);
  });

  it('waits for no frame while the file is being asked whether it has a picture', async () => {
    let answer: ((r: Response) => void) | undefined;
    vi.stubGlobal(
      'fetch',
      vi.fn(
        () =>
          new Promise<Response>((done) => {
            answer = done;
          }),
      ),
    );
    const w = viewer();
    const v = videoOf(w, { videoWidth: 0, videoHeight: 0, paused: false, requestVideoFrameCallback: vi.fn(() => 1), cancelVideoFrameCallback: vi.fn() });
    await v.trigger('loadedmetadata');
    await v.trigger('playing');
    vi.advanceTimersByTime(FRAME_WAIT_MS * 2);
    await flushPromises();
    expect(verdict(w).exists(), 'not "no picture came" for a file that may have none').toBe(false);
    answer?.(new Response(mp4('soun'), { status: 200 }));
    await flushPromises();
    expect(w.get('video').attributes('data-mode')).toBe('audio');
    expect(verdict(w).exists()).toBe(false);
  });

  it('a video track the browser shows nothing of is the codec', async () => {
    const w = viewer();
    await videoOf(w, { videoWidth: 0, videoHeight: 0, videoTracks: { length: 1 } }).trigger('loadedmetadata');
    await flushPromises();
    expect(verdict(w).attributes('data-reason')).toBe('no-picture');
  });

  it('where the browser keeps no track list, the file’s own header is asked', async () => {
    vi.stubGlobal('fetch', rangeServer(mp4('soun')));
    const w = viewer();
    await videoOf(w, { videoWidth: 0, videoHeight: 0 }).trigger('loadedmetadata');
    await flushPromises();
    expect(w.get('video').attributes('data-mode')).toBe('audio');

    vi.stubGlobal('fetch', rangeServer(mp4('vide', 'soun')));
    const phone = viewer();
    await videoOf(phone, { videoWidth: 0, videoHeight: 0 }).trigger('loadedmetadata');
    await flushPromises();
    expect(verdict(phone).attributes('data-reason')).toBe('no-picture');
  });

  it('not known: the sound plays, and the viewer says only the sound does', async () => {
    // The default fetch answers '{}': not a container this can read.
    const w = viewer({ openHandlers: [appHandler, builtin] });
    await videoOf(w, { videoWidth: 0, videoHeight: 0 }).trigger('loadedmetadata');
    await flushPromises();
    expect(verdict(w).exists()).toBe(false);
    expect(w.get('video').attributes('data-mode')).toBe('sound-only');
    const note = w.get('[data-testid="video-sound-only"]');
    expect(note.text()).toContain(en['viewer.video.sound_only']);
    expect(note.find('[data-testid="video-download"]').exists()).toBe(true);
    expect(note.find(`[data-testid="video-open-with-${appHandler.id}"]`).exists()).toBe(true);
  });
});

describe('a video whose picture never comes', () => {
  it('metadata with no picture from a video track: the sound would play over nothing', async () => {
    const w = viewer();
    await videoOf(w, { videoWidth: 0, videoHeight: 0, videoTracks: { length: 1 } }).trigger('loadedmetadata');
    await flushPromises();
    expect(verdict(w).attributes('data-reason')).toBe('no-picture');
  });

  it('metadata with a picture is a video like any other', async () => {
    const w = viewer();
    await videoOf(w, { videoWidth: 1920, videoHeight: 1080 }).trigger('loadedmetadata');
    expect(verdict(w).exists()).toBe(false);
  });

  it('play pressed, and no frame within the wait', async () => {
    const w = viewer();
    const v = videoOf(w, { paused: false, requestVideoFrameCallback: vi.fn(() => 1), cancelVideoFrameCallback: vi.fn() });
    await v.trigger('playing');
    vi.advanceTimersByTime(FRAME_WAIT_MS - 1);
    await flushPromises();
    expect(verdict(w).exists(), 'not before the wait is over').toBe(false);
    vi.advanceTimersByTime(2);
    await flushPromises();
    expect(verdict(w).attributes('data-reason')).toBe('no-frames');
    expect(w.get('[data-testid="video-unplayable-reason"]').text()).toBe(en['viewer.video.reason.no_frames']);
  });

  it('a frame that comes keeps the player', async () => {
    const w = viewer();
    const v = videoOf(w, {
      paused: false,
      requestVideoFrameCallback: vi.fn((cb: () => void) => {
        setTimeout(cb, 40);
        return 1;
      }),
      cancelVideoFrameCallback: vi.fn(),
    });
    await v.trigger('playing');
    vi.advanceTimersByTime(FRAME_WAIT_MS * 2);
    await flushPromises();
    expect(verdict(w).exists()).toBe(false);
  });

  it('a pause or a slow connection is not a codec', async () => {
    const w = viewer();
    const v = videoOf(w, { paused: false, requestVideoFrameCallback: vi.fn(() => 1), cancelVideoFrameCallback: vi.fn() });
    await v.trigger('playing');
    vi.advanceTimersByTime(1000);
    await v.trigger('waiting');
    vi.advanceTimersByTime(FRAME_WAIT_MS * 2);
    await flushPromises();
    expect(verdict(w).exists()).toBe(false);
  });

  it('measures by the clock where a browser has no frame callback', async () => {
    const w = viewer();
    // The browser holds the data, yet the time does not move.
    const v = videoOf(w, {
      paused: false,
      currentTime: 0,
      readyState: 4,
      requestVideoFrameCallback: undefined,
      getVideoPlaybackQuality: undefined,
    });
    await v.trigger('playing');
    vi.advanceTimersByTime(FRAME_WAIT_MS + 1);
    await flushPromises();
    expect(verdict(w).attributes('data-reason')).toBe('no-frames');
  });

  it('starts over for the next file', async () => {
    const w = viewer();
    await videoOf(w, { error: { code: 3 } }).trigger('error');
    expect(verdict(w).exists()).toBe(true);
    await w.setProps({ file: { ...film, path: 'arsiv://tatil/IMG_0413.mp4', basename: 'IMG_0413.mp4', extension: 'mp4' } });
    expect(verdict(w).exists()).toBe(false);
    expect(w.find('video').exists()).toBe(true);
  });
});

describe('what can be done with it', () => {
  it('offers "Open with <app>" for each installed app that opens it', async () => {
    const w = viewer({ openHandlers: [appHandler, builtin] });
    await videoOf(w, { error: { code: 3 } }).trigger('error');
    const open = w.get(`[data-testid="video-open-with-${appHandler.id}"]`);
    expect(open.text()).toBe('Open with Video Player');
    // filex's own viewer is the one that could not play it.
    expect(w.find(`[data-testid="video-open-with-${BUILTIN_VIEWER}"]`).exists()).toBe(false);
    await open.trigger('click');
    expect(w.emitted('open-with')).toEqual([[appHandler.id]]);
  });

  it('offers the download alone when no app is installed', async () => {
    const w = viewer({ openHandlers: [builtin] });
    await videoOf(w, { error: { code: 3 } }).trigger('error');
    expect(w.findAll('[data-testid^="video-open-with-"]')).toHaveLength(0);
    expect(w.find('[data-testid="video-download"]').exists()).toBe(true);
  });

  it('an app surface’s preview says the same, with its download', async () => {
    if (!('revokeObjectURL' in URL)) (URL as unknown as { revokeObjectURL: () => void }).revokeObjectURL = () => {};
    const w = mount(SurfacePreview, {
      props: {
        path: film.path,
        locale: 'en',
        api: { fetchBlob: vi.fn(async () => ({ url: 'blob:film', mime: 'video/quicktime', blob: new Blob() })) },
      },
    });
    await flushPromises();
    await videoOf(w, { error: { code: 4 } }).trigger('error');
    await flushPromises();
    expect(verdict(w).text()).toContain(en['viewer.video.unplayable']);
    const dl = w.get('[data-testid="video-download"]');
    expect(dl.attributes('href')).toBe('blob:film');
    expect(dl.attributes('download')).toBe('IMG_0412.mov');
  });

  it('the Space peek is the same viewer, with the same buttons', async () => {
    const w = mount(QuickLook, {
      props: {
        open: true,
        locale: 'en',
        file: film,
        previewUrl: (p: string) => `/preview?path=${p}`,
        downloadUrl: (p: string) => `/download?path=${p}`,
        openHandlers: [appHandler, builtin],
      },
    });
    await videoOf(w, { error: { code: 3 } }).trigger('error');
    expect(verdict(w).text()).toContain(en['viewer.video.unplayable']);
    expect(w.find('[data-testid="video-download"]').exists()).toBe(true);
    const open = w.get(`[data-testid="video-open-with-${appHandler.id}"]`);
    expect(open.text()).toBe('Open with Video Player');
    await open.trigger('click');
    expect(w.emitted('open-with')).toEqual([[appHandler.id]]);
  });

  it('every host hands the viewer the file’s handlers and acts on the choice', () => {
    const explorer = readFileSync(resolve(REPO, 'packages/core/src/FileExplorer.vue'), 'utf8');
    expect(explorer).toMatch(/:open-handlers="previewOpenHandlers/);
    expect(explorer).toMatch(/@open-with="previewOpenWith"/);
    expect(explorer).toMatch(/:open-handlers="quickLookOpenHandlers/);
    expect(explorer).toMatch(/@open-with="quickLookOpenWith"/);
    const editor = readFileSync(resolve(REPO, 'web/src/views/Editor.vue'), 'utf8');
    expect(editor).toMatch(/:open-handlers="openHandlers"/);
    expect(editor).toMatch(/@open-with="openWith"/);
  });
});

describe('lib/videoPlayability', () => {
  it('an aborted load says nothing about the video', () => {
    for (const code of [1, undefined, null]) expect(readMediaError(code)).toBeNull();
  });

  it('counts decoded frames where a browser can, not the clock', () => {
    const onNoFrames = vi.fn();
    let frames = 0;
    const v = {
      paused: false,
      currentTime: 0,
      readyState: 4,
      getVideoPlaybackQuality: () => ({ totalVideoFrames: frames }),
    } as unknown as HTMLVideoElement;
    watchFrames(v, onNoFrames);
    (v as { currentTime: number }).currentTime = 3.9; // the sound plays on
    vi.advanceTimersByTime(FRAME_WAIT_MS + 1);
    expect(onNoFrames).toHaveBeenCalledTimes(1);

    const fine = vi.fn();
    frames = 96;
    watchFrames(v, fine);
    vi.advanceTimersByTime(FRAME_WAIT_MS + 1);
    expect(fine).not.toHaveBeenCalled();
  });

  it('waits again while the page is hidden', () => {
    const onNoFrames = vi.fn();
    const v = { paused: false, requestVideoFrameCallback: () => 1 } as unknown as HTMLVideoElement;
    // The getter lives a few prototypes up; an own property shadows it.
    let visibility: DocumentVisibilityState = 'hidden';
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility });
    try {
      watchFrames(v, onNoFrames);
      vi.advanceTimersByTime(FRAME_WAIT_MS * 3);
      expect(onNoFrames).not.toHaveBeenCalled();
      visibility = 'visible';
      vi.advanceTimersByTime(FRAME_WAIT_MS + 1);
      expect(onNoFrames).toHaveBeenCalledTimes(1);
    } finally {
      delete (document as unknown as { visibilityState?: unknown }).visibilityState;
    }
  });
});
