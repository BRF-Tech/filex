// From "the person began to drag" to "the operating system has it": what is
// waited for, and when there is nothing left to hand over.
//
// ⚠ The person may let go at any moment of it, and may drop inside the window.
// `startDrag` for a button that is already up drops the files where the pointer
// happens to be, or leaves a drag nobody holds. So one gesture lives from the
// first line to the last, and is looked at right before every hand-over.
//
// ⚠ No `electron` import, so node:test can drive it. main.ts has the parts.

import { ASK_MS, WAIT_MS, dragWaitMs } from './drag-policy.ts';
import type { DragItem, DragProgress, Prepared } from './drag-cache.ts';

/** One drag, from the press to the hand-over. `released`: the button is up. */
export interface Gesture {
  released: boolean;
}

export interface Preparation {
  /** The server has answered for every item; true: none has to be fetched.
   *  Never settles when the preparation fails before that - `done` does. */
  asked: Promise<boolean>;
  done: Promise<Prepared>;
}

export interface DragParts {
  prepare(): Preparation;
  /** Empty stand-ins and the watch for where they land; null in a copy of the
   *  app that cannot see where that is. */
  standIns: (() => Promise<{ paths: string[]; ready: Promise<unknown>; discard(): void }>) | null;
  /** Gives the paths to the OS. On Windows it returns when they are dropped. */
  hand(paths: string[], kind: 'files' | 'stand-ins'): void;
  say(p: DragProgress): void;
}

/** A watch that cannot be armed by then is gone without: a drag that never
 *  starts is worse than one whose first moments are unwatched. */
const WATCH_MS = 2000;

export type DragOutcome = 'files' | 'placeholder' | 'released' | 'failed';

function within<T>(p: Promise<T>, ms: number): Promise<T | null> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<null>((r) => {
    timer = setTimeout(() => r(null), Math.max(0, ms));
  });
  return Promise.race([p, late]).finally(() => clearTimeout(timer));
}

export async function startDrag(items: readonly DragItem[], gesture: Gesture, parts: DragParts): Promise<DragOutcome> {
  const total = items.length;
  const name = items[0]?.basename;
  const { asked, done } = parts.prepare();
  // The files a drag had to go without have arrived. A preparation that failed
  // has said so itself.
  const sayReady = () =>
    void done.then(({ ready, incomplete, locked, offline }) => {
      if (ready) parts.say({ done: total, total, name, finished: true, ready: true, incomplete, locked, offline });
    });

  const began = Date.now();
  const settled = done.then(() => null);
  const here = await within(Promise.race([asked, settled]), ASK_MS);
  // Nothing waited for when it has to be fetched and is large, or when the
  // server has not answered; `done` is looked at all the same.
  const ms = here === false ? dragWaitMs(items) : WAIT_MS;
  const got = await within(done, here === null && Date.now() - began >= ASK_MS ? 0 : began + ms - Date.now());
  if (gesture.released) {
    sayReady();
    return 'released';
  }
  // Nothing is dragged that could not be had. Too large to keep a copy of is
  // not that: into a folder it goes all the same.
  if (got && !got.ready && got.error !== 'too_large') return 'failed';
  if (got?.error === 'too_large' && !parts.standIns) {
    parts.say({ done: 0, total, name, finished: true, error: 'too_large_to_drag' });
    return 'failed';
  }
  if (got?.ready) {
    // The line that says "getting it ready" ends here.
    const { incomplete, locked, offline } = got;
    parts.say({ done: total, total, name, finished: true, incomplete, locked, offline });
    parts.hand(got.paths, 'files');
    return 'files';
  }

  // The files are still coming: what the drag hands over is a stand-in, and
  // the window says when it can be dragged again.
  sayReady();
  if (!parts.standIns) return 'failed';
  const standIns = await parts.standIns();
  if (!gesture.released) await within(standIns.ready, WATCH_MS);
  if (gesture.released) {
    standIns.discard();
    return 'released';
  }
  parts.hand(standIns.paths, 'stand-ins');
  return 'placeholder';
}
