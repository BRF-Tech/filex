/**
 * The server said this person's bell has something new (realtime
 * `bell.changed`, backend realtime/bell.go), or the live socket came back
 * after a drop and could have missed it. The socket belongs to the explorer,
 * the bell may be the host's (the web app's lives at its root), so the news is
 * passed on here: whoever polls a bell hears it and asks now.
 */
type Listener = () => void;

/** Everybody connected heard the same frame: each asks at a moment of its own
 *  within this long. */
export const BELL_SPREAD_MS = 2_000;

const listeners = new Set<Listener>();
let spread: ReturnType<typeof setTimeout> | null = null;

function tell(): void {
  if (spread) clearTimeout(spread);
  spread = null;
  for (const l of [...listeners]) {
    try {
      l();
    } catch {
      /* one bell's trouble is not the others' */
    }
  }
}

/** Tell every bell on this page to ask; `all` when everybody connected was told. */
export function announceBellNews(all = false): void {
  if (!all) tell();
  else if (!spread) spread = setTimeout(tell, Math.random() * BELL_SPREAD_MS);
}

function onVisible(): void {
  if (document.visibilityState === 'visible') tell();
}

/**
 * Hear it, and hear when the page comes back on screen: a browser slows a
 * hidden tab's timers down, so its bell may be behind. The returned function
 * stops hearing it.
 */
export function onBellNews(l: Listener): () => void {
  if (!listeners.size && typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisible);
  listeners.add(l);
  return () => {
    listeners.delete(l);
    if (listeners.size) return;
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisible);
    if (spread) clearTimeout(spread);
    spread = null;
  };
}
