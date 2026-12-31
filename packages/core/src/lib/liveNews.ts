/**
 * News that carries nothing but its kind (backend realtime/news.go): the bell
 * has something new, the apps here changed. The live socket belongs to an
 * explorer, whoever keeps the list may be anywhere on the page (the web app's
 * bell lives at its root, the panel's side menu lists apps with no explorer
 * in sight), so the news is passed on here, once per page: whoever keeps an
 * answer hears it and asks again, with its own credential.
 *
 * The page coming back on screen is news as well. A hidden tab's timers are
 * slowed down, and a page with no live socket has no other way to hear.
 */
type Listener = () => void;

/** Everybody connected heard the same frame: each asks at a moment of its own
 *  within this long. */
export const NEWS_SPREAD_MS = 2_000;

/** The live sockets open on this page (useRealtime). */
const sockets = new Set<object>();

/** `owner`'s live socket opened, or went. */
export function noteLiveSocket(owner: object, up: boolean): void {
  if (up) sockets.add(owner);
  else sockets.delete(owner);
}

/** Does this page have a live socket right now? */
export const hasLiveSocket = (): boolean => sockets.size > 0;

export interface LiveNews {
  /** Tell everybody on this page to ask; `all` when everybody connected was
   *  told, so the pages do not ask in one instant. */
  announce(all?: boolean): void;
  /** Hear it. The returned function stops hearing it. */
  on(l: Listener): () => void;
  /** Counts the news told: an answer asked for in an earlier era is old. */
  era(): number;
}

/** @param whenShown does the page coming back on screen count as news? */
export function createLiveNews(whenShown: () => boolean = () => true): LiveNews {
  const listeners = new Set<Listener>();
  let spread: ReturnType<typeof setTimeout> | null = null;
  let era = 0;

  function tell(): void {
    if (spread) clearTimeout(spread);
    spread = null;
    era += 1;
    for (const l of [...listeners]) {
      try {
        l();
      } catch {
        /* one listener's trouble is not the others' */
      }
    }
  }
  const onVisible = () => {
    if (document.visibilityState === 'visible' && whenShown()) tell();
  };

  return {
    announce(all = false) {
      if (!all) tell();
      else if (!spread) spread = setTimeout(tell, Math.random() * NEWS_SPREAD_MS);
    },
    on(l) {
      if (!listeners.size && typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisible);
      listeners.add(l);
      return () => {
        listeners.delete(l);
        if (listeners.size) return;
        if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisible);
        if (spread) clearTimeout(spread);
        spread = null;
      };
    },
    era: () => era,
  };
}
