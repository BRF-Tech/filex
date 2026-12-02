// The one "how fast, and how long is left" rule (GitHub #144,
// packages/core/src/lib/transferRate.ts), on a fake clock.
//
// ⚠ What the reporter asked for is a number a person can plan by: "85 MB/s ·
// ~6 min left". The ways such a number lies are the cases here - a speed that
// saws up and down with every 8 MB chunk, a time left that reads "Infinity" or
// "0 B/s" when the line drops, a first-second guess that is pure noise, and a
// retry that sends the byte count backwards.
import { describe, expect, it, vi } from 'vitest';

import {
  RATE_STALL_MS,
  RATE_WARMUP_MS,
  combineEstimates,
  createRateBook,
  createRateTracker,
  createTicker,
  durationWordsOf,
  sayDuration,
  type RateEstimate,
} from '@brftech/filex-core/src/lib/transferRate';

const MB = 1_000_000;
/** 10 MB/s, in bytes per millisecond. */
const TEN_MB_S = 10_000;

/** A steady 10 MB/s, one reading every `every` ms, from 0 to `until` ms. */
function steady(until: number, every = 500) {
  const tr = createRateTracker();
  for (let t = 0; t <= until; t += every) tr.push(t, t * TEN_MB_S);
  return tr;
}

describe('the speed of a steady transfer', () => {
  it('is the speed it goes at, and the time left is what is left at it', () => {
    const e = steady(10_000).estimate(10_000, 200 * MB);
    expect(e.state).toBe('moving');
    expect(e.rate).toBeCloseTo(10 * MB, -3);
    expect(e.etaSeconds).toBeCloseTo(10, 5);
    expect(e.averageRate).toBeCloseTo(10 * MB, -3);
    expect(e.elapsedMs).toBe(10_000);
  });

  it('counts the time left down between two readings', () => {
    const tr = steady(10_000);
    // No new reading for 2 s (a chunk is out): the time left still moves.
    expect(tr.estimate(12_000, 200 * MB).etaSeconds).toBeCloseTo(8, 5);
  });

  it('says it is still measuring for the first seconds, not a guess', () => {
    const tr = steady(RATE_WARMUP_MS - 1000);
    const e = tr.estimate(RATE_WARMUP_MS - 1000, 200 * MB);
    expect(e.state).toBe('estimating');
    expect(e.rate).toBeNull();
    expect(e.etaSeconds).toBeNull();
    expect(e.averageRate).toBeNull();
  });

  it('has nothing to say before its first reading', () => {
    const e = createRateTracker().estimate(5_000, 100);
    expect(e).toMatchObject({ state: 'estimating', rate: null, etaSeconds: null, bytes: 0 });
  });
});

describe('an upload that goes in 8 MB chunks', () => {
  // Each chunk goes out at 10 MB/s (the browser reports every 100 ms), then
  // waits 400 ms for filex to answer it: 8 MB per 1.2 s, 6.67 MB/s on average.
  // Measured up to "now", that speed fell to nothing in every wait and jumped
  // at every chunk.
  const CHUNK = 8 * MB;
  const TOTAL = 400 * MB;
  const AVERAGE = (CHUNK * 1000) / 1200;

  function readings(): Array<[number, number]> {
    const out: Array<[number, number]> = [[0, 0]];
    for (let t = 0, sent = 0; sent < TOTAL; t += 1200, sent += CHUNK) {
      for (let k = 1; k <= 8; k++) out.push([t + k * 100, sent + (CHUNK * k) / 8]);
    }
    return out;
  }

  it('reads one steady speed, not a saw-tooth', () => {
    const tr = createRateTracker();
    const events = readings();
    let i = 0;
    const seen: number[] = [];
    for (let now = 0; now < 40_000; now += 100) {
      while (i < events.length && events[i][0] <= now) tr.push(...events[i++]);
      const e = tr.estimate(now, TOTAL);
      if (now < 5_000) continue;
      expect(e.state, `at ${now} ms`).toBe('moving');
      seen.push((e.rate ?? 0) / AVERAGE);
    }
    expect(Math.min(...seen), 'never far below the real average').toBeGreaterThan(0.9);
    expect(Math.max(...seen), 'never far above it').toBeLessThan(1.15);
  });

  it('has a time left that only goes down', () => {
    const tr = createRateTracker();
    const events = readings();
    let i = 0;
    let before: number | null = null;
    for (let now = 0; now < 40_000; now += 1000) {
      while (i < events.length && events[i][0] <= now) tr.push(...events[i++]);
      if (now < 5_000) continue;
      const eta = tr.estimate(now, TOTAL).etaSeconds;
      expect(eta).not.toBeNull();
      if (before !== null) expect(eta!, `at ${now} ms`).toBeLessThanOrEqual(before);
      before = eta;
    }
  });
});

describe('a transfer that stops moving', () => {
  it('is stalled - never "0 B/s", never an endless time left', () => {
    const tr = steady(10_000);
    expect(tr.estimate(10_000 + RATE_STALL_MS - 1000, 200 * MB).state).toBe('moving');
    for (const quiet of [RATE_STALL_MS + 1, 60_000, 3_600_000]) {
      const e = tr.estimate(10_000 + quiet, 200 * MB);
      expect(e.state).toBe('stalled');
      expect(e.rate).toBeNull();
      expect(e.etaSeconds).toBeNull();
    }
  });

  it('is stalled when it never moved at all', () => {
    const tr = createRateTracker();
    tr.push(0, 0);
    expect(tr.estimate(RATE_STALL_MS + 1, 100 * MB).state).toBe('stalled');
  });

  it('measures afresh when it moves again, not across the pause', () => {
    const tr = steady(10_000);
    // 20 s of nothing, then 10 MB/s again.
    for (let k = 1; k <= 4; k++) tr.push(30_000 + k * 500, 100 * MB + k * 5 * MB);
    const e = tr.estimate(32_000, 400 * MB);
    expect(e.state).toBe('moving');
    // Measured across the 20 s pause this read ~0.4 MB/s and a time left of
    // ten minutes for the next 10 s.
    expect(e.rate).toBeCloseTo(10 * MB, -3);
    expect(e.etaSeconds).toBeCloseTo(28, 5);
  });

  it('follows a transfer that reports slowly, without calling every gap a stall', () => {
    // An object store's part every 8 s: 5 MB at 0.625 MB/s.
    const tr = createRateTracker();
    for (let k = 0; k <= 6; k++) tr.push(k * 8_000, k * 5 * MB);
    const e = tr.estimate(6 * 8_000 + 7_000, 100 * MB);
    expect(e.state).toBe('moving');
    expect(e.rate).toBeCloseTo(0.625 * MB, -3);
  });
});

describe('a count that goes back', () => {
  it('starts the measurement again instead of a negative speed', () => {
    const tr = steady(6_000);
    tr.push(6_500, 50 * MB); // a chunk's unacknowledged part, lost to a retry
    const e = tr.estimate(6_500, 200 * MB);
    expect(e.state).toBe('estimating');
    expect(e.rate).toBeNull();
    for (let k = 1; k <= 3; k++) tr.push(6_500 + k * 500, 50 * MB + k * 5 * MB);
    const after = tr.estimate(8_000, 200 * MB);
    expect(after.state).toBe('moving');
    expect(after.rate).toBeGreaterThan(0);
  });
});

describe('a total that is not known', () => {
  it('has a speed but no time left', () => {
    for (const total of [0, -1, Number.NaN]) {
      const e = steady(10_000).estimate(10_000, total);
      expect(e.state).toBe('moving');
      expect(e.rate).toBeCloseTo(10 * MB, -3);
      expect(e.etaSeconds).toBeNull();
      expect(e.total).toBe(0);
    }
  });

  it('is nothing left once every byte is in', () => {
    const e = steady(10_000).estimate(10_000, 100 * MB);
    expect(e.etaSeconds).toBe(0);
  });
});

describe('RateBook', () => {
  it('gives a new phase a new measurement', () => {
    let now = 0;
    const book = createRateBook(() => now);
    for (; now <= 10_000; now += 1000) book.push('u1', 'transfer', now * TEN_MB_S);
    now = 10_000;
    expect(book.estimate('u1', 400 * MB)?.rate).toBeCloseTo(10 * MB, -3);
    // The bytes reached filex; the server now writes them into its storage.
    book.push('u1', 'saving', 0);
    const saving = book.estimate('u1', 400 * MB)!;
    expect(saving.state).toBe('estimating');
    expect(saving.elapsedMs).toBe(0);
    expect(saving.bytes).toBe(0);
  });

  it('forgets what it is no longer asked to keep', () => {
    const book = createRateBook(() => 0);
    book.push('a', 'transfer', 1);
    book.push('b', 'transfer', 1);
    book.keep(['b']);
    expect(book.estimate('a', 10)).toBeNull();
    expect(book.estimate('b', 10)).not.toBeNull();
  });
});

describe('combineEstimates', () => {
  const row = (over: Partial<RateEstimate>): RateEstimate => ({
    state: 'moving', rate: 5 * MB, etaSeconds: 10, averageRate: null, elapsedMs: 10_000, bytes: 50 * MB, total: 100 * MB, ...over,
  });

  it('is what is left of everything over every speed together', () => {
    expect(combineEstimates([row({}), row({})])).toEqual({ state: 'moving', rate: 10 * MB, etaSeconds: 10 });
  });

  it('counts the files still waiting their turn', () => {
    expect(combineEstimates([row({}), row({})], 100 * MB)?.etaSeconds).toBeCloseTo(20, 5);
  });

  it('has no time left while a total is not known', () => {
    expect(combineEstimates([row({}), row({ total: 0, etaSeconds: null })])?.etaSeconds).toBeNull();
  });

  it('says stalled or measuring when nothing moves', () => {
    const still = row({ state: 'stalled', rate: null, etaSeconds: null });
    expect(combineEstimates([still])?.state).toBe('stalled');
    expect(combineEstimates([still, row({ state: 'estimating', rate: null, etaSeconds: null })])?.state).toBe('estimating');
    expect(combineEstimates([])).toBeNull();
  });
});

describe('sayDuration', () => {
  const words = {
    seconds: (n: number) => `${n} sec`,
    minutes: (n: number) => `${n} min`,
    hours: (h: number, m: number) => (m > 0 ? `${h} h ${m} min` : `${h} h`),
  };

  it('rounds a time left up, in steps that do not flicker', () => {
    expect(sayDuration(0.4, words)).toBe('5 sec');
    expect(sayDuration(31, words)).toBe('35 sec');
    expect(sayDuration(54.5, words)).toBe('1 min');
    expect(sayDuration(61, words)).toBe('2 min');
    expect(sayDuration(3599, words)).toBe('1 h');
    expect(sayDuration(3700, words)).toBe('1 h 2 min');
    expect(sayDuration(Number.POSITIVE_INFINITY, words), 'never "Infinity"').toBe('5 sec');
  });

  it('rounds a time gone by to the nearest', () => {
    expect(sayDuration(7.2, words, { nearest: true })).toBe('7 sec');
    expect(sayDuration(0.2, words, { nearest: true })).toBe('1 sec');
    expect(sayDuration(89, words, { nearest: true })).toBe('1 min');
    expect(sayDuration(7260, words, { nearest: true })).toBe('2 h 1 min');
  });
});

describe('durationWordsOf: the keys of a surface, said by its own t', () => {
  it('reads every key with the values its catalogue writes', () => {
    const asked: Array<[string, Record<string, number>]> = [];
    const t = (key: string, vars: Record<string, number>) => {
      asked.push([key, vars]);
      return key;
    };
    const words = durationWordsOf(t, { seconds: 's', minutes: 'm', hours: 'h', hoursMinutes: 'hm' });
    expect([words.seconds(5), words.minutes(3), words.hours(2, 0), words.hours(2, 7)]).toEqual(['s', 'm', 'h', 'hm']);
    expect(asked).toEqual([
      ['s', { n: 5 }],
      ['m', { n: 3 }],
      ['h', { h: 2 }],
      ['hm', { h: 2, m: 7 }],
    ]);
  });
});

describe('createTicker: a clock only while something is measured', () => {
  it('starts once, stops, and holds no timer when idle', () => {
    vi.useFakeTimers();
    try {
      let ticks = 0;
      const ticker = createTicker(() => (ticks += 1), 1000);
      ticker.set(false);
      vi.advanceTimersByTime(3000);
      expect(ticks, 'idle: no clock').toBe(0);
      ticker.set(true);
      ticker.set(true);
      vi.advanceTimersByTime(3000);
      expect(ticks, 'one clock, however often it is asked for').toBe(3);
      ticker.set(false);
      vi.advanceTimersByTime(3000);
      expect(ticks).toBe(3);
      ticker.set(true);
      ticker.stop();
      vi.advanceTimersByTime(3000);
      expect(ticks, 'stop is the surface going away').toBe(3);
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
});
