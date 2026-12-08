// New accounts (task #400, GitHub discussion #148): what every account filex
// opens by itself starts with, and the sign-up on the sign-in page.
//
//   node e2e/shots/newaccounts.mjs       (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/newaccounts/ (or SHOTS_OUT):
//
//   new-accounts-warn-1440.png   Admin → Settings → General, the New accounts
//                                card while a storage keeps per-item access
//                                control on and nothing is chosen: the warning
//   new-accounts-1440.png        the same card with a group, a folder and a
//                                starting storage quota (10 GB for everyone,
//                                2 GB for a Viewer) chosen and saved: what a
//                                new account starts with, in one sentence
//   users-add-quota-1440.png     Users → Add user with Viewer picked: the
//                                storage quota field filled in with the
//                                Viewer's starting quota (GitHub #152)
//   register-1440.png            the sign-in page's sign-up form
//   register-pending-1440.png    its answer while an administrator approves
//                                each sign-up (no mail server: no
//                                confirmation link)
//   no-storage-1440.png          a newcomer approved before anything was
//                                chosen: the empty page says why
//
// It also MEASURES, in a real browser, in both languages and in the dark
// theme too: at 958 and 1440 px the card and the sign-up form have no
// horizontal scroll, nothing sticks out of the window and no two controls
// overlap, and each says what it must. A failed measurement throws; the
// pictures are only written by a run that passed it.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { chromium } from '@playwright/test';
import { bootInstance, client, layoutProblems, log, mustSay, newContext, setLanguage, shootWhole, shot, signIn } from './scene.mjs';
import { endBelow } from './frame.mjs';

const SET = 'newaccounts';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
/** Accounts a sign-up opens; never real people. */
const NEWCOMER = { email: 'alex@example.com', password: 'shots-newcomer-pass', name: 'Alex Kim' };
const SECOND = { email: 'sam@example.com', password: 'shots-second-pass', name: 'Sam Ortiz' };

/** The words each surface must say, per language. */
const SAYS = {
  en: {
    card: ['New accounts', 'People may create an account', 'An administrator approves each sign-up', 'Confirm the email address', 'Role', 'Groups to join', 'Access', 'Starting storage quota', 'Every new account'],
    warn: ['A new account is given no access'],
    signup: ['Create an account', 'Email address', 'Your name', 'Password'],
  },
  tr: {
    card: ['Yeni hesaplar', 'Herkes hesap oluşturabilir', 'Her kaydı bir yönetici onaylar', 'E-posta adresini doğrula', 'Rol', 'Katılacağı gruplar', 'Erişim', 'Başlangıç depolama kotası', 'Her yeni hesap'],
    warn: ['Yeni hesaba hiçbir erişim verilmiyor'],
    signup: ['Hesap oluştur', 'E-posta adresi', 'Adınız', 'Parola'],
  },
};

async function openCard(page, url, width) {
  await page.setViewportSize({ width, height: 900 });
  await page.goto(`${url}/admin/settings#new-accounts`);
  const card = page.locator('#new-accounts');
  await card.getByTestId('new-accounts-save').waitFor({ timeout: 20_000 });
  await card.scrollIntoViewIfNeeded();
  return card;
}

/**
 * Waits until the page has stopped moving before a picture.
 * ⚠ The sign-in page's card and the explorer fade in: 0.64.0's first take of
 * register-1440.png and no-storage-1440.png came out at partial opacity,
 * nearly white. Two frames first (a Vue <Transition> puts its classes on in
 * the next frame), then no animation or transition still running; bounded,
 * as in e2e-recovery.mjs, so a spinner cannot hold the run.
 */
async function still(page) {
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
  await page
    .waitForFunction(() => document.getAnimations().every((a) => a.playState !== 'running'), null, { timeout: 5000 })
    .catch(() => log('the page still animates after 5 s; shooting anyway'));
}

/**
 * Frames the card whole, flush under the admin's sticky top bar, before its
 * picture.
 * ⚠ The card is taller than the 900px window: an element picture of it
 * scrolls the page, and the sticky top bar landed across the card's sign-up
 * section (0.64.0's first take). So the card is scrolled to just under the
 * bar, the window ends 12px under the card, and both edges are MEASURED
 * before the shutter (appearance.mjs frames its composing card the same way).
 */
async function frameCard(page, file) {
  await page.mouse.move(0, 0);
  await page.evaluate(() => {
    const card = document.querySelector('#new-accounts');
    let scroller = document.scrollingElement ?? document.documentElement;
    for (let el = card.parentElement; el && el !== document.body; el = el.parentElement) {
      const s = getComputedStyle(el);
      if (/(auto|scroll)/.test(s.overflowY) && el.scrollHeight > el.clientHeight + 4) { scroller = el; break; }
    }
    const bar = document.querySelector('header');
    const barBottom = bar ? bar.getBoundingClientRect().bottom : 0;
    scroller.scrollBy(0, card.getBoundingClientRect().top - barBottom - 16);
  });
  await endBelow(page, '#new-accounts', { pad: 12, what: file });
  await new Promise((r) => setTimeout(r, 400));
  const wrong = await page.evaluate(() => {
    const r = document.querySelector('#new-accounts').getBoundingClientRect();
    const bar = document.querySelector('header');
    const barBottom = bar ? bar.getBoundingClientRect().bottom : 0;
    if (r.top < barBottom - 1) return `the card starts ${Math.round(barBottom - r.top)}px under the sticky bar`;
    if (r.bottom > window.innerHeight + 1) return `the card ends ${Math.round(r.bottom - window.innerHeight)}px below the window`;
    return '';
  });
  if (wrong) throw new Error(`${file} would be framed wrong: ${wrong}`);
  await still(page);
}

async function openSignUp(page, url, width) {
  await page.setViewportSize({ width, height: 900 });
  await page.goto(`${url}/drive/register`);
  await page.getByTestId('register-submit').waitFor({ timeout: 20_000 });
}

/** A sign-up through the form; the answer panel it ends on. */
async function signUp(page, url, who) {
  await openSignUp(page, url, 1440);
  await page.getByTestId('register-email').fill(who.email);
  await page.getByTestId('register-name').fill(who.name);
  await page.getByTestId('register-password').fill(who.password);
  await page.getByTestId('register-submit').click();
  const result = page.getByTestId('register-result-pending_approval');
  await result.waitFor({ timeout: 20_000 });
  return result;
}

async function approve(admin, email) {
  const body = await admin.json('/api/admin/users');
  const rows = body.users ?? body.items ?? body;
  const row = rows.find((u) => u.email === email);
  if (!row) throw new Error(`no account ${email} after its sign-up`);
  if (row.disabled_reason !== 'pending_approval') throw new Error(`${email} is ${row.disabled_reason || 'on'}, expected pending_approval`);
  await admin.patch(`/api/admin/users/${row.id}`, { enabled: true });
}

async function main() {
  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0' } });
  const browser = await chromium.launch();
  try {
    const admin = client(inst.url);
    await admin.login(ADMIN.email, ADMIN.password);
    await admin.patch('/api/auth/profile', { locale: 'en', display_name: 'Dana Reyes' });

    // A storage with per-item access control on (a new storage's default
    // since 0.63) and a group for newcomers.
    const root = inst.storageRoot('team');
    mkdirSync(join(root, 'Shared'), { recursive: true });
    const team = await admin.post('/api/admin/storages', {
      name: 'Team',
      driver: 'local',
      mount_path: root,
      config: { path: root },
      sync_mode: 'ondemand',
      sync_interval_s: 0,
      enabled: true,
      read_only: false,
      rbac_enabled: true,
    });
    const created = await admin.post('/api/admin/groups', { name: 'Newcomers' });
    const group = created.group ?? created;
    await admin.json('/api/admin/new-accounts', { method: 'PUT', body: JSON.stringify({ registration: { enabled: true, approval: true, verify_email: true } }) });
    const before = await admin.json('/api/admin/new-accounts');
    if (!before.summary?.warn) throw new Error(`nothing chosen with an access-controlled storage, and no warning: ${JSON.stringify(before.summary)}`);

    // ── measure: both languages, both widths, light and dark ───────────────
    const problems = [];
    // ⚠ A page (and a context) per language. setLanguage and the visitor's
    // locale are init scripts, and init scripts pile up on a page in an order
    // Playwright does not define: a second language added to the page that
    // had English ran the English one last, and the Turkish card read
    // "New accounts" (0.64.0's first chain run).
    for (const scheme of ['light', 'dark']) {
      for (const locale of ['en', 'tr']) {
        const ctx = await newContext(browser, { scheme, height: 900 });
        const page = await ctx.newPage();
        await signIn(page, inst.url, ADMIN);
        await setLanguage(admin, page, locale);
        const guest = await newContext(browser, { scheme, height: 900 });
        const visitor = await guest.newPage();
        await visitor.addInitScript((l) => localStorage.setItem('filex.locale', l), locale);
        for (const width of [958, 1440]) {
          const card = await openCard(page, inst.url, width);
          await mustSay(card, `the ${locale} card`, [...SAYS[locale].card, ...SAYS[locale].warn]);
          for (const p of await layoutProblems(page)) problems.push(`${scheme} ${locale} ${width}px card: ${p}`);
          await openSignUp(visitor, inst.url, width);
          await mustSay(visitor.locator('body'), `the ${locale} sign-up`, SAYS[locale].signup);
          for (const p of await layoutProblems(visitor)) problems.push(`${scheme} ${locale} ${width}px sign-up: ${p}`);
        }
        await guest.close();
        await ctx.close();
      }
    }
    if (problems.length) throw new Error(`layout problems:\n  ${problems.join('\n  ')}`);
    log('no overflow or overlap at 958 and 1440 px, in English and Turkish, light and dark');

    // ── pictures, English ───────────────────────────────────────────────────
    const ctx = await newContext(browser, { height: 900 });
    const page = await ctx.newPage();
    await signIn(page, inst.url, ADMIN);
    await setLanguage(admin, page, 'en');
    let card = await openCard(page, inst.url, 1440);
    await frameCard(page, 'new-accounts-warn-1440.png');
    await shot(card, SET, 'new-accounts-warn-1440.png');

    // A newcomer who signs up before anything is chosen.
    const guest = await newContext(browser, { height: 900 });
    const visitor = await guest.newPage();
    await openSignUp(visitor, inst.url, 1440);
    await still(visitor);
    await shot(visitor, SET, 'register-1440.png');
    const result = await signUp(visitor, inst.url, NEWCOMER);
    await mustSay(result, 'the sign-up answer', ['administrator']);
    await still(visitor);
    await shot(visitor, SET, 'register-pending-1440.png');
    await approve(admin, NEWCOMER.email);
    await signIn(visitor, inst.url, NEWCOMER);
    const empty = visitor.getByText('Your account has no storage yet');
    await empty.waitFor({ timeout: 20_000 });
    await still(visitor);
    await shot(visitor, SET, 'no-storage-1440.png');
    await guest.close();

    // The starting storage quota (GitHub #152): 10 GB for every new account,
    // 2 GB for a Viewer. Through the API, as the card then shows it; the
    // card's save below carries it on.
    const GB = 1_000_000_000;
    await admin.json('/api/admin/new-accounts', {
      method: 'PUT',
      body: JSON.stringify({ quota_bytes: 10 * GB, role_quotas: [{ role: 'viewer', quota_bytes: 2 * GB }] }),
    });
    // ⚠ The page is still on the card it opened for the warning, and a goto
    // to the same address with its #fragment is no reload: the card kept the
    // quota it had read (unlimited), and its save wrote that back (0.66.0's
    // first chain run).
    await page.reload();

    // The setting chosen on the card, saved through it.
    card = await openCard(page, inst.url, 1440);
    await card.getByTestId(`new-accounts-group-${group.id}`).click();
    await card.getByTestId('new-accounts-access-add').click();
    await card.locator('input[name="new-accounts-access-0-path"]').fill('Shared');
    await card.getByTestId('new-accounts-access-0-level-editor').click();
    await card.getByTestId('new-accounts-save').click();
    await card.getByTestId('new-accounts-summary').waitFor({ timeout: 20_000 });
    await mustSay(card.getByTestId('new-accounts-summary'), 'the saved card', ['Newcomers', 'Team', 'Shared', '10 GB']);
    await mustSay(card.getByTestId('new-accounts-quota'), 'the quota section', ['Starting storage quota', 'Every new account', 'Viewer']);
    await frameCard(page, 'new-accounts-1440.png');
    await shot(card, SET, 'new-accounts-1440.png');
    const stored = await admin.json('/api/admin/new-accounts');
    if (stored.quota_bytes !== 10 * GB || stored.role_quotas?.[0]?.quota_bytes !== 2 * GB) {
      throw new Error(`the card's save lost the starting quota: ${JSON.stringify({ quota_bytes: stored.quota_bytes, role_quotas: stored.role_quotas })}`);
    }

    // Users → Add user, Viewer picked: the quota field holds the Viewer's
    // starting quota, which the administrator may change.
    await page.goto(`${inst.url}/admin/users`);
    await page.getByRole('button', { name: 'Add user' }).click();
    const form = page.getByTestId('user-create-form');
    await form.waitFor({ timeout: 20_000 });
    await form.locator('input[name="new-user-email"]').fill('robin@example.com');
    await form.locator('input[name="new-user-name"]').fill('Robin Hale');
    // ⚠ What the field holds is waited for, not the request behind it: the
    // form may have asked for the role's quota before a listener could see
    // it (0.66.0's full chain run timed out on waitForResponse).
    await form.getByRole('combobox', { name: 'Role' }).click();
    await page.getByRole('option', { name: /^Viewer/ }).click();
    await mustSay(form.getByRole('combobox', { name: 'Role' }), 'the role picked', ['Viewer']);
    await page.waitForFunction(() => document.querySelector('input[name="new-user-quota-gb"]')?.value === '2', null, { timeout: 20_000 });
    await mustSay(form, 'the Add user form', ['Storage quota', 'Filled in from Settings → New accounts for the role picked.']);
    await page.mouse.move(4, 4);
    await still(page);
    await shootWhole(page, page.locator('dialog[open] [role="dialog"]').last(), SET, 'users-add-quota-1440.png', { restore: { width: 1440, height: 900 } });
    await page.keyboard.press('Escape');

    // And a second newcomer starts with it: the folder, as their own grant.
    const second = await newContext(browser, { height: 900 });
    const p2 = await second.newPage();
    await signUp(p2, inst.url, SECOND);
    await second.close();
    await approve(admin, SECOND.email);
    const all = await admin.json('/api/admin/grants');
    const rows = all.grants ?? all.items ?? all;
    const given = rows.find((g) => g.user_email === SECOND.email && g.storage_id === team.id);
    if (!given || given.level !== 'editor') throw new Error(`the second newcomer was not given Team/Shared as editor: ${JSON.stringify(given ?? null)}`);
    await ctx.close();
    log('new accounts: the card warned and saved, a sign-up waited for approval, the empty page said why');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
