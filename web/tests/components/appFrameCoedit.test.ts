// filex 0.76 (#630, #637) - what AppFrame tells an app that edits together
// when its session is lost, and how an app gets back into it:
//
//  - the connection (`coedit.line`), the coming change of the folder's key
//    (`coedit.rekey`) and why the membership ended (`coedit.dropped` `why`);
//  - the folder's key was changed: the page never joins with the old one; it
//    asks the person for the new password and joins with the key that opens;
//  - `resume` and `lock` reach the join, `coedit.unsent` the outbox;
//  - closing with "Save and close" says first that the save is for closing;
//  - the question about unsent changes names the file as the person sees it,
//    not as an encrypted folder stores it.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';

import AppFrame from '@brftech/filex-core/src/components/plugin/AppFrame.vue';
import { createAppPlaintextDoor } from '@brftech/filex-core/src/lib/appPlaintext';
import { BridgeFailure } from '@brftech/filex-core/src/lib/appBridge';
import { CoEditSession, type CoEditEvents, type CoEditOptions } from '@brftech/filex-core/src/lib/coeditSession';
import { HELLO } from '../../../packages/app-ui/src/protocol';
import { teardownDom } from '../helpers/teardown';
import { answerAccountPrefs } from '../helpers/accountPrefs';

answerAccountPrefs();

afterEach(async () => {
  await teardownDom();
  vi.restoreAllMocks();
});

const settle = async () => {
  for (let i = 0; i < 6; i++) {
    await new Promise((r) => setTimeout(r, 0));
    await flushPromises();
  }
};

const STORED = 'kf83jd02ma.fxn';
const PATH = `docs://Kasa/${STORED}`;

interface Joined {
  ev: CoEditEvents;
  opts: CoEditOptions;
  key: CryptoKey | null;
}

async function setup(o: { encrypted?: boolean } = {}) {
  const make = () => crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']);
  const old = await make();
  const fresh = await make();
  let ring = old;
  /** The key the session's own key is sealed with. */
  const sealed = { with: old };
  const joins: Joined[] = [];
  const session = {
    hello: () => ({ session: 's1', me: { client: `c${joins.length}` } }),
    kept: vi.fn(async () => undefined),
    dropUnsent: vi.fn(async () => undefined),
    leave: vi.fn(async () => undefined),
  };
  vi.spyOn(CoEditSession, 'join').mockImplementation(async (_t, _p, ev, opts = {}) => {
    const key = opts.folder?.()?.fmk ?? null;
    joins.push({ ev, opts, key });
    if (opts.folder && key !== sealed.with) throw new BridgeFailure('failed', 'forged');
    return session as never;
  });
  const unlock = vi.fn(async (password: string) => {
    if (password !== 'new password') return 'wrong';
    ring = fresh;
    return null;
  });
  const w = mount(AppFrame, {
    props: {
      api: { appUIUrl: (u: string) => `about:blank#${u}`, coeditJoin: vi.fn(), coeditCall: vi.fn(), coeditBlobPut: vi.fn(), coeditBlobGet: vi.fn() } as never,
      app: 'office-editor',
      view: 'editor',
      placement: 'viewer',
      ui: { url: '/_appui/office-editor/0123456789abcdef/index.html', grants: ['files:read', 'files:write', 'files:co-edit', 'files:e2e-plaintext'], engine: false, version: '0.6.0' },
      locale: 'en',
      files: [{ path: PATH, name: 'Report.docx', size: 10, modified: 1, ...(o.encrypted === false ? {} : { encrypted: 'folder' as const }) }],
      e2e: o.encrypted === false ? null : createAppPlaintextDoor(() => ({ fmk: ring, previous: null })),
      unlock,
    },
    attachTo: document.body,
  });
  await settle();
  const f = document.querySelector('iframe') as HTMLIFrameElement;
  const sent: { ports: MessagePort[] }[] = [];
  const win = { postMessage: (_d: unknown, _o: string, ports?: Transferable[]) => void sent.push({ ports: (ports ?? []) as MessagePort[] }) };
  Object.defineProperty(f, 'contentWindow', { get: () => win });
  window.dispatchEvent(new MessageEvent('message', { data: { type: HELLO, v: 1 }, source: win as unknown as Window, origin: 'null' }));
  const port = sent[0].ports[0];
  const events: { event: string; data: any }[] = [];
  const asked: { hid: number; request: string }[] = [];
  const answers = new Map<number, (v: any) => void>();
  port.onmessage = (ev) => {
    if (ev.data?.id !== undefined) answers.get(ev.data.id)?.(ev.data);
    else if (ev.data?.hid !== undefined) {
      asked.push(ev.data);
      events.push({ event: `ask ${ev.data.request}`, data: null });
      port.postMessage({ hid: ev.data.hid, result: { saved: true } });
    } else if (ev.data?.event) events.push(ev.data);
  };
  let n = 0;
  const call = (method: string, params?: unknown) =>
    new Promise<any>((resolve) => {
      const id = ++n;
      answers.set(id, resolve);
      port.postMessage({ id, method, params });
    });
  return { w, call, events, joins, session, unlock, sealed, old, fresh };
}

describe('an app that edits together', () => {
  it('may ask only to follow (filex 0.76); anything but true is a join as before', async () => {
    const x = await setup({ encrypted: false });
    await x.call('coedit.join', { index: 0, watch: true });
    await x.call('coedit.join', { index: 0, watch: 'yes' });
    expect(x.joins.map((j) => j.opts.watch)).toEqual([true, false]);
  });

  it('hears of the connection, of a coming key change, and why its membership ended', async () => {
    const x = await setup({ encrypted: false });
    expect((await x.call('coedit.join', { index: 0, lock: true })).result).toMatchObject({ session: 's1' });
    const { ev, opts } = x.joins[0];
    expect(opts).toMatchObject({ lock: true, resume: null });
    ev.line!(false);
    ev.rekey!(1234);
    ev.ended!('revoked');
    ev.dropped({ from: 7, reason: 'gone' });
    await settle();
    expect(x.events.filter((e) => e.event.startsWith('coedit.'))).toEqual([
      expect.objectContaining({ event: 'coedit.line', data: { up: false } }),
      expect.objectContaining({ event: 'coedit.rekey', data: { untilMs: 1234 } }),
      expect.objectContaining({ event: 'coedit.dropped', data: { from: 7, reason: 'gone', why: 'revoked' } }),
    ]);
    // Back: the membership it had is named, so that its unsent changes are the app's.
    await x.call('coedit.join', { index: 0, resume: true, lock: true });
    expect(x.joins[1].opts.resume).toEqual({ sid: 's1', client: 'c1' });
    await x.call('coedit.unsent', { op: 'flush' });
    await x.call('coedit.unsent', { op: 'drop' });
    expect(x.session.kept).toHaveBeenCalledTimes(1);
    expect(x.session.dropUnsent).toHaveBeenCalledTimes(1);
    expect((await x.call('coedit.unsent', { op: 'other' })).error.code).toBe('invalid');
  });

  it('asks for the new password when the folder got a new key, and never joins with the old one', async () => {
    const x = await setup();
    await x.call('coedit.join', { index: 0 });
    x.joins[0].ev.ended!('rekeyed');
    x.joins[0].ev.dropped({ from: 7, reason: 'gone' });
    x.sealed.with = x.fresh;
    const back = x.call('coedit.join', { index: 0, resume: true });
    await settle();
    expect(x.joins).toHaveLength(1);
    const form = x.w.get('[data-testid="appframe-need-key"]');
    await form.get('input').setValue('old password');
    await form.trigger('submit');
    await settle();
    expect(form.get('[role="alert"]').text()).toBe('wrong');
    await form.get('input').setValue('new password');
    await form.trigger('submit');
    await settle();
    expect((await back).result).toMatchObject({ session: 's1' });
    expect(x.joins).toHaveLength(2);
    expect(x.joins[1].key).toBe(x.fresh);
    expect(x.w.find('[data-testid="appframe-need-key"]').exists()).toBe(false);
  });

  it('opening a file whose session is under another key asks too, instead of editing alone', async () => {
    const x = await setup();
    x.sealed.with = x.fresh;
    const first = x.call('coedit.join', { index: 0 });
    await settle();
    const form = x.w.get('[data-testid="appframe-need-key"]');
    await form.get('input').setValue('new password');
    await form.trigger('submit');
    expect((await first).result).toMatchObject({ session: 's1' });
  });

  it('is told that the save it is asked for is for closing', async () => {
    const x = await setup({ encrypted: false });
    await x.call('ui.dirty', { dirty: true });
    const closed = (x.w.vm as unknown as { confirmClose(): Promise<boolean> }).confirmClose();
    await settle();
    (document.querySelector('[data-testid="appframe-save-close"]') as HTMLButtonElement).click();
    expect(await closed).toBe(true);
    await settle();
    expect(x.events.map((e) => e.event)).toEqual(['save.closing', 'ask save', 'close.request']);
  });

  it('names the file in the question about unsent changes as the person knows it', async () => {
    const x = await setup();
    await x.call('coedit.join', { index: 0 });
    void x.joins[0].opts.askUnsent!({ text: `Changes of “${STORED}” were not sent.`, apply: 'Apply', discard: 'Discard' });
    await settle();
    expect(x.w.get('[data-testid="appframe-unsent"]').text()).toContain('“Report.docx”');
    expect(x.w.get('[data-testid="appframe-unsent"]').text()).not.toContain(STORED);
  });
});
