// Folders that open while a drag rests on them (GitHub Discussion #104, task
// #230; composables/useSpringLoad).
//
// What is pinned here, on the countdown alone (no DOM):
//   1. A drag over a folder arms it; after the setting's delay it opens, once.
//      The browser repeating `dragover` does not restart the count, and one
//      `dragover` is enough (a still pointer is the one that should open it).
//   2. A `dragleave` counts only after a short grace: the pointer crossing into
//      the row's own name or icon fires a leave and an over at once, and that
//      must not restart or stop the count. A real leave stops it.
//   3. Another folder re-arms; the folder that just opened is not opened again
//      while its old row is still under the pointer.
//   4. Off means nothing arms; the delay is read when a folder is armed, so a
//      changed setting applies to the next one; cancel stops everything.
//   5. The setting's stored values, and the items a drag carries (a folder
//      being dragged never opens under its own drag).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  SPRING_DELAY_MS,
  SPRING_LEAVE_GRACE_MS,
  SPRING_SETTINGS,
  beginSpringDrag,
  createSpringTimer,
  crumbKey,
  endSpringDrag,
  isBeingDragged,
  springDelayOf,
  springSettingOf,
} from '@brftech/filex-core/src/composables/useSpringLoad';
import { PREF_KEYS } from '@brftech/filex-core/src/lib/prefs';

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
  endSpringDrag();
});

describe('the setting', () => {
  it('offers off and three delays, the middle one the default', () => {
    expect(SPRING_SETTINGS).toEqual(['off', 'short', 'normal', 'long']);
    expect(springSettingOf('off')).toBe('off');
    expect(springSettingOf('short')).toBe('short');
    expect(springSettingOf('long')).toBe('long');
    for (const v of [undefined, '', 'normal', 'fast', 3, null]) expect(springSettingOf(v)).toBe('normal');
    expect(springDelayOf('off')).toBeNull();
    expect(springDelayOf('normal')).toBe(800);
    expect(SPRING_DELAY_MS.short).toBeLessThan(SPRING_DELAY_MS.normal);
    expect(SPRING_DELAY_MS.long).toBeGreaterThan(SPRING_DELAY_MS.normal);
  });

  it('is kept on the account with the other preferences (a key the document does not list is dropped)', () => {
    expect(PREF_KEYS).toContain('springLoad');
  });
});

describe('the countdown', () => {
  it('opens the folder a drag rests on after the delay, once, however many dragovers come', () => {
    const t = createSpringTimer(() => 800);
    const open = vi.fn();
    t.over('s://Outer', open);
    expect(t.armed.value).toBe('s://Outer');
    for (let i = 0; i < 15; i++) {
      vi.advanceTimersByTime(50);
      t.over('s://Outer', open);
    }
    expect(open).not.toHaveBeenCalled();
    vi.advanceTimersByTime(49);
    expect(open).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(open).toHaveBeenCalledTimes(1);
    expect(t.armed.value).toBeNull();
    vi.advanceTimersByTime(5000);
    expect(open).toHaveBeenCalledTimes(1);
  });

  it('one dragover is enough: a still pointer opens the folder', () => {
    const t = createSpringTimer(() => 500);
    const open = vi.fn();
    t.over('s://A', open);
    vi.advanceTimersByTime(500);
    expect(open).toHaveBeenCalledTimes(1);
  });

  it('a leave followed by a dragover within the grace (a child of the row) keeps the count', () => {
    const t = createSpringTimer(() => 800);
    const open = vi.fn();
    t.over('s://A', open);
    vi.advanceTimersByTime(300);
    t.leave('s://A');
    vi.advanceTimersByTime(SPRING_LEAVE_GRACE_MS - 10);
    t.over('s://A', open);
    expect(t.armed.value).toBe('s://A');
    vi.advanceTimersByTime(500);
    expect(open).toHaveBeenCalledTimes(1);
  });

  it('a real leave stops it', () => {
    const t = createSpringTimer(() => 800);
    const open = vi.fn();
    t.over('s://A', open);
    vi.advanceTimersByTime(300);
    t.leave('s://A');
    vi.advanceTimersByTime(SPRING_LEAVE_GRACE_MS);
    expect(t.armed.value).toBeNull();
    vi.advanceTimersByTime(5000);
    expect(open).not.toHaveBeenCalled();
  });

  it('a leave of another target does nothing to the one counting', () => {
    const t = createSpringTimer(() => 800);
    const open = vi.fn();
    t.over('s://A', open);
    t.leave('s://B');
    vi.advanceTimersByTime(800);
    expect(open).toHaveBeenCalledTimes(1);
  });

  it('another folder starts its own count and the first never opens', () => {
    const t = createSpringTimer(() => 800);
    const a = vi.fn();
    const b = vi.fn();
    t.over('s://A', a);
    vi.advanceTimersByTime(700);
    t.over('s://B', b);
    expect(t.armed.value).toBe('s://B');
    vi.advanceTimersByTime(700);
    expect(a).not.toHaveBeenCalled();
    expect(b).not.toHaveBeenCalled();
    vi.advanceTimersByTime(100);
    expect(b).toHaveBeenCalledTimes(1);
    expect(a).not.toHaveBeenCalled();
  });

  it('the folder that just opened is not opened again while its old row is under the pointer', () => {
    const t = createSpringTimer(() => 800);
    const open = vi.fn();
    t.over('s://A', open);
    vi.advanceTimersByTime(800);
    expect(open).toHaveBeenCalledTimes(1);
    // The listing has not arrived yet: the same row still sends dragovers.
    for (let i = 0; i < 40; i++) {
      t.over('s://A', open);
      vi.advanceTimersByTime(50);
    }
    expect(open).toHaveBeenCalledTimes(1);
    expect(t.armed.value).toBeNull();
    // Over something else, and back: it is a folder like any other again.
    t.over('s://A/inner', vi.fn());
    t.over('s://A', open);
    vi.advanceTimersByTime(800);
    expect(open).toHaveBeenCalledTimes(2);
  });

  it('off arms nothing; the delay is read when a folder is armed', () => {
    let ms: number | null = null;
    const t = createSpringTimer(() => ms);
    const open = vi.fn();
    t.over('s://A', open);
    expect(t.armed.value).toBeNull();
    vi.advanceTimersByTime(10_000);
    expect(open).not.toHaveBeenCalled();
    ms = 1500;
    t.over('s://B', open);
    vi.advanceTimersByTime(1499);
    expect(open).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(open).toHaveBeenCalledTimes(1);
  });

  it('cancel stops the count (a drop, the end of the drag, the pane moving)', () => {
    const t = createSpringTimer(() => 800);
    const open = vi.fn();
    t.over('s://A', open);
    vi.advanceTimersByTime(700);
    t.cancel();
    expect(t.armed.value).toBeNull();
    vi.advanceTimersByTime(5000);
    expect(open).not.toHaveBeenCalled();
  });

  it('a crumb counts under its own key, apart from a row of the same folder', () => {
    expect(crumbKey('s://A')).toBe('crumb:s://A');
    expect(crumbKey('s://A')).not.toBe('s://A');
  });
});

describe('the folders being dragged', () => {
  it('are known from the drag start to its end', () => {
    expect(isBeingDragged('s://A')).toBe(false);
    beginSpringDrag(['s://A', 's://B/c.txt']);
    expect(isBeingDragged('s://A')).toBe(true);
    expect(isBeingDragged('s://B/c.txt')).toBe(true);
    expect(isBeingDragged('s://B')).toBe(false);
    endSpringDrag();
    expect(isBeingDragged('s://A')).toBe(false);
  });
});
