import { mount } from '@vue/test-utils';
import { describe, expect, it, vi } from 'vitest';
import { nextTick } from 'vue';
import OperationsCenter from '@brftech/filex-core/src/components/OperationsCenter.vue';
import PendingOpsTray from '@brftech/filex-core/src/components/PendingOpsTray.vue';
import { useOperations } from '@brftech/filex-core/src/composables/useOperations';
import { normalizeOp } from '@brftech/filex-core/src/composables/usePendingOps';
import { createTransferPublisher } from '@brftech/filex-core/src/composables/transferPublisher';

/**
 * A cross-storage move as the server lists it for its owner (#236): what this
 * caller may do with it is the server's answer (`can_pause`, `can_resume`,
 * `can_retry`), never worked out from the row's kind or storages.
 */
const transfer = (status: string, may: Record<string, boolean> = {}) =>
  normalizeOp({
    id: 8, kind: 'move', storage_id: 1, dest_storage_id: 2, dest: 'folder', status, cancellable: true, transfer: true,
    can_pause: status === 'running', can_resume: status === 'paused', can_retry: status === 'failed', ...may,
  });

describe('shared transfer center', () => {
  it('hydrates failed jobs without a new notification and reuses their id after replay', async () => {
    const center = useOperations();
    const reveal = vi.spyOn(center, 'reveal');
    const tray = mount(PendingOpsTray, { props: { center, locale: 'en', ops: [], recent: [transfer('failed')] } });
    expect(center.active.value).toHaveLength(0);
    expect(center.history.value).toHaveLength(1);
    // "Without a new notification": nothing announced, nothing opened, and no
    // floating badge for a job with no end time (one that ended in the last
    // minutes does float it: opsRecentAfterReload.test.ts).
    expect(center.revealRequests.value).toBe(0);
    expect(reveal).not.toHaveBeenCalled();
    expect(center.hasError.value).toBe(false);
    const panel = mount(OperationsCenter, { props: { center, locale: 'en' } });
    await nextTick();
    expect(panel.find('.fe-opc__badge').exists(), 'a restored job with no end time raises no badge').toBe(false);
    expect(panel.find('.fe-opc__panel').exists()).toBe(false);
    center.retry('ops:8');
    expect(tray.emitted('control')).toEqual([[8, 'retry']]);
    await tray.setProps({ ops: [transfer('paused')] });
    expect(center.history.value).toHaveLength(0);
    expect(center.runningCount.value).toBe(0);
    await panel.get('.fe-opc__badge').trigger('click');
    expect(panel.get('[data-testid="opc-pause"]').text()).toBe('Resume');
    await panel.get('[data-testid="opc-pause"]').trigger('click');
    expect(tray.emitted('control')?.at(-1)).toEqual([8, 'resume']);
    await tray.setProps({ ops: [transfer('running')] });
    expect(panel.get('[data-testid="opc-pause"]').text()).toBe('Pause');
    await panel.get('[data-testid="opc-pause"]').trigger('click');
    expect(tray.emitted('control')?.at(-1)).toEqual([8, 'pause']);
    panel.unmount(); tray.unmount();
  });

  // #236 b — an administrator sees another person's transfer in the list. The
  // server says they may not steer it (no can_*), and the explorer offers
  // nothing: it used to work Retry/Resume out on its own and draw a 403.
  it('offers Pause, Resume and Retry only where the server says this caller may', async () => {
    const center = useOperations();
    const someone = { can_pause: false, can_resume: false, can_retry: false };
    const tray = mount(PendingOpsTray, { props: { center, locale: 'en', ops: [transfer('paused', someone)], recent: [] } });
    const panel = mount(OperationsCenter, { props: { center, locale: 'en' } });
    await panel.get('.fe-opc__badge').trigger('click');
    expect(panel.find('[data-testid="opc-pause"]').exists()).toBe(false);
    await tray.setProps({ ops: [transfer('running', someone)] });
    expect(panel.find('[data-testid="opc-pause"]').exists()).toBe(false);
    await tray.setProps({ ops: [transfer('failed', someone)] });
    expect(center.active.value[0].retryable).toBe(false);
    expect(panel.find('.fe-opc__act--retry').exists()).toBe(false);
    panel.unmount(); tray.unmount();
  });

  // A job the server kept dying under is not started by itself any more: the
  // row says why, in the server's sentence, beside its Resume.
  it('says why a job on hold waits, and offers Resume for any kind', async () => {
    const center = useOperations();
    const why = 'The server stopped unexpectedly 5 times in a row while this was running.';
    const held = normalizeOp({
      id: 9, kind: 'delete', storage_id: 1, sources: ['a'], status: 'paused', cancellable: true,
      can_resume: true, error_code: 'job_on_hold', error_text: why,
    });
    const tray = mount(PendingOpsTray, { props: { center, locale: 'en', ops: [held], recent: [] } });
    const panel = mount(OperationsCenter, { props: { center, locale: 'en' } });
    await panel.get('.fe-opc__badge').trigger('click');
    expect(panel.get('[data-testid="opc-on-hold"]').text()).toBe(why);
    await panel.get('[data-testid="opc-pause"]').trigger('click');
    expect(tray.emitted('control')).toEqual([[9, 'resume']]);
    await tray.setProps({ ops: [transfer('paused')] });
    expect(panel.find('[data-testid="opc-on-hold"]').exists(), 'a person paused this one').toBe(false);
    panel.unmount(); tray.unmount();
  });

  it('reads no transfer, and no control, into a row an older server sends without them', () => {
    const op = normalizeOp({ id: 3, kind: 'copy', storage_id: 1, dest_storage_id: 2, status: 'paused' });
    expect(op.transfer).toBe(false);
    expect(op.can_pause).toBe(false);
    expect(op.can_resume).toBe(false);
    expect(op.can_retry).toBe(false);
  });

  // #236 a — the badge floats while a job runs, a moment after it ends, and
  // while a failure is undismissed; then it goes.
  it('lets the badge go once nothing is active and the panel is closed', async () => {
    vi.useFakeTimers();
    try {
      const center = useOperations();
      const panel = mount(OperationsCenter, { props: { center, locale: 'en' } });
      center.sync('ops', [{ input: { id: 1, kind: 'copy', name: 'a', percent: null, status: 'running' }, actions: {} }]);
      await nextTick();
      expect(panel.find('.fe-opc__badge').exists()).toBe(true);
      center.sync('ops', [{ input: { id: 1, kind: 'copy', name: 'a', percent: null, status: 'done' }, actions: {} }]);
      await nextTick();
      expect(panel.find('.fe-opc__badge').exists(), 'a moment after it ends').toBe(true);
      vi.advanceTimersByTime(10_000);
      await nextTick();
      expect(center.history.value).toHaveLength(1);
      expect(panel.find('.fe-opc__badge').exists(), 'gone once the job is history').toBe(false);
      center.sync('ops', [{ input: { id: 2, kind: 'copy', name: 'b', percent: null, status: 'error', error: 'no' }, actions: {} }]);
      await nextTick();
      vi.advanceTimersByTime(10_000);
      await nextTick();
      expect(panel.find('.fe-opc__badge').exists(), 'an undismissed failure keeps it').toBe(true);
      await panel.get('.fe-opc__badge').trigger('click');
      center.dismiss('ops:2');
      await nextTick();
      expect(panel.find('.fe-opc__panel').exists(), 'the open panel stays, showing history').toBe(true);
      await panel.get('.fe-opc__badge').trigger('click');
      await nextTick();
      expect(panel.find('.fe-opc__badge').exists()).toBe(false);
      panel.unmount();
    } finally {
      vi.useRealTimers();
    }
  });

  it('isolates sync and drag actions, and only advertises capabilities supplied by the host', () => {
    const center = useOperations();
    const pub = createTransferPublisher(center);
    const cancel = vi.fn(), retry = vi.fn();
    pub.sync({ running: true, active: { remote: 'docs', phase: 'transfer', done: 1, total: 4 } }, { cancel });
    pub.drag({ dropped: 'downloads', done: 1, total: 2, error: 'failed' }, { retry });
    const [drag, sync] = center.active.value;
    expect(sync.percent).toBe(25);
    expect(drag.cancellable).toBe(false);
    center.cancel(sync.key); center.retry(drag.key);
    expect(cancel).toHaveBeenCalledTimes(1); expect(retry).toHaveBeenCalledTimes(1);
  });

  it('says whether a drag-out row is running, so that whoever ends it can close it', () => {
    const center = useOperations();
    const pub = createTransferPublisher(center);
    expect(pub.dragging()).toBe(false);
    pub.drag({ name: 'a.pdf', done: 0, total: 1 });
    expect(pub.dragging()).toBe(true);
    pub.drag({ name: 'a.pdf', done: 1, total: 1, finished: true });
    expect(pub.dragging()).toBe(false);
    // The row says so for a moment before it is history, as every ended row.
    expect(center.active.value.map((o) => o.status)).toEqual(['done']);
  });

  // #236 e — the desktop engine's error from before this page opened is not
  // news: it used to land as an unnamed, sticky failure on every page open.
  it('does not publish the error the engine already had when the page opened', () => {
    const center = useOperations();
    const pub = createTransferPublisher(center);
    pub.sync({ running: true, lastError: 'HTTP 401', active: null });
    pub.sync({ running: true, lastError: 'HTTP 401', active: null });
    expect(center.active.value).toHaveLength(0);
    // A different failure is.
    pub.sync({ running: true, lastError: 'disk full', active: null });
    expect(center.active.value.map((o) => o.error)).toEqual(['disk full']);
  });

  it('a run it watched that fails is published, with the same words as the old error too', () => {
    const center = useOperations();
    const pub = createTransferPublisher(center);
    pub.sync({ running: true, lastError: 'HTTP 401', active: null });
    pub.sync({ running: true, lastError: null, active: { remote: 'docs://', phase: 'transfer', done: 0, total: 2 } });
    pub.sync({ running: true, lastError: 'HTTP 401', active: null });
    const failed = center.active.value.filter((o) => o.status === 'error');
    expect(failed).toHaveLength(1);
    expect(failed[0]).toMatchObject({ name: 'docs://', error: 'HTTP 401' });
  });

  // #211: the engine worked again, and the badge stayed red until the window closed.
  it('a sync failure is over once the engine works again, and the same one later is new', () => {
    const center = useOperations();
    const pub = createTransferPublisher(center);
    pub.sync({ running: true, lastError: null, active: null });
    pub.sync({ running: true, lastError: 'server unreachable', active: null });
    expect(center.errorCount.value).toBe(1);
    pub.sync({ running: false, lastError: null, active: null });
    expect(center.errorCount.value, 'a stopped engine has not recovered').toBe(1);
    pub.sync({ running: true, lastError: null, active: null });
    expect(center.errorCount.value).toBe(0);
    pub.sync({ running: true, lastError: 'server unreachable', active: null });
    expect(center.errorCount.value).toBe(1);
  });

  it('a run that ends well ends the failure before it, and a row put away stays away', () => {
    const center = useOperations();
    const pub = createTransferPublisher(center);
    const run = { remote: 'docs://', phase: 'transfer', done: 0, total: 2 };
    pub.sync({ running: true, lastError: null, active: run });
    pub.sync({ running: true, lastError: 'server unreachable', active: null });
    pub.sync({ running: true, lastError: null, active: run });
    pub.sync({ running: true, lastError: null, active: null });
    expect(center.errorCount.value).toBe(0);
    pub.sync({ running: true, lastError: 'server unreachable', active: null });
    center.dismiss(center.active.value.find((o) => o.status === 'error')!.key);
    const before = center.active.value.length;
    pub.sync({ running: true, lastError: null, active: null });
    expect(center.active.value.length).toBeLessThanOrEqual(before);
    expect(center.errorCount.value).toBe(0);
  });

  it('a Retry that fails again the same way comes back as a row of its own', () => {
    const center = useOperations();
    const pub = createTransferPublisher(center);
    const retry = vi.fn();
    pub.sync({ running: true, lastError: null, active: { remote: 'docs://', phase: 'transfer', done: 0, total: 2 } }, { retry });
    pub.sync({ running: true, lastError: 'quota exceeded', active: null }, { retry });
    const first = center.active.value.find((o) => o.status === 'error')!;
    expect(first.retryable).toBe(true);
    center.retry(first.key);
    expect(retry).toHaveBeenCalledTimes(1);
    expect(center.active.value.some((o) => o.key === first.key)).toBe(false);
    pub.sync({ running: true, lastError: 'quota exceeded', active: null }, { retry });
    const again = center.active.value.filter((o) => o.status === 'error');
    expect(again).toHaveLength(1);
    expect(again[0].key).not.toBe(first.key);
    expect(again[0]).toMatchObject({ name: 'docs://', error: 'quota exceeded' });
  });

  it('a drag-out Retry that fails again the same way comes back too', () => {
    const center = useOperations();
    const pub = createTransferPublisher(center);
    const retry = vi.fn();
    pub.drag({ dropped: 'Downloads', done: 0, total: 1, error: 'drop_not_found' }, { retry });
    const first = center.active.value[0];
    center.retry(first.key);
    pub.drag({ dropped: 'Downloads', done: 0, total: 1, error: 'drop_not_found' }, { retry });
    const again = center.active.value.filter((o) => o.status === 'error');
    expect(again).toHaveLength(1);
    expect(again[0].key).not.toBe(first.key);
    // The same report twice, with no Retry between, is one row.
    pub.drag({ dropped: 'Downloads', done: 0, total: 1, error: 'drop_not_found' }, { retry });
    expect(center.active.value.filter((o) => o.status === 'error')).toHaveLength(1);
  });
});
