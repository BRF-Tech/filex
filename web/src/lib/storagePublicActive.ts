/**
 * A public storage's pages and scripts on the dedicated S3 address (PR #187;
 * the maintainer's decision of 2026-12-17, task #506). The switch lives in the
 * storage's config map, beside the scan settings, under one key the server
 * names too (backend storage.PublicActiveContentKey). The storage page and the
 * new-storage form keep it in a switch of their own and put it in the config
 * they save with these two, so a driver change that rebuilds the config does
 * not lose it and a storage that is not public never sends it.
 */
export const PUBLIC_ACTIVE_CONTENT_KEY = 'public_active_content';

/** Whether a stored config turns it on: only the value true does. */
export function publicActiveOf(config: Record<string, unknown> | null | undefined): boolean {
  return config?.[PUBLIC_ACTIVE_CONTENT_KEY] === true;
}

/**
 * The config to save: `on` writes the key, off leaves it out, and a storage
 * that is not public never carries it (the server drops it there anyway).
 */
export function withPublicActive(
  config: Record<string, unknown>,
  isPublic: boolean,
  on: boolean,
): Record<string, unknown> {
  const out = { ...config };
  delete out[PUBLIC_ACTIVE_CONTENT_KEY];
  if (isPublic && on) out[PUBLIC_ACTIVE_CONTENT_KEY] = true;
  return out;
}
