// The SDK an app's interface bundles (@brftech/filex-app-ui): the app's half
// of the handshake takes the port ONLY from its parent window, and then speaks
// over the port alone — requests, events, and the host's own `save` request.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { PORT } from '../../../packages/app-ui/src/protocol';

afterEach(() => {
  vi.restoreAllMocks();
  vi.resetModules();
});

async function freshSdk() {
  return import('../../../packages/app-ui/src/index');
}

/** Make this window a frame: its parent is `parent`. */
function asFrame(parent: { postMessage: (...a: unknown[]) => void }) {
  const desc = Object.getOwnPropertyDescriptor(window, 'parent');
  Object.defineProperty(window, 'parent', { configurable: true, get: () => parent });
  return () => {
    if (desc) Object.defineProperty(window, 'parent', desc);
  };
}

describe('connect()', () => {
  it('says hello to its parent, takes the port only from it, then asks for the session', async () => {
    const parent = { postMessage: vi.fn() };
    const restore = asFrame(parent);
    try {
      const { connect } = await freshSdk();
      const p = connect({ applyTheme: false, saveShortcut: false });
      expect(parent.postMessage).toHaveBeenCalledWith({ type: 'filex:hello', v: 1 }, '*');

      const impostor = new MessageChannel();
      window.dispatchEvent(new MessageEvent('message', { data: { type: PORT, v: 1 }, source: window as Window, ports: [impostor.port2] }));
      const impostorAsked = vi.fn();
      impostor.port1.onmessage = impostorAsked;

      const ch = new MessageChannel();
      const host = ch.port1;
      const saves: unknown[] = [];
      host.onmessage = (ev) => {
        const m = ev.data;
        if (m.method === 'session.get') {
          host.postMessage({ id: m.id, result: { v: 1, app: { name: 'x', version: '1' }, files: [{ index: 0, name: 'a.txt' }], grants: [] } });
        } else if (m.method === 'file.save') {
          saves.push(m.params);
          host.postMessage({ id: m.id, result: { saved: true, size: 5 } });
        } else if (m.hid) {
          saves.push({ answer: m });
        }
      };
      window.dispatchEvent(new MessageEvent('message', { data: { type: PORT, v: 1 }, source: parent as unknown as Window, ports: [ch.port2] }));
      const fx = await p;
      expect(fx.session.app.name).toBe('x');
      await new Promise((r) => setTimeout(r, 10));
      expect(impostorAsked).not.toHaveBeenCalled();

      // The host's own request: save now. The handler's document is saved.
      fx.onSave(() => 'hello');
      host.postMessage({ hid: 1, request: 'save' });
      await new Promise((r) => setTimeout(r, 20));
      expect(saves[0]).toMatchObject({ index: 0, data: 'hello' });
      expect(saves[1]).toMatchObject({ answer: { hid: 1, result: { saved: true, size: 5 } } });
    } finally {
      restore();
    }
  });

  it('refuses to run outside filex', async () => {
    const { connect } = await freshSdk();
    await expect(connect()).rejects.toMatchObject({ code: 'unavailable' });
  });
});

describe('a .csv through the SDK (filex 0.57)', () => {
  it('passes the csv declaration with the save, and answers the whole read with its dialect', async () => {
    const parent = { postMessage: vi.fn() };
    const restore = asFrame(parent);
    try {
      const { connect } = await freshSdk();
      const p = connect({ applyTheme: false, saveShortcut: false });
      const ch = new MessageChannel();
      const host = ch.port1;
      const asked: Array<{ method: string; params: unknown }> = [];
      const dialect = { delimiter: ';', bom: false, crlf: true, encoding: 'windows-1254' };
      host.onmessage = (ev) => {
        const m = ev.data;
        asked.push({ method: m.method, params: m.params });
        if (m.method === 'session.get') {
          host.postMessage({ id: m.id, result: { v: 1, app: { name: 'x', version: '1' }, files: [{ index: 0, name: 'a.csv' }], grants: [] } });
        } else if (m.method === 'file.read') {
          host.postMessage({ id: m.id, result: { name: 'a.csv', size: 3, mime: 'text/csv', text: 'a;b', text_dialect: dialect } });
        } else if (m.method === 'file.save') {
          host.postMessage({ id: m.id, result: { saved: true, size: 3 } });
        }
      };
      window.dispatchEvent(new MessageEvent('message', { data: { type: PORT, v: 1 }, source: parent as unknown as Window, ports: [ch.port2] }));
      const fx = await p;
      const file = await fx.open();
      const read = await file.read('text');
      expect(read.text_dialect).toEqual(dialect);
      expect(asked.find((a) => a.method === 'file.read')?.params).toEqual({ index: 0, as: 'text' });

      const csv = { delimiter: ';', encoding: 'utf-8', bom: false, eol: 'lf' as const };
      await fx.save('a;b\n', { csv });
      expect(asked.find((a) => a.method === 'file.save')?.params).toMatchObject({ index: 0, data: 'a;b\n', csv });
    } finally {
      restore();
    }
  });
});

describe('fx.camera()', () => {
  it('asks for at most `max` pictures and hands over the list; without one it says nothing of it', async () => {
    const parent = { postMessage: vi.fn() };
    const restore = asFrame(parent);
    try {
      const { connect } = await freshSdk();
      const p = connect({ applyTheme: false, saveShortcut: false });
      const ch = new MessageChannel();
      const host = ch.port1;
      const asked: unknown[] = [];
      const photo = { data: new Uint8Array([0xff, 0xd8]).buffer, mime: 'image/jpeg', width: 4, height: 3 };
      host.onmessage = (ev) => {
        const m = ev.data;
        if (m.method === 'session.get') {
          host.postMessage({ id: m.id, result: { v: 1, app: { name: 'x', version: '1' }, files: [], grants: [] } });
        } else if (m.method === 'ui.camera') {
          asked.push(m.params);
          host.postMessage(asked.length < 3 ? { id: m.id, result: { photos: [photo] } } : { id: m.id, error: { code: 'unknown_method' } });
        }
      };
      window.dispatchEvent(new MessageEvent('message', { data: { type: PORT, v: 1 }, source: parent as unknown as Window, ports: [ch.port2] }));
      const fx = await p;
      const taken = await fx.camera({ max: 2 });
      expect(taken).toHaveLength(1);
      expect(taken[0]).toMatchObject({ mime: 'image/jpeg', width: 4, height: 3 });
      expect(new Uint8Array(taken[0].data)[0]).toBe(0xff);
      await fx.camera();
      expect(asked).toEqual([{ max: 2 }, {}]);
      // An older filex: the app offers a file instead.
      await expect(fx.camera()).rejects.toMatchObject({ code: 'unknown_method' });
    } finally {
      restore();
    }
  });
});
