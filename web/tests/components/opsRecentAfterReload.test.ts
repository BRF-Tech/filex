// #236 — "after a reload the recent jobs are where they were". The explorer
// restores the jobs the server lists on page open into the operations
// center's history (PendingOpsTray `recent` → useOperations `restore`). The
// floating badge used to rise only while something was active, so after F5 a
// job that had just finished was nowhere to be seen until somebody knew to
// look for the badge that was not there.
//
// Now a restored job that ended inside RECENT_WINDOW_MS (by the server's
// `finished_at`) floats the badge until it leaves the window or the person
// closes the panel on it. Older history, and a row with no end time, raise
// nothing (lesson #2281: history alone must not keep the badge up for ever).
// The command palette opens the panel whenever asked.
import { mount } from '@vue/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { nextTick } from 'vue';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import OperationsCenter from '@brftech/filex-core/src/components/OperationsCenter.vue';
import PendingOpsTray from '@brftech/filex-core/src/components/PendingOpsTray.vue';
import CommandPalette from '@brftech/filex-core/src/components/CommandPalette.vue';
import { RECENT_WINDOW_MS, useOperations } from '@brftech/filex-core/src/composables/useOperations';
import { normalizeOp } from '@brftech/filex-core/src/composables/usePendingOps';

const NOW = Date.UTC(2026, 11, 16, 9, 0, 0);
const MINUTE = 60_000;

/** A copy the server lists as ended `agoMs` before now (null: no end time). */
const ended = (id: number, agoMs: number | null, status = 'ok') =>
  normalizeOp({
    id, kind: 'copy', storage_id: 1, dest: `folder-${id}`, status,
    finished_at: agoMs === null ? null : new Date(NOW - agoMs).toISOString(),
  });

function mountCenter(recent: ReturnType<typeof ended>[]) {
  const center = useOperations();
  const tray = mount(PendingOpsTray, { props: { center, locale: 'en', ops: [], recent } });
  const panel = mount(OperationsCenter, { props: { center, locale: 'en' } });
  return { center, tray, panel };
}

describe('the operations center after a reload (#236)', () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: NOW });
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('floats the badge for a job that ended a minute before the page opened', async () => {
    const { center, tray, panel } = mountCenter([ended(1, MINUTE)]);
    await nextTick();
    expect(center.active.value, 'a restored job is not active').toHaveLength(0);
    expect(center.history.value).toHaveLength(1);
    expect(center.recent.value.map((o) => o.key)).toEqual(['ops:1']);
    expect(panel.find('.fe-opc__badge').exists()).toBe(true);
    expect(panel.get('[data-testid="opc-count"]').text(), 'it counts the recent job, not 0').toBe('1');
    expect(center.revealRequests.value, 'nothing opens by itself').toBe(0);
    panel.unmount(); tray.unmount();
  });

  it('lets the badge go once the job leaves the window', async () => {
    const { center, tray, panel } = mountCenter([ended(1, MINUTE)]);
    await nextTick();
    vi.advanceTimersByTime(RECENT_WINDOW_MS - MINUTE - 1000);
    await nextTick();
    expect(panel.find('.fe-opc__badge').exists(), 'still inside the window').toBe(true);
    vi.advanceTimersByTime(2000);
    await nextTick();
    expect(center.recent.value).toHaveLength(0);
    expect(panel.find('.fe-opc__badge').exists(), 'out of the window').toBe(false);
    expect(center.history.value, 'it stays in the history').toHaveLength(1);
    panel.unmount(); tray.unmount();
  });

  it('lets the badge go once the person closes the panel on it', async () => {
    const { center, tray, panel } = mountCenter([ended(1, MINUTE), ended(2, 2 * MINUTE, 'failed')]);
    await nextTick();
    expect(panel.get('[data-testid="opc-count"]').text()).toBe('2');
    expect(panel.get('.fe-opc__badge').classes(), 'a restored failure reads as one').toContain('is-error');
    await panel.get('.fe-opc__badge').trigger('click');
    expect(panel.find('.fe-opc__panel').exists()).toBe(true);
    expect(panel.findAll('.fe-opc__item--history')).toHaveLength(2);
    await panel.get('.fe-opc__head .fe-opc__x').trigger('click');
    await nextTick();
    expect(center.recent.value).toHaveLength(0);
    expect(panel.find('.fe-opc__badge').exists()).toBe(false);
    panel.unmount(); tray.unmount();
  });

  it('raises nothing for an older job, or one with no end time', async () => {
    const { center, tray, panel } = mountCenter([ended(1, RECENT_WINDOW_MS + MINUTE), ended(2, null)]);
    await nextTick();
    expect(center.history.value).toHaveLength(2);
    expect(center.recent.value).toHaveLength(0);
    expect(panel.find('.fe-opc__badge').exists()).toBe(false);
    panel.unmount(); tray.unmount();
  });

  it('does not stretch the window when the server clock is ahead of this one', async () => {
    const { center, tray, panel } = mountCenter([ended(1, -10 * MINUTE)]);
    await nextTick();
    expect(center.recent.value).toHaveLength(1);
    vi.advanceTimersByTime(RECENT_WINDOW_MS + 1000);
    await nextTick();
    expect(center.recent.value).toHaveLength(0);
    expect(panel.find('.fe-opc__badge').exists()).toBe(false);
    panel.unmount(); tray.unmount();
  });

  it('a running job still counts as active, with the recent ones in its history', async () => {
    const center = useOperations();
    const tray = mount(PendingOpsTray, {
      props: { center, locale: 'en', ops: [normalizeOp({ id: 5, kind: 'move', storage_id: 1, status: 'running' })], recent: [ended(1, MINUTE)] },
    });
    const panel = mount(OperationsCenter, { props: { center, locale: 'en' } });
    await nextTick();
    expect(panel.get('[data-testid="opc-count"]').text()).toBe('1');
    expect(center.active.value.map((o) => o.key)).toEqual(['ops:5']);
    expect(center.recent.value.map((o) => o.key)).toEqual(['ops:1']);
    panel.unmount(); tray.unmount();
  });

  it('clearing the history clears what floats with it', async () => {
    const { center, tray, panel } = mountCenter([ended(1, MINUTE)]);
    await nextTick();
    center.clearHistory();
    await nextTick();
    expect(center.recent.value).toHaveLength(0);
    expect(panel.find('.fe-opc__badge').exists()).toBe(false);
    panel.unmount(); tray.unmount();
  });

  it('opens on request with nothing on show, and closes again', async () => {
    const center = useOperations();
    const panel = mount(OperationsCenter, { props: { center, locale: 'en' } });
    await nextTick();
    expect(panel.find('.fe-opc__badge').exists()).toBe(false);
    center.reveal();
    await nextTick();
    expect(panel.find('.fe-opc__panel').exists()).toBe(true);
    expect(panel.get('.fe-opc__empty').text()).toBe('No operations');
    await panel.get('.fe-opc__head .fe-opc__x').trigger('click');
    await nextTick();
    expect(panel.find('.fe-opc__badge').exists()).toBe(false);
    panel.unmount();
  });
});

describe('the command palette opens the operations center (#236)', () => {
  async function paletteRows(locale: 'en' | 'tr', q: string) {
    const w = mount(CommandPalette, {
      props: { open: false, locale, files: [], viewMode: 'list' as const },
      attachTo: document.body,
    });
    await w.setProps({ open: true });
    await nextTick();
    await w.find('.fe-cmdp__input').setValue(q);
    await nextTick();
    return w;
  }

  it('offers it in both languages', async () => {
    const en = await paletteRows('en', 'operations');
    expect(en.findAll('.fe-cmdp__item .fe-cmdp__label').map((l) => l.text())).toContain('Operations');
    en.unmount();
    const tr = await paletteRows('tr', 'lemler');
    expect(tr.findAll('.fe-cmdp__item .fe-cmdp__label').map((l) => l.text())).toContain('İşlemler');
    tr.unmount();
  });

  it('asks the host to open it', async () => {
    const w = await paletteRows('en', 'operations');
    const row = w.findAll('.fe-cmdp__item').find((r) => r.find('.fe-cmdp__label').text() === 'Operations');
    if (!row) throw new Error('no Operations row');
    await row.trigger('click');
    expect(w.emitted('open-operations')).toHaveLength(1);
    w.unmount();
  });

  it('the explorer opens the panel for it', () => {
    const here = path.dirname(fileURLToPath(import.meta.url));
    const explorer = fs.readFileSync(path.resolve(here, '../../../packages/core/src/FileExplorer.vue'), 'utf8');
    expect(explorer).toMatch(/@open-operations="opsCenter\.reveal\(\)/);
  });
});
