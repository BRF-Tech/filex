/**
 * shareAppApi - an app's viewer on a share link (filex 0.63).
 *
 * The share page (`/s/<token>`) opens the shared file in a viewer the
 * administrator let run on links (Admin → Apps → the app → "Run on share
 * links"). The viewer is the same AppFrame the explorer opens, handed this
 * instead of the signed-in FileApi: three of its doors, each under the link's
 * own address (backend handlers/public_app.go), and nothing else.
 *
 *   GET  …/s/{token}/viewers                   which viewers may open what
 *   GET  …/s/{token}/app/{plugin}/{view}/read  the file (`file.read`)
 *   POST …/s/{token}/app/{plugin}/{view}/call  the module (`engine.call`)
 *
 * ⚠⚠ The PIN is the unlock cookie THIS page holds, sent with these requests
 * (same origin). The app's frame is sandboxed with no network and no cookie
 * of its own (the WebKit lesson, #634): it reaches the doors only through
 * this page's bridge, and a stream it plays carries its own token in its
 * address and reads no cookie.
 *
 * A page visit has its own random id (`visit`): the server keeps a visit's
 * stream sessions apart from another visitor's of the same link.
 */
import { BridgeFailure } from './appBridge';
import type { PublicRoot } from '../composables/usePublicLink';
import type { OpenRule, PluginViewRow } from '../types/Plugins';

/** `GET …/s/{token}/viewers`. */
export interface ShareViewers {
  views: PluginViewRow[];
  open_rules?: Record<string, OpenRule>;
}

/** What AppFrame asks of its api on a share link. */
export interface ShareAppApi {
  viewers(): Promise<ShareViewers>;
  appUIUrl(url: string): string;
  pluginUIRead(plugin: string, view: string, path: string): Promise<Response>;
  pluginUICall(plugin: string, view: string, body: { method: string; params?: unknown; paths: string[] }): Promise<{ result: unknown }>;
}

export interface ShareAppApiOptions {
  /** API origin; empty = same origin. */
  base?: string;
  /** The visitor's language, sent as `Accept-Language`. */
  locale: () => string;
  fetchImpl?: typeof fetch;
  /** The visit's id; a fresh one when absent. */
  visit?: string;
}

/** A page visit's id: 24 random bytes, base64url (the server's visitRe). */
export function newVisitId(): string {
  const b = new Uint8Array(24);
  crypto.getRandomValues(b);
  let s = '';
  for (const x of b) s += String.fromCharCode(x);
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

/**
 * A refused answer as the interface is told it: what kind of refusal, never
 * the server's detail. The app's own error (`plugin_error`) is the app's
 * words and goes back to it.
 */
async function refusal(res: Response): Promise<BridgeFailure> {
  let body: { error?: string; message?: string } = {};
  try {
    body = (await res.json()) as typeof body;
  } catch {
    /* no body */
  }
  const code = body.error ?? '';
  switch (res.status) {
    case 400:
      return new BridgeFailure('invalid', 'the request was not understood');
    case 401:
      return new BridgeFailure('unavailable', 'the link asks for its PIN again');
    case 403:
      return code === 'not_granted'
        ? new BridgeFailure('not_granted', 'this app was not granted files:read')
        : new BridgeFailure('unavailable', 'not on this link');
    case 404:
      return new BridgeFailure(code === 'unsupported' ? 'unavailable' : 'not_found', 'not on this link');
    case 410:
      return new BridgeFailure('unavailable', 'this link has ended');
    case 503:
      return new BridgeFailure('failed', code === 'busy' ? 'busy, try again' : 'not available now');
    case 504:
      return new BridgeFailure('failed', 'the app did not answer in time');
    default:
      return new BridgeFailure('failed', code === 'plugin_error' && body.message ? body.message : 'the call failed');
  }
}

/** The api a viewer on the link at `url` (usePublicLink shareRoot) is given. */
export function shareAppApi(url: PublicRoot, opts: ShareAppApiOptions): ShareAppApi {
  const doFetch = (...args: Parameters<typeof fetch>) => (opts.fetchImpl ?? fetch)(...args);
  const visit = opts.visit ?? newVisitId();
  const origin = (opts.base ?? '').replace(/\/+$/, '');
  const app = (plugin: string, view: string, tail: string) =>
    url(`/app/${encodeURIComponent(plugin)}/${encodeURIComponent(view)}/${tail}`);
  const headers = (extra?: Record<string, string>) => ({ 'Accept-Language': opts.locale(), ...(extra ?? {}) });

  return {
    async viewers() {
      try {
        const res = await doFetch(url('/viewers'), { headers: headers(), credentials: 'same-origin', cache: 'no-store' });
        if (!res.ok) return { views: [] };
        const body = (await res.json()) as ShareViewers;
        return { views: Array.isArray(body.views) ? body.views : [], ...(body.open_rules ? { open_rules: body.open_rules } : {}) };
      } catch {
        // No viewers is the page as it always was.
        return { views: [] };
      }
    },

    appUIUrl(u: string) {
      if (/^https?:\/\//i.test(u)) return u;
      return origin + (u.startsWith('/') ? u : `/${u}`);
    },

    async pluginUIRead(plugin, view, path) {
      const res = await doFetch(`${app(plugin, view, 'read')}?path=${encodeURIComponent(path)}`, {
        headers: headers(),
        credentials: 'same-origin',
        cache: 'no-store',
      });
      if (!res.ok) throw await refusal(res);
      return res;
    },

    async pluginUICall(plugin, view, body) {
      const res = await doFetch(app(plugin, view, 'call'), {
        method: 'POST',
        headers: headers({ 'Content-Type': 'application/json' }),
        credentials: 'same-origin',
        cache: 'no-store',
        body: JSON.stringify({ method: body.method, params: body.params, path: body.paths[0] ?? '', visit }),
      });
      if (!res.ok) throw await refusal(res);
      return (await res.json()) as { result: unknown };
    },
  };
}
