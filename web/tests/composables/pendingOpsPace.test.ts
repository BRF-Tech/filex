// #236 d — a paused transfer is not a job in motion. The list used to be read
// every 2 seconds for as long as one paused job sat in it, which is forever
// for a job somebody paused and went home. While every job left is paused it
// is read every 30 seconds; queuing, steering a job or coming back to the
// window reads it at once and returns to the 2 second pace.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h } from 'vue';
import { mount, type VueWrapper } from '@vue/test-utils';

import { usePendingOps } from '@brftech/filex-core/src/composables/usePendingOps';

const mounted: VueWrapper[] = [];
afterEach(() => {
  mounted.splice(0).forEach((w) => w.unmount());
  vi.useRealTimers();
});

const row = (id: number, status: string) => ({
  id, kind: 'copy', status, total: 1, done: 0, transfer: true,
  can_pause: status === 'running', can_resume: status === 'paused',
});

function rig(initial: Array<Record<string, unknown>>) {
  let list = initial;
  const api = {
    endpoints: { opsList: '/api/files/ops' },
    withScreenLang: (u: string) => u,
    jsonFetch: vi.fn(async (url: string, req?: RequestInit) => {
      if (req?.method === 'POST') {
        const [, id, action] = /\/(\d+)\/(\w+)$/.exec(url)!;
        const status = action === 'resume' ? 'running' : action === 'pause' ? 'paused' : 'pending';
        list = list.map((o) => (o.id === Number(id) ? { ...o, status } : o));
        return { op: list.find((o) => o.id === Number(id)) };
      }
      return { ops: list };
    }),
  };
  let ops!: ReturnType<typeof usePendingOps>;
  const C = defineComponent({
    setup() {
      ops = usePendingOps({ apiBase: '' } as never, api as never);
      return () => h('div');
    },
  });
  mounted.push(mount(C));
  const reads = () => api.jsonFetch.mock.calls.filter(([, req]) => !(req as RequestInit | undefined)?.method).length;
  return { api, ops: () => ops, reads, set: (next: Array<Record<string, unknown>>) => { list = next; } };
}

describe('the ops list, read while only paused jobs are left', () => {
  it('is read every 30 seconds instead of every 2', async () => {
    vi.useFakeTimers();
    const r = rig([row(1, 'paused')]);
    r.ops().startPolling();
    await vi.advanceTimersByTimeAsync(10);
    expect(r.reads()).toBe(1);
    await vi.advanceTimersByTimeAsync(2_100);
    // One more read on the 2 s pace finds it still paused and slows down.
    const afterSlowing = r.reads();
    expect(afterSlowing).toBeLessThanOrEqual(2);
    await vi.advanceTimersByTimeAsync(20_000);
    expect(r.reads(), 'no read for 20 seconds of a paused list').toBe(afterSlowing);
    await vi.advanceTimersByTimeAsync(11_000);
    expect(r.reads()).toBe(afterSlowing + 1);
    // Still polling: the paused job stays in the list.
    expect(r.ops().ops.value.map((o) => o.status)).toEqual(['paused']);
  });

  it('a Resume reads at once and goes back to the 2 second pace', async () => {
    vi.useFakeTimers();
    const r = rig([row(1, 'paused')]);
    r.ops().startPolling();
    await vi.advanceTimersByTimeAsync(2_100);
    const before = r.reads();
    await r.ops().control(1, 'resume');
    await vi.advanceTimersByTimeAsync(10);
    expect(r.reads()).toBe(before + 1);
    await vi.advanceTimersByTimeAsync(4_100);
    expect(r.reads()).toBeGreaterThanOrEqual(before + 3);
  });

  it('a job resumed elsewhere is seen when the window comes back', async () => {
    vi.useFakeTimers();
    const r = rig([row(1, 'paused')]);
    r.ops().startPolling();
    await vi.advanceTimersByTimeAsync(2_100);
    const before = r.reads();
    r.set([row(1, 'running')]);
    window.dispatchEvent(new Event('focus'));
    await vi.advanceTimersByTimeAsync(10);
    expect(r.reads()).toBe(before + 1);
    expect(r.ops().ops.value.map((o) => o.status)).toEqual(['running']);
    await vi.advanceTimersByTimeAsync(2_100);
    expect(r.reads()).toBe(before + 2);
  });

  it('a running job next to a paused one keeps the 2 second pace', async () => {
    vi.useFakeTimers();
    const r = rig([row(1, 'paused'), row(2, 'running')]);
    r.ops().startPolling();
    await vi.advanceTimersByTimeAsync(10);
    const first = r.reads();
    await vi.advanceTimersByTimeAsync(6_100);
    expect(r.reads()).toBe(first + 3);
  });

  it('a focus while the pace is already 2 seconds adds no read', async () => {
    vi.useFakeTimers();
    const r = rig([row(2, 'running')]);
    r.ops().startPolling();
    await vi.advanceTimersByTimeAsync(10);
    const first = r.reads();
    window.dispatchEvent(new Event('focus'));
    await vi.advanceTimersByTimeAsync(10);
    expect(r.reads()).toBe(first);
  });
});
