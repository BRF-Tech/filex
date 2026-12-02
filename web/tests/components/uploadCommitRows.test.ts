// One upload, one row (task #384, the #144 follow-up).
//
// ⚠ The report: a large upload showed its own row in the explorer's operations
// center - "Saving · 40% · 120 MB/s · ~2 min left" - and, under it, a second
// row for the same file: the server's commit op (`upload-commit`) from the
// queue, labelled "App" (the kind the center had no glyph for). The admin
// panel's tray showed that op too, as "Copying". One rule for both trays (core
// lib/uploadOps): an upload commit an upload row follows is that row's, not a
// queue row; one nothing on the page follows (another tab's upload, the
// desktop app's) is drawn, as an upload being saved, in the upload row's word.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { enableAutoUnmount, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { nextTick, watchEffect } from 'vue';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { useOperations } from '@brftech/filex-core/src/composables/useOperations';
import { normalizeOp as coreNormalizeOp } from '@brftech/filex-core/src/composables/usePendingOps';
import type { UploadJob } from '@brftech/filex-core/src/composables/useUploadChunked';
import OperationsCenter from '@brftech/filex-core/src/components/OperationsCenter.vue';
import UploadProgress from '@brftech/filex-core/src/components/UploadProgress.vue';
import CorePendingOpsTray from '@brftech/filex-core/src/components/PendingOpsTray.vue';
import {
  holdUploadOps as holdHere,
  opShownByUpload,
  releaseUploadOps as releaseHere,
  savingVerb,
} from '@brftech/filex-core/src/lib/uploadOps';
import { en as coreEn } from '@brftech/filex-core/src/locales/en';
// The admin tray reads the package as the web app is built against it: the
// registry it asks is the one the explorer's upload rows (same package) hold.
import { holdUploadOps, normalizeOp, releaseUploadOps } from '@brftech/filex-core';
import AdminPendingOpsTray from '@/components/PendingOpsTray.vue';
import { usePendingOpsStore } from '@/stores/pendingOps';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const REPO = resolve(__dirname, '../../..');
const MB = 1_000_000;

enableAutoUnmount(afterEach);
beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

function commitOp(over: Record<string, unknown> = {}) {
  return coreNormalizeOp({
    id: 42,
    kind: 'upload-commit',
    status: 'running',
    total: 1,
    done: 0,
    sources: ['5f0c2c1e-staged'],
    target_path: 'tatil/film.mov',
    bytes_done: 40 * MB,
    bytes_total: 100 * MB,
    storage_id: 1,
    ...over,
  });
}

function savingJob(over: Partial<UploadJob> = {}): UploadJob {
  return {
    id: 'u1',
    file: new File(['x'], 'film.mov'),
    path: 'main://tatil',
    totalBytes: 100 * MB,
    uploadedBytes: 100 * MB,
    percent: 100,
    status: 'transferring',
    opId: 42,
    transferBytes: 40 * MB,
    transferTotal: 100 * MB,
    cancel() {},
    ...over,
  };
}

/** The explorer's two publishers over one operations center, as FileExplorer
 *  mounts them. */
async function explorer(jobs: UploadJob[], ops: ReturnType<typeof commitOp>[]) {
  const center = useOperations();
  const uploads = mount(UploadProgress, { props: { jobs, locale: 'en', center } });
  const tray = mount(CorePendingOpsTray, { props: { ops, locale: 'en', center } });
  const w = mount(OperationsCenter, { props: { center, locale: 'en' }, attachTo: document.body });
  await nextTick();
  await w.find('.fe-opc__badge').trigger('click');
  return { center, uploads, tray, w, rows: () => w.findAll('.fe-opc__item:not(.fe-opc__item--history)') };
}

describe('the explorer’s operations center', () => {
  it('shows an upload being saved once, as the upload', async () => {
    const r = await explorer([savingJob()], [commitOp()]);
    expect(r.rows()).toHaveLength(1);
    expect(r.rows()[0]!.text()).toContain('film.mov');
    expect(r.rows()[0]!.find('.fe-opc__kind').text()).toBe(coreEn['opc.kind.upload']);
    expect(r.w.text()).not.toContain(coreEn['opc.kind.plugin']);
  });

  it('keeps it to one row after the upload has said "done"', async () => {
    // The queue lists a finished op for a moment longer than the upload row.
    const r = await explorer([savingJob({ status: 'done' })], [commitOp({ status: 'ok' })]);
    expect(r.rows().filter((row) => row.text().includes(coreEn['opc.kind.plugin']))).toHaveLength(0);
    expect(r.rows()).toHaveLength(1);
  });

  it('draws a commit nothing here follows as an upload being saved, never "App"', async () => {
    const r = await explorer([], [commitOp({ id: 43 })]);
    expect(r.rows()).toHaveLength(1);
    const row = r.rows()[0]!;
    expect(row.find('.fe-opc__kind').text()).toBe(coreEn['opc.kind.upload']);
    expect(row.find('.fe-opc__name').text()).toBe('tatil/film.mov');
    expect(row.find('.fe-opc__state').text()).toMatch(/^Saving to the storage · 40%/);
  });

  it('hands the row to the queue when the upload row goes away', async () => {
    const r = await explorer([savingJob()], [commitOp()]);
    expect(opShownByUpload({ id: 42, op_type: 'upload-commit' })).toBe(true);
    r.uploads.unmount();
    await nextTick();
    expect(opShownByUpload({ id: 42, op_type: 'upload-commit' })).toBe(false);
    const queued = r.center.active.value.filter((o) => o.key === 'ops:42');
    expect(queued, 'the server still writes: somebody has to say so').toHaveLength(1);
    expect(queued[0]!.kind).toBe('upload');
  });

  it('only ever hides an upload commit', () => {
    expect(opShownByUpload({ id: 42, op_type: 'copy' })).toBe(false);
  });

  it('an upload row reporting its next chunk wakes no tray', () => {
    // The upload row re-holds its ops on every report; a write that changes
    // nothing would re-run every tray's sync (and add a reading to every
    // other row's speed).
    const holder = {};
    let runs = 0;
    const stop = watchEffect(
      () => {
        opShownByUpload({ id: 7, op_type: 'upload-commit' });
        runs++;
      },
      { flush: 'sync' },
    );
    holdHere(holder, [7]);
    holdHere(holder, [7]);
    holdHere(holder, new Set([7, undefined]));
    expect(runs).toBe(2);
    releaseHere(holder);
    expect(runs).toBe(3);
    stop();
  });
});

describe('the admin panel’s tray', () => {
  async function tray(locale: 'en' | 'tr', held: number[]) {
    setActivePinia(createPinia());
    const store = usePendingOpsStore();
    vi.spyOn(store, 'start').mockImplementation(() => {});
    store.items = [
      {
        op: normalizeOp({ id: 42, kind: 'upload-commit', status: 'running', total: 1, done: 0, bytes_done: 40 * MB, bytes_total: 100 * MB, storage_id: 1 }),
        settledAt: null,
        missCount: 0,
      },
    ];
    const holder = {};
    holdUploadOps(holder, held);
    const i18n = createI18n({ legacy: false, locale, messages: { en, tr } });
    const w = mount(AdminPendingOpsTray, { global: { plugins: [i18n] } });
    await nextTick();
    return { w, release: () => releaseUploadOps(holder) };
  }

  it('does not repeat an upload the explorer’s upload row shows', async () => {
    const { w, release } = await tray('en', [42]);
    expect(w.find('[aria-live]').exists(), 'nothing else to show: no tray').toBe(false);
    release();
    await nextTick();
    expect(w.find('[aria-live]').exists()).toBe(true);
  });

  it('calls an upload being saved what the explorer calls it, not "Copying"', async () => {
    const { w } = await tray('en', []);
    expect(w.text()).toContain('Saving to the storage');
    expect(w.text()).not.toContain('Copying');
    expect(w.text()).not.toContain('Saving to the storage…');
  });

  it('in Turkish too, from the explorer’s catalogue', async () => {
    const { w } = await tray('tr', []);
    expect(w.text()).toContain('Depoya kaydediliyor');
    expect(w.text()).not.toContain('Kopyalanıyor');
  });
});

describe('one rule, one word', () => {
  it('both trays ask lib/uploadOps; the word is the upload row’s', () => {
    const read = (p: string) => readFileSync(resolve(REPO, p), 'utf8');
    expect(read('packages/core/src/components/PendingOpsTray.vue')).toMatch(/opShownByUpload\(op\)/);
    expect(read('web/src/components/PendingOpsTray.vue')).toMatch(/opShownByUpload\(it\.op\)/);
    expect(read('web/src/components/PendingOpsTray.vue')).toMatch(/savingVerb\(/);
    expect(read('packages/core/src/components/UploadProgress.vue')).toMatch(/holdUploadOps\(/);
    expect(savingVerb((k) => coreEn[k] ?? k)).toBe('Saving to the storage');
  });
});
