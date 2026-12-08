// useLookIcons — the pictures of folder appearances (lib/folderLook).
//
// An icon is served by filex behind the same sign-in as every call
// (`/api/folder-looks/emblems/<name>.svg`, `/api/folder-looks/icons/<tenant>/
// <sha>.svg`), so, like a thumbnail (useThumbs), it is fetched through the
// API's own auth and handed to the views as an object URL they paint as a
// CSS mask. A plain `url(/api/...)` would resolve against the host page in an
// embed and could not carry the bearer header a proxied host needs.
//
// Few pictures, many folders: one request per picture however many folders
// name it, and a small cache (the same emblem on a hundred folders is one
// entry).

import { shallowReactive, toRaw } from 'vue';
import { underApiBase } from '../lib/appBase';

interface LookApiSlice {
  authHeaders: (extra?: Record<string, string>) => Promise<Record<string, string>>;
  credentialsMode: () => RequestCredentials;
}

const MAX_CACHED = 200;
/** The server refuses an upload over 16 KiB; a larger answer is not one. */
const MAX_BYTES = 64 * 1024;

export function useLookIcons(apiBase: string | undefined, api: LookApiSlice) {
  const cache = shallowReactive(new Map<string, string>());
  const failed = new Set<string>();
  const pending = new Set<string>();

  /** Reactive per picture: the object URL, or null (not yet, or it failed),
   *  starting the fetch on first sight. */
  function maskOf(url: string): string | null {
    if (!url) return null;
    const got = cache.get(url);
    if (got) return got;
    if (!failed.has(url) && !pending.has(url)) void load(url);
    return null;
  }

  async function load(url: string): Promise<void> {
    pending.add(url);
    try {
      const res = await fetch(underApiBase(apiBase, url), {
        headers: await api.authHeaders({ Accept: 'image/svg+xml' }),
        credentials: api.credentialsMode(),
      });
      if (!res.ok) throw new Error(String(res.status));
      const ct = res.headers.get('Content-Type') ?? '';
      if (!ct.startsWith('image/svg+xml')) throw new Error('not an svg');
      const body = await res.blob();
      if (body.size === 0 || body.size > MAX_BYTES) throw new Error('size');
      const raw = toRaw(cache);
      if (raw.size >= MAX_CACHED) {
        // The oldest goes without a word to a tile that may still show it:
        // a painted mask outlives its revoked URL, and a tile drawn later
        // asks again, once.
        const oldest = raw.keys().next().value;
        if (oldest !== undefined) {
          const old = raw.get(oldest);
          if (old) URL.revokeObjectURL(old);
          raw.delete(oldest);
        }
      }
      cache.set(url, URL.createObjectURL(new Blob([body], { type: 'image/svg+xml' })));
    } catch {
      failed.add(url);
    } finally {
      pending.delete(url);
    }
  }

  return { maskOf };
}
