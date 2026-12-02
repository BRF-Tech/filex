// #371 - single sign-on from a framed sign-in page (lib/ssoPopup): the window
// of its own, the done page's signal (believed from filex's own origin only),
// the poll that covers a cut signal, the blocked window and the browser that
// keeps the frame's sign-in apart.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  SSO_CHANNEL,
  SSO_POPUP_FEATURES,
  SSO_POPUP_NAME,
  createSsoPopup,
  isSsoSignal,
  listenForSsoSignal,
  ssoDonePath,
  type SsoPopupPhase,
} from '@/lib/ssoPopup';

const OWN = window.location.origin;

describe('the done page and its signal', () => {
  it('lives under the base path the server published', () => {
    expect(ssoDonePath('')).toBe('/api/auth/oidc/done');
    expect(ssoDonePath('/filex')).toBe('/filex/api/auth/oidc/done');
  });

  it('is believed only from this origin, and only in its own shape', () => {
    const data = { type: 'filex-sso', ok: true };
    expect(isSsoSignal({ origin: OWN, data }, OWN)).toBe(true);
    expect(isSsoSignal({ origin: 'https://evil.example', data }, OWN)).toBe(false);
    expect(isSsoSignal({ origin: `${OWN}.evil.example`, data }, OWN)).toBe(false);
    expect(isSsoSignal({ origin: 'null', data }, 'null')).toBe(false);
    expect(isSsoSignal({ origin: OWN, data: { type: 'other' } }, OWN)).toBe(false);
    expect(isSsoSignal({ origin: OWN, data: 'filex-sso' }, OWN)).toBe(false);
    expect(isSsoSignal({ origin: OWN, data: null }, OWN)).toBe(false);
  });

  it('is heard as a message and on the broadcast channel, and no longer once stopped', async () => {
    const heard: boolean[] = [];
    const stop = listenForSsoSignal((ok) => heard.push(ok));
    window.dispatchEvent(new MessageEvent('message', { origin: 'https://evil.example', data: { type: 'filex-sso', ok: true } }));
    window.dispatchEvent(new MessageEvent('message', { origin: OWN, data: { type: 'filex-sso', ok: true } }));
    expect(heard).toEqual([true]);
    if (typeof BroadcastChannel === 'function') {
      const ch = new BroadcastChannel(SSO_CHANNEL);
      ch.postMessage({ type: 'filex-sso', ok: false });
      await new Promise((r) => setTimeout(r, 20));
      ch.close();
      expect(heard).toEqual([true, false]);
    }
    stop();
    window.dispatchEvent(new MessageEvent('message', { origin: OWN, data: { type: 'filex-sso', ok: true } }));
    expect(heard.filter(Boolean)).toHaveLength(1);
  });
});

describe('one wait for a sign-in window', () => {
  let phases: SsoPopupPhase[];
  let session: boolean;
  let onSession: ReturnType<typeof vi.fn>;
  let open: ReturnType<typeof vi.fn>;

  function make(opened: Window | null) {
    open = vi.fn(() => opened);
    const win = Object.assign(Object.create(window), {
      open,
      addEventListener: window.addEventListener.bind(window),
      removeEventListener: window.removeEventListener.bind(window),
      location: window.location,
      BroadcastChannel: undefined,
    }) as Window;
    return createSsoPopup({
      win,
      hasSession: async () => session,
      onSession,
      onPhase: (p) => phases.push(p),
      pollMs: 2000,
      waitMs: 60_000,
      apartChecks: 2,
      apartGapMs: 500,
    });
  }

  beforeEach(() => {
    vi.useFakeTimers();
    phases = [];
    session = false;
    onSession = vi.fn();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('opens a top-level window by name and waits for it', () => {
    const p = make({} as Window);
    p.start('/api/auth/oidc/start?return_to=x');
    expect(open).toHaveBeenCalledWith('/api/auth/oidc/start?return_to=x', SSO_POPUP_NAME, SSO_POPUP_FEATURES);
    expect(phases).toEqual(['waiting']);
    p.stop();
  });

  it('says the window was blocked, and keeps waiting (the link opens the same sign-in)', async () => {
    const p = make(null);
    p.start('/start');
    expect(phases).toEqual(['blocked']);
    session = true;
    await vi.advanceTimersByTimeAsync(2000);
    expect(onSession).toHaveBeenCalledTimes(1);
    p.stop();
  });

  it('continues once the session is there, found by the poll alone (the signal may be cut)', async () => {
    const p = make({} as Window);
    p.start('/start');
    await vi.advanceTimersByTimeAsync(4000);
    expect(onSession).not.toHaveBeenCalled();
    session = true;
    await vi.advanceTimersByTimeAsync(2000);
    expect(onSession).toHaveBeenCalledTimes(1);
    // Once: the poll stops with it.
    await vi.advanceTimersByTimeAsync(10_000);
    expect(onSession).toHaveBeenCalledTimes(1);
  });

  it('looks at once when the window says it signed in', async () => {
    const p = make({} as Window);
    p.start('/start');
    session = true;
    window.dispatchEvent(new MessageEvent('message', { origin: OWN, data: { type: 'filex-sso', ok: true } }));
    await vi.advanceTimersByTimeAsync(0);
    expect(onSession).toHaveBeenCalledTimes(1);
    p.stop();
  });

  it('a signal from another origin is not heard', async () => {
    const p = make({} as Window);
    p.start('/start');
    session = false;
    window.dispatchEvent(new MessageEvent('message', { origin: 'https://evil.example', data: { type: 'filex-sso', ok: true } }));
    await vi.advanceTimersByTimeAsync(5000);
    expect(phases).toEqual(['waiting']);
    p.stop();
  });

  it('says the browser keeps the frame apart when the window signed in and no session shows here', async () => {
    const p = make({} as Window);
    p.start('/start');
    window.dispatchEvent(new MessageEvent('message', { origin: OWN, data: { type: 'filex-sso', ok: true } }));
    await vi.advanceTimersByTimeAsync(1500);
    expect(phases).toEqual(['waiting', 'apart']);
    expect(onSession).not.toHaveBeenCalled();
    p.stop();
  });

  it('gives up after its time, and a new start waits again', async () => {
    const p = make({} as Window);
    p.start('/start');
    await vi.advanceTimersByTimeAsync(60_000);
    expect(phases).toEqual(['waiting', 'expired']);
    session = true;
    await vi.advanceTimersByTimeAsync(4000);
    expect(onSession).not.toHaveBeenCalled();
    p.start('/start');
    await vi.advanceTimersByTimeAsync(2000);
    expect(onSession).toHaveBeenCalledTimes(1);
  });

  it('stops looking when the page is left', async () => {
    const p = make({} as Window);
    p.start('/start');
    p.stop();
    session = true;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(onSession).not.toHaveBeenCalled();
  });
});
