import { splitList, type PluginField } from '@brftech/filex-core';

/**
 * Stored app settings are strings on the wire (docs/APP-PLUGINS-API.md) and
 * the controls hold TYPED values: these two are the one conversion, for the
 * operator's settings and a tenant's alike.
 *
 * ⚠ Without the first a stored `"true"` arrives at a `bool` as a string, and
 * the toggle drew itself off for a setting that was on; a `multi` select read
 * its whole answer as one unknown option.
 */
export function settingFromWire(f: PluginField, v: string): unknown {
  if (f.type === 'bool') return v === 'true' || v === '1';
  // ⚠ Through the shared splitter (core lib/listInput), so a value typed with
  // an Arabic "،" or a fullwidth "，" still splits.
  if (f.type === 'select' && f.multi === true) return splitList(v);
  return v;
}

/** ⚠ A list is joined EXPLICITLY: `String([...])` giving "a,b" is an accident. */
export function settingToWire(v: unknown): string {
  if (v === undefined || v === null) return '';
  return Array.isArray(v) ? v.join(',') : String(v);
}
