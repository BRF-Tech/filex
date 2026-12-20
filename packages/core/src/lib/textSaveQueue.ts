/**
 * textSaveQueue - one writer for the built-in text editors (GitHub #190).
 *
 * The editors save three ways - Ctrl+S, the Save button, and an autosave a
 * moment after the last keystroke - and each used to send its own request.
 * Ctrl+S did not cancel the autosave already counting down, so one save went
 * out as two (68 ms to 1 s apart in the reporter's log); a save asked for
 * while another was on its way was dropped, so the newest text could stay
 * unsaved; and nothing tied a save to the editor it came from.
 *
 * Here every save of one document goes through one line: at most one request
 * on its way, and behind it at most one per document - a later save of the
 * same document takes the waiting one's place (its text is newer), so a burst
 * of Ctrl+S, a click and an autosave sends what was asked for last, once. A
 * save of ANOTHER document (the one the editor held before it moved on) keeps
 * its own place in the line: it is that document's last text, not a stale
 * copy of this one.
 *
 * The text is taken when the save is asked for, from the editor that holds
 * it: a save never reads an editor later, when it may be gone.
 */

export interface SaveQueue<J> {
  /** Line `job` up. Resolves once it - or a later job of the same document
   *  that took its place - has been sent (whatever the answer). */
  push(job: J): Promise<void>;
  /** Resolves once nothing is on its way and nothing waits. */
  idle(): Promise<void>;
  /** Something is on its way or waits. */
  busy(): boolean;
}

/**
 * `keyOf` names a job's document; `merge` makes the job that takes a waiting
 * one's place (default: the newer one as it is); `send` sends one and reports
 * its own failures (a rejection is swallowed so the line goes on).
 */
export function createSaveQueue<J>(
  keyOf: (job: J) => unknown,
  send: (job: J) => Promise<void>,
  merge: (waiting: J, next: J) => J = (_w, next) => next,
): SaveQueue<J> {
  type Entry = { job: J; done: Array<() => void> };
  const waiting: Entry[] = [];
  let running = false;
  let idlers: Array<() => void> = [];

  async function run(): Promise<void> {
    if (running) return;
    running = true;
    try {
      while (waiting.length) {
        const e = waiting.shift()!;
        try {
          await send(e.job);
        } catch {
          /* send says its own failure; the next save still goes */
        }
        e.done.forEach((d) => d());
      }
    } finally {
      running = false;
      const w = idlers;
      idlers = [];
      w.forEach((d) => d());
    }
  }

  return {
    push(job: J): Promise<void> {
      return new Promise<void>((resolve) => {
        const key = keyOf(job);
        const same = waiting.find((e) => keyOf(e.job) === key);
        if (same) {
          same.job = merge(same.job, job);
          same.done.push(resolve);
        } else {
          waiting.push({ job, done: [resolve] });
        }
        void run();
      });
    },
    idle(): Promise<void> {
      if (!running && waiting.length === 0) return Promise.resolve();
      return new Promise<void>((resolve) => idlers.push(resolve));
    },
    busy(): boolean {
      return running || waiting.length > 0;
    },
  };
}
