// The live socket follows its sign-in (docs/REALTIME.md). A client whose
// ticket is answered 401 has nothing to come back with: it stops asking, and
// does not poll the folder either, until the person opens a folder again.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises } from '@vue/test-utils';

import { useFileApi } from '@brftech/filex-core/src/composables/useFileApi';
import { useRealtime } from '@brftech/filex-core/src/composables/useRealtime';

let sockets: { onopen?: () => void; onclose?: () => void; readyState: number; send: () => void; close: () => void }[] = [];
let answer: number;
let asked: number;

beforeEach(() => {
  sockets = [];
  answer = 200;
  asked = 0;
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  vi.stubGlobal(
    'WebSocket',
    class {
      static OPEN = 1;
      readyState = 1;
      constructor() {
        sockets.push(this);
      }
      send() {}
      close() {}
    },
  );
  vi.stubGlobal('fetch', async () => {
    asked++;
    return new Response(answer === 200 ? '{"ticket":"t","ws_url":"ws://x/api/ws"}' : '{"error":"unauthorized"}', { status: answer });
  });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

async function live() {
  const reload = vi.fn();
  const api = useFileApi({ apiBase: 'https://files.example.com' } as never);
  const rt = useRealtime(api, { reload });
  rt.start();
  await flushPromises();
  rt.subscribe('main://a');
  sockets[0].onopen?.();
  return { rt, reload };
}

describe('a socket whose sign-in ended', () => {
  it('asks once, is told 401 and leaves it there', async () => {
    const { rt, reload } = await live();
    answer = 401;
    asked = 0;
    sockets[0].onclose?.();
    await vi.advanceTimersByTimeAsync(10 * 60_000);
    expect(asked).toBe(1);
    expect(sockets).toHaveLength(1);
    expect(reload, 'nor does it poll').not.toHaveBeenCalled();
    rt.stop();
  });

  it('comes back when the person opens a folder after signing in again', async () => {
    const { rt } = await live();
    answer = 401;
    sockets[0].onclose?.();
    await vi.advanceTimersByTimeAsync(60_000);
    answer = 200;
    rt.subscribe('main://b');
    await flushPromises();
    expect(sockets).toHaveLength(2);
    rt.stop();
  });

  // #211: the page polled, and never asked for the socket again.
  it('a server that is away is polled, and live again once it is back', async () => {
    const { rt, reload } = await live();
    answer = 503;
    asked = 0;
    sockets[0].onclose?.();
    await vi.advanceTimersByTimeAsync(10 * 60_000);
    expect(asked).toBeGreaterThan(6);
    expect(asked, 'not a storm').toBeLessThan(30);
    expect(rt.degraded.value).toBe(true);
    expect(reload).toHaveBeenCalled();
    answer = 200;
    await vi.advanceTimersByTimeAsync(31_000);
    expect(sockets).toHaveLength(2);
    sockets[1].onopen?.();
    expect(rt.degraded.value, 'the warning goes').toBe(false);
    rt.stop();
  });

  it('asks at once when the network is back, and not after it is closed', async () => {
    const { rt } = await live();
    answer = 503;
    sockets[0].onclose?.();
    await vi.advanceTimersByTimeAsync(5 * 60_000);
    answer = 200;
    window.dispatchEvent(new Event('online'));
    await flushPromises();
    expect(sockets).toHaveLength(2);
    rt.stop();
    asked = 0;
    window.dispatchEvent(new Event('online'));
    await vi.advanceTimersByTimeAsync(60_000);
    expect(asked).toBe(0);
  });
});
