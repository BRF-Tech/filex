/**
 * useSpringLoad - folders that open while a dragged item is held over them
 * (GitHub Discussion #104, task #230; docs/FEATURES.md -> Drag and drop).
 *
 * Hold a drag over a folder - a row in the list, a card in the grid or the
 * gallery, a crumb of the address row - and after a moment it opens, so a
 * file can be dropped deep in the tree in one gesture instead of being moved
 * folder by folder. The person's setting (Preferences -> "Open folders while
 * dragging") picks how long the moment is, or turns it off.
 *
 * The parts:
 *   - `createSpringTimer` is the clock: one target counting down at a time,
 *     keyed by whatever the caller names it (a row's path, `crumb:<path>`).
 *     It is a plain object with no Vue lifecycle, so it is tested on its own.
 *   - a pane (FilePane) owns one, decides WHICH drags may open WHICH folders,
 *     and hands the views a `SpringLoadHandle` through `SPRING_LOAD`; the list,
 *     the grid, the gallery and the breadcrumb only report "a drag is over
 *     this folder" and "it left". A view mounted without a pane has no handle
 *     and nothing springs.
 *
 * ⚠ One `dragover` is enough. Browsers repeat `dragover` while the pointer is
 * still (Chromium every ~50 ms, Firefox less often), but a test driver may
 * send none, and a still pointer is exactly the one that should open the
 * folder: the countdown starts on the first `dragover` and only a `dragleave`
 * (after a short grace, below), another target, a drop or the end of the drag
 * stops it.
 *
 * ⚠ The grace on `dragleave`. Moving across a row fires `dragleave` on the row
 * every time the pointer crosses into one of its own children (the name, the
 * icon), immediately followed by a `dragover` that bubbles back to the row. A
 * leave that disarmed at once would restart the countdown on every child the
 * pointer crossed. So a leave waits SPRING_LEAVE_GRACE_MS for that `dragover`
 * before it counts.
 *
 * ⚠ The folder that just opened is not opened again. Until its listing
 * arrives the old rows are still on screen, and the row that opened is still
 * under the pointer sending `dragover`s: `fired` remembers it until the pointer
 * is over something else.
 */
import { shallowRef, type InjectionKey, type Ref } from 'vue';
import type { FileNode } from '../types/FileNode';

/** How long a drag rests on a folder before it opens, per setting. */
export const SPRING_DELAY_MS = { short: 500, normal: 800, long: 1500 } as const;

/** The person's setting: off, or one of the three delays. */
export type SpringSetting = 'off' | keyof typeof SPRING_DELAY_MS;

/** In the order the setting offers them. */
export const SPRING_SETTINGS: readonly SpringSetting[] = ['off', 'short', 'normal', 'long'];

/** How long a `dragleave` waits for the `dragover` that says the pointer only crossed into a child. */
export const SPRING_LEAVE_GRACE_MS = 150;

/** The stored value (lib/prefs `springLoad`) read as a setting; anything else is the default. */
export function springSettingOf(stored: unknown): SpringSetting {
  return typeof stored === 'string' && (SPRING_SETTINGS as readonly string[]).includes(stored)
    ? (stored as SpringSetting)
    : 'normal';
}

/** The delay a setting means, or null when folders do not open at all. */
export function springDelayOf(setting: SpringSetting): number | null {
  return setting === 'off' ? null : SPRING_DELAY_MS[setting];
}

/** What `createSpringTimer` needs of a clock; tests hand in a fake one. */
export interface SpringClock {
  set(fn: () => void, ms: number): unknown;
  clear(handle: unknown): void;
}

const realClock: SpringClock = {
  set: (fn, ms) => setTimeout(fn, ms),
  clear: (h) => clearTimeout(h as ReturnType<typeof setTimeout>),
};

export interface SpringTimer {
  /** The key counting down, for the "about to open" look; null when none is. */
  readonly armed: Readonly<Ref<string | null>>;
  /** A drag is over `key`; `open` runs once the delay has passed with it still there. */
  over(key: string, open: () => void): void;
  /** The drag left `key` (counted after the grace). */
  leave(key: string): void;
  /** Stop counting: a drop, the end of the drag, the pane moved. */
  cancel(): void;
}

/**
 * The countdown. `delay` is read when a target is armed, so a setting changed
 * in another tab or in Preferences applies to the next folder without a reload;
 * null means off.
 */
export function createSpringTimer(delay: () => number | null, clock: SpringClock = realClock): SpringTimer {
  const armed = shallowRef<string | null>(null);
  let open: (() => void) | null = null;
  let fireTimer: unknown = null;
  let graceTimer: unknown = null;
  let fired: string | null = null;

  function clearGrace() {
    if (graceTimer !== null) clock.clear(graceTimer);
    graceTimer = null;
  }

  function disarm() {
    if (fireTimer !== null) clock.clear(fireTimer);
    fireTimer = null;
    clearGrace();
    armed.value = null;
    open = null;
  }

  function over(key: string, run: () => void) {
    if (!key) return;
    if (key === fired) return;
    if (key === armed.value) {
      clearGrace();
      open = run;
      return;
    }
    disarm();
    fired = null;
    const ms = delay();
    if (ms === null || !Number.isFinite(ms) || ms < 0) return;
    armed.value = key;
    open = run;
    fireTimer = clock.set(() => {
      fireTimer = null;
      const go = open;
      const k = armed.value;
      disarm();
      fired = k;
      go?.();
    }, ms);
  }

  function leave(key: string) {
    if (key === fired) fired = null;
    if (key !== armed.value) return;
    clearGrace();
    graceTimer = clock.set(() => {
      graceTimer = null;
      disarm();
    }, SPRING_LEAVE_GRACE_MS);
  }

  function cancel() {
    disarm();
    fired = null;
  }

  return { armed, over, leave, cancel };
}

/**
 * The items a drag started in filex carries, by path, while it lasts: a
 * folder that is itself being dragged does not open under the pointer that is
 * dragging it (a drag begins on its own row, and a person who pauses before
 * moving would watch the folder they hold open itself).
 *
 * Module state on purpose: a drag started in one pane can be held over the
 * other. Set by the pane that starts it, cleared by the pane that sees it end.
 */
let draggedNow: ReadonlySet<string> = new Set();

export function beginSpringDrag(paths: readonly string[]): void {
  draggedNow = new Set(paths);
}

export function endSpringDrag(): void {
  draggedNow = new Set();
}

export function isBeingDragged(path: string): boolean {
  return draggedNow.has(path);
}

/** What a pane hands its views (SPRING_LOAD). */
export interface SpringLoadHandle {
  /** The key counting down: a folder's path, or `crumbKey(path)` for a crumb. */
  readonly armed: Readonly<Ref<string | null>>;
  /** A drag is over this folder (a row or a card). */
  overFolder(node: FileNode, ev: DragEvent): void;
  /** A drag is over this crumb; `current` is the folder on screen, which never opens. */
  overCrumb(adapterPath: string, current: boolean, ev: DragEvent): void;
  /** The drag left the target with this key. */
  leave(key: string): void;
}

/** The key a crumb counts down under, apart from a row of the same folder. */
export function crumbKey(adapterPath: string): string {
  return `crumb:${adapterPath}`;
}

export const SPRING_LOAD: InjectionKey<SpringLoadHandle> = Symbol('filex.springLoad');
