/**
 * useCardWindow — the windowed card grid GridView and GalleryView share.
 *
 * Past VIRTUAL_MIN_ITEMS a card view draws only the visual rows near the
 * viewport (useVirtualWindow); a folder of ten thousand files used to mount
 * ten thousand cards and freeze the tab (GitHub #180, PR #184). A "visual row"
 * is what the CSS grid makes of the items on its own: up to `cols` cards, or a
 * section heading alone. Each drawn unit keeps its place with an explicit
 * grid-row/grid-column, and two spacers hold the scroll height — the classes
 * and the markup are the ones the small grid always drew, and below the
 * threshold `pos` stays empty, so the DOM is what it was.
 *
 * ONE home for both views: the chunking into rows, the column count and the
 * row gap read off the resolved grid, the spacer arithmetic and the reveal
 * were written twice at first, and two copies of a layout rule drift.
 *
 * The column count is READ off the resolved grid, not recomputed: the
 * stylesheet's `repeat(auto-fill, …)` — and its `.fe--narrow` /
 * `.fe--density-compact` variants — answers in `grid-template-columns` already
 * resolved to pixels, so counting its tracks is the answer the browser's own
 * auto-placement gives. The track arithmetic (`fallbackTrack`) is only the
 * pre-layout fallback.
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import { cssPx, findScrollParent, useVirtualWindow, VIRTUAL_MIN_ITEMS } from './useVirtualWindow';
import { distinctKeys, rowKeyOf } from '../lib/rowKey';

/** A card view's renderable unit: a section heading, or a card. */
export type CardUnit<N> =
  | { kind: 'heading'; key: string; label: string }
  | { kind: 'card'; key: string; n: N };

/** A unit plus where the grid puts it (only while windowing). */
export type PlacedCardUnit<N> = CardUnit<N> & { pos?: { gridRow: number; gridColumn: number | string } };

/** A visual row: its units, and whether it is a lone heading. */
interface CardRow<N> {
  key: string;
  heading: boolean;
  units: PlacedCardUnit<N>[];
}

/** A track is never narrower than this, whatever the arithmetic says. */
const MIN_TRACK_PX = 84;

export interface CardWindowOptions<N extends { path: string; row_key?: string }> {
  /** The view's cards, in the order it draws them. */
  nodes: () => readonly N[];
  /** The section heading drawn before a card, if any. */
  headingBefore: (n: N) => string | null | undefined;
  /** Height px of a unit before it has been measured; `track` is the
   *  resolved column width. */
  unitEstimate: (u: CardUnit<N>, track: number) => number;
  /** The stylesheet's track width, for the column count before layout. */
  fallbackTrack: number;
}

export function useCardWindow<N extends { path: string; row_key?: string }>(o: CardWindowOptions<N>) {
  /* ⚠ One key per card, whatever the paths (GitHub #198): a card is known by
   * its row key (lib/rowKey), and `distinctKeys` keeps two cards apart even
   * where that repeats - one key on two cards leaves a stale card behind
   * after a re-sort, as it left stale rows in the list. */
  const units = computed<CardUnit<N>[]>(() => {
    const nodes = o.nodes();
    const keys = distinctKeys(nodes, (n) => rowKeyOf(n));
    const out: CardUnit<N>[] = [];
    nodes.forEach((n, i) => {
      const h = o.headingBefore(n);
      if (h) out.push({ kind: 'heading', key: `h:${keys[i]}`, label: h });
      out.push({ kind: 'card', key: `c:${keys[i]}`, n });
    });
    return out;
  });

  /** The grid element — the view binds it with `ref`. */
  const gridEl = ref<HTMLElement | null>(null);
  const scrollEl = ref<HTMLElement | null>(null);
  const colCount = ref(1);
  /** The resolved ROW gap, px off the computed style (a theme's `--fe-gap`):
   *  the window's offsets count it, because no card's box carries it. */
  const rowGapPx = ref(0);
  const trackPx = ref(o.fallbackTrack);
  const measured = ref(false);
  let gridRO: ResizeObserver | null = null;

  function measureGrid() {
    const el = gridEl.value;
    if (!el) return;
    const cs = getComputedStyle(el);
    const tracks = (cs.gridTemplateColumns || '').trim().split(/\s+/).filter(Boolean);
    const gap = cssPx(cs.columnGap);
    rowGapPx.value = cssPx(cs.rowGap);
    if (tracks.length > 0 && tracks[0] !== 'none') {
      colCount.value = tracks.length;
      const padX = cssPx(cs.paddingLeft) + cssPx(cs.paddingRight);
      trackPx.value = Math.max(MIN_TRACK_PX, (el.clientWidth - padX - gap * (tracks.length - 1)) / tracks.length);
    } else {
      // Padding is var(--fe-gap), the same as the gap.
      const w = el.clientWidth - gap * 2;
      colCount.value = Math.max(1, Math.floor((w + gap) / (o.fallbackTrack + gap)));
      trackPx.value = o.fallbackTrack;
    }
    measured.value = true;
  }

  const virtual = computed(() => units.value.length >= VIRTUAL_MIN_ITEMS);

  /** The units chunked into visual rows. `pos` is filled only while windowing
   *  AND the grid has been measured — an unmeasured column count would place
   *  cards in columns that do not exist. */
  const rows = computed<CardRow<N>[]>(() => {
    const usePos = virtual.value && measured.value;
    const cols = Math.max(1, colCount.value);
    const out: CardRow<N>[] = [];
    let cards: PlacedCardUnit<N>[] = [];
    const flush = () => {
      if (!cards.length) return;
      const r = out.length + 1;
      if (usePos) cards.forEach((u, i) => { u.pos = { gridRow: r, gridColumn: i + 1 }; });
      out.push({ key: `r${out.length}`, heading: false, units: cards });
      cards = [];
    };
    for (const it of units.value) {
      if (it.kind === 'heading') {
        flush();
        const r = out.length + 1;
        const u: PlacedCardUnit<N> = { ...it };
        if (usePos) u.pos = { gridRow: r, gridColumn: '1 / -1' };
        out.push({ key: `h${out.length}`, heading: true, units: [u] });
      } else {
        cards.push({ ...it });
        if (cards.length >= cols) flush();
      }
    }
    flush();
    return out;
  });

  /** The window's measured heights by unit key; set once the window exists
   *  (its estimate may be asked before `vw` is assigned). */
  let measuredHeights: Map<string, number> | null = null;

  const vw = useVirtualWindow({
    scroll: scrollEl,
    content: gridEl,
    gap: rowGapPx,
    enabled: virtual,
    count: () => rows.value.length,
    keyOf: (i) => rows.value[i]?.key ?? String(i),
    /* A visual row is as tall as its tallest unit — which is why the units,
     * not the rows, are what `bind` measures. */
    estimate: (i) => {
      let h = 0;
      for (const u of rows.value[i]?.units ?? []) {
        const uh = measuredHeights?.get(u.key) ?? o.unitEstimate(u, trackPx.value);
        if (uh > h) h = uh;
      }
      return h;
    },
  });
  measuredHeights = vw.heights;

  watch(
    gridEl,
    (el) => {
      gridRO?.disconnect();
      gridRO = null;
      scrollEl.value = findScrollParent(el);
      if (el && typeof ResizeObserver !== 'undefined') {
        gridRO = new ResizeObserver(() => {
          measureGrid();
          vw.refresh();
        });
        gridRO.observe(el);
      }
      measureGrid();
      // The scroller and the columns are known now: window before the render.
      vw.refresh();
    },
    { flush: 'post' },
  );

  onBeforeUnmount(() => {
    gridRO?.disconnect();
    gridRO = null;
  });

  const shownUnits = computed<PlacedCardUnit<N>[]>(() => {
    /* Below the threshold: the whole list, unplaced — what the grid always
     * drew. Neither `measured` nor the rows are read: with no `pos` the
     * browser's own auto-placement does the laying out, and a resize (a new
     * column count) re-renders nothing. */
    if (!virtual.value) return units.value;
    if (!measured.value) return [];
    const { start, end } = vw.range.value;
    return rows.value.slice(start, end).flatMap((r) => r.units);
  });

  /* The spacers sit in grid rows of their own, and every row between a
   * spacer and the drawn rows is an empty implicit track: the grid lays a
   * row-gap between each pair of those tracks itself. The window's pads
   * count the gaps of the rows they stand for, so the gaps the grid adds are
   * taken back out — above, `start` of them (track 1 to the first drawn
   * row's track, start + 1); below, `n + 1 - end` (the last drawn row's
   * track, end, to the spacer's, one past the last row). */
  const padTopPx = computed(() =>
    virtual.value ? Math.max(0, vw.padTop.value - vw.range.value.start * rowGapPx.value) : 0,
  );
  const padBottomPx = computed(() =>
    virtual.value
      ? Math.max(0, vw.padBottom.value - (rows.value.length + 1 - vw.range.value.end) * rowGapPx.value)
      : 0,
  );
  /** The bottom spacer's grid row: one past the last row. */
  const lastRowIndex = computed(() => rows.value.length + 1);

  /**
   * Bring a card into view and into the DOM. Past the threshold a card far
   * from the viewport is not drawn, so a caller that looks it up
   * (`[data-fe-path]`) to scroll to it would find nothing: this scrolls to
   * its row's computed offset and waits for the render. Below the threshold
   * every card is drawn already and this only waits a tick.
   */
  async function revealPath(path: string): Promise<void> {
    if (virtual.value && measured.value) {
      const i = rows.value.findIndex((r) => r.units.some((u) => u.kind === 'card' && u.n.path === path));
      if (i >= 0) vw.scrollToIndex(i, 'center');
    }
    await nextTick();
  }

  return {
    gridEl,
    virtual,
    shownUnits,
    padTopPx,
    padBottomPx,
    lastRowIndex,
    bindUnit: vw.bind,
    revealPath,
  };
}
