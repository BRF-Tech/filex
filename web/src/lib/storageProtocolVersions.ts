/**
 * Versions of files overwritten over SFTP, FTPS and NFS (GitHub #213): a
 * switch of the storage, in its config map under one key the server names too
 * (backend storage.ProtocolVersionsKey). Absent is off, so a storage from
 * before the switch goes on as it did.
 */
export const PROTOCOL_VERSIONS_KEY = 'protocol_versions';

/** Whether a stored config turns it on: only the value true does. */
export function protocolVersionsOf(config: Record<string, unknown> | null | undefined): boolean {
  return config?.[PROTOCOL_VERSIONS_KEY] === true;
}

/** The config to save: `on` writes the key, off leaves it out. */
export function withProtocolVersions(config: Record<string, unknown>, on: boolean): Record<string, unknown> {
  const out = { ...config };
  delete out[PROTOCOL_VERSIONS_KEY];
  if (on) out[PROTOCOL_VERSIONS_KEY] = true;
  return out;
}
