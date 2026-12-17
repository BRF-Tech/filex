// A public storage's pages on the S3 address (task #506): the switch lives in
// the storage's config under the key the server reads, only the value true
// turns it on, and a storage that is not public never sends it.
import { describe, expect, it } from 'vitest';

import { PUBLIC_ACTIVE_CONTENT_KEY, publicActiveOf, withPublicActive } from '@/lib/storagePublicActive';

describe('storagePublicActive', () => {
  it('names the key the server reads', () => {
    expect(PUBLIC_ACTIVE_CONTENT_KEY).toBe('public_active_content');
  });

  it('reads only true as on', () => {
    expect(publicActiveOf(undefined)).toBe(false);
    expect(publicActiveOf({})).toBe(false);
    expect(publicActiveOf({ public_active_content: 'true' })).toBe(false);
    expect(publicActiveOf({ public_active_content: 1 })).toBe(false);
    expect(publicActiveOf({ public_active_content: true })).toBe(true);
  });

  it('writes it only for a public storage with it on, and keeps the rest', () => {
    const cfg = { path: '/srv/dersler', public_active_content: true };
    expect(withPublicActive(cfg, true, true)).toEqual({ path: '/srv/dersler', public_active_content: true });
    expect(withPublicActive(cfg, true, false)).toEqual({ path: '/srv/dersler' });
    expect(withPublicActive(cfg, false, true)).toEqual({ path: '/srv/dersler' });
    expect(cfg).toEqual({ path: '/srv/dersler', public_active_content: true });
  });
});
