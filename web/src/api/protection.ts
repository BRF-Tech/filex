// koru:k3 — data-protection settings adapter.
//
// Frozen contract (koru wave #1):
//   GET   /api/admin/protection  → ProtectionSettings
//   PATCH /api/admin/protection  → partial {trash_retention_days?, versions_keep_n?,
//                                            share_max_ttl_days?, av_save_scan_window_minutes?,
//                                            av_max_scan_mb?, av_enabled?, av_mode?,
//                                            av_clamd_addr?}
//
// The antivirus block separates STATUS (what the server is doing) from
// SETTINGS (what an admin saved). They can disagree, and the disagreement is
// the point: see ProtectionAntivirus.
//
// The backend half ships in the same wave; when the endpoint is missing
// (older server → 404/405) the Protection view shows an "unsupported" band
// instead of erroring, so the SPA stays deployable ahead of the backend.
import { api } from './client';

export interface ProtectionAntivirus {
  /**
   * STATUS: scanning is switched on AND something is configured to reach
   * (a binary resolved, or a clamd address that parses). This is the badge,
   * NOT the toggle — the toggle is `scan_enabled`, and the two differ exactly
   * when someone has switched scanning on with nothing to reach.
   */
  enabled: boolean;
  /** What would answer a scan: "clamscan" | "clamdscan" | "clamd" | "". */
  binary: string;
  /** How ClamAV is reached in force: "binary" | "daemon" | "" (unavailable). */
  mode?: string;
  /** The clamd address in force; absent in binary mode. */
  address?: string;
  /**
   * A live probe — clamd answered PING, or the executable is still there.
   * ⚠ Separate from `enabled` on purpose: a configured daemon that is down
   * would otherwise render as a green light over a scanner that is passing
   * nothing, which is the failure this whole field exists to make visible.
   * `health` carries the reason when it is false.
   */
  reachable?: boolean;
  health?: string;
  /** clamd's VERSION reply, when it could be asked. */
  version?: string;
  /**
   * The stored antivirus configuration differs from what the running server
   * booted with, i.e. a restart would change behaviour. It goes false by
   * itself after that restart — which is what makes the "takes effect at the
   * next restart" message honest instead of decorative.
   */
  restart_pending?: boolean;
  /**
   * SETTING (writable): the on/off switch, `antivirus.enabled`.
   * ⚠⚠ Deferred — stored at once, in force at the next restart, BOTH
   * directions. Say so in the UI at the moment of the flip.
   */
  scan_enabled?: boolean;
  /** SETTING (writable): `antivirus.mode`. Deferred the same way. */
  scan_mode?: string;
  /** SETTING (writable): `antivirus.clamd_addr`. Deferred the same way. */
  clamd_addr?: string;
  /** The closed set of modes the API accepts, so this form cannot offer one
   *  the API refuses. */
  modes?: string[];
  /**
   * Minutes a save from the built-in text editor waits before its scan is
   * queued; further saves to the same file inside that window are absorbed
   * into that one scan. Editable, unlike `enabled`/`binary` which are env.
   * Absent on older servers — treat undefined as "field not supported".
   */
  save_scan_window_minutes?: number;
  /** Bounds the API enforces. Shipped with the value so this form does not
   *  keep a second copy of them that can drift. */
  save_scan_window_min?: number;
  save_scan_window_max?: number;
  /** Largest file that gets scanned, in MB. Bigger files are skipped, not
   *  failed. Editable; the next file scanned uses the new value. */
  max_scan_mb?: number;
  max_scan_mb_min?: number;
  max_scan_mb_max?: number;
}

export interface ProtectionSettings {
  /** The protection period in days, 0 = off: until it is over nothing deleted
   *  or replaced goes for good. Absent on a server from before it. */
  recovery_days?: number;
  recovery_days_choices?: number[];
  /** Days a soft-deleted node survives in the trash before the purge job
   *  hard-deletes it. Backend floor is 1 (values <= 0 fall back to 30). */
  trash_retention_days: number;
  /** Versions kept per node by the daily cleanup. 0 = unlimited (no cleanup). */
  versions_keep_n: number;
  /** The bounds the API enforces for the three numbers around them, shipped
   *  with the values (absent on a server older than 0.54). A value outside
   *  them is refused with the server's sentence (`message`), which the page
   *  shows under the field - it has no range rule of its own. */
  trash_retention_days_min?: number;
  trash_retention_days_max?: number;
  versions_keep_n_min?: number;
  versions_keep_n_max?: number;
  share_max_ttl_days_min?: number;
  share_max_ttl_days_max?: number;
  /** Longest life a NEW share link may be given, in days. 0 = no ceiling.
   *  Applies to links created from now on — existing links are never touched. */
  share_max_ttl_days: number;
  /** How many existing live links outlive the ceiling (reported only). */
  shares_over_max_ttl: number;
  /** Drafts (issue #71): how many drafts one person may keep, and the bounds
   *  the API enforces. Absent on a server from before drafts. */
  drafts_limit?: number;
  drafts_limit_min?: number;
  drafts_limit_max?: number;
  antivirus: ProtectionAntivirus;
  /** The file check. Absent on a server from before it. */
  file_check?: ProtectionFileCheck;
}

/** The check that reads stored files again and compares them with their
 *  recorded SHA-256: its settings, its latest pass and what it found. */
export interface ProtectionFileCheck {
  enabled: boolean;
  mb_per_second: number;
  mb_per_second_min: number;
  mb_per_second_max: number;
  every_days: number;
  every_days_min: number;
  every_days_max: number;
  running: boolean;
  started_at?: string;
  finished_at?: string;
  files: number;
  bytes: number;
  /** Files that had no SHA-256 and got one from this pass. */
  recorded: number;
  unread: number;
  skipped: number;
  /** Names of the storages the pass left out: they did not answer. */
  left_out: string[];
  /** Every finding; `damaged` is the newest of them. */
  damaged_total: number;
  damaged: ProtectionDamagedFile[];
}

export interface ProtectionDamagedFile {
  id: number;
  storage_id: number;
  storage: string;
  path: string;
  name: string;
  size: number;
  expected: string;
  found: string;
  found_at: string;
  checked_at: string;
  /** A kept version that can be restored; absent when there is none. `same`:
   *  its recorded SHA-256 is the one the file should have. */
  version?: { version_n: number; created_at: string; same: boolean };
}

export interface ProtectionPatch {
  recovery_days?: number;
  trash_retention_days?: number;
  versions_keep_n?: number;
  share_max_ttl_days?: number;
  drafts_limit?: number;
  file_check_enabled?: boolean;
  file_check_mb_per_second?: number;
  file_check_every_days?: number;
  av_save_scan_window_minutes?: number;
  av_max_scan_mb?: number;
  /** ⚠⚠ These three take effect at the NEXT RESTART, in both directions. */
  av_enabled?: boolean;
  av_mode?: string;
  av_clamd_addr?: string;
}

export const ProtectionApi = {
  async get(): Promise<ProtectionSettings> {
    const { data } = await api.get<ProtectionSettings>('/admin/protection');
    return data;
  },

  async update(patch: ProtectionPatch): Promise<ProtectionSettings> {
    const { data } = await api.patch<ProtectionSettings>('/admin/protection', patch);
    return data;
  },
};
