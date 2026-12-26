// A row swiped sideways uncovers its actions (task #225). Measured here: which
// touches are a swipe, that no swipe runs an action, and which way a
// right-to-left row goes. The strip drawn by the list, with real touches, is
// e2e/tests/225-row-swipe.spec.ts.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h } from 'vue';
import { mount, type VueWrapper } from '@vue/test-utils';
import { SWIPE_ACTION_PX, useRowSwipe } from '../../../packages/core/src/composables/useRowSwipe';

type Swipe = ReturnType<typeof useRowSwipe<string, string>>;
let w: VueWrapper;
let swipe: Swipe;
let actions: string[];
let dir: 'ltr' | 'rtl';
let row: HTMLElement;
let other: HTMLElement;
let ran: string[][];
let at = 0;

beforeEach(() => {
  vi.useFakeTimers();
  actions = ['share', 'move', 'delete'];
  dir = 'ltr';
  ran = [];
  Object.defineProperty(window, 'innerWidth', { value: 390, configurable: true });
  w = mount(
    defineComponent({
      setup() {
        swipe = useRowSwipe<string, string>({ actionsOf: () => actions, dir: () => dir, onAction: (...a) => ran.push(a) });
        return () => h('div', [h('div', { id: 'row' }, [h('button', { 'data-swipe': 'delete' }, [h('i')])]), h('div', { id: 'other' })]);
      },
    }),
    { attachTo: document.body },
  );
  row = w.get('#row').element as HTMLElement;
  other = w.get('#other').element as HTMLElement;
});
afterEach(() => {
  w.unmount();
  vi.useRealTimers();
});

function touch(type: string, on: HTMLElement, points: Array<[number, number]>, ms = 100, from: Element = on) {
  const ev = new Event(type, { bubbles: true, cancelable: true });
  Object.defineProperty(ev, 'touches', { value: points.map(([clientX, clientY]) => ({ clientX, clientY })) });
  Object.defineProperty(ev, 'timeStamp', { value: (at += ms) });
  let answer: unknown;
  const hear = (e: Event) => {
    if (type === 'touchstart') answer = swipe.onTouchStart(on.id, e as TouchEvent);
    if (type === 'touchmove') swipe.onTouchMove(e as TouchEvent);
    if (type === 'touchend') answer = swipe.onTouchEnd(e as TouchEvent);
  };
  on.addEventListener(type, hear);
  from.dispatchEvent(ev);
  on.removeEventListener(type, hear);
  return { ev, answer };
}
function drag(on: HTMLElement, from: [number, number], ...to: Array<[number, number]>) {
  touch('touchstart', on, [from]);
  for (const p of to) touch('touchmove', on, [p], 1000);
  return touch('touchend', on, [], 1000);
}
const FULL = 3 * SWIPE_ACTION_PX;

describe('useRowSwipe', () => {
  it('uncovers the actions, stops at their width, and is not a tap', () => {
    touch('touchstart', row, [[300, 100]]);
    touch('touchmove', row, [[200, 102]], 1000);
    touch('touchmove', row, [[30, 102]], 1000);
    expect(row.style.transform, 'with the finger still on it, and past the width').toBe(`translateX(${-FULL}px)`);
    const end = touch('touchend', row, [], 1000);
    expect(swipe.row.value).toEqual({ item: 'row', actions: ['share', 'move', 'delete'] });
    expect(row.style.transform).toBe(`translateX(${-FULL}px)`);
    expect(end.answer).toBe(true);
    expect(end.ev.defaultPrevented, 'no emulated click').toBe(true);
  });

  it('goes the other way in a right-to-left list', () => {
    dir = 'rtl';
    drag(row, [100, 100], [30, 100]);
    expect(swipe.row.value).toBeNull();
    drag(row, [100, 100], [350, 100]);
    expect(row.style.transform).toBe(`translateX(${FULL}px)`);
  });

  it('a scroll stays a scroll, whatever the finger does after', () => {
    const end = drag(row, [300, 100], [292, 130], [100, 130]);
    expect(swipe.row.value).toBeNull();
    expect(row.style.transform).toBe('');
    expect(end.answer).toBe(false);
  });

  it('a touch from the screen’s edge is the system’s', () => {
    drag(row, [380, 100], [100, 100]);
    expect(swipe.row.value).toBeNull();
  });

  it('a row with nothing to offer does not move', () => {
    actions = [];
    drag(row, [300, 100], [100, 100]);
    expect(row.style.transform).toBe('');
    expect(swipe.row.value).toBeNull();
  });

  it('let go early, it goes back', () => {
    drag(row, [300, 100], [250, 100]);
    expect(row.style.transform).toBe('');
    vi.advanceTimersByTime(300);
    expect(swipe.row.value).toBeNull();
  });

  it('a tap on the open row closes it, and opens nothing', () => {
    drag(row, [300, 100], [100, 100]);
    expect(touch('touchstart', row, [[60, 100]]).answer).toBe(true);
    const end = touch('touchend', row, []);
    expect(end.answer).toBe(true);
    expect(end.ev.defaultPrevented).toBe(true);
    expect(row.style.transform).toBe('');
  });

  it('a touch beside the open row closes it, and does only that', () => {
    drag(row, [300, 100], [100, 100]);
    expect(touch('touchstart', other, [[60, 200]]).answer).toBe(true);
    expect(touch('touchend', other, []).ev.defaultPrevented).toBe(true);
    expect(row.style.transform).toBe('');
    vi.advanceTimersByTime(300);
    // The next one is an ordinary touch.
    expect(touch('touchstart', other, [[60, 200]]).answer).toBe(false);
    expect(touch('touchend', other, []).answer).toBe(false);
  });

  it('a tap on a button of the strip runs that action, once, and puts the row back', () => {
    drag(row, [300, 100], [100, 100]);
    expect(ran, 'the swipe itself ran nothing').toEqual([]);
    const icon = row.querySelector('i')!;
    expect(touch('touchstart', row, [[350, 100]], 100, icon).answer, 'no tap or long press of the row').toBe(true);
    const end = touch('touchend', row, [], 100, icon);
    expect(ran).toEqual([['row', 'delete']]);
    expect(end.ev.defaultPrevented, 'no click after it, which would run it twice').toBe(true);
    expect(row.style.transform).toBe('');
  });

  it('a drag that begins on a button moves the row back and runs nothing', () => {
    drag(row, [300, 100], [100, 100]);
    const button = row.querySelector('button')!;
    touch('touchstart', row, [[200, 100]], 100, button);
    touch('touchmove', row, [[380, 100]], 1000, button);
    touch('touchend', row, [], 1000, button);
    expect(ran).toEqual([]);
    expect(row.style.transform).toBe('');
  });

  it('stays open when the rows are drawn again, unless its row is gone', () => {
    drag(row, [300, 100], [100, 100]);
    swipe.redrawn(() => true);
    expect(row.style.transform).toBe(`translateX(${-FULL}px)`);
    swipe.redrawn(() => false);
    expect(swipe.row.value).toBeNull();
    expect(row.style.transform).toBe('');
    drag(row, [300, 100], [100, 100]);
    row.remove();
    swipe.redrawn(() => true);
    expect(swipe.row.value).toBeNull();
  });

  it('a row that goes while the finger is on it takes the gesture with it', () => {
    touch('touchstart', row, [[300, 100]]);
    touch('touchmove', row, [[150, 100]], 1000);
    expect(swipe.row.value).not.toBeNull();
    swipe.redrawn(() => false);
    touch('touchmove', row, [[80, 100]], 1000);
    expect(touch('touchend', row, []).answer).toBe(false);
    expect(swipe.row.value).toBeNull();
    // The touches after it are ordinary ones, not spent on closing a strip
    // that is not there.
    expect(touch('touchstart', other, [[60, 200]]).answer).toBe(false);
    touch('touchend', other, []);
    drag(row, [300, 100], [100, 100]);
    expect(row.style.transform).toBe(`translateX(${-FULL}px)`);
  });

  it('a touch given up (a long press opened the menu) uncovers nothing', () => {
    touch('touchstart', row, [[300, 100]]);
    swipe.onTouchCancel();
    touch('touchmove', row, [[100, 100]], 1000);
    expect(touch('touchend', row, []).answer).toBe(false);
    expect(swipe.row.value).toBeNull();
  });

  it('a scroll closes it', () => {
    drag(row, [300, 100], [100, 100]);
    document.dispatchEvent(new Event('scroll'));
    vi.advanceTimersByTime(300);
    expect(swipe.row.value).toBeNull();
  });
});
