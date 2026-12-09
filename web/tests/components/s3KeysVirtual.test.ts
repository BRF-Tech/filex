/**
 * A virtual bucket on the S3 keys panel (PR #162 / GitHub #161, task #430):
 * the key list names the client's bucket beside the backing and says
 * "rooted" once, with the pill; the name's field sits beside the bucket it
 * renames, its rule is said under the form once a bucket is chosen, and it
 * is sent trimmed or not at all.
 *
 * RED PROOF (PR #162 as submitted): the rooted row read "ratings →
 * media/apps/rating · rooted" and then the pill "rooted" - the word twice,
 * and the suffix #423 had replaced with the pill; the field came after the
 * chroot box (with the box not drawn, the button fell into a 1fr column);
 * its rule was only in a hover title.
 */
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import S3KeysPanel from '@brftech/filex-core/src/components/S3KeysPanel.vue';
import { pickOption } from '../helpers/choiceSelect';

const CONFIG = { apiBase: '', locale: 'en', endpoint: '/api/files/manager' } as never;

const KEYS = [
  {
    id: 1,
    label: 'ratings',
    access_key_id: 'AKIAVIRTUAL1',
    bucket: 'media',
    prefix: 'apps/rating',
    chroot: true,
    virtual_bucket: 'ratings',
    created_at: '2026-12-09T10:00:00Z',
    last_used_at: null,
  },
  {
    id: 2,
    label: 'renamed',
    access_key_id: 'AKIARENAME2',
    bucket: 'media',
    virtual_bucket: 'archive',
    created_at: '2026-12-01T10:00:00Z',
    last_used_at: null,
  },
];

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

function rowOf(p: VueWrapper, label: string): Element {
  const row = p.findAll('.fe-list__row').find((r) => r.text().includes(label));
  if (!row) throw new Error(`no row for ${label}`);
  return row.element;
}

describe('S3 keys: a virtual bucket', () => {
  it('names the client bucket beside the backing, and a rooted one says "rooted" once', async () => {
    const p = await mountPanel();
    const rooted = rowOf(p, 'AKIAVIRTUAL1');
    expect(rooted.textContent).toContain('ratings → media/apps/rating');
    expect(rooted.textContent?.match(/rooted/g)).toHaveLength(1);
    expect(rooted.textContent).not.toContain('·');
    expect(rooted.querySelectorAll('[data-testid="s3-key-rooted"]')).toHaveLength(1);

    const renamed = rowOf(p, 'AKIARENAME2');
    expect(renamed.textContent).toContain('archive → media');
    expect(renamed.textContent).not.toContain('rooted');
  });

  it('sits beside the bucket it renames, before the folder and the chroot box', async () => {
    const p = await mountPanel();
    await pickOption(p.find('[data-testid="s3-key-bucket"]'), 'media');
    await p.find('[data-testid="s3-key-prefix"]').setValue('apps/rating');
    const order = p
      .findAll('.fe-s3keys__form > *')
      .map((c) => c.attributes('data-testid') ?? c.find('[data-testid]').attributes('data-testid'));
    expect(order).toEqual([
      's3-key-label',
      's3-key-bucket',
      's3-key-virtual-bucket',
      's3-key-prefix',
      's3-key-chroot',
      's3-key-mint',
    ]);
  });

  it('says its rule under the form once a bucket is chosen, not in a hover title', async () => {
    const p = await mountPanel();
    expect(p.find('[data-testid="s3-key-virtual-bucket-hint"]').exists()).toBe(false);
    await pickOption(p.find('[data-testid="s3-key-bucket"]'), 'media');
    const hint = p.find('[data-testid="s3-key-virtual-bucket-hint"]');
    expect(hint.exists()).toBe(true);
    expect(hint.text()).toContain('lowercase letters, digits and hyphens');
    expect(p.find('[data-testid="s3-key-virtual-bucket"]').attributes('title')).toBeUndefined();
  });

  it("hands the guide the bucket name of the key it fills in, when that key has one", async () => {
    const p = await mountPanel();
    const active = p.emitted('active') as Array<[{ accessKeyID: string; bucket?: string }]>;
    expect(active?.length).toBeGreaterThan(0);
    // The newest usable key is the guide's (useS3Keys.guideKey).
    const last = active[active.length - 1][0];
    expect(last.accessKeyID).toBe('AKIAVIRTUAL1');
    expect(last.bucket).toBe('ratings');
  });

  it('is sent trimmed with the bucket, and not at all once the bucket is cleared', async () => {
    const sent: Array<Record<string, unknown>> = [];
    const p = await mountPanel(sent);
    await pickOption(p.find('[data-testid="s3-key-bucket"]'), 'media');
    await p.find('[data-testid="s3-key-virtual-bucket"]').setValue('  ratings ');
    await p.find('[data-testid="s3-key-mint"]').trigger('click');
    await flushPromises();
    expect(sent[0]).toMatchObject({ bucket: 'media', virtual_bucket: 'ratings' });

    await p.find('[data-testid="s3-key-virtual-bucket"]').setValue('ratings');
    await pickOption(p.find('[data-testid="s3-key-bucket"]'), '');
    await p.find('[data-testid="s3-key-mint"]').trigger('click');
    await flushPromises();
    expect(sent[1].virtual_bucket).toBeUndefined();
  });
});
