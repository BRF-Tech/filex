// useVirtualWindow — the arithmetic of a windowed listing, without a layout.
//
// GitHub #180 / PR #184: a folder of ~12,000 files froze the tab, because the
// three views mounted every row. Past VIRTUAL_MIN_ITEMS they now draw only the
// units near the viewport. The first cut summed measured heights alone, and a
// CSS grid's row-gap is in no card's box: every row slid one gap, and a few
// dozen rows down the window drew rows above the viewport while the viewport
// itself stayed empty. These tests hold the offsets, the slice and the pads to
// where the units really are — with made-up heights, no layout engine needed.
import { describe, expect, it, vi } from 'vitest';
import { defineComponent, h, nextTick, ref } from 'vue';
import { mount } from '@vue/test-utils';

import {
  cssPx,
  revealTop,
  unitOffsets,
  useVirtualWindow,
  VIRTUAL_MIN_ITEMS,
  windowSlice,
  type VirtualWindow,
  type VirtualWindowOptions,
} from '@brftech/filex-core/src/composables/useVirtualWindow';

/** Where unit i really is when n units of `hs` px are laid out with `gap`
 *  between neighbours — the layout the browser makes, written out longhand. */
function layout(hs: number[], gap: number) {
  const top: number[] = [];
  let y = 0;
  for (let i = 0; i < hs.length; i++) {
    top.push(y);
    y += hs[i] + (i < hs.length - 1 ? gap : 0);
  }
  return { top, bottom: hs.map((hh, i) => top[i] + hh), total: y };
}

/** A small deterministic generator, so a failure names the same heights again. */
function seeded(seed: number) {
  let s = seed >>> 0;
  return () => {
    s = (s * 1664525 + 1013904223) >>> 0;
    return s / 2 ** 32;
  };
}

describe('unitOffsets', () => {
  it('is the prefix sum of the heights with one gap per unit', () => {
    expect(unitOffsets(3, (i) => [10, 20, 30][i])).toEqual([0, 10, 30, 60]);
    expect(unitOffsets(3, (i) => [10, 20, 30][i], 4)).toEqual([0, 14, 38, 72]);
  });

  it('puts each unit where the layout puts it, gaps included', () => {
    const hs = [56, 166, 166, 34, 200, 62];
    const offs = unitOffsets(hs.length, (i) => hs[i], 12);
    const real = layout(hs, 12);
    hs.forEach((_, i) => expect(offs[i], `unit ${i}`).toBe(real.top[i]));
    // offs[n] is the run plus one trailing gap.
    expect(offs[hs.length] - 12).toBe(real.total);
  });

  it('reads a missing or negative gap as none', () => {
    expect(unitOffsets(2, () => 10, Number.NaN)).toEqual([0, 10, 20]);
    expect(unitOffsets(2, () => 10, -5)).toEqual([0, 10, 20]);
    expect(unitOffsets(0, () => 10, 12)).toEqual([0]);
  });
});

describe('windowSlice', () => {
  it('draws the units that touch the band, and pads the rest', () => {
    const offs = unitOffsets(100, () => 10);
    expect(windowSlice(offs, 250, 400)).toEqual({ start: 25, end: 40, padTop: 250, padBottom: 600 });
  });

  it('with a row gap, draws the rows that are really on screen (the drift of PR #184)', () => {
    // 100 grid rows of 100px, 12px row-gap; the viewport shows [5600, 6000).
    const n = 100;
    const offs = unitOffsets(n, () => 100, 12);
    const s = windowSlice(offs, 5600, 6000, 12);
    expect(s.start).toBe(50); // row 49 ends at 5588, above the viewport
    expect(s.end).toBe(54); // row 54 starts at 6048, below it
    expect(s.padTop).toBe(5600);
    expect(s.padBottom).toBe(offs[n] - offs[54]);

    // The same band read through offsets that forget the gap lands six rows
    // too far down: row 56 is at 6272, and the rows on screen are not drawn.
    const blind = windowSlice(unitOffsets(n, () => 100), 5600, 6000);
    expect(blind.start).toBe(56);
    expect(blind.start).toBeGreaterThan(s.end);
  });

  it('covers every unit whose box meets the band, for any heights and gaps', () => {
    const rnd = seeded(180);
    for (let round = 0; round < 40; round++) {
      const n = 1 + Math.floor(rnd() * 400);
      const gap = round % 3 === 0 ? 0 : Math.floor(rnd() * 24);
      const hs = Array.from({ length: n }, () => 20 + Math.floor(rnd() * 200));
      const offs = unitOffsets(n, (i) => hs[i], gap);
      const real = layout(hs, gap);
      for (let k = 0; k < 25; k++) {
        const top = Math.floor(rnd() * (real.total + 400)) - 200;
        const bottom = top + 1 + Math.floor(rnd() * 900);
        const s = windowSlice(offs, top, bottom, gap);
        const where = `round ${round}, n ${n}, gap ${gap}, band [${top}, ${bottom})`;
        expect(s.start, where).toBeGreaterThanOrEqual(0);
        expect(s.end, where).toBeLessThanOrEqual(n);
        expect(s.end, where).toBeGreaterThan(s.start);
        for (let i = 0; i < n; i++) {
          const meets = real.top[i] < bottom && real.bottom[i] > top;
          if (meets) {
            expect(i, `${where}: unit ${i} is on screen`).toBeGreaterThanOrEqual(s.start);
            expect(i, `${where}: unit ${i} is on screen`).toBeLessThan(s.end);
          }
        }
        // The pads stand exactly for what is not drawn.
        expect(s.padTop, where).toBe(real.top[s.start]);
        let drawn = 0;
        for (let i = s.start; i < s.end; i++) drawn += hs[i] + gap;
        expect(s.padTop + drawn + s.padBottom, where).toBe(offs[n]);
      }
    }
  });

  it('draws one unit at the ends rather than none', () => {
    const offs = unitOffsets(10, () => 10);
    expect(windowSlice(offs, -500, -100)).toMatchObject({ start: 0, end: 1, padTop: 0 });
    expect(windowSlice(offs, 5000, 6000)).toMatchObject({ start: 9, end: 10, padBottom: 0 });
    expect(windowSlice([0], 0, 100)).toEqual({ start: 0, end: 0, padTop: 0, padBottom: 0 });
  });
});

describe('revealTop', () => {
  it('centres, starts, or moves only as far as needed', () => {
    // A 40px unit at 2000 in a 500px viewport scrolled to 0.
    expect(revealTop(2000, 40, 500, 0, 'center')).toBe(2000 - 230);
    expect(revealTop(2000, 40, 500, 0, 'start')).toBe(2000);
    expect(revealTop(2000, 40, 500, 0, 'nearest')).toBe(2040 - 500);
    expect(revealTop(2000, 40, 500, 3000, 'nearest')).toBe(2000);
    expect(revealTop(2000, 40, 500, 1800, 'nearest'), 'already in view').toBe(1800);
    expect(revealTop(10, 40, 500, 0, 'center'), 'never above the top').toBe(0);
  });
});

describe('cssPx', () => {
  it('reads a computed length and nothing else', () => {
    expect(cssPx('12px')).toBe(12);
    expect(cssPx('normal')).toBe(0);
    expect(cssPx('')).toBe(0);
    expect(cssPx(undefined)).toBe(0);
  });
});

/** A scroller with the geometry a test DOM does not have. */
function scroller(height: number) {
  const el = document.createElement('div');
  let top = 0;
  Object.defineProperty(el, 'clientHeight', { configurable: true, get: () => height });
  Object.defineProperty(el, 'scrollTop', {
    configurable: true,
    get: () => top,
    set: (v: number) => {
      top = Math.max(0, v);
    },
  });
  return el;
}

/** Mount a component that owns one window over the given options. */
function rig(opts: Partial<VirtualWindowOptions> & { scroll: VirtualWindowOptions['scroll'] }) {
  let vw!: VirtualWindow;
  const Host = defineComponent({
    setup() {
      vw = useVirtualWindow({
        count: 1000,
        keyOf: (i) => `k${i}`,
        estimate: () => 40,
        ...opts,
      });
      return () => h('div');
    },
  });
  const w = mount(Host);
  return { w, vw: () => vw };
}

describe('useVirtualWindow', () => {
  it('is a threshold of 300 units (below it the views draw their old DOM)', () => {
    expect(VIRTUAL_MIN_ITEMS).toBe(300);
  });

  it('reveals a unit far below the window: scrolls to its offset and draws its range', async () => {
    const el = scroller(500);
    const { vw } = rig({ scroll: ref(el) });
    await nextTick();
    expect(vw().range.value.start).toBe(0);
    expect(vw().range.value.end).toBeLessThan(500);

    expect(vw().scrollToIndex(700, 'center')).toBe(true);
    expect(el.scrollTop).toBe(700 * 40 - (500 - 40) / 2);
    const { start, end } = vw().range.value;
    expect(start).toBeLessThanOrEqual(700);
    expect(end).toBeGreaterThan(700);
  });

  it('counts the gap when it reveals', async () => {
    const el = scroller(500);
    const { vw } = rig({ scroll: ref(el), gap: 12 });
    await nextTick();
    vw().scrollToIndex(400, 'start');
    expect(el.scrollTop).toBe(400 * (40 + 12));
    expect(vw().range.value.start).toBeLessThanOrEqual(400);
    expect(vw().range.value.end).toBeGreaterThan(400);
  });

  it('below the threshold, binds nothing and reveals nothing', async () => {
    const el = scroller(500);
    const observe = vi.fn();
    const RO = globalThis.ResizeObserver;
    globalThis.ResizeObserver = class {
      observe = observe;
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
    try {
      const { vw } = rig({ scroll: ref(el), enabled: false });
      await nextTick();
      // ⚠ Not the scroller either: DataTable measures its own width on that
      // same element, and a small table must keep the observers it had.
      expect(observe, 'the scroller is observed below the threshold').not.toHaveBeenCalled();
      observe.mockClear();
      const unit = document.createElement('div');
      Object.defineProperty(unit, 'offsetHeight', { configurable: true, get: () => 55 });
      vw().bind(unit, 'k1');
      expect(observe, 'no unit is observed below the threshold').not.toHaveBeenCalled();
      expect(vw().heights.size).toBe(0);
      expect(vw().scrollToIndex(700)).toBe(false);
      expect(el.scrollTop).toBe(0);
    } finally {
      globalThis.ResizeObserver = RO;
    }
  });

  it('binds a unit once, however often a render hands the same element back', async () => {
    const el = scroller(500);
    const observe = vi.fn();
    const RO = globalThis.ResizeObserver;
    globalThis.ResizeObserver = class {
      observe = observe;
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
    try {
      const { vw } = rig({ scroll: ref(el) });
      await nextTick();
      observe.mockClear();
      const unit = document.createElement('div');
      vw().bind(unit, 'k1');
      vw().bind(unit, 'k1');
      vw().bind(unit, 'k1');
      expect(observe).toHaveBeenCalledTimes(1);
    } finally {
      globalThis.ResizeObserver = RO;
    }
  });

  it('lets go of the old scroller’s scroll listener when the scroller changes', async () => {
    const a = scroller(500);
    const b = scroller(500);
    const off = vi.spyOn(a, 'removeEventListener');
    const on = vi.spyOn(b, 'addEventListener');
    const sc = ref<HTMLElement | null>(a);
    rig({ scroll: sc });
    await nextTick();
    sc.value = b;
    await nextTick();
    expect(off).toHaveBeenCalledWith('scroll', expect.any(Function));
    expect(on).toHaveBeenCalledWith('scroll', expect.any(Function), expect.anything());
  });

  it('with no scroller, draws everything (a page that scrolls itself)', async () => {
    const { vw } = rig({ scroll: ref(null), count: 400 });
    await nextTick();
    vw().refresh();
    expect(vw().range.value).toEqual({ start: 0, end: 400 });
    expect(vw().padTop.value).toBe(0);
    expect(vw().padBottom.value).toBe(0);
  });

  // PR #186: "no scroller" also means "the caller has not mounted yet", and
  // drawing everything then mounted the whole folder at once. Those are told
  // apart by the content element: not there yet, nothing is known; there and
  // no scroller found, the page scrolls itself and everything is drawn (the
  // contributor's first cut windowed that case too: the grid and the gallery
  // drew their first rows and never any after them).
  it('before its caller mounts, draws a first window rather than the whole list', async () => {
    const scroll = ref<HTMLElement | null>(null);
    const content = ref<HTMLElement | null>(null);
    const n = 10_000;
    const { vw } = rig({ scroll, content, count: n });
    await nextTick();
    vw().refresh();
    const offs = unitOffsets(n, () => 40);
    const first = windowSlice(offs, 0, 800);
    expect(vw().range.value).toEqual({ start: 0, end: first.end });
    expect(first.end).toBeLessThan(100);
    expect(vw().padBottom.value).toBe(offs[n] - offs[first.end]);

    // It mounts, scroller and all: the window is the scroller's from then on.
    content.value = document.createElement('div');
    scroll.value = scroller(500);
    await nextTick();
    expect(vw().range.value).toEqual({ start: 0, end: windowSlice(offs, -800, 500 + 800).end });
  });

  it('once its caller has mounted and found no scroller, draws everything', async () => {
    const { vw } = rig({ scroll: ref(null), content: ref(document.createElement('div')), count: 400 });
    await nextTick();
    vw().refresh();
    expect(vw().range.value).toEqual({ start: 0, end: 400 });
    expect(vw().padBottom.value).toBe(0);
  });

  // PR #186: the browser's scroll anchoring re-anchored the scroller to the
  // pads and units that change under it on every slice, and a long scrollbar
  // drag ran on to the bottom of the folder.
  it('turns scroll anchoring off on the scroller it windows, and gives the old value back', async () => {
    const a = scroller(500);
    const b = scroller(500);
    a.style.overflowAnchor = 'auto';
    const sc = ref<HTMLElement | null>(a);
    const { w } = rig({ scroll: sc });
    await nextTick();
    expect(a.style.overflowAnchor).toBe('none');

    sc.value = b;
    await nextTick();
    expect(a.style.overflowAnchor, 'the scroller it let go of').toBe('auto');
    expect(b.style.overflowAnchor).toBe('none');

    w.unmount();
    expect(b.style.overflowAnchor, 'after the unmount').toBe('');
  });

  it('leaves anchoring alone below the threshold, and follows the threshold both ways', async () => {
    const el = scroller(500);
    const on = ref(false);
    const count = ref(100);
    rig({ scroll: ref(el), enabled: on, count });
    await nextTick();
    expect(el.style.overflowAnchor, 'below the threshold').toBe('');

    count.value = 1000;
    on.value = true;
    await nextTick();
    expect(el.style.overflowAnchor, 'past the threshold').toBe('none');

    count.value = 100;
    on.value = false;
    await nextTick();
    expect(el.style.overflowAnchor, 'back below it').toBe('');
  });
});
