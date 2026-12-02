import type { APIRequestContext } from '@playwright/test';
import { apiLogin, ADMIN_EMAIL, ADMIN_PASSWORD } from './auth';
import os from 'node:os';
import path from 'node:path';

/**
 * Turn a spec's mount string into a real directory ON THIS MACHINE.
 *
 * Specs write POSIX-looking mounts (`/tmp/filex-e2e-share-…`). On Windows
 * the server resolves that against the current drive (`C:\tmp\…`), which is
 * outside anything the harness cleans up. Map the `/tmp/` prefix onto the
 * OS temp dir so both platforms get a real, writable, per-storage directory
 * that a run can throw away.
 */
export function storageRoot(mountPath: string): string {
  if (!mountPath.startsWith('/tmp/')) return mountPath;
  const leaf = mountPath.slice('/tmp/'.length).replace(/[\/]+/g, '-');
  // The harness points this at a directory inside the run's throwaway data
  // dir, so nothing survives into the next run. Several specs use FIXED mount
  // names (`/tmp/filex-e2e-files`), and without a per-run root those kept
  // yesterday's files: a delete would collide with a trash sidecar from an
  // earlier run and fail, in a spec that had done nothing wrong.
  const base = process.env.E2E_STORAGE_ROOT ?? os.tmpdir();
  return path.join(base, leaf);
}

/**
 * Seed a local-driver storage so the file tests have somewhere to play.
 * Returns the storage row from the API.
 *
 * ⚠ The root of a local storage is `config.path` — NOT `mount_path`, and not
 * `config.root` when `config.path` is also set. `local.Driver.Init` reads
 * `config["path"]` first and only falls back to `config["root"]`; `mount_path`
 * is a display column the driver never looks at (25-connections asserts the
 * same contract from the admin form: `made.config.path === MOUNT`).
 *
 * This helper used to send `{ root: mountPath, path: 'fileman' }`, so `path`
 * won and EVERY storage every spec seeded resolved to the same relative
 * directory — `./fileman` under the server's working dir. The `mountPath`
 * argument was dead. Measured consequence: one shared folder holding every
 * spec's files, so a listing scoped to "my storage" returned other specs'
 * uploads, node-id lookups found the wrong row or none, and the explorer
 * never saw a single-storage deployment. It also leaked outside the throwaway
 * data dir, so state survived between runs.
 */
export async function seedLocalStorage(
  request: APIRequestContext,
  name = 'e2e-local',
  mountPath = '/tmp/filex-e2e-storage',
  /** Row fields a spec wants otherwise (`read_only: true`, a poll cadence…). */
  overrides: Record<string, unknown> = {},
) {
  await apiLogin(request);
  const root = storageRoot(mountPath);
  const res = await request.post('/api/admin/storages', {
    data: {
      name,
      driver: 'local',
      mount_path: root,
      // model.Storage's JSON tag is `config` (not `config_json`) and the
      // field is json.RawMessage — pass an object, not a string.
      config: { path: root },
      sync_mode: 'fsnotify',
      sync_interval_s: 0,
      enabled: true,
      read_only: false,
      // #381: new storages are born with per-item access control on since 0.63.
      // The specs were written against a storage every signed-in account opens
      // by its role, so the seed says so; a spec that wants it on overrides
      // it, and 318-rbac-default covers the default itself.
      rbac_enabled: false,
      ...overrides,
    },
  });
  if (!res.ok()) throw new Error(`seedLocalStorage failed: ${res.status()} ${await res.text()}`);
  const row = (await res.json()) as { id: number; config?: { path?: string } };
  // Fail loudly rather than hand back a storage pointing somewhere else —
  // that is precisely how the shared-`./fileman` bug stayed invisible.
  if (row.config?.path !== root) {
    throw new Error(
      `seedLocalStorage(${name}): asked for root ${root}, server stored ${row.config?.path}`,
    );
  }
  return row;
}

/**
 * Best-effort cleanup — removes any storage with the given name. The
 * tests share a single DB so cleanup between runs avoids drift.
 *
 * ⚠⚠ Tried three times. A storage this misses is not one spec's problem:
 * it is visible to every later spec on the shared server. Measured in the
 * 0.50 three-engine run: one 30 s disk stall made 173's cleanup sign-in
 * fail (401 after "context canceled"), its 1.1 GB storage stayed, and 25,
 * 109 and 180 went red in other specs — the explorer opened on two
 * storages, a non-admin was no longer storage-less.
 */
export async function dropStorageByName(request: APIRequestContext, name: string) {
  let last: unknown;
  for (let attempt = 0; attempt < 3; attempt++) {
    if (attempt) await new Promise((r) => setTimeout(r, 5_000 * attempt));
    try {
      await apiLogin(request);
      const list = await request.get('/api/admin/storages');
      // Only what a stall answers is retried; any other refusal is the old
      // best-effort shrug.
      if (list.status() >= 500) throw new Error(`listing storages: ${list.status()}`);
      if (!list.ok()) return;
      const items: Array<{ id: number; name: string }> = await list.json();
      for (const item of items) {
        if (item.name !== name) continue;
        const del = await request.delete(`/api/admin/storages/${item.id}`);
        if (del.status() >= 500) throw new Error(`deleting storage ${name}: ${del.status()}`);
      }
      return;
    } catch (err) {
      last = err;
    }
  }
  throw last;
}

/**
 * Builds a Bearer-token-bearing APIRequestContext that survives across
 * tests. Per-test `request` fixtures are fresh contexts so cookies set
 * by `apiLogin` in beforeAll don't leak — this helper turns a token
 * obtained once at suite start into a self-contained authed context.
 *
 * Caller is responsible for `dispose()` (typically in `afterAll`).
 */
export async function newAuthedRequest(
  playwright: { request: { newContext(opts: object): Promise<APIRequestContext> } },
  baseURL: string,
  email = ADMIN_EMAIL,
  password = ADMIN_PASSWORD,
): Promise<APIRequestContext> {
  const ctx = await playwright.request.newContext({ baseURL });
  const login = await ctx.post('/api/auth/login', { data: { email, password } });
  if (!login.ok()) {
    throw new Error(`newAuthedRequest login failed: ${login.status()} ${await login.text()}`);
  }
  const { token } = await login.json();
  await ctx.dispose();
  return playwright.request.newContext({
    baseURL,
    extraHTTPHeaders: { Authorization: `Bearer ${token}` },
  });
}

/**
 * One row of `/api/files/ops`.
 *
 * ⚠ `message` is not a column of `pending_ops`: for a plugin action the ops
 * service DECORATES the row from the `app_plugin_jobs` row behind it
 * (`wasmplugin.Registry.DecorateOps`), which is where a plugin's own answer —
 * a public link, a summary — comes from. It is absent for every other kind.
 */
export interface OpRow {
  id: number;
  status: string;
  error?: string;
  total?: number;
  done?: number;
  message?: string;
}

/**
 * Polls /api/files/ops/{id} until the op reaches a terminal state
 * ("ok" / "failed" / "partial") or the deadline elapses.
 *
 * The per-verb endpoints (POST /api/files/copy etc.) return 202 with a
 * pending op handle; this helper is the standard wait-for-completion
 * shim used by tests that need the side effect to land before they
 * assert on the storage state.
 */
export async function waitForOp(
  request: APIRequestContext,
  opID: number,
  timeoutMs = 10_000,
): Promise<OpRow> {
  const deadline = Date.now() + timeoutMs;
  const terminal = new Set(['ok', 'failed', 'partial', 'done']);
  let last: OpRow = {
    id: opID,
    status: 'unknown',
  };
  while (Date.now() < deadline) {
    const res = await request.get(`/api/files/ops/${opID}`);
    if (res.ok()) {
      last = await res.json();
      if (last.status && terminal.has(last.status)) return last;
    }
    await new Promise((r) => setTimeout(r, 200));
  }
  throw new Error(`waitForOp(${opID}) timed out — last status=${JSON.stringify(last)}`);
}

/**
 * Find a node id by uploading the listing and matching basename. Useful
 * when you uploaded a file and want its DB id without parsing the
 * upload response (which projects the parent dir, not the new file).
 */
export async function findNodeIdByBasename(
  request: APIRequestContext,
  storagePath: string,
  basename: string,
): Promise<number | null> {
  const res = await request.get(
    `/api/files/manager?action=index&path=${encodeURIComponent(storagePath)}`,
  );
  if (!res.ok()) return null;
  const body: { files?: Array<{ id?: number; basename?: string }> } = await res.json();
  const f = (body.files ?? []).find((x) => x.basename === basename);
  return f?.id ?? null;
}
