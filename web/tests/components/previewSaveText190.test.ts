// GitHub #190: the built-in text editor saved, the answer was 200, and the
// file was 0 bytes.
//
// The autosave a keystroke starts (1.5 s) was not cancelled when the editor
// went away. Closing the viewer, or moving to the next file, disposed Monaco;
// the countdown then went off and the save read `monacoEditor ? getValue() :
// ''` - an empty file, written to whatever path was in view. Ctrl+S did not
// cancel the countdown either (every save went out as a pair: 68 ms to 1 s
// apart in the reporter's log), a save asked for while another was on its way
// was dropped, and the text was read through the preview's minute of browser
// cache, so a file opened again soon after its saves showed the older text.
//
// What the editor does now, for every host (the explorer, the standalone
// /files/edit route and the embeds all mount this one viewer):
//   · a save carries the text taken when it was asked for, never read later;
//   · leaving the editor saves what it held to the file it came from, and
//     nothing else is written afterwards;
//   · one save on its way at a time, the newest text once after it;
//   · the text is read with `cache: 'no-store'`, and the version the read
//     named goes back with the save (`expect`): a file changed elsewhere is
//     refused (412), said in words, and the next Save replaces it.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';

import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import { en } from '@brftech/filex-core/src/locales/en';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import { teardownDom } from '../helpers/teardown';

/* A stand-in for Monaco (an optional peer the test build does not carry): it
 * keeps the text, the Ctrl+S command and the change listener it was given, so
 * the test can type and press Ctrl+S. */
const monaco = vi.hoisted(() => {
  const state = {
    value: '',
    created: 0,
    save: null as null | (() => void),
    change: null as null | (() => void),
  };
  const ns = {
    editor: {
      create: (_el: unknown, opts: Record<string, unknown>) => {
        state.created++;
        state.value = String(opts.value ?? '');
        return {
          getValue: () => state.value,
          addCommand: (_keys: number, fn: () => void) => {
            state.save = fn;
          },
          onDidChangeModelContent: (fn: () => void) => {
            state.change = fn;
            return { dispose: () => undefined };
          },
          dispose: () => undefined,
        };
      },
    },
    KeyMod: { CtrlCmd: 2048 },
    KeyCode: { KeyS: 49 },
  };
  return { state, ns };
});

vi.mock('@brftech/filex-core/src/composables/useMonacoLoader', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ensureMonaco: async () => monaco.ns,
  getMonaco: () => monaco.ns,
}));

const SAVE = '/api/files/save-text';

interface Post {
  path: string;
  content?: unknown;
  expect?: unknown;
}

/** A server: files by path, every save it was sent, and knobs for a save
 *  that waits, a save refused as changed elsewhere, and a read that waits. */
let files: Record<string, string>;
let posts: Post[];
let reads: Array<{ path: string; cache: RequestCache | undefined }>;
let stamp: number;
let holdSaves: Array<() => void> | null;
let refuseNext: number;
let holdRead: { path: string; release: () => void; wait: Promise<void> } | null;
let failRead: string | null;

beforeEach(() => {
  files = {};
  posts = [];
  reads = [];
  stamp = 1000;
  holdSaves = null;
  refuseNext = 0;
  holdRead = null;
  failRead = null;
  monaco.state.value = '';
  monaco.state.created = 0;
  monaco.state.save = null;
  monaco.state.change = null;
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? 'GET').toUpperCase();
      if (method === 'POST' && url === SAVE) {
        const body = JSON.parse(String(init?.body)) as Post;
        posts.push(body);
        if (holdSaves) await new Promise<void>((r) => holdSaves!.push(r));
        if (refuseNext > 0) {
          refuseNext--;
          return new Response('{"error":"the file changed on the server since it was listed","code":"PRECONDITION_FAILED"}', { status: 412 });
        }
        const text = String(body.content);
        files[body.path] = text;
        stamp++;
        return new Response(JSON.stringify({ ok: true, size: text.length, expect: `${text.length}:${stamp}` }), { status: 200 });
      }
      if (url.startsWith('/preview?path=')) {
        const path = decodeURIComponent(url.slice('/preview?path='.length));
        reads.push({ path, cache: init?.cache });
        if (failRead === path) return new Response('{"error":"storage offline"}', { status: 503 });
        if (holdRead && holdRead.path === path) await holdRead.wait;
        const text = files[path] ?? '';
        return new Response(text, { status: 200, headers: { 'X-Filex-Version': `${text.length}:${stamp}` } });
      }
      return new Response('{"error":"not found"}', { status: 404 });
    }),
  );
});

// Pages down first (what they still send lands on this file's server), only
// then the server and the clock are taken away.
afterEach(async () => {
  await teardownDom();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

/** Lets the pending work run without moving the clock. */
const settle = async () => {
  for (let i = 0; i < 8; i++) {
    await vi.advanceTimersByTimeAsync(0);
    await flushPromises();
  }
};

/** Walks the clock past the autosave's countdown. */
const pastAutosave = async () => {
  await vi.advanceTimersByTimeAsync(2000);
  await settle();
};

const node = (path: string, extension: string): FileNode =>
  ({
    path,
    basename: path.slice(path.lastIndexOf('/') + 1),
    type: 'file',
    extension,
    mime_type: 'text/plain',
    size: (files[path] ?? '').length,
    last_modified: 1_757_376_000,
  }) as FileNode;

async function editor(path: string, extension = 'txt'): Promise<VueWrapper> {
  const w = mount(PreviewModal, {
    attachTo: document.body,
    props: {
      open: true,
      locale: 'en',
      openMode: 'edit',
      file: node(path, extension),
      previewUrl: (p: string) => `/preview?path=${encodeURIComponent(p)}`,
      downloadUrl: (p: string) => `/download?path=${encodeURIComponent(p)}`,
      saveTextEndpoint: SAVE,
    },
  });
  await settle();
  return w;
}

/** The person types: the editor's text changes and it says so. */
function type(text: string): void {
  monaco.state.value = text;
  monaco.state.change?.();
}

async function ctrlS(): Promise<void> {
  monaco.state.save?.();
  await settle();
}

const A = 'depo://notes/a.txt';
const B = 'depo://notes/b.txt';

describe('#190: nothing the editor no longer holds is saved', () => {
  it('Ctrl+S, then closing before the autosave: the text is saved once and no empty file follows', async () => {
    files[A] = 'before';
    const w = await editor(A);
    expect(monaco.state.created).toBe(1);
    type('before, edited');
    await ctrlS();
    await w.setProps({ open: false });
    await settle();
    await pastAutosave();

    expect(posts.map((p) => p.content)).toEqual(['before, edited']);
    expect(files[A]).toBe('before, edited');
  });

  it('closing with the autosave counting down saves what the editor held, to its own file', async () => {
    files[A] = 'before';
    const w = await editor(A);
    type('typed just before closing');
    await w.setProps({ open: false });
    await settle();
    await pastAutosave();

    expect(posts).toHaveLength(1);
    expect(posts[0]).toMatchObject({ path: A, content: 'typed just before closing' });
    expect(posts.some((p) => p.content === ''), 'an empty file was written').toBe(false);
  });

  it('moving to the next file with a save counting down writes nothing into that file', async () => {
    files[A] = 'aaa';
    files[B] = 'bbb';
    let release!: () => void;
    holdRead = { path: B, release: () => release(), wait: new Promise<void>((r) => (release = r)) };
    const w = await editor(A);
    type('aaa!');
    await w.setProps({ file: node(B, 'txt') });
    await settle();
    // B is still being read when the countdown would have gone off.
    await pastAutosave();
    holdRead.release();
    await settle();
    await pastAutosave();

    expect(posts.filter((p) => p.path === B), 'the next file was written to').toEqual([]);
    expect(posts.filter((p) => p.path === A).map((p) => p.content)).toEqual(['aaa!']);
    expect(files[B]).toBe('bbb');
  });

  it('the Markdown editor: closing with its autosave counting down never empties the file', async () => {
    const M = 'depo://notes/readme.md';
    files[M] = '# Title\n';
    const w = await editor(M, 'md');
    const area = w.get('textarea');
    await area.setValue('# Title\n\nmore');
    await w.setProps({ open: false });
    await settle();
    await pastAutosave();

    expect(posts.some((p) => p.content === ''), 'an empty file was written').toBe(false);
    expect(posts.map((p) => p.content)).toEqual(['# Title\n\nmore']);
  });

  it('a file whose read failed is not saved over with what was typed into the empty editor', async () => {
    // The Markdown editor stays open under a failed read (the code editor
    // shows the error and a Download instead).
    const M = 'depo://notes/unread.md';
    files[M] = '# the real text\n';
    failRead = M;
    const w = await editor(M, 'md');
    const area = w.get('textarea');
    await area.setValue('typed into an editor that never held the file');
    await area.trigger('keydown', { key: 's', ctrlKey: true });
    await settle();
    await pastAutosave();
    expect(posts, 'nothing is written over a file that was not read').toEqual([]);
    expect(files[M]).toBe('# the real text\n');
    expect(w.find('.fe-preview__md-split-error').text()).toBe(en['err.load_failed']);
  });

  it('deleting every line and saving still writes an empty file', async () => {
    files[A] = 'all of it';
    await editor(A);
    type('');
    await ctrlS();
    expect(posts).toHaveLength(1);
    expect(posts[0]).toMatchObject({ path: A, content: '' });
    expect(files[A]).toBe('');
  });
});

describe('#190: one save at a time, the newest text once', () => {
  it('Ctrl+S cancels the autosave counting down: one request, not a pair', async () => {
    files[A] = 'x';
    const w = await editor(A);
    type('x1');
    await ctrlS();
    // The Save button right after it, with nothing new typed: nothing to send.
    const save = w.findAll('button').find((b) => b.text() === en['viewer.save']);
    expect(save, 'a Save button').toBeTruthy();
    await save!.trigger('click');
    await settle();
    await pastAutosave();
    expect(posts.map((p) => p.content)).toEqual(['x1']);
  });

  it('a save asked for while one is on its way is sent after it, with the newest text', async () => {
    files[A] = 'x';
    await editor(A);
    holdSaves = [];
    type('one');
    await ctrlS();
    type('one, two');
    await ctrlS();
    type('one, two, three');
    await ctrlS();
    expect(posts.map((p) => p.content), 'only the first is on its way').toEqual(['one']);
    const first = holdSaves;
    holdSaves = null;
    first.forEach((r) => r());
    await settle();
    expect(posts.map((p) => p.content)).toEqual(['one', 'one, two, three']);
    expect(files[A]).toBe('one, two, three');
  });
});

describe('#190: the text is the file as it is now', () => {
  it('is read past the browser cache', async () => {
    files[A] = 'fresh';
    await editor(A);
    expect(reads).toHaveLength(1);
    expect(reads[0].cache).toBe('no-store');
  });

  it('sends back the version the read named, and each save the version its answer named', async () => {
    files[A] = '12345678';
    stamp = 4242;
    await editor(A);
    type('v2');
    await ctrlS();
    type('v3');
    await ctrlS();
    expect(posts[0]).toMatchObject({ content: 'v2', expect: '8:4242' });
    expect(posts[1]).toMatchObject({ content: 'v3', expect: '2:4243' });
  });

  it('a file changed elsewhere: said in words, the autosave stops, and Save replaces it', async () => {
    files[A] = 'as read';
    await editor(A);
    refuseNext = 1;
    type('mine');
    await ctrlS();
    const said = document.querySelector('[data-testid="save-conflict"]');
    expect(said?.textContent).toContain(en['viewer.save_conflict']);
    expect(files[A]).toBe('as read');

    type('mine, more');
    await pastAutosave();
    expect(posts, 'no autosave over a file that changed elsewhere').toHaveLength(1);

    await ctrlS();
    expect(posts).toHaveLength(2);
    expect(posts[1].content).toBe('mine, more');
    expect(posts[1].expect, 'Save after the conflict replaces the file').toBeUndefined();
    expect(files[A]).toBe('mine, more');
    expect(document.querySelector('[data-testid="save-conflict"]')).toBeNull();
  });
});
