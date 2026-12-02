/**
 * transferRate - the one rule for "how fast is this going, and how long is
 * left" (GitHub #144).
 *
 * Every row that counts bytes reads it: an upload while its chunks go up, the
 * same upload while the server writes it to its storage ("Saving"), and a
 * queued transfer between two storages. The explorer's operations center
 * (composables/useOperations) and the admin app's tray both measure with it;
 * two copies of this rule are how one surface starts saying "2 min" while the
 * other says "5" (filex lesson #119, the note at the top of lib/opProgress).
 *
 * The caller pushes `(time, bytes)` readings as progress arrives and asks for
 * an estimate on its own clock, so the rule is tested with a fake one.
 *
 *  - The speed is measured over a sliding window (RATE_WINDOW_MS) between two
 *    READINGS, never between a reading and "now". An upload reports in bursts:
 *    an 8 MB chunk goes out, then filex answers it, then the next one starts.
 *    Measured up to "now", the speed fell between bursts and jumped at each
 *    one - a saw-tooth. An average over time (SMOOTH_MS) settles the rest.
 *  - For the first RATE_WARMUP_MS of a phase there is no honest number: the
 *    state is `estimating`, and the surface says so.
 *  - When nothing has moved for a while (a chunk being retried, a dropped
 *    connection, a storage that stopped answering) the speed is not "0 B/s"
 *    and the time left is not infinity: the state is `stalled`. How long "a
 *    while" is follows how often this transfer reports: RATE_STALL_MS, or
 *    three of its usual gaps if that is longer (the server's write is polled
 *    every 2 s, and an object store's moves in 5 MB parts).
 *  - Bytes going BACK (the unacknowledged part of a chunk, lost to a retry)
 *    restart the window. They are not a negative speed. So does the first
 *    byte after a stall: measured across the pause, the speed would crawl
 *    back up for the length of a window, and the time left with it.
 *  - Each phase is its own measurement. A caller that moves a row from sending
 *    to saving gives the new phase a new tracker (RateBook does), so the
 *    browser's upload speed never leaks into the storage's.
 */

export const RATE_WINDOW_MS = 10_000;
export const RATE_WARMUP_MS = 3_000;
export const RATE_STALL_MS = 5_000;
/** The time constant of the average over the windowed speed. */
const SMOOTH_MS = 3_000;
/** Two readings closer than this measure noise, not speed. */
const MIN_SPAN_MS = 1_000;
/** "Stalled" after this many of the transfer's usual gaps without a byte. */
const STALL_GAPS = 3;
/** However slowly a transfer reports, this long without a byte is stalled. */
const STALL_CAP_MS = 30_000;
/** How quickly the usual gap follows a change of pace. */
const GAP_WEIGHT = 0.3;
const MS_PER_SECOND = 1000;

export type RateState = 'estimating' | 'moving' | 'stalled';

/** Where one transfer stands, read at one moment. */
export interface RateEstimate {
  state: RateState;
  /** Bytes per second now. Only while `moving`. */
  rate: number | null;
  /** Seconds left at that speed. Only while `moving`, with a known total. */
  etaSeconds: number | null;
  /** Bytes moved in this phase over the time it has run; null in its first seconds. */
  averageRate: number | null;
  /** Milliseconds since this phase's first reading. */
  elapsedMs: number;
  /** The last count read. */
  bytes: number;
  /** The count it is measured against; 0 when it is not known. */
  total: number;
}

export interface RateTracker {
  /** One reading: `bytes` so far at time `at` (ms). */
  push(at: number, bytes: number): void;
  /** Where the transfer stands at `now` (ms), against `total` bytes (0: unknown). */
  estimate(now: number, total: number): RateEstimate;
}

interface Reading {
  t: number;
  bytes: number;
}

export function createRateTracker(): RateTracker {
  let readings: Reading[] = [];
  let startT: number | null = null;
  let startBytes = 0;
  /** The last reading at which the count moved (or the first one). */
  let last: Reading | null = null;
  let smoothed: number | null = null;
  /** The usual time between two movements. */
  let gap: number | null = null;

  /** How long without a byte is a stall, for this transfer's pace. */
  function stallAfter(): number {
    return Math.min(STALL_CAP_MS, Math.max(RATE_STALL_MS, (gap ?? 0) * STALL_GAPS));
  }

  function push(at: number, bytes: number): void {
    if (!Number.isFinite(at) || !Number.isFinite(bytes) || bytes < 0) return;
    if (startT === null || last === null) {
      startT = at;
      startBytes = bytes;
      last = { t: at, bytes };
      readings = [last];
      return;
    }
    if (bytes < last.bytes) {
      last = { t: at, bytes };
      readings = [last];
      smoothed = null;
      startBytes = Math.min(startBytes, bytes);
      return;
    }
    if (bytes === last.bytes || at <= last.t) return;
    const dt = at - last.t;
    const resumed = dt > stallAfter();
    gap = gap === null ? dt : gap + (dt - gap) * GAP_WEIGHT;
    last = { t: at, bytes };
    if (resumed) {
      readings = [last];
      smoothed = null;
      return;
    }
    readings.push(last);
    while (readings.length > 2 && at - readings[1].t >= RATE_WINDOW_MS) readings.shift();
    const span = at - readings[0].t;
    if (span < MIN_SPAN_MS) return;
    const windowed = ((bytes - readings[0].bytes) * MS_PER_SECOND) / span;
    if (smoothed === null || at - startT < RATE_WARMUP_MS) {
      smoothed = windowed;
    } else {
      smoothed += (windowed - smoothed) * (1 - Math.exp(-dt / SMOOTH_MS));
    }
  }

  function estimate(now: number, total: number): RateEstimate {
    const known = Number.isFinite(total) && total > 0 ? total : 0;
    if (startT === null || last === null) {
      return { state: 'estimating', rate: null, etaSeconds: null, averageRate: null, elapsedMs: 0, bytes: 0, total: known };
    }
    const elapsedMs = Math.max(0, now - startT);
    const bytes = last.bytes;
    const averageRate = elapsedMs < RATE_WARMUP_MS ? null : ((bytes - startBytes) * MS_PER_SECOND) / elapsedMs;
    const base = { elapsedMs, bytes, total: known, averageRate };
    if (known > 0 && bytes >= known) {
      return { ...base, state: 'moving', rate: smoothed ?? averageRate, etaSeconds: 0 };
    }
    const quiet = Math.max(0, now - last.t);
    if (quiet > stallAfter()) return { ...base, state: 'stalled', rate: null, etaSeconds: null };
    if (smoothed === null || elapsedMs < RATE_WARMUP_MS) {
      return { ...base, state: 'estimating', rate: null, etaSeconds: null };
    }
    if (smoothed <= 0) return { ...base, state: 'stalled', rate: null, etaSeconds: null };
    // Counted down between readings, so the time left does not freeze while a
    // chunk is out and jump when its answer lands.
    const etaSeconds = known > 0 ? Math.max(0, (known - bytes) / smoothed - quiet / MS_PER_SECOND) : null;
    return { ...base, state: 'moving', rate: smoothed, etaSeconds };
  }

  return { push, estimate };
}

/**
 * Trackers by key, each started over when its phase changes - what a surface
 * keeps beside a list it is handed again and again (a store's `sync`, a poll).
 */
export interface RateBook {
  /** One reading of `key`'s count in `phase`. A new phase is a new measurement. */
  push(key: string, phase: string, bytes: number): void;
  /** Where `key` stands now, or null when nothing was read for it. */
  estimate(key: string, total: number): RateEstimate | null;
  /** Forget every key not among `keys` (finished, gone). */
  keep(keys: Iterable<string>): void;
  forget(key: string): void;
}

export function createRateBook(now: () => number = () => Date.now()): RateBook {
  const book = new Map<string, { phase: string; tracker: RateTracker }>();
  return {
    push(key, phase, bytes) {
      let entry = book.get(key);
      if (!entry || entry.phase !== phase) {
        entry = { phase, tracker: createRateTracker() };
        book.set(key, entry);
      }
      entry.tracker.push(now(), bytes);
    },
    estimate(key, total) {
      return book.get(key)?.tracker.estimate(now(), total) ?? null;
    },
    keep(keys) {
      const wanted = new Set(keys);
      for (const key of [...book.keys()]) if (!wanted.has(key)) book.delete(key);
    },
    forget(key) {
      book.delete(key);
    },
  };
}

/** Where everything running stands together. */
export interface TotalEstimate {
  state: RateState;
  /** All the moving transfers' speeds together. */
  rate: number | null;
  /** Seconds until every one of them, and what still waits its turn, is done. */
  etaSeconds: number | null;
}

/**
 * The time left for several transfers and the bytes still waiting their turn
 * (`waitingBytes`: files picked together that have not started). What is left
 * of all of them over all the speeds together - transfers that run side by
 * side share the line, and ones that run one after another use it in turn, so
 * the sum of the speeds is what the rest will move at. null for no rows.
 * A row whose total is not known leaves the total unknown.
 */
export function combineEstimates(rows: readonly RateEstimate[], waitingBytes = 0): TotalEstimate | null {
  if (rows.length === 0) return null;
  const moving = rows.filter((r) => r.state === 'moving' && r.rate !== null && r.rate > 0);
  if (moving.length === 0) {
    return { state: rows.some((r) => r.state === 'estimating') ? 'estimating' : 'stalled', rate: null, etaSeconds: null };
  }
  const rate = moving.reduce((sum, r) => sum + (r.rate ?? 0), 0);
  if (rows.some((r) => r.total <= 0)) return { state: 'moving', rate, etaSeconds: null };
  let left = Math.max(0, waitingBytes);
  for (const r of rows) {
    left += r.state === 'moving' && r.etaSeconds !== null && r.rate !== null ? r.etaSeconds * r.rate : Math.max(0, r.total - r.bytes);
  }
  return { state: 'moving', rate, etaSeconds: left / rate };
}

/** How a surface says a stretch of time, in its own words. */
export interface DurationWords {
  seconds(n: number): string;
  minutes(n: number): string;
  /** `m` is 0 for a whole number of hours. */
  hours(h: number, m: number): string;
}

/** The catalogue keys a surface says a stretch of time with: `{n}` for
 *  seconds and minutes, `{h}` for hours, `{h}` and `{m}` for both. */
export interface DurationKeys {
  seconds: string;
  minutes: string;
  hours: string;
  hoursMinutes: string;
}

/**
 * A surface's DurationWords from its own keys and its own `t`, so the
 * operations centre and the admin panel's tray say a time the same way from
 * their own catalogues. ⚠ Call it when the time is said, not once at setup:
 * the words are then the language on screen.
 */
export function durationWordsOf(t: (key: string, vars: Record<string, number>) => string, keys: DurationKeys): DurationWords {
  return {
    seconds: (n) => t(keys.seconds, { n }),
    minutes: (n) => t(keys.minutes, { n }),
    hours: (h, m) => (m > 0 ? t(keys.hoursMinutes, { h, m }) : t(keys.hours, { h })),
  };
}

/** A clock that runs only while a surface has something to measure. */
export interface Ticker {
  /** Runs the clock while `on`, stops it otherwise; calling it again changes nothing. */
  set(on: boolean): void;
  /** Stops the clock (a surface going away). */
  stop(): void;
}

/**
 * The second-by-second clock behind a time left: it counts down, and
 * "stalled" appears, between two readings. ⚠ It runs only while a row is
 * measured, so an idle tray holds no timer.
 */
export function createTicker(onTick: () => void, ms: number): Ticker {
  let timer: ReturnType<typeof setInterval> | null = null;
  const stop = () => {
    if (timer !== null) clearInterval(timer);
    timer = null;
  };
  return {
    set(on) {
      if (!on) stop();
      else if (timer === null) timer = setInterval(onTick, ms);
    },
    stop,
  };
}

const SECONDS_STEP = 5;
const SECONDS_PER_MINUTE = 60;
const MINUTES_PER_HOUR = 60;

/** Whole minutes, said as minutes, or hours and minutes from an hour up. */
function sayMinutes(minutes: number, words: DurationWords): string {
  if (minutes < MINUTES_PER_HOUR) return words.minutes(minutes);
  return words.hours(Math.floor(minutes / MINUTES_PER_HOUR), minutes % MINUTES_PER_HOUR);
}

/**
 * A stretch of time the way it is said. A time LEFT is rounded up - in steps
 * of five seconds under a minute, then whole minutes, then hours and minutes -
 * so it reads "~1 min" until the end, never "0 min", and does not flicker
 * through every second. A time gone by (`nearest`) is rounded to the nearest
 * second under a minute, then to the nearest minute.
 */
export function sayDuration(seconds: number, words: DurationWords, opts: { nearest?: boolean } = {}): string {
  const s = Math.max(0, Number.isFinite(seconds) ? seconds : 0);
  if (opts.nearest) {
    if (Math.round(s) < SECONDS_PER_MINUTE) return words.seconds(Math.max(1, Math.round(s)));
    return sayMinutes(Math.round(s / SECONDS_PER_MINUTE), words);
  }
  if (Math.ceil(s) < SECONDS_PER_MINUTE - SECONDS_STEP) {
    return words.seconds(Math.max(SECONDS_STEP, Math.ceil(s / SECONDS_STEP) * SECONDS_STEP));
  }
  return sayMinutes(Math.max(1, Math.ceil(s / SECONDS_PER_MINUTE)), words);
}
