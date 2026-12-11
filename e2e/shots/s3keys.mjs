// S3 access keys that show their folder as the bucket root (0.66, PR #156,
// GitHub #155, task #423), and keys that answer to a bucket name of their
// own (0.67, PR #162, GitHub #161, task #430).
//
//   node e2e/shots/s3keys.mjs       (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/s3keys/ (or SHOTS_OUT):
//
//   s3-key-root-1440.png      Connections → S3 → Access keys: a new key's
//                             bucket and folder chosen, "Show folder as root"
//                             ticked with what it does said under it, and a
//                             rooted key in the list wearing its pill
//   s3-key-virtual-1440.png   the same panel with a key that answers to a
//                             virtual bucket listed as "ratings →
//                             Media/apps/rating" beside its one rooted pill,
//                             and a new key's virtual name typed beside its
//                             bucket with the rule said under the form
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
const SAMPLE_VIRTUAL_KEY = 'FLXEXAMPLEVIRTUAL8RT';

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
    // Filled in once the second picture's key is minted (below).
    let virtualKey = '';
    await ctx.route('**/api/auth/s3-keys', async (route) => {
      if (route.request().method() !== 'GET') return route.continue();
      const res = await route.fetch();
      const body = await res.json();
      if (!(body.keys ?? []).some((k) => k.access_key_id === realKey)) throw new Error('the list does not hold the minted key');
      for (const k of body.keys ?? []) {
        if (k.access_key_id === realKey) k.access_key_id = SAMPLE_KEY;
        if (virtualKey && k.access_key_id === virtualKey) k.access_key_id = SAMPLE_VIRTUAL_KEY;
      }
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

    // ── a key that answers to a bucket name of its own (task #430) ──
    const vminted = await admin.post('/api/auth/s3-keys', {
      label: 'Ratings app',
      bucket: STORAGE,
      prefix: 'apps/rating',
      chroot: true,
      virtual_bucket: 'ratings',
    });
    virtualKey = vminted.key?.access_key_id ?? '';
    if (!virtualKey || vminted.key?.virtual_bucket !== 'ratings') {
      throw new Error(`the virtual key was not minted as one: ${JSON.stringify(vminted.key ?? vminted).slice(0, 300)}`);
    }
    await page.reload();
    await page.getByTestId('connections-panel').waitFor({ timeout: 20_000 });
    await pick(page, 'guide-protocol', 's3');
    await keys.waitFor({ timeout: 20_000 });
    await keys.getByText(SAMPLE_VIRTUAL_KEY).waitFor({ timeout: 20_000 });
    // ⚠ What PR #162 got wrong, measured on the drawn page and said all at
    // once (task #430): the row says "rooted" once, the pill, and not a
    // "· rooted" suffix as well; the pill is never cut; and the Create key
    // button keeps its own width while the chroot box is not drawn (no
    // folder yet), where the PR's grid put it in a 1fr column, wider than
    // the name's own field.
    // ⚠ The scope's words are held to what every cell promises, not to a
    // typeface (task #463): whole, or ending in "..." with the whole scope in
    // their title. The chain sets the page in Liberation Sans and the
    // example fits there, as published; the v0.67.0 tag's run on GitHub
    // (48325583881) set it in the runner's own sans-serif, wider, and found
    // the words AND the pill cut - the panel let both shrink at one rate,
    // which any scope longer than its column did in any typeface. The words
    // give way first now, and the pill keeps its word.
    const wrong = [];
    const row = keys.locator('.fe-list__row', { hasText: SAMPLE_VIRTUAL_KEY });
    const rowText = (await row.innerText()).replace(/\s+/g, ' ');
    if ((rowText.match(/rooted/g) ?? []).length !== 1 || rowText.includes('·')) wrong.push(`the row does not say "rooted" once: "${rowText}"`);
    // A new key being made with a name of its own, beside the bucket it
    // renames.
    await keys.getByTestId('s3-key-label').fill('Invoices app');
    await pick(page, 's3-key-bucket', STORAGE);
    await keys.getByTestId('s3-key-virtual-bucket').fill('invoices');
    const mint = await keys.getByTestId('s3-key-mint').boundingBox();
    const named = await keys.getByTestId('s3-key-virtual-bucket').boundingBox();
    if (!mint || !named || mint.width >= named.width) wrong.push(`the Create key button is stretched: ${JSON.stringify({ mint, named })}`);
    await keys.getByTestId('s3-key-prefix').fill('apps/invoices');
    // Its rule is said under the form, not in a hover title.
    await keys.getByTestId('s3-key-virtual-bucket-hint').waitFor();
    await mustSay(keys, 'the S3 keys', ['Ratings app', 'ratings → Media/apps/rating', SAMPLE_VIRTUAL_KEY, 'lowercase letters, digits and hyphens']);
    await keys.scrollIntoViewIfNeeded();
    await page.mouse.move(4, 4);
    await sleep(500);
    // ⚠ Measured on the page as it is photographed, not when the row first
    // appears: in DejaVu Sans the words read 182 px in 182 right after the
    // reload and 182 in 173 at the shutter, so a reading taken early said
    // "whole" over a picture that ends them in "..." (task #463).
    const fit = (e) => ({ cut: e.scrollWidth > e.clientWidth + 1, scroll: e.scrollWidth, client: e.clientWidth, title: e.getAttribute('title') ?? '' });
    const words = await row.locator('.fe-s3keys__scope .fe-list__cell-text').evaluate(fit);
    const pill = await row.getByTestId('s3-key-rooted').evaluate(fit);
    if (pill.cut) wrong.push(`the rooted pill is cut (${pill.scroll} px in ${pill.client}): "${rowText}"`);
    if (words.cut && words.title !== 'ratings → Media/apps/rating') {
      wrong.push(`the scope is cut and its title does not name it whole: "${rowText}", title "${words.title}"`);
    }
    log(`the scope's words: ${words.scroll} px in ${words.client}${words.cut ? ', cut, the whole scope in their title' : ', whole'}; the pill: ${pill.scroll} px in ${pill.client}`);
    if (wrong.length) throw new Error(`the virtual key's panel:\n  ${wrong.join('\n  ')}`);
    await shot(keys, SET, 's3-key-virtual-1440.png');
    await ctx.close();
    log('S3 keys: a rooted key listed, and Show folder as root chosen for a new one; a key with a virtual bucket listed, and one being made');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
