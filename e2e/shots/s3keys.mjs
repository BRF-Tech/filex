// S3 access keys that show their folder as the bucket root (0.66, PR #156,
// GitHub #155, task #423).
//
//   node e2e/shots/s3keys.mjs       (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/s3keys/ (or SHOTS_OUT):
//
//   s3-key-root-1440.png   Connections → S3 → Access keys: a new key's
//                          bucket and folder chosen, "Show folder as root"
//                          ticked with what it does said under it, and a
//                          rooted key in the list wearing its pill
//
// ⚠ An access key id is new on every run: the list's answer is changed on
// the way to the page so the picture shows one fixed example (a run's real
// key is still minted and listed, and checked before the shutter).
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { chromium } from '@playwright/test';
import { addLocalStorage, bootInstance, client, log, mustSay, newContext, shot, signIn, sleep } from './scene.mjs';

const SET = 's3keys';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const STORAGE = 'Media';
const SAMPLE_KEY = 'FLXEXAMPLEROOTED7Q2M';

async function pick(page, testid, value) {
  await page.getByTestId(testid).click();
  await page.getByTestId(`${testid}-option-${value}`).click();
}

async function main() {
  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0' } });
  const browser = await chromium.launch();
  try {
    const admin = client(inst.url);
    await admin.login(ADMIN.email, ADMIN.password);
    await admin.patch('/api/auth/profile', { locale: 'en', display_name: 'Dana Reyes' });
    await addLocalStorage(admin, STORAGE, inst.storageRoot('media'));
    for (const name of ['apps', 'backups']) {
      await admin.post('/api/files/manager?action=newfolder', { path: `${STORAGE}://`, name });
    }
    await admin.post('/api/files/manager?action=newfolder', { path: `${STORAGE}://apps`, name: 'rating' });
    // A key already rooted at backups: the one the list shows.
    const minted = await admin.post('/api/auth/s3-keys', { label: 'Backup service', bucket: STORAGE, prefix: 'backups', chroot: true });
    const realKey = minted.key?.access_key_id;
    if (!realKey || !minted.key?.chroot) throw new Error(`the rooted key was not minted as one: ${JSON.stringify(minted.key ?? minted).slice(0, 300)}`);
    await admin.post('/api/notifications/read-all', {});

    const ctx = await newContext(browser, { height: 900 });
    await ctx.route('**/api/auth/s3-keys', async (route) => {
      if (route.request().method() !== 'GET') return route.continue();
      const res = await route.fetch();
      const body = await res.json();
      if (!(body.keys ?? []).some((k) => k.access_key_id === realKey)) throw new Error('the list does not hold the minted key');
      for (const k of body.keys ?? []) if (k.access_key_id === realKey) k.access_key_id = SAMPLE_KEY;
      await route.fulfill({ response: res, json: body });
    });
    const page = await ctx.newPage();
    await signIn(page, inst.url, ADMIN);
    await page.goto(`${inst.url}/admin/connections`);
    await page.getByTestId('connections-panel').waitFor({ timeout: 20_000 });
    await pick(page, 'guide-protocol', 's3');
    const keys = page.getByTestId('s3-keys');
    await keys.waitFor({ timeout: 20_000 });
    await keys.getByTestId('s3-key-rooted').waitFor({ timeout: 20_000 });

    // A second key being made: the bucket, the folder, and the option.
    await keys.getByTestId('s3-key-label').fill('Ratings app');
    await pick(page, 's3-key-bucket', STORAGE);
    await keys.getByTestId('s3-key-prefix').fill('apps/rating');
    await keys.getByTestId('s3-key-chroot').check();
    await keys.getByTestId('s3-key-chroot-hint').waitFor();
    // ⚠ The scope column's shipped width holds "Media/backups" and its pill;
    // a deeper folder is cut with "..." (the pill too) - 0.66.0's first take,
    // apps/backup, read "Media/apps/bac... roo...".
    await mustSay(keys, 'the S3 keys', ['Show folder as root', 'Backup service', 'Media/backups', 'rooted', SAMPLE_KEY]);
    if (await keys.getByTestId('s3-key-rooted').evaluate((el) => el.scrollWidth > el.clientWidth + 1)) throw new Error('the rooted pill is still cut');
    await keys.scrollIntoViewIfNeeded();
    await page.mouse.move(4, 4);
    await sleep(500);
    await shot(keys, SET, 's3-key-root-1440.png');
    await ctx.close();
    log('S3 keys: a rooted key listed, and Show folder as root chosen for a new one');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
