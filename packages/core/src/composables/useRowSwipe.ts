/**
 * useRowSwipe — a finger drawn sideways across a row uncovers the row's
 * actions beside it (Share, Move, Delete on a phone's list).
 *
 * ⚠⚠ A swipe only UNCOVERS. No distance and no speed runs an action: the
 * strip stops at its own width, and an action runs when its button is tapped.
 *
 * ⚠ The strip is a shortcut, never the only way: its buttons are the same
 * entries the row's ⋮ menu holds, hidden from screen readers and out of the
 * tab order, because the menu is where a keyboard and a reader find them.
 *
 * How a gesture is told from the others that begin with the same touch:
 *   - scrolling: the row says `touch-action: pan-y`, so the browser scrolls a
 *     vertical drag itself and hands us the sideways ones; a drag that is not
 *     clearly sideways is given up at once and never taken back;
 *   - the system's back gesture: a touch that begins at the screen's edge
 *     (`EDGE_PX`) is the system's, on either side;
 *   - a tap and a long press: useRowTouch gives both up at the distance this
 *     one begins at (`MOVE_TOLERANCE_PX`), so one touch is never two things.
 *
 * ⚠ The row follows the finger by its element's style, not through the
 * template: a listing is hundreds of rows, and a render per touch move is
 * what makes a swipe stutter.
 */
import { onBeforeUnmount, shallowRef } from 'vue';
import { inlineSign, type TextDirection } from '../lib/direction';
import { MOVE_TOLERANCE_PX } from './useRowTouch';

/** A touch that begins this near the screen's side is the system's (back). */
export const EDGE_PX = 24;
/** One action's width in the strip; base.css draws it (`.fe-list__swipe-btn`). */
export const SWIPE_ACTION_PX = 72;
/** Sideways has to outweigh up-and-down by this much. */
const SIDEWAYS = 1.5;
/** px/ms at which letting go decides by the direction, not by the distance. */
const FLICK = 0.4;
/** The row's way back (base.css has the same time), then the strip goes. */
const SETTLE_MS = 180;

export interface SwipeRow<T, A> {
  item: T;
  actions: A[];
}

export interface RowSwipeOptions<T, A> {
  /** What the row uncovers; none = the row does not move. */
  actionsOf: (item: T) => A[];
  dir: () => TextDirection;
  /**
   * A button of the strip (`data-swipe`, its key) was tapped. Run on the lift,
   * as a tap on the row is, and not on the click the browser makes of it.
   */
  onAction: (item: T, key: string) => void;
  /** A strip was opened. */
  onOpen?: () => void;
}

export function useRowSwipe<T, A>(options: RowSwipeOptions<T, A>) {
  /** The row whose strip is drawn: being drawn out, open, or closing. */
  const row = shallowRef<SwipeRow<T, A> | null>(null);

  let el: HTMLElement | null = null;
  let isOpen = false;
  let settle: ReturnType<typeof setTimeout> | undefined;

  // The gesture under way.
  let phase: 'none' | 'undecided' | 'swiping' | 'tap-closes' = 'none';
  let start = { x: 0, y: 0, base: 0 };
  let shown = 0;
  let last = { x: 0, at: 0, speed: 0 };
  let pressed: { item: T; el: HTMLElement } | null = null;
  /** The strip's button under the touch. */
  let button: string | null = null;
  /** The touch that closed another row's strip: that is all it does. */
  let spent: Event | null = null;

  const width = () => (row.value?.actions.length ?? 0) * SWIPE_ACTION_PX;

  function place(px: number, moving: boolean) {
    shown = px;
    if (!el) return;
    el.style.transition = moving ? 'none' : '';
    el.style.transform = px ? `translateX(${-inlineSign(options.dir()) * px}px)` : '';
  }

  function forget() {
    clearTimeout(settle);
    settle = undefined;
    if (el) {
      el.style.transition = '';
      el.style.transform = '';
    }
    el = null;
    shown = 0;
    isOpen = false;
    row.value = null;
    // ⚠ A finger may still be on it (the listing was read again and the row is
    // gone): what is left of its gesture is nobody's. Taken for a swipe, its
    // lift opened a strip of no row, and every touch after it was spent on
    // closing that.
    phase = 'none';
    listen(false);
  }

  /**
   * The rows were drawn again: a listing is read again behind the person's
   * back (a file arrived, a folder's size), and the open row stays open while
   * it is still there (`there`) and its element is the one that was moved.
   */
  function redrawn(there: (item: T) => boolean) {
    if (row.value && (!there(row.value.item) || !el?.isConnected)) forget();
  }

  function close() {
    if (!row.value) return;
    isOpen = false;
    listen(false);
    place(0, false);
    clearTimeout(settle);
    settle = setTimeout(forget, SETTLE_MS);
  }

  function open() {
    if (!row.value) return;
    isOpen = true;
    place(width(), false);
    listen(true);
    options.onOpen?.();
  }

  // Anything else on the page puts the row back: a touch beside it, a scroll.
  function onElsewhere(ev: Event) {
    if (!isOpen || (el && ev.target instanceof Node && el.contains(ev.target))) return;
    if (ev.type === 'touchstart') spent = ev;
    close();
  }
  function listen(on: boolean) {
    const turn = on ? 'addEventListener' : 'removeEventListener';
    document[turn]('touchstart', onElsewhere, { capture: true, passive: true } as AddEventListenerOptions);
    document[turn]('scroll', onElsewhere, { capture: true, passive: true } as AddEventListenerOptions);
  }

  /** True: this touch is the swipe's, and no tap or long press may start. */
  function onTouchStart(item: T, ev: TouchEvent): boolean {
    phase = 'none';
    button = null;
    const t0 = ev.touches[0];
    const target = ev.currentTarget as HTMLElement | null;
    if (!t0 || !target) return false;
    if (spent === ev) {
      spent = null;
      phase = 'tap-closes';
      return true;
    }
    if (isOpen && target === el) {
      button = (ev.target as Element | null)?.closest?.('[data-swipe]')?.getAttribute('data-swipe') ?? null;
      phase = button ? 'undecided' : 'tap-closes';
    } else if (ev.touches.length === 1 && t0.clientX > EDGE_PX && t0.clientX < window.innerWidth - EDGE_PX) {
      phase = 'undecided';
    }
    pressed = { item, el: target };
    start = { x: t0.clientX, y: t0.clientY, base: isOpen ? shown : 0 };
    last = { x: t0.clientX, at: ev.timeStamp, speed: 0 };
    return phase === 'tap-closes' || button !== null;
  }

  function onTouchMove(ev: TouchEvent) {
    if (phase === 'none' || !pressed) return;
    const t0 = ev.touches[0];
    if (!t0 || ev.touches.length > 1) {
      onTouchCancel();
      return;
    }
    const dx = t0.clientX - start.x;
    const dy = t0.clientY - start.y;
    if (phase !== 'swiping') {
      if (Math.max(Math.abs(dx), Math.abs(dy)) <= MOVE_TOLERANCE_PX) return;
      const outward = -inlineSign(options.dir()) * dx;
      const sideways = Math.abs(dx) > SIDEWAYS * Math.abs(dy);
      if (!sideways || (!isOpen && outward <= 0)) {
        // A scroll, or the way that uncovers nothing.
        phase = 'none';
        if (isOpen) close();
        return;
      }
      if (!isOpen) {
        const actions = options.actionsOf(pressed.item);
        if (!actions.length) {
          phase = 'none';
          return;
        }
        forget();
        row.value = { item: pressed.item, actions };
        el = pressed.el;
      }
      phase = 'swiping';
    }
    const at = ev.timeStamp;
    if (at > last.at) last = { x: t0.clientX, at, speed: (t0.clientX - last.x) / (at - last.at) };
    const outward = start.base - inlineSign(options.dir()) * dx;
    place(Math.min(width(), Math.max(0, outward)), true);
  }

  /** True: the lift ended a swipe, or closed an open row, and is not a tap. */
  function onTouchEnd(ev?: TouchEvent): boolean {
    const was = phase;
    const item = pressed?.item;
    phase = 'none';
    pressed = null;
    if (was === 'undecided' && button && item !== undefined) {
      if (ev?.cancelable) ev.preventDefault();
      close();
      options.onAction(item, button);
      return true;
    }
    if (was !== 'swiping' && was !== 'tap-closes') return false;
    // No emulated click: it would open the file the row stands for.
    if (ev?.cancelable) ev.preventDefault();
    if (was === 'tap-closes') close();
    else {
      const outward = -inlineSign(options.dir()) * last.speed;
      if (Math.abs(outward) > FLICK ? outward > 0 : shown > width() / 2) open();
      else close();
    }
    return true;
  }

  /** The touch is somebody else's now: the browser took it (a scroll, a system
   *  gesture), or a long press opened the row's menu. */
  function onTouchCancel() {
    const was = phase;
    phase = 'none';
    pressed = null;
    if (was === 'swiping') close();
  }

  onBeforeUnmount(forget);

  return { row, onTouchStart, onTouchMove, onTouchEnd, onTouchCancel, redrawn, close, forget };
}
