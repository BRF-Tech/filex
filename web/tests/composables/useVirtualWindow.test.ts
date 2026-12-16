import { defineComponent, nextTick, ref } from 'vue';
import { mount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import { chunkGridRows, useVirtualWindow } from '../../../packages/core/src/composables/useVirtualWindow';

function makeScroller(clientHeight: number, scrollTop = 0): HTMLElement {
  const el = document.createElement('div');
  Object.defineProperty(el, 'clientHeight', { value: clientHeight, configurable: true });
  el.scrollTop = scrollTop;
  return el;
}

async function mountVW(opts: {
  count: number;
  estimate: (i: number) => number;
  gap?: number;
  overscan?: number;
  enabled?: boolean;
  clientHeight?: number;
  scrollTop?: number;
}) {
  const scroller = makeScroller(opts.clientHeight ?? 200, opts.scrollTop ?? 0);
  let api!: ReturnType<typeof useVirtualWindow>;
  const Comp = defineComponent({
    setup() {
      const scroll = ref<HTMLElement | null>(scroller);
      api = useVirtualWindow({
        scroll,
        count: opts.count,
        keyOf: (i) => `k${i}`,
        estimate: opts.estimate,
        gap: opts.gap ?? 0,
        overscan: opts.overscan ?? 0,
        enabled: opts.enabled ?? true,
      });
      return {};
    },
    template: '<div />',
  });
  const w = mount(Comp);
  await new Promise((r) => requestAnimationFrame(() => r(null)));
  await nextTick();
  return { w, scroller, api };
}

describe('useVirtualWindow', () => {
  it('computes range, padTop, padBottom, and totalHeight from estimates', async () => {
    // 10 items * 50px = 500px total; viewport [100, 300) -> items 2..6
    const { api } = await mountVW({
      count: 10,
      estimate: () => 50,
      clientHeight: 200,
      scrollTop: 100,
    });
    expect(api.totalHeight.value).toBe(500);
    expect(api.range.value).toEqual({ start: 2, end: 6 });
    expect(api.padTop.value).toBe(100);
    expect(api.padBottom.value).toBe(200);
  });

  it('accounts for row gap in offsets and spacer padding', async () => {
    // 5 items * 50px + 4 * 10px gap = 290px total
    // offsets: [0, 60, 120, 180, 240, 290]
    // viewport [120, 220) -> start=2, end=4; padTop = 120 - 10 = 110, padBottom = 290 - 240 - 10 = 40
    const { api } = await mountVW({
      count: 5,
      estimate: () => 50,
      gap: 10,
      clientHeight: 100,
      scrollTop: 120,
    });
    expect(api.totalHeight.value).toBe(290);
    expect(api.range.value).toEqual({ start: 2, end: 4 });
    expect(api.padTop.value).toBe(110);
    expect(api.padBottom.value).toBe(40);
  });

  it('scrollToIndex jumps scrollTop to the unit offset and updates range', async () => {
    const { api, scroller } = await mountVW({
      count: 20,
      estimate: () => 40,
      gap: 10,
      clientHeight: 100,
      scrollTop: 0,
    });
    expect(api.scrollToIndex(10)).toBe(true);
    expect(scroller.scrollTop).toBe(500);
    expect(api.range.value.start).toBe(10);
    expect(api.range.value.end).toBeGreaterThan(10);
    expect(api.scrollToIndex(-1)).toBe(false);
    expect(api.scrollToIndex(20)).toBe(false);
  });

  it('renders full range with zero padding when disabled', async () => {
    const { api } = await mountVW({
      count: 10,
      estimate: () => 50,
      clientHeight: 100,
      scrollTop: 200,
      enabled: false,
    });
    expect(api.ready.value).toBe(false);
    expect(api.range.value).toEqual({ start: 0, end: 10 });
    expect(api.padTop.value).toBe(0);
    expect(api.padBottom.value).toBe(0);
  });
});

describe('chunkGridRows', () => {
  it('chunks headings and cards with explicit grid positions', () => {
    const units = [
      { kind: 'heading', pos: undefined as any },
      { kind: 'card', pos: undefined as any },
      { kind: 'card', pos: undefined as any },
      { kind: 'card', pos: undefined as any },
    ];
    const rows = chunkGridRows(units, 2, true);
    expect(rows).toHaveLength(3);
    expect(rows[0].heading).toBe(true);
    expect(rows[0].units[0].pos).toEqual({ gridRow: 1, gridColumn: '1 / -1' });
    expect(rows[1].units.map((u) => u.pos)).toEqual([
      { gridRow: 2, gridColumn: 1 },
      { gridRow: 2, gridColumn: 2 },
    ]);
    expect(rows[2].units[0].pos).toEqual({ gridRow: 3, gridColumn: 1 });
  });
});
