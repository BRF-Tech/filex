// #630 - filex's text editor, for one person or several (components/
// TextTogether + CodeEditor `live`), over a relay that is a stand-in with one
// other member. Monaco does not run in jsdom: the textarea stands in, with the
// same edits. The session itself: tests/lib/textSession.test.ts.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { nextTick } from 'vue';

vi.mock('@brftech/filex-core/src/composables/useMonacoLoader', async (orig) => ({
  ...(await orig<typeof import('@brftech/filex-core/src/composables/useMonacoLoader')>()),
  ensureMonaco: async () => null,
  getMonaco: () => null,
}));

type Ev = import('@brftech/filex-core/src/lib/textSession').TextEvents;
const live = vi.hoisted(() => ({ opened: [] as unknown[], fail: null as null | Error }));
vi.mock('@brftech/filex-core/src/lib/textSession', async (orig) => {
  const real = await orig<typeof import('@brftech/filex-core/src/lib/textSession')>();
  const { applyOp } = await import('@brftech/filex-core/src/lib/textOt');
  class Fake {
    seen = '';
    edits: unknown[] = [];
    saved = 0;
    asking = false;
    leaves = true;
    key = 0;
    constructor(public o: { original: () => Promise<Uint8Array> }, public ev: Ev) {}
    static async open(o: never, ev: Ev) {
      if (live.fail) throw live.fail;
      const f = new Fake(o, ev);
      f.seen = new TextDecoder().decode(await f.o.original());
      live.opened.push(f);
      ev.text(f.seen);
      f.say({});
      return f;
    }
    say(x: object) {
      this.ev.state({
        phase: 'live', message: '', canEdit: true, pending: false, unsaved: false, saving: false, saveError: null, conflict: '', restored: false,
        people: [
          { client: 'c1', user: 'u1', name: 'Ayşe Kaya', canEdit: true, me: true },
          { client: 'c2', user: 'u2', name: 'Bora', canEdit: false, me: false },
        ],
        ...x,
      });
    }
    text() { return this.seen; }
    edit(op: never) { this.edits.push(op); this.seen = applyOp(op, this.seen); }
    remote(op: never) { this.seen = applyOp(op, this.seen); this.ev.change(op); }
    undo() { this.edits.push('undo'); }
    redo() { this.edits.push('redo'); }
    cursor() {}
    async save() { this.saved++; return true; }
    asks() { return this.asking; }
    async leave() { return this.leaves; }
    leaveNow() {}
    keyChanged() { this.key++; }
  }
  return { ...real, TextSession: Fake };
});

import TextTogether from '@brftech/filex-core/src/components/TextTogether.vue';
import { TextNotTogether } from '@brftech/filex-core/src/lib/textSession';

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const last = () => live.opened[live.opened.length - 1] as any;
let w: VueWrapper | null = null;
afterEach(() => {
  w?.unmount();
  w = null;
  live.fail = null;
});
async function open(file: string, props: Record<string, unknown> = {}) {
  w = mount(TextTogether, {
    attachTo: document.body,
    props: {
      path: 'main://a.txt', transport: {} as never, load: async () => ({ arrayBuffer: async () => new TextEncoder().encode(file).buffer }) as Blob,
      language: 'plaintext', label: 'txt', locale: 'en', ...props,
    },
  });
  await flushPromises();
  await vi.waitFor(() => expect(w!.find('textarea').exists() || !!w!.emitted('fallback')).toBe(true));
  return w;
}
const box = () => w!.find('textarea').element as HTMLTextAreaElement;

describe('TextTogether', () => {
  it('what is typed goes to the session as the change it is, with the file’s own line end', async () => {
    await open('one\r\ntwo');
    expect(box().value).toBe('one\ntwo');
    await w!.find('textarea').setValue('one\nnew\ntwo');
    expect(last().edits).toEqual([[5, 'new\r\n', 3]]);
    expect(last().text()).toBe('one\r\nnew\r\ntwo');
  });

  it('what others write goes into the box, and the cursor stays by its word', async () => {
    await open('one two');
    box().focus();
    box().setSelectionRange(4, 7);
    last().remote([0, 'xx ', 7].filter(Boolean));
    await nextTick();
    expect(box().value).toBe('xx one two');
    expect([box().selectionStart, box().selectionEnd]).toEqual([7, 10]);
    // And what is typed after it is counted from there.
    await w!.find('textarea').setValue('xx one two!');
    expect(last().text()).toBe('xx one two!');
  });

  it('says who is in it, and who only reads', async () => {
    await open('x');
    expect(w!.find('[data-testid="together-people"]').attributes('aria-label')).toBe('In this file: Ayşe Kaya (you), Bora (reading)');
    expect(w!.findAll('.fe-together__person').map((x) => x.text())).toEqual(['AK', 'B']);
  });

  it('Ctrl+S saves, Ctrl+Z is this person’s own undo', async () => {
    await open('x');
    const key = (k: string, o = {}) => w!.find('textarea').trigger('keydown', { key: k, ctrlKey: true, ...o });
    await key('s');
    await key('z');
    await key('Z', { shiftKey: true });
    expect(last().saved).toBe(1);
    expect(last().edits).toEqual(['undo', 'redo']);
  });

  it('what the file does not have yet stands out, and is told to the host', async () => {
    await open('x');
    const status = () => w!.find('[data-testid="together-status"]');
    expect(status().classes()).not.toContain('fe-together__unsaved');
    last().say({ unsaved: true });
    await nextTick();
    expect(status().text()).toBe('Not saved yet');
    expect(status().classes()).toContain('fe-together__unsaved');
    expect(status().attributes('title')).toContain('ten minutes');
    last().say({ unsaved: false });
    await nextTick();
    expect(status().classes()).not.toContain('fe-together__unsaved');
    expect(w!.emitted('unsaved')).toEqual([[true], [false]]);
  });

  it('a person who may only read gets no Save and cannot type', async () => {
    await open('x', { readOnly: true });
    last().say({ canEdit: false });
    await nextTick();
    expect(box().readOnly).toBe(true);
    expect(w!.find('[data-testid="together-save"]').exists()).toBe(false);
    expect(w!.find('[data-testid="together-status"]').text()).toBe('Read only');
  });

  it('a folder whose password was changed asks for the new one and goes on', async () => {
    const unlock = vi.fn(async (pw: string) => (pw === 'yeni' ? null : 'Wrong password.'));
    await open('x', { unlock, e2e: null });
    last().say({ phase: 'need_key', unsaved: true });
    await nextTick();
    const form = w!.find('[data-testid="together-need-key"]');
    await form.find('input').setValue('eski');
    await form.trigger('submit');
    await flushPromises();
    expect(form.text()).toContain('Wrong password.');
    expect(last().key).toBe(0);
    await form.find('input').setValue('yeni');
    await form.trigger('submit');
    await flushPromises();
    expect(last().key).toBe(1);
  });

  it.each([
    [{ phase: 'away' }, 'No connection'],
    [{ phase: 'locked', message: 'Bora has it open.' }, 'Bora has it open.'],
    [{ saveError: 'It was changed.' }, 'It was changed.'],
    [{ conflict: 'a (2).txt' }, 'a (2).txt'],
  ])('says it in words: %o', async (state, words) => {
    await open('x');
    last().say(state);
    await nextTick();
    expect(w!.find('[data-testid="together-note"]').text()).toContain(words);
  });

  it('closing with something that could not be saved asks first', async () => {
    await open('x');
    const vm = w!.vm as unknown as { confirmClose(): Promise<boolean>; asks(): boolean };
    expect(await vm.confirmClose()).toBe(true);
    last().asking = true;
    last().leaves = false;
    expect(vm.asks()).toBe(true);
    const stay = vm.confirmClose();
    await flushPromises();
    const q = () => document.querySelector('[data-testid="together-close-question"]');
    expect(q()).not.toBeNull();
    const buttons = () => [...document.querySelectorAll('.fe-modal__card button')] as HTMLButtonElement[];
    buttons().find((b) => b.textContent!.includes('Keep editing'))!.click();
    expect(await stay).toBe(false);
    await flushPromises();
    const close = vm.confirmClose();
    await flushPromises();
    buttons().find((b) => b.textContent!.includes('Close anyway'))!.click();
    expect(await close).toBe(true);
  });

  it('a file that is not edited together is handed back, with the server’s words', async () => {
    live.fail = new TextNotTogether('coedit_locked', 'Bora has it open.');
    await open('x');
    expect(w!.emitted('fallback')).toEqual([['coedit_locked', 'Bora has it open.']]);
  });
});
