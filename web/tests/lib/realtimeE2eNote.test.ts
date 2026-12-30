// #630 - the realtime socket's half of an encrypted folder's channel: joining,
// joining again after a drop, and passing sealed notes. What is in a note is
// lib/e2enote's; who may be a member is the server's.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises } from '@vue/test-utils';

import { RealtimeClient, type RealtimeHandlers } from '@brftech/filex-core/src/lib/realtime';

class FakeWS {
  static OPEN = 1;
  onmessage?: (ev: MessageEvent) => void;
  onopen?: () => void;
  onclose?: () => void;
  readyState = 0;
  sent: Array<Record<string, unknown>> = [];
  constructor() {
    sockets.push(this);
  }
  send(raw: string) {
    this.sent.push(JSON.parse(raw));
  }
  close() {}
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  say(body: unknown) {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(body) }));
  }
}
let sockets: FakeWS[] = [];

const ROOT = 'docs://Muhasebe';
const from = { conn: 3, user: 9, uid: '9', name: 'Ayşe' };
const sealed = { key: 'k', sn: 's', ctr: 1, ct: 'c' };

beforeEach(() => {
  sockets = [];
  vi.stubGlobal('WebSocket', FakeWS);
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

async function client(handlers: RealtimeHandlers) {
  const c = new RealtimeClient({ getTicket: async () => ({ ticket: 't', ws_url: 'ws://x/api/ws' }), handlers });
  await flushPromises();
  return c;
}

describe('an encrypted folder’s channel', () => {
  it('is joined once the socket is open, stays while the folder on screen changes, and is left', async () => {
    const onE2eJoined = vi.fn();
    const c = await client({ onE2eJoined });
    c.joinE2e(ROOT);
    expect(c.sendE2eNote(ROOT, sealed), 'no socket yet').toBe(false);
    const ws = sockets[0];
    ws.open();
    c.subscribe('docs://Muhasebe/2026');
    c.subscribe(null);
    expect(ws.sent.filter((m) => String(m.type).startsWith('e2e.'))).toEqual([{ type: 'e2e.join', path: ROOT }]);
    const joined = { type: 'e2e.joined', path: ROOT, conn: 7, now: 123, members: [from] };
    ws.say(joined);
    expect(onE2eJoined).toHaveBeenCalledWith(joined);

    c.leaveE2e(ROOT);
    c.leaveE2e(ROOT);
    expect(ws.sent.filter((m) => m.type === 'e2e.leave')).toEqual([{ type: 'e2e.leave', path: ROOT }]);
    expect(c.sendE2eNote(ROOT, sealed)).toBe(false);
    c.close();
  });

  it('carries notes both ways, and only of a folder it is in', async () => {
    const onE2eNote = vi.fn();
    const c = await client({ onE2eNote });
    sockets[0].open();
    c.joinE2e(ROOT);
    expect(c.sendE2eNote(ROOT, { ...sealed, extra: 'x' } as never)).toBe(true);
    expect(sockets[0].sent.at(-1), 'nothing but the sealed note').toEqual({ type: 'e2e.note', path: ROOT, ...sealed });
    const note = { type: 'e2e.note', path: ROOT, from, ...sealed };
    sockets[0].say(note);
    sockets[0].say({ ...note, path: 'docs://Other' });
    sockets[0].say({ ...note, from: undefined });
    expect(onE2eNote.mock.calls).toEqual([[note]]);
    c.close();
  });

  it('is joined again after a drop, except where the server said no', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
    const onE2eLeft = vi.fn();
    const c = await client({ onE2eLeft });
    sockets[0].open();
    c.joinE2e(ROOT);
    c.joinE2e('docs://Gizli');
    const left = { type: 'e2e.left', path: 'docs://Gizli', error: 'forbidden' };
    sockets[0].say(left);
    sockets[0].say(left);
    expect(onE2eLeft.mock.calls).toEqual([[left]]);
    sockets[0].onclose?.();
    vi.advanceTimersByTime(1000);
    await flushPromises();
    sockets[1].open();
    expect(sockets[1].sent.filter((m) => m.type === 'e2e.join')).toEqual([{ type: 'e2e.join', path: ROOT }]);
    c.close();
  });
});
