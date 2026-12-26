// Many names at once (task #553): the dialog asks the server what the names
// would be, draws the answer in the product's table, and sends back the
// preview that was confirmed. It makes no name itself.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import BulkRenameModal from '../../../packages/core/src/modals/BulkRenameModal.vue';

const root = path.resolve(__dirname, '../../..');
const fe = readFileSync(path.join(root, 'packages/core/src/FileExplorer.vue'), 'utf8');

const good = {
  items: [
    { path: 's://b.jpg', name: 'b.jpg', new_name: 'Tatil 001.jpg', changed: true },
    { path: 's://a.jpg', name: 'a.jpg', new_name: 'Tatil 002.jpg', changed: true },
  ],
  changed: 2,
  problems: 0,
  plan: 'p1',
};
const bad = {
  items: [{ ...good.items[0], problem: 'taken', problem_text: 'Something else is called that.' }, good.items[1]],
  changed: 2,
  problems: 1,
  plan: 'p2',
};

let w: VueWrapper | null = null;
beforeEach(() => vi.useFakeTimers());
afterEach(() => {
  w?.unmount();
  w = null;
  vi.useRealTimers();
});

function open(preview: (rule: unknown) => Promise<unknown>, extra: Record<string, unknown> = {}) {
  w = mount(BulkRenameModal, {
    props: { open: true, locale: 'en', count: 2, preview, failure: () => 'It failed.', ...extra } as never,
    attachTo: document.body,
    global: { stubs: { teleport: true } },
  });
  return w;
}
const submit = () => w!.get('[data-testid="bulk-rename-submit"]');
const summary = () => w!.get('[data-testid="bulk-rename-summary"]').text();

describe('the bulk rename dialog', () => {
  it('draws the server’s names, in the server’s order, and confirms that preview', async () => {
    const preview = vi.fn(async () => good);
    open(preview);
    await flushPromises();
    const text = w!.text();
    expect(text.indexOf('Tatil 001.jpg')).toBeGreaterThan(-1);
    expect(text.indexOf('Tatil 001.jpg')).toBeLessThan(text.indexOf('Tatil 002.jpg'));
    expect(summary()).toBe('2 items will be renamed.');
    await submit().trigger('click');
    expect(w!.emitted('submit')).toEqual([[{ rule: { mode: 'number', name: '', start: 1, digits: 0 }, plan: 'p1', count: 2 }]]);
  });

  it('says which name cannot be given, and cannot be confirmed', async () => {
    open(async () => bad);
    await flushPromises();
    expect(w!.get('[data-problem="taken"]').text()).toContain('Something else is called that.');
    expect(submit().attributes('disabled')).toBeDefined();
    await w!.get('form').trigger('submit');
    expect(w!.emitted('submit')).toBeUndefined();
  });

  it('asks once the typing rests, and an answer about an older rule is dropped', async () => {
    const waiting: Array<(v: unknown) => void> = [];
    const preview = vi.fn((_: unknown) => new Promise((done) => waiting.push(done)));
    open(preview);
    const name = w!.get('[data-testid="bulk-rename-name"]');
    await name.setValue('T');
    await name.setValue('Tatil');
    expect(preview).toHaveBeenCalledTimes(1); // the opening one
    vi.advanceTimersByTime(300);
    expect(preview).toHaveBeenCalledTimes(2);
    expect(preview.mock.calls[1][0]).toMatchObject({ mode: 'number', name: 'Tatil' });
    waiting[0](bad); // about the rule before
    await flushPromises();
    expect(w!.find('[data-problem]').exists()).toBe(false);
    expect(submit().attributes('disabled')).toBeDefined();
    waiting[1](good);
    await flushPromises();
    expect(submit().attributes('disabled')).toBeUndefined();
  });

  it('does not ask for a replacement of nothing', async () => {
    const preview = vi.fn(async () => good);
    open(preview);
    await flushPromises();
    await w!.get('[data-testid="bulk-rename-mode-replace"]').trigger('click');
    vi.advanceTimersByTime(300);
    await flushPromises();
    expect(preview).toHaveBeenCalledTimes(1);
    expect(summary()).toBe('Type the text to find.');
    expect(submit().attributes('disabled')).toBeDefined();
    await w!.get('[data-testid="bulk-rename-find"]').setValue('IMG_');
    vi.advanceTimersByTime(300);
    await flushPromises();
    expect(preview.mock.calls[1]).toEqual([
      { mode: 'replace', find: 'IMG_', replace: '', match_case: false, extension: false },
    ]);
  });

  it('a refused rename asks for the names again, and says why', async () => {
    const preview = vi.fn(async () => good);
    open(preview);
    await flushPromises();
    await w!.setProps({ error: 'The names have changed.' } as never);
    await flushPromises();
    expect(preview).toHaveBeenCalledTimes(2);
    expect(w!.get('[data-testid="bulk-rename-error"]').text()).toBe('The names have changed.');
  });

  it('a preview that fails is said, and nothing can be confirmed', async () => {
    open(async () => {
      throw new Error('x');
    });
    await flushPromises();
    expect(w!.get('[data-testid="bulk-rename-error"]').text()).toBe('It failed.');
    expect(submit().attributes('disabled')).toBeDefined();
  });
});

// The explorer is read as source, as queuedRenameRestoreWiring.test.ts does;
// the whole of it in a browser is e2e/tests/553-bulk-rename.spec.ts.
describe('the explorer offers it', () => {
  const body = (from: string) => {
    const at = fe.indexOf(from);
    expect(at, from).toBeGreaterThan(-1);
    return fe.slice(at, fe.indexOf('\n}\n', at));
  };

  it('for several items of one storage, outside encryption, on a server that does it', () => {
    const fn = body('function canBulkRename(');
    expect(fn).toMatch(/sel\.length < 2 \|\| e2eActive\.value \|\| !serverQueues\('rename-batch'\)/);
    expect(fn).toMatch(/!vault\.isVaultRow\(n\) && !n\.e2e_root/);
    expect(fe).toMatch(/'rename-batch': \['files\.rename'\]/);
  });

  it('and its undo is the server’s, by the job', () => {
    const fn = body('async function submitBulkRename(');
    expect(fn).toMatch(/opUndo\.set\(op\.id/);
    expect(fn).toMatch(/api\.renameUndo\(op\.id\)/);
  });
});
