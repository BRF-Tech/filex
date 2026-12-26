/**
 * realenv import - "Move from Nextcloud" (docs/IMPORT-NEXTCLOUD.md) against a
 * REAL Nextcloud. e2e/realenv/run.sh import starts filex at
 * http://files.import.test:5212 and Nextcloud at http://cloud.example.test,
 * fills one account (stack/nextcloud-seed.sh) and runs this file three times:
 *
 *   start   an ordinary user is refused the internal address until the
 *           administrator allows it, signs in at Nextcloud in the browser,
 *           and starts importing everything. Ends while it runs; run.sh kills
 *           filex there.
 *   finish  the import goes on by itself; every file is here with its
 *           checksum, size and time, empty folders too, the one Nextcloud
 *           cannot give is named, and the credential is in no log.
 *   again   one file changed there: a second run downloads that file only.
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { openSignedIn } from '../../helpers/auth';
import { adminApi, env, missing, okJSON, readLog, until } from '../lib/realenv';

const why = missing('REALENV_IMPORT', 'import', 'a Nextcloud');
const part = process.env.REALENV_IMPORT_PART ?? '';
const EMAIL = 'mover@example.test';
const PASSWORD = 'Realenv-Mover-2468';
const STORE = 'files';
const ROOT = '/work/import/files';
const HERE = `${ROOT}/From Nextcloud`;

interface Job {
  id: number;
  op_id: number;
  status: string;
  running: boolean;
  message?: string;
  counts: { found: number; found_bytes: number; folders: number; copied: number; unchanged: number; skipped: number; failed: number; here_bytes: number };
}

const base = () => env('REALENV_IMPORT_URL');
const shot = (page: Page, name: string) =>
  page.screenshot({ path: path.join(process.env.REALENV_RESULTS ?? '/work/results/import', `${name}.png`) });

test.use({ baseURL: process.env.REALENV_IMPORT_URL, viewport: { width: 1280, height: 860 } });
test.skip(why !== '', why);

async function mover(playwright: { request: { newContext(o: object): Promise<APIRequestContext> } }): Promise<APIRequestContext> {
  const anon = await playwright.request.newContext({ baseURL: base() });
  const { token } = await okJSON<{ token: string }>(await anon.post('/api/auth/login', { data: { email: EMAIL, password: PASSWORD } }), 'sign in');
  await anon.dispose();
  return playwright.request.newContext({ baseURL: base(), extraHTTPHeaders: { Authorization: `Bearer ${token}` } });
}

async function onlyJob(api: APIRequestContext): Promise<Job> {
  const { imports } = await okJSON<{ imports: Job[] }>(await api.get('/api/files/imports'), 'imports');
  expect(imports).toHaveLength(1);
  return imports[0]!;
}

/** What a folder holds, spelled as the seed's manifest spells it. */
function listed(dir: string): string[] {
  const out: string[] = [];
  const walk = (rel: string) => {
    for (const e of fs.readdirSync(path.join(dir, rel), { withFileTypes: true })) {
      const p = rel ? `${rel}/${e.name}` : e.name;
      if (e.isDirectory()) {
        out.push(`d - - ${p}`);
        walk(p);
        continue;
      }
      const st = fs.statSync(path.join(dir, p));
      const sum = createHash('sha256').update(fs.readFileSync(path.join(dir, p))).digest('hex');
      out.push(`f ${sum} ${st.size}:${Math.floor(st.mtimeMs / 1000)} ${p}`);
    }
  };
  walk('');
  return out.sort();
}
const manifest = () => fs.readFileSync('/work/import/manifest.txt', 'utf8').split('\n').filter(Boolean).sort();

/** The requests Nextcloud logged from filex for files, by method. */
function asked(): { method: string; line: string }[] {
  return readLog(env('REALENV_NC_LOG'))
    .split('\n')
    .map((line) => ({ line, method: / "([A-Z]+) \/remote\.php\/dav/.exec(line)?.[1] ?? '' }))
    .filter((r) => r.method !== '');
}

test('an ordinary user signs in at their Nextcloud and starts importing everything', async ({ page, playwright }) => {
  test.skip(part !== 'start', 'the first run');
  const admin = await adminApi(playwright.request, base());
  await okJSON(
    await admin.post('/api/admin/storages', {
      data: { name: STORE, driver: 'local', mount_path: ROOT, sync_mode: 'poll', config: { path: ROOT }, enabled: true, read_only: false, rbac_enabled: false },
    }),
    'a storage',
  );
  await okJSON(await admin.post('/api/admin/users', { data: { email: EMAIL, password: PASSWORD, role: 'user' } }), 'a user');
  // Large enough to be killed half way: nothing else waits for this.
  await openSignedIn(page, `/drive/explore#${STORE}://`, { email: EMAIL, password: PASSWORD });

  await page.getByTestId('sidenav-new').click();
  await page.getByTestId('new-import').click();
  const panel = page.getByTestId('import-panel');
  await expect(panel).toBeVisible();
  await page.getByTestId('import-new').click();
  await page.getByTestId('import-address').fill(env('REALENV_NC_URL'));
  await page.getByTestId('import-connect').click();
  // Plain http on the internal network: not until the administrator says so.
  await expect(page.getByTestId('import-error')).toBeVisible();
  await shot(page, '01-refused');
  await okJSON(await admin.patch('/api/admin/instance-settings', { data: { 'import.allow_private': true } }), 'allow the internal network');
  await page.getByTestId('import-connect').click();
  await expect(page.getByTestId('import-open-login')).toBeVisible();
  await shot(page, '02-allow');

  // Nextcloud's own pages, in the window the link opens.
  const [cloud] = await Promise.all([page.waitForEvent('popup'), page.getByTestId('import-open-login').click()]);
  await cloud.getByRole('button', { name: 'Log in' }).or(cloud.getByRole('link', { name: 'Log in' })).first().click();
  await cloud.locator('input[name="user"]').fill(env('REALENV_NC_USER'));
  await cloud.locator('input[name="password"]').fill(env('REALENV_NC_PASSWORD'));
  await cloud.locator('button[type="submit"]').first().click();
  await cloud.getByRole('button', { name: /grant access/i }).click();
  await cloud.waitForLoadState('networkidle').catch(() => undefined);
  await cloud.screenshot({ path: path.join(process.env.REALENV_RESULTS ?? '/work/results/import', '03-nextcloud.png') });

  await expect(page.getByTestId('import-folders')).toBeVisible({ timeout: 30_000 });
  await expect(page.getByTestId('import-folders')).toContainText('Many');
  await shot(page, '04-folder');
  await page.getByTestId('import-choose-folder').click();
  await page.getByTestId('import-into').fill('From Nextcloud');
  await shot(page, '05-target');
  await page.emulateMedia({ colorScheme: 'dark' });
  await shot(page, '05-target-dark');
  await page.emulateMedia({ colorScheme: 'light' });
  await page.getByTestId('import-keep').check();
  await page.getByTestId('import-start').click();
  await expect(panel).toHaveAttribute('data-step', 'home');

  const api = await mover(playwright);
  await until('some files are here, not all', async () => {
    const j = await onlyJob(api);
    expect(j.running, `it ended before it could be interrupted: ${JSON.stringify(j)}`).toBe(true);
    return j.counts.copied > 200;
  }, 240_000, 300);
  await shot(page, '06-running');
});

test('it goes on after the server was killed, and every file is here', async ({ page, playwright }) => {
  test.skip(part !== 'finish', 'the second run');
  test.setTimeout(900_000);
  const api = await mover(playwright);
  const job = await until('the import ends', async () => {
    const j = await onlyJob(api);
    return j.running ? undefined : j;
  }, 800_000, 2000);
  expect(job.status, JSON.stringify(job)).toBe('partial');
  expect(job.counts.failed).toBe(1);

  const want = manifest();
  const got = listed(HERE);
  expect(got.filter((l) => !want.includes(l)), 'here and not there, or not the same').toEqual([]);
  expect(want.filter((l) => !got.includes(l)), 'there and not here').toEqual([]);
  expect(job.counts.copied + job.counts.unchanged).toBe(want.filter((l) => l.startsWith('f ')).length);

  const { problems } = await okJSON<{ problems: { path: string; message: string }[] }>(
    await api.get(`/api/files/imports/${job.id}/problems?state=failed`), 'problems');
  expect(problems.map((p) => p.path)).toEqual(['Broken/unreadable.txt']);

  // Nothing but reading, whatever the names.
  expect([...new Set(asked().map((r) => r.method))].sort()).toEqual(['GET', 'PROPFIND']);
  expect(readLog(env('REALENV_FILEX_LOG'))).not.toContain(env('REALENV_NC_PASSWORD'));

  await openSignedIn(page, `/drive/explore#${STORE}://From%20Nextcloud`, { email: EMAIL, password: PASSWORD });
  await page.getByTestId('sidenav-new').click();
  await page.getByTestId('new-import').click();
  await expect(page.getByTestId('import-panel')).toContainText('1 could not be copied');
  await shot(page, '07-result');
  await page.emulateMedia({ colorScheme: 'dark' });
  await shot(page, '07-result-dark');
});

test('a second run downloads only what changed', async ({ playwright }) => {
  test.skip(part !== 'again', 'the third run');
  test.setTimeout(900_000);
  const api = await mover(playwright);
  const before = await onlyJob(api);
  const cloud = await playwright.request.newContext({
    httpCredentials: { username: env('REALENV_NC_USER'), password: env('REALENV_NC_PASSWORD'), send: 'always' },
  });
  const put = await cloud.put(`${env('REALENV_NC_URL')}/remote.php/dav/files/${env('REALENV_NC_USER')}/Many/folder%201/file-1.txt`, { data: 'changed there' });
  expect(put.ok(), `${put.status()}`).toBe(true);

  // Nextcloud takes a file it could not open off its own list. Then there is
  // nothing left to try again, and nothing that failed.
  const list = await cloud.fetch(`${env('REALENV_NC_URL')}/remote.php/dav/files/${env('REALENV_NC_USER')}/Broken`, { method: 'PROPFIND', headers: { Depth: '1' } });
  expect(list.status()).toBe(207);
  const still = (await list.text()).includes('unreadable.txt') ? 1 : 0;

  const gets = () => asked().filter((r) => r.method === 'GET').length;
  const had = gets();
  await okJSON(await api.post(`/api/files/imports/${before.id}/run`), 'run again');
  const job = await until('it ends', async () => {
    const j = await onlyJob(api);
    return j.running ? undefined : j;
  }, 800_000, 2000);
  expect(job.counts.copied, JSON.stringify(job)).toBe(1);
  expect(job.counts.failed, JSON.stringify(job)).toBe(still);
  expect(job.counts.skipped).toBe(0);
  expect(fs.readFileSync(`${HERE}/Many/folder 1/file-1.txt`, 'utf8')).toBe('changed there');
  // The changed file, and another try at the one that failed.
  expect(gets() - had).toBeLessThanOrEqual(3);
});
