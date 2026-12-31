// The live socket's `bell.changed` frame: a notification was written for this
// person (backend internal/realtime/bell.go), so the bell asks at once instead
// of at its next 15-second poll. It is passed on by lib/bellNews, because the
// socket is the explorer's and the bell may be the page's.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises } from '@vue/test-utils';

import { useRealtime } from '@brftech/filex-core/src/composables/useRealtime';
import { onAppsNews } from '@brftech/filex-core/src/lib/appsNews';
import { BELL_SPREAD_MS, announceBellNews, onBellNews } from '@brftech/filex-core/src/lib/bellNews';

interface FakeSocket {
  onmessage?: (ev: MessageEvent) => void;
  onopen?: () => void;
  onclose?: () => void;
}
let sockets: FakeSocket[] = [];
let stops: Array<() => void> = [];

class FakeWS implements FakeSocket {
  static OPEN = 1;
  readyState = 1;
  onmessage?: (ev: MessageEvent) => void;
  onopen?: () => void;
  onclose?: () => void;
  constructor() {
    sockets.push(this);
  }
  send() {}
  close() {}
}

const frame = (ws: FakeSocket, body: unknown) =>
  ws.onmessage?.(new MessageEvent('message', { data: JSON.stringify(body) }));

function hear(on = onBellNews) {
  const heard = vi.fn();
  stops.push(on(heard));
  return heard;
}

async function connected() {
  const rt = useRealtime({ wsTicket: async () => ({ ticket: 't', ws_url: 'ws://x/api/ws' }) }, { reload: vi.fn() });
  stops.push(() => rt.stop());
  rt.start();
  await flushPromises();
  sockets[0].onopen?.();
}

beforeEach(() => {
  sockets = [];
  stops = [];
  vi.stubGlobal('WebSocket', FakeWS);
  // Only the timers: flushPromises schedules on setImmediate.
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
});
afterEach(() => {
  for (const stop of stops) stop();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('the bell.changed frame', () => {
  it('tells the bell at once; the first connection does not', async () => {
    const heard = hear();
    await connected();
    await vi.advanceTimersByTimeAsync(BELL_SPREAD_MS);
    expect(heard).not.toHaveBeenCalled();
    frame(sockets[0], { type: 'bell.changed' });
    expect(heard).toHaveBeenCalledTimes(1);
  });

  it('that everybody heard is asked about within a moment, once', async () => {
    const heard = hear();
    await connected();
    vi.spyOn(Math, 'random').mockReturnValue(0.5);
    frame(sockets[0], { type: 'bell.changed', scope: 'all' });
    frame(sockets[0], { type: 'bell.changed', scope: 'all' });
    expect(heard).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(BELL_SPREAD_MS);
    expect(heard).toHaveBeenCalledTimes(1);
  });

  it('may have been missed by a socket that came back after a drop', async () => {
    const heard = hear();
    await connected();
    sockets[0].onclose?.();
    await vi.advanceTimersByTimeAsync(1_000);
    await flushPromises();
    sockets[1].onopen?.();
    await vi.advanceTimersByTimeAsync(BELL_SPREAD_MS);
    expect(heard).toHaveBeenCalledTimes(1);
  });
});

describe('who hears it', () => {
  it('nobody after they stopped, not even a question already waiting', async () => {
    const heard = vi.fn();
    const stop = onBellNews(heard);
    announceBellNews(true);
    stop();
    await vi.advanceTimersByTimeAsync(BELL_SPREAD_MS);
    announceBellNews();
    document.dispatchEvent(new Event('visibilitychange'));
    expect(heard).not.toHaveBeenCalled();
  });

  it('a page that comes back on screen, not one that leaves it', () => {
    const heard = hear();
    const state = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden');
    document.dispatchEvent(new Event('visibilitychange'));
    expect(heard).not.toHaveBeenCalled();
    state.mockReturnValue('visible');
    document.dispatchEvent(new Event('visibilitychange'));
    expect(heard).toHaveBeenCalledTimes(1);
    state.mockRestore();
  });
});

// `apps.changed` (backend internal/realtime/apps.go) goes the same way, to
// whoever keeps a list of the installed apps (lib/appsNews).
describe('the apps changed', () => {
  function onScreen(state: 'visible' | 'hidden') {
    const spy = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue(state);
    document.dispatchEvent(new Event('visibilitychange'));
    spy.mockRestore();
  }

  it('the frame, an older server\'s app.updated and a changed permission tell it', async () => {
    const heard = hear(onAppsNews);
    await connected();
    for (const [i, body] of [
      { type: 'apps.changed' },
      { type: 'app.updated', app: 'sign', version: '1.2.0' },
      { type: 'access.changed' },
    ].entries()) {
      frame(sockets[0], body);
      await vi.advanceTimersByTimeAsync(BELL_SPREAD_MS);
      expect(heard, body.type).toHaveBeenCalledTimes(i + 1);
    }
  });

  it('may have been missed by a socket that came back after a drop', async () => {
    const heard = hear(onAppsNews);
    await connected();
    sockets[0].onclose?.();
    await vi.advanceTimersByTimeAsync(1_000);
    await flushPromises();
    sockets[1].onopen?.();
    await vi.advanceTimersByTimeAsync(BELL_SPREAD_MS);
    expect(heard).toHaveBeenCalledTimes(1);
  });

  it('coming back on screen asks only while the page has no live socket', async () => {
    const heard = hear(onAppsNews);
    onScreen('visible');
    expect(heard).toHaveBeenCalledTimes(1);
    onScreen('hidden');
    await connected();
    onScreen('visible');
    expect(heard, 'with a socket it was told').toHaveBeenCalledTimes(1);
    sockets[0].onclose?.();
    onScreen('visible');
    expect(heard).toHaveBeenCalledTimes(2);
  });
});
