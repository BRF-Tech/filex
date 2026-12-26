// `ui.camera` (task #551): pictures for an app's interface, taken in filex's
// own dialog (modals/CameraModal.vue).
//
//  - the frame keeps no camera of its own: no `allow`, whatever the grant;
//  - without `ui:camera` the call is refused and no camera is opened;
//  - on a gesture in the frame the dialog opens at once, otherwise filex asks;
//  - the app gets the pictures the person kept, in their order, never the
//    stream; closed, it gets `cancelled`; no camera, `unavailable`;
//  - the camera is off when the dialog goes, also one that answers late.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import AppFrame from '@brftech/filex-core/src/components/plugin/AppFrame.vue';
import { cameraTrouble, photoSize, PHOTO_MAX_SIDE } from '@brftech/filex-core/src/lib/camera';
import { HELLO, LIMITS } from '../../../packages/app-ui/src/protocol';
import { teardownDom, unmountAll } from '../helpers/teardown';
import { answerAccountPrefs } from '../helpers/accountPrefs';

let shot = 0;
vi.mock('@brftech/filex-core/src/lib/camera', async (orig) => ({
  ...(await orig<typeof import('@brftech/filex-core/src/lib/camera')>()),
  // jsdom draws no video: each picture is one byte, its number.
  takePhoto: async () => ({ blob: new Blob([new Uint8Array([++shot])], { type: 'image/jpeg' }), width: 40, height: 30 }),
}));

answerAccountPrefs();

class FakeTrack extends EventTarget {
  stopped = false;
  constructor(readonly id: string) {
    super();
  }
  stop() {
    this.stopped = true;
  }
  getSettings() {
    return { deviceId: this.id };
  }
}
const tracks: FakeTrack[] = [];
function stream(id = 'back') {
  const track = new FakeTrack(id);
  tracks.push(track);
  return { getTracks: () => [track], getVideoTracks: () => [track] } as unknown as MediaStream;
}
const getUserMedia = vi.fn();
let cameras = ['back'];

beforeEach(() => {
  shot = 0;
  tracks.length = 0;
  cameras = ['back'];
  getUserMedia.mockReset().mockImplementation(async () => stream());
  Object.defineProperty(navigator, 'mediaDevices', {
    configurable: true,
    value: { getUserMedia, enumerateDevices: async () => cameras.map((deviceId) => ({ kind: 'videoinput', deviceId })) },
  });
  Object.defineProperty(HTMLMediaElement.prototype, 'srcObject', { configurable: true, writable: true, value: null });
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined);
  URL.createObjectURL = vi.fn(() => 'blob:photo');
  URL.revokeObjectURL = vi.fn();
});

afterEach(async () => {
  await teardownDom();
  vi.restoreAllMocks();
  delete (navigator as unknown as Record<string, unknown>).userActivation;
  delete (navigator as unknown as Record<string, unknown>).mediaDevices;
});

const settle = async () => {
  for (let i = 0; i < 4; i++) {
    await new Promise((r) => setTimeout(r, 0));
    await flushPromises();
  }
};

function fakeWindow() {
  const sent: Array<{ data: unknown; ports: MessagePort[] }> = [];
  return {
    sent,
    postMessage(data: unknown, _origin: string, transfer?: Transferable[]) {
      sent.push({ data, ports: (transfer ?? []) as MessagePort[] });
    },
  };
}

/** The answers each port is waiting for, by id: two calls may be open at once. */
const waiting = new WeakMap<MessagePort, Map<number, (v: any) => void>>();

function ask(port: MessagePort, id: number, method: string, params?: unknown, transfer: Transferable[] = []): Promise<any> {
  let open = waiting.get(port);
  if (!open) {
    const m = new Map<number, (v: any) => void>();
    port.onmessage = (ev) => {
      const done = m.get(ev.data?.id);
      if (!done) return;
      m.delete(ev.data.id);
      done(ev.data);
    };
    waiting.set(port, m);
    open = m;
  }
  const pending = open;
  return new Promise((resolve) => {
    pending.set(id, resolve);
    port.postMessage({ id, method, params }, transfer);
  });
}

const UI = { url: '/_appui/scanner/0123456789abcdef/index.html', grants: ['files:write', 'ui'], engine: false, version: '1.0.0' };
const CAMERA = { ...UI, grants: [...UI.grants, 'ui:camera'] };

async function connectFrame(props: Record<string, unknown> = {}, api: Record<string, unknown> = {}) {
  const w = mount(AppFrame, {
    props: {
      api: {
        appUIUrl: (u: string) => `about:blank#${u}`,
        ...api,
      },
      app: 'scanner', view: 'scan', placement: 'home', ui: UI, locale: 'en', title: 'Scanner', files: [],
      ...props,
    },
    attachTo: document.body,
  });
  await settle();
  const f = document.querySelector('iframe') as HTMLIFrameElement;
  const win = fakeWindow();
  Object.defineProperty(f, 'contentWindow', { get: () => win });
  window.dispatchEvent(new MessageEvent('message', { data: { type: HELLO, v: 1 }, source: win as unknown as Window, origin: 'null' }));
  return { w, port: win.sent[0].ports[0] };
}

/** Set it once the frame is up: an activation already live at mount is the one
 *  that opened the app, and does not count as a gesture in it (AppFrame). */
function activation(active: boolean) {
  Object.defineProperty(navigator, 'userActivation', { configurable: true, get: () => ({ isActive: active, hasBeenActive: active }) });
}

const by = <T extends HTMLElement = HTMLButtonElement>(id: string) => document.querySelector(`[data-testid="${id}"]`) as T | null;
/** The dialog comes with an import() of its own. */
async function until(what: string, ok: () => unknown) {
  for (let i = 0; i < 100; i++) {
    if (ok()) return;
    await new Promise((r) => setTimeout(r, 20));
  }
  throw new Error(`never: ${what}`);
}
const ready = () => until('a shutter that answers', () => by('camera-take') && !by('camera-take')!.disabled);
async function shoot() {
  by('camera-take')!.click();
  await settle();
}

describe('ui.camera', () => {
  it('is refused without the grant, and for a max that is no count; no camera is opened', async () => {
    activation(true);
    const { port } = await connectFrame({ ui: UI });
    expect((await ask(port, 1, 'ui.camera')).error.code).toBe('not_granted');
    unmountAll();
    const { port: p2 } = await connectFrame({ ui: CAMERA });
    for (const max of [0, -1, 1.5, '3']) {
      expect((await ask(p2, 2, 'ui.camera', { max })).error.code, String(max)).toBe('invalid');
    }
    expect(getUserMedia).not.toHaveBeenCalled();
    expect(by('camera')).toBeNull();
  });

  it('the frame is allowed no camera, with the grant or without', async () => {
    await connectFrame({ ui: CAMERA });
    const f = document.querySelector('iframe')!;
    expect(f.getAttribute('allow')).toBeNull();
    expect(f.getAttribute('sandbox')).toBe('allow-scripts');
  });

  it('hands over the pictures kept, in order, and turns the camera off', async () => {
    const { port } = await connectFrame({ ui: CAMERA });
    activation(true);
    const answer = ask(port, 1, 'ui.camera');
    await ready();
    expect(getUserMedia.mock.calls[0][0]).toMatchObject({ audio: false, video: { facingMode: { ideal: 'environment' } } });
    expect(by('camera-done')!.disabled).toBe(true);
    await shoot();
    await shoot();
    await shoot();
    document.querySelectorAll<HTMLButtonElement>('[data-testid="camera-remove"]')[1].click();
    await settle();
    by('camera-done')!.click();
    const { photos } = (await answer).result;
    expect(photos.map((p: { data: ArrayBuffer }) => new Uint8Array(p.data)[0])).toEqual([1, 3]);
    expect(photos[0]).toMatchObject({ mime: 'image/jpeg', width: 40, height: 30 });
    expect(tracks.every((t) => t.stopped)).toBe(true);
    await settle();
    expect(by('camera')).toBeNull();
    expect(URL.revokeObjectURL).toHaveBeenCalledTimes(3);
  });

  it('the shutter does not answer a click at once, and stops at max', async () => {
    const { port } = await connectFrame({ ui: CAMERA });
    activation(true);
    const answer = ask(port, 1, 'ui.camera', { max: 1 });
    await until('the dialog', () => by('camera-take'));
    await settle();
    expect(by('camera-take')!.disabled).toBe(true);
    await ready();
    await shoot();
    expect(by('camera-take')!.disabled).toBe(true);
    by('camera-done')!.click();
    expect((await answer).result.photos).toHaveLength(1);
    expect(LIMITS.maxPhotos).toBeGreaterThan(1);
  });

  it('without a gesture filex asks first; no opens nothing', async () => {
    activation(false);
    const { port } = await connectFrame({ ui: CAMERA });
    const answer = ask(port, 1, 'ui.camera');
    await until('the question', () => by('appframe-consent-deny'));
    expect(getUserMedia).not.toHaveBeenCalled();
    by('appframe-consent-deny')!.click();
    expect((await answer).error.code).toBe('cancelled');
    expect(getUserMedia).not.toHaveBeenCalled();
  });

  it('closed with pictures it asks, and then hands over none', async () => {
    const { port } = await connectFrame({ ui: CAMERA });
    activation(true);
    const answer = ask(port, 1, 'ui.camera');
    await ready();
    await shoot();
    by('camera-cancel')!.click();
    await settle();
    expect(by('camera-ask')).not.toBeNull();
    by('camera-keep')!.click();
    await settle();
    expect(by('camera-ask')).toBeNull();
    by('camera-cancel')!.click();
    await settle();
    by('camera-discard')!.click();
    expect((await answer).error.code).toBe('cancelled');
    expect(tracks.every((t) => t.stopped)).toBe(true);
  });

  it('a camera the browser refused: said, tried again on the click, `unavailable` when left', async () => {
    getUserMedia.mockRejectedValue(new DOMException('no', 'NotAllowedError'));
    const { port } = await connectFrame({ ui: CAMERA });
    activation(true);
    const answer = ask(port, 1, 'ui.camera');
    await until('why', () => by('camera-trouble'));
    expect(by('camera-trouble')!.textContent).toContain('not allowed');
    by('camera-retry')!.click();
    await settle();
    expect(getUserMedia).toHaveBeenCalledTimes(2);
    by('camera-cancel')!.click();
    expect((await answer).error.code).toBe('unavailable');
  });

  it('a page that has no camera to ask for answers `unavailable` without a dialog', async () => {
    Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: undefined });
    const { port } = await connectFrame({ ui: CAMERA });
    activation(true);
    expect((await ask(port, 1, 'ui.camera')).error.code).toBe('unavailable');
    expect(by('camera')).toBeNull();
  });

  it('one at a time', async () => {
    const { port } = await connectFrame({ ui: CAMERA });
    activation(true);
    const first = ask(port, 1, 'ui.camera');
    await ready();
    expect((await ask(port, 2, 'ui.camera')).error.code).toBe('unavailable');
    by('camera-cancel')!.click();
    expect((await first).error.code).toBe('cancelled');
  });

  it('a camera that answers after the frame is gone is let go', async () => {
    let give: (s: MediaStream) => void = () => undefined;
    getUserMedia.mockImplementation(() => new Promise((r) => (give = r)));
    const { w, port } = await connectFrame({ ui: CAMERA });
    activation(true);
    void ask(port, 1, 'ui.camera');
    await until('the camera asked for', () => getUserMedia.mock.calls.length);
    w.unmount();
    give(stream());
    await settle();
    expect(tracks).toHaveLength(1);
    expect(tracks[0].stopped).toBe(true);
  });

  it('switches between the cameras there are, and turns the one before off', async () => {
    cameras = ['back', 'front'];
    const { port } = await connectFrame({ ui: CAMERA });
    activation(true);
    const answer = ask(port, 1, 'ui.camera');
    await ready();
    await until('the switch', () => by('camera-switch'));
    getUserMedia.mockImplementation(async () => stream('front'));
    by('camera-switch')!.click();
    await ready();
    expect(getUserMedia.mock.calls[1][0]).toMatchObject({ video: { deviceId: { exact: 'front' } } });
    expect(tracks.map((t) => t.stopped)).toEqual([true, false]);
    by('camera-cancel')!.click();
    await answer;
    expect(tracks[1].stopped).toBe(true);
  });
});

describe('lib/camera', () => {
  it('says why there is no camera', () => {
    expect(cameraTrouble(new DOMException('', 'NotAllowedError'))).toBe('refused');
    expect(cameraTrouble(new DOMException('', 'SecurityError'))).toBe('refused');
    expect(cameraTrouble(new DOMException('', 'NotFoundError'))).toBe('missing');
    expect(cameraTrouble(new DOMException('', 'NotReadableError'))).toBe('failed');
    expect(cameraTrouble(undefined)).toBe('failed');
  });

  it('keeps a picture as it is, or its longest side at the limit', () => {
    expect(photoSize(3840, 2160)).toEqual({ width: 3840, height: 2160 });
    expect(photoSize(3000, 8192)).toEqual({ width: 1500, height: PHOTO_MAX_SIDE });
  });
});
