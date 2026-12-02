// Speed and time left on the operations rows (GitHub #144).
//
// ⚠ The report: a 40 GB video going to a NAS showed "12.4 GB / 40 GB" and a bar
// for the half hour it took, then a bare "Saving" over no number for minutes
// more - nothing to say whether to wait, or come back after lunch. The rows
// now read "12.4 GB / 40 GB · 85 MB/s · ~6 min left", the save says how far it
// has got, and the badge says the time left for all of it. The numbers come
// from one rule (core lib/transferRate) that the explorer's operations center
// and the admin app's tray both read (lesson #119).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { enableAutoUnmount, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { nextTick } from 'vue';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { useOperations } from '@brftech/filex-core/src/composables/useOperations';
import { normalizeOp as coreNormalizeOp } from '@brftech/filex-core/src/composables/usePendingOps';
import type { UploadJob } from '@brftech/filex-core/src/composables/useUploadChunked';
import OperationsCenter from '@brftech/filex-core/src/components/OperationsCenter.vue';
import UploadProgress from '@brftech/filex-core/src/components/UploadProgress.vue';
import CorePendingOpsTray from '@brftech/filex-core/src/components/PendingOpsTray.vue';
import { normalizeOp } from '@brftech/filex-core';
import AdminPendingOpsTray from '@/components/PendingOpsTray.vue';
import { usePendingOpsStore } from '@/stores/pendingOps';
import { formatBytes } from '@/lib/format';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const REPO = resolve(__dirname, '../../..');
const MB = 1_000_000;
const TOTAL = 400 * MB;
const size = (n: number, locale = 'en') => formatBytes(n, locale);

enableAutoUnmount(afterEach);
beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

function upload(over: Partial<UploadJob>): UploadJob {
  return {
    id: 'u1', file: new File(['x'], 'film.mov'), path: 'main://', totalBytes: TOTAL,
    uploadedBytes: 0, percent: 0, status: 'uploading', cancel() {}, ...over,
  };
}

/** An upload published on a fake clock, and the operations center over it. */
async function rig(locale: 'en' | 'tr' = 'en') {
  let clock = 1_000_000;
  const center = useOperations({ now: () => clock });
  const publisher = mount(UploadProgress, { props: { jobs: [] as UploadJob[], locale, center } });
  const w = mount(OperationsCenter, { props: { center, locale }, attachTo: document.body });
  return {
    center,
    w,
    /** The job as it stands `ms` later. */
    async at(ms: number, job: UploadJob) {
      clock += ms;
      await publisher.setProps({ jobs: [job] });
      await nextTick();
    },
    /** `ms` pass with no word from the upload. */
    async wait(ms: number) {
      clock += ms;
      vi.advanceTimersByTime(1000);
      await nextTick();
    },
    async open() {
      await w.find('.fe-opc__badge').trigger('click');
    },
    state: () => w.find('.fe-opc__state').text(),
  };
}

/** Ten seconds of a steady 10 MB/s: 100 MB of 400 MB sent. */
async function tenSeconds(r: Awaited<ReturnType<typeof rig>>) {
  await r.at(0, upload({ uploadedBytes: 0, percent: 0 }));
  for (let s = 1; s <= 10; s++) {
    const sent = s * 10 * MB;
    await r.at(1000, upload({ uploadedBytes: sent, percent: Math.round((sent / TOTAL) * 100) }));
  }
}

describe('an upload row', () => {
  it('says its speed and the time left', async () => {
    const r = await rig();
    await tenSeconds(r);
    await r.open();
    expect(r.state()).toBe(`${size(100 * MB)} / ${size(TOTAL)} · ${size(10 * MB)}/s · ~30 sec left`);
  });

  it('says so in Turkish too', async () => {
    const r = await rig('tr');
    await tenSeconds(r);
    await r.open();
    expect(r.state()).toBe(`${size(100 * MB, 'tr')} / ${size(TOTAL, 'tr')} · ${size(10 * MB, 'tr')}/sn · ~30 sn kaldı`);
  });

  it('is still measuring in its first seconds, not guessing', async () => {
    const r = await rig();
    await r.at(0, upload({}));
    await r.at(1000, upload({ uploadedBytes: 10 * MB, percent: 3 }));
    await r.open();
    expect(r.state()).toBe(`${size(10 * MB)} / ${size(TOTAL)} · calculating time left…`);
  });

  it('says stalled when the bytes stop - never "0 B/s", never an endless time', async () => {
    const r = await rig();
    await tenSeconds(r);
    await r.open();
    await r.wait(6000);
    const text = r.state();
    expect(text).toBe(`${size(100 * MB)} / ${size(TOTAL)} · stalled`);
    expect(text).not.toMatch(/Infinity|NaN|0 B\/s/);
  });

  it('counts the time left down while it waits for the next reading', async () => {
    const r = await rig();
    await tenSeconds(r);
    await r.open();
    await r.wait(2000); // 28 s left: said in steps of five, so "30 sec"
    expect(r.state()).toMatch(/~30 sec left$/);
    await r.wait(3000); // 25 s, and five quiet seconds are not a stall yet
    expect(r.state()).toMatch(/~25 sec left$/);
  });

  it('gives the average speed and the time it has run on hover', async () => {
    const r = await rig();
    await tenSeconds(r);
    await r.open();
    expect(r.w.find('.fe-opc__state').attributes('title')).toBe(`Average: ${size(10 * MB)}/s · Elapsed: 10 sec`);
  });

  it('forgets the speed when it ends', async () => {
    const r = await rig();
    await tenSeconds(r);
    await r.at(1000, upload({ uploadedBytes: TOTAL, percent: 100, status: 'done' }));
    expect(r.center.rateOf('upload:u1')).toBeNull();
    expect(r.center.totalEstimate()).toBeNull();
  });
});

describe('an upload being saved into its storage', () => {
  it('says how far the save has got, at the storage’s own speed', async () => {
    const r = await rig();
    await tenSeconds(r);
    // Every byte reached filex (at 10 MB/s); the server now writes at 40 MB/s.
    const sent = { uploadedBytes: TOTAL, percent: 100, status: 'transferring' as const };
    await r.at(1000, upload({ ...sent, transferBytes: 0, transferTotal: TOTAL }));
    for (let s = 1; s <= 4; s++) {
      await r.at(1000, upload({ ...sent, transferBytes: s * 40 * MB, transferTotal: TOTAL }));
    }
    await r.open();
    // 240 MB left at 40 MB/s: 6 s, said "~10 sec". The upload's 10 MB/s is
    // not in it.
    expect(r.state()).toBe(`Saving to the storage · 40% · ${size(40 * MB)}/s · ~10 sec left`);
    expect(r.center.active.value[0].percent).toBe(40);
  });

  it('measures the save afresh: its first second is still measuring', async () => {
    const r = await rig('tr');
    await tenSeconds(r);
    const sent = { uploadedBytes: TOTAL, percent: 100, status: 'transferring' as const };
    await r.at(1000, upload({ ...sent, transferBytes: 0, transferTotal: TOTAL }));
    await r.at(1000, upload({ ...sent, transferBytes: 40 * MB, transferTotal: TOTAL }));
    await r.open();
    expect(r.state()).toBe('Depoya kaydediliyor · %10 · kalan süre hesaplanıyor…');
  });
});

describe('the total time left', () => {
  it('is on the badge and over the panel, and counts the files still waiting', async () => {
    const r = await rig();
    await tenSeconds(r);
    // A pick of five: this is the third, and two more (200 MB) wait their turn.
    r.center.setBacklog('upload', { count: 2, bytes: 200 * MB, files: 5 });
    await r.wait(0);
    // (300 MB left + 200 MB waiting) at 10 MB/s.
    expect(r.w.find('[data-testid="opc-badge-eta"]').text()).toBe('~50 sec left');
    await r.open();
    expect(r.w.find('[data-testid="opc-total"]').text()).toBe('File 3 of 5 · ~50 sec left in all');
  });

  it('says where the pick stands in Turkish, and nothing of a pick of one', async () => {
    const r = await rig('tr');
    await tenSeconds(r);
    r.center.setBacklog('upload', { count: 0, bytes: 0, files: 5 });
    await r.wait(0);
    await r.open();
    expect(r.w.find('[data-testid="opc-total"]').text()).toBe('Dosya 5/5 · Toplam ~30 sn kaldı');
    r.center.setBacklog('upload', { count: 0, bytes: 0, files: 1 });
    await r.wait(0);
    expect(r.w.find('[data-testid="opc-total"]').text()).toBe('Toplam ~30 sn kaldı');
  });

  it('says nothing while it cannot know', async () => {
    const r = await rig();
    await r.at(0, upload({}));
    await r.at(1000, upload({ uploadedBytes: 10 * MB, percent: 3 }));
    expect(r.w.find('[data-testid="opc-badge-eta"]').exists()).toBe(false);
  });
});

describe('a queued job', () => {
  function op(over: Record<string, unknown>) {
    return coreNormalizeOp({
      id: 5, kind: 'copy', status: 'running', total: 1, done: 0, sources: ['a://film.mkv'], dest: 'b://', storage_id: 1, ...over,
    });
  }

  async function rows(ops: Array<Record<string, unknown>>) {
    let clock = 1_000_000;
    const center = useOperations({ now: () => clock });
    const tray = mount(CorePendingOpsTray, { props: { ops: [] as ReturnType<typeof op>[], locale: 'en', center } });
    for (const o of ops) {
      clock += 1000;
      await tray.setProps({ ops: [op(o)] });
    }
    const w = mount(OperationsCenter, { props: { center, locale: 'en' }, attachTo: document.body });
    await nextTick();
    await w.find('.fe-opc__badge').trigger('click');
    return w.find('.fe-opc__state').text();
  }

  const steadyCopy = (kind: string, extra: Record<string, unknown> = {}) =>
    Array.from({ length: 11 }, (_, s) => ({ kind, bytes_done: s * 10 * MB, bytes_total: TOTAL, ...extra }));

  it('a transfer between two storages says its speed and time left', async () => {
    expect(await rows(steadyCopy('copy'))).toBe(`${size(100 * MB)} / ${size(TOTAL)} · ${size(10 * MB)}/s · ~30 sec left`);
  });

  it('an app job’s own units have no speed', async () => {
    // An app reports done/total through the byte fields in whatever unit it
    // likes; "10 MB/s" over frames or pages would be invented.
    const text = await rows(steadyCopy('plugin-action', { message: 'Encoding' }));
    expect(text).toBe('Encoding');
  });
});

describe('the admin app’s tray', () => {
  it('says the speed and the time left with the same rule', async () => {
    vi.setSystemTime(2_000_000);
    setActivePinia(createPinia());
    const store = usePendingOpsStore();
    vi.spyOn(store, 'start').mockImplementation(() => {});
    const raw = (s: number) => ({
      id: 9, kind: 'move', status: 'running', total: 1, done: 0, bytes_done: s * 10 * MB, bytes_total: TOTAL, sources: ['a://film.mkv'],
    });
    store.items = [{ op: normalizeOp(raw(0)), settledAt: null, missCount: 0 }];
    const i18n = createI18n({ legacy: false, locale: 'en', messages: { en, tr } });
    const w = mount(AdminPendingOpsTray, { global: { plugins: [i18n] } });
    await nextTick();
    for (let s = 1; s <= 10; s++) {
      vi.setSystemTime(2_000_000 + s * 1000);
      store.items = [{ op: normalizeOp(raw(s)), settledAt: null, missCount: 0 }];
      await nextTick();
    }
    expect(w.text()).toContain(`${size(100 * MB)} of ${size(TOTAL)} · 25% · ${size(10 * MB)}/s · ~30 sec left`);

    vi.advanceTimersByTime(6000);
    await nextTick();
    expect(w.text()).toContain(`${size(100 * MB)} of ${size(TOTAL)} · 25% · stalled`);
    expect(w.text()).not.toMatch(/Infinity|NaN/);
    w.unmount();
  });
});

describe('one rule', () => {
  it('both trays measure with lib/transferRate and ask opProgress which bytes count', () => {
    expect(read('packages/core/src/composables/useOperations.ts')).toMatch(/createRateBook\(/);
    expect(read('packages/core/src/components/PendingOpsTray.vue')).toMatch(/opTransferBytes\(op\)/);
    const admin = read('web/src/components/PendingOpsTray.vue');
    expect(admin).toMatch(/createRateBook\(/);
    expect(admin).toMatch(/opTransferBytes\(it\.op\)/);
  });

  it('the explorer tells the center about the files of a pick that have not started', () => {
    const explorer = read('packages/core/src/FileExplorer.vue');
    const body = explorer.match(/async function uploadFiles\([\s\S]*?\n\}/)?.[0] ?? '';
    expect(body).toMatch(/publishUploadsWaiting\(\)/);
    expect(explorer).toMatch(/opsCenter\.setBacklog\('upload', backlogOf\(uploadsWaiting\)\)/);
  });
});

function read(p: string): string {
  return readFileSync(resolve(REPO, p), 'utf8');
}
