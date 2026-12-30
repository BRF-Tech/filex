/**
 * keepPlace - a file on screen is drawn again from its new version, and the
 * reader stays where they were: what was scrolled is scrolled back, and a
 * sound or a film goes on from the same second.
 */

const EVERY_MS = 50;
const AT_MOST_MS = 5000;

function keyOf(el: Element): string {
  return `${el.tagName}.${el.classList[0] ?? ''}`;
}

/** Everything that scrolls or plays, named so that its successor is found. */
function* named(root: Element): Generator<[string, HTMLElement]> {
  const count = new Map<string, number>();
  for (const el of root.querySelectorAll<HTMLElement>('*')) {
    // The code editor keeps its own place.
    if (el.closest('.monaco-editor')) continue;
    const k = keyOf(el);
    const n = count.get(k) ?? 0;
    count.set(k, n + 1);
    yield [`${k}#${n}`, el];
  }
}

type Back = (el: HTMLElement, last: boolean) => boolean;

/**
 * Notes the place in `root` now. Call the answer once the new version is being
 * drawn: it waits until there is enough of it to go back to, for a few seconds
 * at most, and stops when `gone` says so.
 */
export function keepPlace(root: Element | null): (gone?: () => boolean) => Promise<void> {
  const places = new Map<string, Back>();
  if (root) {
    for (const [name, el] of named(root)) {
      if (el instanceof HTMLMediaElement) {
        const { currentTime, paused } = el;
        if (currentTime > 0) places.set(name, (now) => goOn(now, currentTime, paused));
        continue;
      }
      const { scrollTop, scrollLeft } = el;
      if (scrollTop || scrollLeft) places.set(name, (now, last) => scrollBack(now, scrollTop, scrollLeft, last));
    }
  }
  return async (gone = () => false) => {
    const until = Date.now() + AT_MOST_MS;
    while (root && places.size > 0 && !gone()) {
      const last = Date.now() >= until;
      for (const [name, el] of named(root)) {
        const back = places.get(name);
        if (back?.(el, last)) places.delete(name);
      }
      if (last) return;
      if (places.size > 0) await new Promise((r) => setTimeout(r, EVERY_MS));
    }
  };
}

function scrollBack(el: HTMLElement, top: number, left: number, last: boolean): boolean {
  const room = el.scrollHeight - el.clientHeight >= top && el.scrollWidth - el.clientWidth >= Math.abs(left);
  if (!room && !last) return false;
  el.scrollTop = top;
  el.scrollLeft = left;
  return true;
}

function goOn(el: HTMLElement, at: number, paused: boolean): boolean {
  if (!(el instanceof HTMLMediaElement) || el.readyState < 1) return false;
  el.currentTime = Number.isFinite(el.duration) ? Math.min(at, el.duration) : at;
  if (!paused) void el.play().catch(() => undefined);
  return true;
}
