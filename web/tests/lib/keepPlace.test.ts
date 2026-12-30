// #630 - a new version of the file on screen is drawn where the reader was
// (lib/keepPlace).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { keepPlace } from '@brftech/filex-core/src/lib/keepPlace';

function box(height: number) {
  const el = document.createElement('div');
  el.className = 'page';
  Object.defineProperty(el, 'scrollHeight', { value: height, configurable: true });
  Object.defineProperty(el, 'clientHeight', { value: 100, configurable: true });
  return el;
}
let root: HTMLElement;
beforeEach(() => {
  vi.useFakeTimers();
  root = document.createElement('div');
});
afterEach(() => {
  vi.useRealTimers();
});

describe('keepPlace', () => {
  it('scrolls the successor back once it is long enough', async () => {
    const old = box(1000);
    root.append(old);
    old.scrollTop = 400;
    const back = keepPlace(root);
    const next = box(100);
    root.replaceChildren(next);
    const done = back();
    await vi.advanceTimersByTimeAsync(100);
    expect(next.scrollTop).toBe(0);
    Object.defineProperty(next, 'scrollHeight', { value: 900, configurable: true });
    await vi.advanceTimersByTimeAsync(100);
    await done;
    expect(next.scrollTop).toBe(400);
  });

  it('goes no further than a shorter version, and stops when it is told', async () => {
    const old = box(1000);
    root.append(old);
    old.scrollTop = 400;
    const back = keepPlace(root);
    const next = box(100);
    root.replaceChildren(next);
    await back(() => true);
    expect(next.scrollTop).toBe(0);
    const done = back();
    await vi.advanceTimersByTimeAsync(6000);
    await done;
    expect(next.scrollTop).toBe(400); // the browser itself stops at the end
  });
});
