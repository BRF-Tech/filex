// public/nav-sw.js: how the service worker answers a page being opened. Run as
// a worker runs it, with a cache and a network of the test's own.
//
// What it is for: the generated worker answered every page from its precache
// first, so after filex was updated a reload showed the version before, over
// and over, until every tab had been closed.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';

const SOURCE = readFileSync(path.resolve(__dirname, '../../public/nav-sw.js'), 'utf8');
const KEPT = { from: 'kept', status: 200 };

interface World {
  open: (init?: { mode?: string; method?: string }) => { answer: Promise<unknown> | null; others: boolean };
  fire: (type: string) => Promise<void>;
  skipWaiting: ReturnType<typeof vi.fn>;
  matched: string[];
}

function boot(network: () => Promise<unknown>, o: { kept?: boolean; marks?: Set<string> } = {}): World {
  const listeners: Record<string, (e: unknown) => void> = {};
  const matched: string[] = [];
  const marks = o.marks ?? new Set<string>();
  const skipWaiting = vi.fn(async () => {});
  const self = {
    location: { href: 'https://files.example/filex/admin/sw.js' },
    addEventListener: (t: string, fn: (e: unknown) => void) => (listeners[t] = fn),
    skipWaiting,
  };
  const caches = {
    match: async (url: string) => {
      matched.push(url);
      return o.kept === false ? undefined : KEPT;
    },
    has: async (name: string) => marks.has(name),
    open: async (name: string) => void marks.add(name),
  };
  new Function('self', 'caches', 'fetch', SOURCE)(self, caches, network);
  return {
    matched,
    skipWaiting,
    open(init = {}) {
      let answer: Promise<unknown> | null = null;
      let others = true;
      listeners.fetch({
        request: { mode: 'navigate', method: 'GET', ...init },
        respondWith: (p: Promise<unknown>) => (answer = p),
        stopImmediatePropagation: () => (others = false),
      });
      return { answer, others };
    },
    async fire(type) {
      let done: Promise<unknown> = Promise.resolve();
      listeners[type]({ waitUntil: (p: Promise<unknown>) => (done = p) });
      await done;
    },
  };
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe('a page', () => {
  it('is the server\'s, and the precache listener behind this one is not asked', async () => {
    const fresh = { from: 'server', status: 200 };
    const w = boot(async () => fresh);
    const { answer, others } = w.open();
    expect(others).toBe(false);
    expect(await answer).toBe(fresh);
    expect(w.matched).toEqual([]);
  });

  it('is the kept one with no connection, and when only the proxy answers', async () => {
    expect(await boot(() => Promise.reject(new TypeError('offline'))).open().answer).toBe(KEPT);
    for (const status of [502, 503, 504, 521, 530]) {
      const w = boot(async () => ({ status }));
      expect(await w.open().answer, String(status)).toBe(KEPT);
      // Beside the worker's own address, whatever the base path.
      expect(w.matched).toEqual(['https://files.example/filex/admin/index.html']);
    }
  });

  it('is what the server said when it did answer, a refusal or a redirect included', async () => {
    for (const status of [0, 302, 403, 404, 500]) {
      const said = { status };
      expect(await boot(async () => said).open().answer, String(status)).toBe(said);
    }
  });

  it('is the kept one when the server is silent, and waits when there is none', async () => {
    const silent = new Promise(() => {});
    const w = boot(() => silent).open().answer!;
    await vi.advanceTimersByTimeAsync(5_000);
    expect(await w).toBe(KEPT);

    let late: (v: unknown) => void = () => {};
    const none = boot(() => new Promise((r) => (late = r)), { kept: false }).open().answer!;
    await vi.advanceTimersByTimeAsync(20_000);
    const said = { status: 200 };
    late(said);
    expect(await none).toBe(said);
  });

  it('with nothing kept fails as it would without a worker', async () => {
    const err = new TypeError('offline');
    await expect(boot(() => Promise.reject(err), { kept: false }).open().answer).rejects.toBe(err);
  });
});

it('everything that is not a page is left to the precache', () => {
  const { answer, others } = boot(async () => ({})).open({ mode: 'cors' });
  expect(answer).toBeNull();
  expect(others).toBe(true);
});

describe('a new worker', () => {
  // Behind a worker from before this file a reload brings the old filex back
  // for as long as the new one waits; behind one that has it, waiting costs
  // nothing and leaves open pages the files they were built with.
  it('takes over from one that answered pages from its cache, and waits behind its own kind', async () => {
    const marks = new Set<string>();
    const first = boot(async () => ({}), { marks });
    await first.fire('install');
    expect(first.skipWaiting).toHaveBeenCalledTimes(1);
    await first.fire('activate');
    const next = boot(async () => ({}), { marks });
    await next.fire('install');
    expect(next.skipWaiting).not.toHaveBeenCalled();
  });
});
