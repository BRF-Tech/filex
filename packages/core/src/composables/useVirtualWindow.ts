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
 * ⚠ A GAP between units is part of the offsets. A CSS grid's `row-gap` is in
 * no unit's box, so a measured height does not carry it: offsets that summed
 * heights alone drifted one gap per row, and a few dozen rows down the window
 * was drawing rows above the viewport while the viewport itself stayed empty.
 * The caller hands the gap over (`gap`, read from the computed style), and
 * `windowSlice` / `unitOffsets` below are the arithmetic, kept pure so it is
 * tested without a layout engine.
 *
 * Keys, not indexes, carry heights: sorting a folder re-orders the units but
 * a row's height follows the row, so `keyOf` should return something stable
 * per unit (a path). Index-keyed callers (grid rows, whose membership changes
 * with the column count) still converge after one measure pass.
 *
 * The scroller is watched, not assumed: `scroll` may be null until the
 * element mounts (or a `v-if` opens it later), and a ResizeObserver on it
 * catches pane resizes that fire no scroll event.
 *
 * Below the threshold (`enabled` false) none of this runs: `bind` returns at
 * once, so a small table measures nothing and observes nothing on a render.
 */
import { onBeforeUnmount, onMounted, ref, shallowRef, toValue, watch } from 'vue';
import type { MaybeRefOrGetter, Ref } from 'vue';

/** Below this many units a listing renders whole — windowing is only worth
 *  its measurement pass past it, and small tables keep their exact old DOM. */
export const VIRTUAL_MIN_ITEMS = 300;

/** Extra px rendered past each edge of the viewport, by default. */
export const VIRTUAL_OVERSCAN_PX = 800;

/** A re-measure that moves a unit by less than this is sub-pixel rounding,
 *  not a change worth a new window. */
const HEIGHT_NOISE_PX = 0.5;

/** Where a revealed unit should land in the viewport (scrollIntoView's words). */
export type RevealBlock = 'start' | 'center' | 'nearest';

export interface VirtualWindowOptions {
  /** The element that scrolls (`overflow` auto/scroll). May be null at first. */
  scroll: Ref<HTMLElement | null>;
  /** The element whose content box starts with unit 0 (the grid, the table
   *  body). Whatever the scroller draws above it — a sticky header, the
   *  grid's padding — is measured off it. Absent: unit 0 is at the top. */
  content?: Ref<HTMLElement | null>;
  /** How many units the list has right now. */
  count: MaybeRefOrGetter<number>;
  /** A stable key per unit index — heights are remembered under it. */
  keyOf: (index: number) => string;
  /** Height px before the unit has been measured once. */
  estimate: (index: number) => number;
  /** Px between two neighbouring units that no unit's box carries (a grid's
   *  `row-gap`). Default 0. */
  gap?: MaybeRefOrGetter<number>;
  /** Window at all? False below the caller's threshold: nothing is measured,
   *  observed or recomputed. Default true. */
  enabled?: MaybeRefOrGetter<boolean>;
  /** Extra px rendered past each edge of the viewport. Default 800. */
  overscan?: number;
}

export interface VirtualWindow {
  /** Units to render: indices [start, end) of the full list. */
  range: Ref<{ start: number; end: number }>;
  /** Room the units before / after the range take, px — gaps included
   *  (`windowSlice`). A caller whose layout adds gaps of its own between
   *  its spacers and its units subtracts them. */
  padTop: Ref<number>;
  padBottom: Ref<number>;
  /** Height of all units and the gaps between them (measured where known,
   *  estimated elsewhere). */
  totalHeight: Ref<number>;
  /** Measured heights by unit key — a caller whose units are CONTAINERS of
   *  other measured things (a grid row is as tall as its tallest card) reads
   *  it inside its own `estimate`. */
  heights: Map<string, number>;
  /** The scroller was found and is being watched. */
  ready: Ref<boolean>;
  /** Template-ref sink: `:ref="(el) => vw.bind(el, key)"` on each unit root. */
  bind: (el: unknown, key: string) => void;
  /** Recompute now (the caller changed the list without changing its size,
   *  or its scroller, or its column count). */
  refresh: () => void;
  /**
   * Scroll so unit `index` is in the viewport and its range is drawn: the
   * offset is computed (the unit may not be in the DOM at all), the window is
   * recomputed at once, and after the caller's `nextTick` the unit's element
   * exists. Returns false when there is nothing to scroll (no scroller,
   * windowing off, index out of range) — the caller's element, if any, is
   * then already in the DOM.
   */
  scrollToIndex: (index: number, block?: RevealBlock) => boolean;
}

/**
 * Where each unit starts, for `n` units laid out one after another with
 * `gap` px between neighbours: `offs[i]` is unit i's top, and
 * `offs[i + 1] - gap` its bottom. `offs[n]` is the whole run plus one
 * trailing gap (the room the list takes is `offs[n] - gap`).
 */
export function unitOffsets(n: number, heightOf: (index: number) => number, gap = 0): number[] {
  const g = Math.max(0, gap || 0);
  const offs = new Array<number>(n + 1);
  offs[0] = 0;
  for (let i = 0; i < n; i++) offs[i + 1] = offs[i] + Math.max(0, heightOf(i)) + g;
  return offs;
}

/** What a window draws: indices [start, end), and the room left above and below. */
export interface WindowSlice {
  start: number;
  end: number;
  padTop: number;
  padBottom: number;
}

/** First index whose offset is >= y (`strict`: > y). */
function bound(offs: number[], y: number, strict: boolean): number {
  let lo = 0;
  let hi = offs.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (strict ? offs[mid] <= y : offs[mid] < y) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

/**
 * The units of `offs` (from `unitOffsets`, same `gap`) that touch the band
 * [top, bottom), in content px: the first is the one whose BOTTOM passes
 * `top`, the last the one whose TOP precedes `bottom`. At least one unit is
 * drawn when there is any. `padTop` is the room above the first (its gap
 * included), `padBottom` the room below the last.
 */
export function windowSlice(offs: number[], top: number, bottom: number, gap = 0): WindowSlice {
  const n = Math.max(0, offs.length - 1);
  if (n === 0) return { start: 0, end: 0, padTop: 0, padBottom: 0 };
  const g = Math.max(0, gap || 0);
  // Unit i's bottom is offs[i + 1] - g: it is past `top` when offs[i + 1] > top + g.
  let start = bound(offs, top + g, true) - 1;
  if (start < 0) start = 0;
  if (start > n - 1) start = n - 1;
  let end = bound(offs, bottom, false);
  if (end > n) end = n;
  if (end <= start) end = start + 1;
  return { start, end, padTop: offs[start], padBottom: Math.max(0, offs[n] - offs[end]) };
}

/**
 * The scroll position that puts the unit spanning [y, y + h) where `block`
 * says, in a viewport `view` px tall currently at `scrollTop`.
 */
export function revealTop(y: number, h: number, view: number, scrollTop: number, block: RevealBlock): number {
  let to = scrollTop;
  if (block === 'start') to = y;
  else if (block === 'center') to = y - (view - h) / 2;
  else if (y < scrollTop) to = y;
  else if (y + h > scrollTop + view) to = y + h - view;
  return Math.max(0, to);
}

/** A computed-style length in px (`"12px"` → 12); `normal`, empty or
 *  anything unparsable → 0. */
export function cssPx(v: string | null | undefined): number {
  const n = parseFloat(v ?? '');
  return Number.isFinite(n) ? n : 0;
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
  const overscan = o.overscan ?? VIRTUAL_OVERSCAN_PX;

  const heights = new Map<string, number>();
  const els = new Map<string, HTMLElement>();
  const elKey = new WeakMap<Element, string>();
  const offsets = shallowRef<number[]>([0]);
  const totalHeight = ref(0);
  const range = shallowRef({ start: 0, end: 0 });
  const padTop = ref(0);
  const padBottom = ref(0);
  const ready = ref(false);

  /** The scroller the scroll listener is on (`attach`). The arithmetic reads
   *  `o.scroll` itself: a caller that has just found its scroller (and not
   *  yet seen the watcher attach to it) must not be windowed as if it had
   *  none — with none, everything is drawn. */
  let scrollEl: HTMLElement | null = null;
  /** The scroller's own `overflow-anchor`, given back when it is let go.
   *  While it windows, the browser's scroll anchoring is off on it: the pads
   *  and the drawn units change under the viewport on every slice, and an
   *  anchored scroller re-anchored to them and pushed a long scrollbar drag
   *  to the bottom of the folder (PR #186). */
  let prevOverflowAnchor = '';
  let ro: ResizeObserver | null = null;
  let raf = 0;

  function isOn(): boolean {
    return o.enabled === undefined ? true : !!toValue(o.enabled);
  }

  function count(): number {
    return Math.max(0, Math.floor(toValue(o.count)));
  }

  function gapPx(): number {
    const g = o.gap === undefined ? 0 : Number(toValue(o.gap));
    return Number.isFinite(g) && g > 0 ? g : 0;
  }

  function heightOf(i: number): number {
    return heights.get(o.keyOf(i)) ?? o.estimate(i);
  }

  function measureH(el: HTMLElement): number {
    const cs = getComputedStyle(el);
    return (
      el.offsetHeight +
      (parseFloat(cs.marginTop) || 0) +
      (parseFloat(cs.marginBottom) || 0)
    );
  }

  /** The caller names a content element and it is not there yet: whether
   *  there will be a scroller is not known (see `recompute`). A caller with
   *  no content element is taken at its word: no scroller is none. */
  function notMountedYet(): boolean {
    return o.content !== undefined && !o.content.value;
  }

  /** Px from the top of the scroller's content to unit 0's top. */
  function originPx(): number {
    const sc = o.scroll.value;
    const c = o.content?.value;
    if (!sc || !c || typeof c.getBoundingClientRect !== 'function') return 0;
    const cs = getComputedStyle(c);
    const y =
      c.getBoundingClientRect().top -
      sc.getBoundingClientRect().top -
      sc.clientTop +
      sc.scrollTop +
      (parseFloat(cs.paddingTop) || 0) +
      (parseFloat(cs.borderTopWidth) || 0);
    return Number.isFinite(y) ? Math.max(0, y) : 0;
  }

  function recompute() {
    const n = count();
    const gap = gapPx();
    const offs = unitOffsets(n, heightOf, gap);
    offsets.value = offs;
    totalHeight.value = n > 0 ? offs[n] - gap : 0;

    const el = o.scroll.value;
    // No scroller has two meanings. Before the caller has mounted (its
    // content element is not there yet), it is not known: a first window from
    // the top is drawn instead of all `n` units at once, until the scroller
    // comes (PR #186). Once the caller has mounted, none was found and the
    // page itself scrolls: everything is drawn, as before windowing — a
    // window there would draw the first rows and never any after them.
    const s =
      n === 0
        ? { start: 0, end: 0, padTop: 0, padBottom: 0 }
        : el
          ? (() => {
              const at = el.scrollTop - originPx();
              return windowSlice(offs, at - overscan, at + el.clientHeight + overscan, gap);
            })()
          : notMountedYet()
            ? windowSlice(offs, 0, overscan, gap)
            : { start: 0, end: n, padTop: 0, padBottom: 0 };
    const cur = range.value;
    // A new range object re-renders the slice: only when the slice moved.
    if (cur.start !== s.start || cur.end !== s.end) range.value = { start: s.start, end: s.end };
    padTop.value = s.padTop;
    padBottom.value = s.padBottom;
  }

  function schedule() {
    if (!isOn() || raf) return;
    if (typeof requestAnimationFrame !== 'function') {
      recompute();
      return;
    }
    raf = requestAnimationFrame(() => {
      raf = 0;
      recompute();
    });
  }

  /** Recompute now, dropping a pending frame: the caller changed something
   *  (its scroller, its columns) and is about to render. */
  function now() {
    if (!isOn()) return;
    if (raf) {
      cancelAnimationFrame(raf);
      raf = 0;
    }
    recompute();
  }

  function onScroll() {
    schedule();
  }

  /** A measured height, kept when it moved. A unit that was measured before
   *  and now measures differently is a style change (density, font, a wrap
   *  after a resize): the heights of units NOT in the DOM were measured
   *  under the old style, so they go back to estimates. */
  function noteHeight(key: string, h: number): boolean {
    if (!(h > 0)) return false;
    const was = heights.get(key);
    if (was !== undefined && Math.abs(was - h) <= HEIGHT_NOISE_PX) return false;
    if (was !== undefined) {
      for (const k of [...heights.keys()]) if (!els.has(k)) heights.delete(k);
    }
    heights.set(key, h);
    return true;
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
      if (noteHeight(key, measureH(e.target as HTMLElement))) changed = true;
    }
    if (changed) schedule();
  }

  /**
   * Watch `el` — only while windowing is on.
   *
   * ⚠ Below the threshold the scroller is NOT observed and gets no scroll
   * listener: a small table must behave exactly as it did before windowing.
   * An observer created here regardless sat on the very element DataTable
   * measures its own width on (`listEl`), one more ResizeObserver per table
   * that every pane resize woke for nothing — and the table's stacked-row and
   * width tests, which hand the width to the observer the table made, handed
   * it to this one instead (0.69 integration run: 12 DataTable tests red).
   * The enabled watcher below attaches when the threshold is crossed.
   */
  function attach(el: HTMLElement | null) {
    if (scrollEl) {
      scrollEl.removeEventListener('scroll', onScroll);
      scrollEl.style.overflowAnchor = prevOverflowAnchor;
    }
    scrollEl = null;
    ready.value = !!el;
    if (ro) {
      ro.disconnect();
      ro = null;
    }
    if (el && isOn()) {
      prevOverflowAnchor = el.style.overflowAnchor;
      el.style.overflowAnchor = 'none';
      scrollEl = el;
      el.addEventListener('scroll', onScroll, { passive: true });
      if (typeof ResizeObserver !== 'undefined') {
        ro = new ResizeObserver(onMeasure);
        ro.observe(el);
        for (const unit of els.values()) ro.observe(unit);
      }
      now();
      return;
    }
    schedule();
  }

  /** Windowing switched off: let go of every unit. */
  function release() {
    for (const unit of els.values()) {
      ro?.unobserve(unit);
      elKey.delete(unit);
    }
    els.clear();
  }

  watch(
    () => o.scroll.value,
    (el) => attach(el),
    { immediate: true, flush: 'post' },
  );

  // A new list (another folder, a filter, the threshold crossed) is windowed
  // BEFORE it renders: a frame later would draw the old range of the new list.
  watch(
    () => [toValue(o.count), gapPx(), isOn()] as const,
    ([, , on], [, , was]) => {
      // The threshold crossed: the scroller is observed from now on, or no
      // longer (`attach` watches it only while windowing is on).
      if (on !== was) attach(o.scroll.value);
      if (!on) {
        release();
        return;
      }
      now();
    },
  );

  onMounted(schedule);

  onBeforeUnmount(() => {
    if (raf) cancelAnimationFrame(raf);
    raf = 0;
    if (scrollEl) {
      scrollEl.removeEventListener('scroll', onScroll);
      scrollEl.style.overflowAnchor = prevOverflowAnchor;
    }
    scrollEl = null;
    ro?.disconnect();
    ro = null;
  });

  function bind(el: unknown, key: string) {
    // Below the threshold a render costs nothing here (no measure, no observe).
    if (!isOn()) return;
    const prev = els.get(key);
    // A re-render calls every function ref again with the same element: it is
    // already observed, and the observer reports its size changes.
    if (prev === el) return;
    if (prev) {
      elKey.delete(prev);
      ro?.unobserve(prev);
      els.delete(key);
    }
    if (!(el instanceof HTMLElement)) return;
    els.set(key, el);
    elKey.set(el, key);
    // The observer reports a newly observed element's size on its own; with
    // no observer (a test DOM) the height is read here.
    if (ro) ro.observe(el);
    else if (noteHeight(key, measureH(el))) schedule();
  }

  function scrollToIndex(index: number, block: RevealBlock = 'center'): boolean {
    const el = o.scroll.value;
    const n = count();
    if (!isOn() || !el || index < 0 || index >= n) return false;
    now();
    const offs = offsets.value;
    const y = originPx() + offs[index];
    el.scrollTop = revealTop(y, heightOf(index), el.clientHeight, el.scrollTop, block);
    // Draw the unit's range now — the scroll event arrives a frame later.
    recompute();
    return true;
  }

  return {
    range,
    padTop,
    padBottom,
    totalHeight,
    heights,
    ready,
    bind,
    refresh: now,
    scrollToIndex,
  };
}
