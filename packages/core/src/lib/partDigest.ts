/**
 * What an upload declares about its bytes (docs/UPLOADS.md, "Checksums"): the
 * SHA-256 of the bytes that go on the wire, which the server compares before
 * anything is replaced. For an end-to-end encrypted file those are the sealed
 * bytes; the plain content is never hashed for the server.
 */

/** The largest one-request file read into memory to be hashed. Larger ones go
 *  in parts, each with its own digest. */
export const HASHED_FILE_MAX = 16 * 1024 * 1024;

/** Whether this page can hash at all: Web Crypto is there over https and on
 *  localhost only. */
export function canDigest(): boolean {
  return !!globalThis.crypto?.subtle;
}

/**
 * "sha256:<hex>" of the bytes, or '' where the browser has no Web Crypto (a
 * page opened over plain http): the upload then goes without a declaration.
 */
export async function declaredDigest(bytes: Blob): Promise<string> {
  const subtle = globalThis.crypto?.subtle;
  if (!subtle) return '';
  try {
    const sum = new Uint8Array(await subtle.digest('SHA-256', await bytes.arrayBuffer()));
    return 'sha256:' + Array.from(sum, (b) => b.toString(16).padStart(2, '0')).join('');
  } catch {
    return '';
  }
}

/** The part's address, with what is declared about its bytes. */
export function withDigest(url: string, digest: string): string {
  return digest ? `${url}${url.includes('?') ? '&' : '?'}hash=${digest}` : url;
}
