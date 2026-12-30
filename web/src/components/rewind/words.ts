/** The look of a rewind's words, shared by its table, its tiles and its list. */
import type { Rewind, RewindResult, RewindState, RewindStatus } from '@/api/rewind';

type Tone = 'brand' | 'emerald' | 'rose' | 'amber' | 'sky' | 'zinc' | 'violet';

export const STATUSES: readonly RewindStatus[] = ['restore', 'from_trash', 'created', 'conflict', 'uncertain', 'impossible', 'skipped'];

export const STATUS_TONE: Record<RewindStatus, Tone> = {
  restore: 'emerald',
  from_trash: 'sky',
  created: 'violet',
  conflict: 'amber',
  uncertain: 'amber',
  impossible: 'rose',
  skipped: 'zinc',
};

export const STATE_TONE: Record<RewindState, Tone> = {
  preparing: 'sky',
  ready: 'brand',
  running: 'sky',
  stopped: 'amber',
  done: 'emerald',
  failed: 'rose',
};

export const RESULT_TONE: Record<RewindResult, Tone> = {
  pending: 'zinc',
  started: 'sky',
  done: 'emerald',
  skipped: 'amber',
  failed: 'rose',
};

/** `main://Reports`, or `main://` for the whole storage. */
export function placeOf(r: Pick<Rewind, 'storage_name' | 'path'>): string {
  return `${r.storage_name}://${r.path.replace(/^\/+/, '')}`;
}
