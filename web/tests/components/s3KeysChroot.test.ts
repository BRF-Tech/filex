/**
 * "Show folder as root" on the S3 keys panel (PR #156 / GitHub #155, task
 * #423): the option is drawn only once a bucket AND a folder are chosen, it is
 * the shared checkbox (no control of its own), a choice made earlier never
 * survives clearing the folder, and a rooted key wears the shared pill in the
 * key list.
 *
 * RED PROOF (PR #156 as submitted): the box was always drawn, greyed out, with
 * its explanation only in a hover title; the list said "media/raw · rooted" in
 * the scope's own text instead of the pill every other table uses.
 */
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { nextTick } from 'vue';
import S3KeysPanel from '@brftech/filex-core/src/components/S3KeysPanel.vue';
import { pickOption } from '../helpers/choiceSelect';

const CONFIG = { apiBase: '', locale: 'en', endpoint: '/api/files/manager' } as never;

const KEYS = [
  { id: 1, label: 'app', access_key_id: 'AKIAROOTED1', bucket: 'media', prefix: 'apps/rating', chroot: true, last_used_at: null },
  { id: 2, label: 'filter', access_key_id: 'AKIAFILTER2', bucket: 'media', prefix: 'raw', last_used_at: null },
];

/** Answers the list with KEYS and records what a POST sent. */
function stubFetch(sent: unknown[]) {
  return vi.fn(async (_url: string, init?: RequestInit) => {
    const posted = init?.method === 'POST' && init.body ? JSON.parse(String(init.body)) : null;
    if (posted) sent.push(posted);
    const body = posted
      ? { key: { id: 9, label: posted.label, access_key_id: 'AKIANEW9' }, secret: 'x', endpoint: 'https://s3.example' }
      : { keys: KEYS, endpoint: 'https://s3.example', enabled: true, path_style: false };
    return {
      ok: true,
      status: 200,
      headers: { get: () => 'application/json' },
      json: async () => body,
      text: async () => JSON.stringify(body),
    };
  });
}

let w: VueWrapper | null = null;
afterEach(() => {
  w?.unmount();
  w = null;
  vi.unstubAllGlobals();
});

async function mountPanel(sent: unknown[] = []) {
  vi.stubGlobal('fetch', stubFetch(sent));
  w = mount(S3KeysPanel, { props: { config: CONFIG, storages: ['media'] }, attachTo: document.body });
  await flushPromises();
  await flushPromises();
  return w;
}

describe('S3 keys: Show folder as root', () => {
  it('is drawn only once a bucket and a folder are both chosen', async () => {
    const p = await mountPanel();
    expect(p.find('[data-testid="s3-key-chroot"]').exists()).toBe(false);
    expect(p.find('[data-testid="s3-key-chroot-hint"]').exists()).toBe(false);

    await pickOption(p.find('[data-testid="s3-key-bucket"]'), 'media');
    expect(p.find('[data-testid="s3-key-chroot"]').exists()).toBe(false);

    await p.find('[data-testid="s3-key-prefix"]').setValue('   ');
    expect(p.find('[data-testid="s3-key-chroot"]').exists()).toBe(false);

    await p.find('[data-testid="s3-key-prefix"]').setValue('apps/rating');
    const box = p.find('[data-testid="s3-key-chroot"]');
    expect(box.exists()).toBe(true);
    expect(box.element.closest('label')?.classList.contains('fe-checkbox')).toBe(true);
    expect(p.find('[data-testid="s3-key-chroot-hint"]').text()).toContain('never sees the prefix');
    // ⚠ Not a native select anywhere on the form (#160).
    expect(p.find('select').exists()).toBe(false);
  });

  it('drops a choice made earlier when the folder is cleared, so it is never sent hidden', async () => {
    const sent: Array<Record<string, unknown>> = [];
    const p = await mountPanel(sent);
    await pickOption(p.find('[data-testid="s3-key-bucket"]'), 'media');
    await p.find('[data-testid="s3-key-prefix"]').setValue('apps/rating');
    await p.find('[data-testid="s3-key-chroot"]').setValue(true);

    await p.find('[data-testid="s3-key-prefix"]').setValue('');
    await nextTick();
    expect(p.find('[data-testid="s3-key-chroot"]').exists()).toBe(false);
    await p.find('[data-testid="s3-key-mint"]').trigger('click');
    await flushPromises();
    expect(sent).toHaveLength(1);
    expect(sent[0].chroot).toBeUndefined();
  });

  it('sends chroot with the bucket and folder when it is ticked', async () => {
    const sent: Array<Record<string, unknown>> = [];
    const p = await mountPanel(sent);
    await pickOption(p.find('[data-testid="s3-key-bucket"]'), 'media');
    await p.find('[data-testid="s3-key-prefix"]').setValue('apps/rating');
    await p.find('[data-testid="s3-key-chroot"]').setValue(true);
    await p.find('[data-testid="s3-key-mint"]').trigger('click');
    await flushPromises();
    expect(sent[0]).toMatchObject({ bucket: 'media', prefix: 'apps/rating', chroot: true });
  });

  it('marks a rooted key with the shared pill, and only that key', async () => {
    const p = await mountPanel();
    const pills = p.findAll('[data-testid="s3-key-rooted"]');
    expect(pills).toHaveLength(1);
    expect(pills[0].classes()).toEqual(expect.arrayContaining(['fe-stag', 'tbl-pill']));
    expect(pills[0].text()).toBe('rooted');
    const row = pills[0].element.closest('.fe-list__row');
    expect(row?.textContent).toContain('media/apps/rating');
    // The scope's own words are the scope; the mark is the pill, not a suffix.
    expect(row?.textContent).not.toContain('·');
  });
});
