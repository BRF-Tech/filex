/**
 * useVirtualWindow — render only the units near the viewport of a scroller.
 *
 * WHY. A folder of ten thousand files used to mount ten thousand rows (or
 * cards) the moment it opened: the listing API answers whole folders, and the
 * three views drew every row. The DOM, not the network, was the freeze.
 *
 * HOW. The caller keeps its full ordered list; this composable answers WHICH
 * slice of it is on screen. Two spacer heights (`padTop` / `padBottom`) stand
 * in for the units that are not drawn, so the scrollbar still tells the truth.
 *
 * ⚠ Heights are MEASURED, not assumed. List rows grow a second line for a
 * search snippet, grid rows are as tall as their tallest card, and compact
 * density changes both — so every rendered unit reports its real height
 * through `bind` (a template ref), a shared ResizeObserver keeps them, and
 * the offsets are prefix sums over measured-or-estimated heights. An
 * estimate only has to be close: the first measurement corrects it.
 *
 * Keys, not indexes, carry heights: sorting a folder re-orders the units but
 * a row's height follows the row, so `keyOf` should return something stable
 * per unit (a path). Index-keyed callers (grid rows, whose membership changes
 * with the column count) still converge after one measure pass.
 *
 * The scroller is watched, not assumed: `scroll` may be null until the
 * element mounts (or a `v-if` opens it later), and a ResizeObserver on it
 * catches pane resizes that fire no scroll event.
 */
import { onBeforeUnmount, onMounted, ref, shallowRef, toValue, watch } from 'vue';
import type { MaybeRefOrGetter, Ref } from 'vue';

/** Below this many units a listing renders whole — windowing is only worth
 *  its measurement pass past it, and small tables keep their exact old DOM. */
export const VIRTUAL_MIN_ITEMS = 300;

export interface VirtualWindowOptions {
  /** The element that scrolls (`overflow` auto/scroll). May be null at first. */
  scroll: Ref<HTMLElement | null>;
  /** How many units the list has right now. */
  count: MaybeRefOrGetter<number>;
  /** A stable key per unit index — heights are remembered under it. */
  keyOf: (index: number) => string;
  /** Height px before the unit has been measured once. */
  estimate: (index: number) => number;
  /** Extra px rendered past each edge of the viewport. Default 800. */
  overscan?: number;
}

export interface VirtualWindow {
  /** Units to render: indices [start, end) of the full list. */
  range: Ref<{ start: number; end: number }>;
  /** Spacer heights standing in for the units outside the range, px. */
  padTop: Ref<number>;
  padBottom: Ref<number>;
  /** Sum of all unit heights (measured where known, estimated elsewhere). */
  totalHeight: Ref<number>;
  /** Measured heights by unit key — a caller whose units are CONTAINERS of
   *  other measured things (a grid row is as tall as its tallest card) reads
   *  it inside its own `estimate`. */
  heights: Map<string, number>;
  /** The scroller was found and is being watched. */
  ready: Ref<boolean>;
  /** Template-ref sink: `:ref="(el) => vw.bind(el, key)"` on each unit root. */
  bind: (el: unknown, key: string) => void;
  /** Recompute now (the caller changed the list without changing its size). */
  refresh: () => void;
}

/** The first ancestor that actually scrolls vertically, or null. */
export function findScrollParent(el: HTMLElement | null): HTMLElement | null {
  let p = el?.parentElement ?? null;
  while (p) {
    const oy = getComputedStyle(p).overflowY;
    if (oy === 'auto' || oy === 'scroll' || oy === 'overlay') return p;
    p = p.parentElement;
  }
  return null;
}

export function useVirtualWindow(o: VirtualWindowOptions): VirtualWindow {
  const overscan = o.overscan ?? 800;

  const heights = new Map<string, number>();
  const els = new Map<string, HTMLElement>();
  const elKey = new WeakMap<Element, string>();
  const offsets = shallowRef<number[]>([]);
  const totalHeight = ref(0);
  const range = shallowRef({ start: 0, end: 0 });
  const padTop = ref(0);
  const padBottom = ref(0);
  const ready = ref(false);

  let scrollEl: HTMLElement | null = null;
  let ro: ResizeObserver | null = null;
  let raf = 0;
  let dirty = true;

  function count(): number {
    return Math.max(0, Math.floor(toValue(o.count)));
  }

  function measureH(el: HTMLElement): number {
    const cs = getComputedStyle(el);
    return (
      el.offsetHeight +
      (parseFloat(cs.marginTop) || 0) +
      (parseFloat(cs.marginBottom) || 0)
    );
  }

  /** First index whose unit starts at or after `y` (lower bound over offsets). */
  function lowerBound(offs: number[], y: number): number {
    let lo = 0;
    let hi = offs.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (offs[mid] < y) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }

  function recompute() {
    const n = count();
    const offs = new Array<number>(n + 1);
    offs[0] = 0;
    for (let i = 0; i < n; i++) {
      offs[i + 1] = offs[i] + (heights.get(o.keyOf(i)) ?? o.estimate(i));
    }
    offsets.value = offs;
    totalHeight.value = offs[n];

    const el = scrollEl;
    if (!el || n === 0) {
      range.value = { start: 0, end: n };
      padTop.value = 0;
      padBottom.value = 0;
      return;
    }

    const viewTop = el.scrollTop - overscan;
    const viewBot = el.scrollTop + el.clientHeight + overscan;
    // Unit i occupies [offs[i], offs[i+1]). The first visible unit is the one
    // whose END passes viewTop; the last is the one whose START precedes viewBot.
    let start = lowerBound(offs, viewTop + 1) - 1;
    if (start < 0) start = 0;
    let end = lowerBound(offs, viewBot);
    if (end <= start) end = Math.min(n, start + 1);
    if (end > n) end = n;

    range.value = { start, end };
    padTop.value = offs[start] ?? 0;
    padBottom.value = Math.max(0, offs[n] - offs[end]);
  }

  function schedule() {
    dirty = true;
    if (raf) return;
    raf = requestAnimationFrame(() => {
      raf = 0;
      if (dirty) {
        dirty = false;
        recompute();
      }
    });
  }

  function onScroll() {
    schedule();
  }

  function onMeasure(entries: ResizeObserverEntry[]) {
    let changed = false;
    for (const e of entries) {
      const key = elKey.get(e.target);
      if (key === undefined) {
        // The scroller itself changed size — no scroll event fires for that.
        schedule();
        continue;
      }
      const el = e.target as HTMLElement;
      const h = measureH(el);
      if (h > 0 && Math.abs((heights.get(key) ?? -1) - h) > 0.5) {
        heights.set(key, h);
        changed = true;
      }
    }
    if (changed) schedule();
  }

  function attach(el: HTMLElement | null) {
    scrollEl = el;
    ready.value = !!el;
    if (ro) {
      ro.disconnect();
      ro = null;
    }
    if (el) {
      el.addEventListener('scroll', onScroll, { passive: true });
      if (typeof ResizeObserver !== 'undefined') {
        ro = new ResizeObserver(onMeasure);
        ro.observe(el);
        for (const unit of els.values()) ro.observe(unit);
      }
    }
    schedule();
  }

  watch(
    () => o.scroll.value,
    (el) => attach(el),
    { immediate: true, flush: 'post' },
  );

  watch(
    () => toValue(o.count),
    () => schedule(),
  );

  onMounted(schedule);

  onBeforeUnmount(() => {
    if (raf) cancelAnimationFrame(raf);
    raf = 0;
    scrollEl?.removeEventListener('scroll', onScroll);
    ro?.disconnect();
    ro = null;
  });

  function bind(el: unknown, key: string) {
    const prev = els.get(key);
    if (prev && prev !== el) {
      elKey.delete(prev);
      ro?.unobserve(prev);
    }
    if (el instanceof HTMLElement) {
      els.set(key, el);
      elKey.set(el, key);
      ro?.observe(el);
      const h = measureH(el);
      if (h > 0 && Math.abs((heights.get(key) ?? -1) - h) > 0.5) {
        heights.set(key, h);
        schedule();
      }
    } else {
      if (prev) elKey.delete(prev);
      els.delete(key);
    }
  }

  return {
    range,
    padTop,
    padBottom,
    totalHeight,
    heights,
    ready,
    bind,
    refresh: schedule,
  };
}
