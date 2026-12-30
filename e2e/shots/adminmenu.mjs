// The admin panel's side menu (GitHub #215, 0.76.1, docs/ADMIN-PANEL.md):
//
//   node e2e/shots/adminmenu.mjs     (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/adminmenu/ (or SHOTS_OUT):
//
//   people-1440.png        Admin → Users with the menu beside it: "Open files",
//                          the search, eight groups, People open, Users marked
//   security-dark-tr-1440.png  Admin → Sign-in limits in Turkish, in the dark
//                          theme - the same menu, translated
//   drawer-390.png         a phone: the Menu button's drawer, the same menu
//   search-old-name-1440.png  the search for "identity providers": the
//                          Sign-in methods page, "Was called Identity providers"
//   search-ldap-1440.png   the panel's search (task #168) for "ldap": the
//                          Sign-in methods page and its LDAP tab, found by a
//                          synonym
//   search-tr-390.png      a phone, in Turkish: the search over the window
//                          for "kullanici" (Kullanıcılar, folded)
//
// It also MEASURES, in a real browser (jsdom has no layout): every group
// opens inside the menu at 1024 and 1440 px in English and Turkish, no name
// is cut, nothing on the page scrolls sideways, the drawer fits a 390 px
// phone, the search's panel opens inside the window at both widths in both
// languages, and the phone's search covers the window. A failed measurement
// throws; the pictures are only written by a run that passed it.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { chromium } from '@playwright/test';
import { bootInstance, client, layoutProblems, log, mustSay, newContext, setLanguage, shot, signIn, sleep } from './scene.mjs';

const SET = 'adminmenu';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const PEOPLE = [
  { email: 'deniz@example.com', display_name: 'Deniz Kaya' },
  { email: 'ece@example.com', display_name: 'Ece Aydın' },
  { email: 'sam@example.com', display_name: 'Sam Carter' },
  { email: 'lena@example.com', display_name: 'Lena Fischer' },
  { email: 'omar@example.com', display_name: 'Omar Haddad' },
];

/** One menu on the page. */
async function settled(page) {
  const menu = page.getByTestId('side-menu');
  for (let i = 0; i < 50 && (await menu.count()) !== 1; i++) await sleep(100);
  if ((await menu.count()) !== 1) throw new Error(`expected one side menu, found ${await menu.count()}`);
  await sleep(300);
}

/** The groups, in the menu's order. */
const GROUPS = ['files', 'storage', 'people', 'security', 'connections', 'look', 'system', 'activity'];

/** Opens the group `id` (one of GROUPS) and returns its list, measured. */
async function openGroup(page, id, what) {
  await settled(page);
  const button = page.getByTestId(`nav-top-${id}`);
  if ((await button.getAttribute('aria-expanded')) !== 'true') await button.click();
  const panel = page.getByTestId(`nav-panel-${id}`);
  await panel.waitFor({ state: 'visible', timeout: 10_000 });
  await sleep(200);
  const box = await panel.boundingBox();
  const side = await page.getByTestId('admin-side').boundingBox();
  if (!box || !side) throw new Error(`${what}: the group or the menu has no box`);
  if (box.x < side.x || box.x + box.width > side.x + side.width + 0.5) throw new Error(`${what}: the group is wider than the menu`);
  const cut = await panel.locator('.fx-side__label').evaluateAll((els) => els.filter((e) => e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent));
  if (cut.length) throw new Error(`${what}: names cut short: ${cut.join(', ')}`);
  return panel;
}

async function main() {
  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0' } });
  const browser = await chromium.launch();
  try {
    const admin = client(inst.url);
    await admin.login(ADMIN.email, ADMIN.password);
    await admin.patch('/api/auth/profile', { locale: 'en', display_name: 'Dana Reyes' });
    for (const p of PEOPLE) {
      await admin.post('/api/admin/users', {
        email: p.email,
        password: `${p.email.split('@')[0]}-shots-2026`,
        display_name: p.display_name,
        role: 'user',
        locale: 'en',
      });
    }
    await admin.post('/api/notifications/read-all', {});

    // ── measure: every group, two widths, both languages ─────────────────
    const ctx = await newContext(browser, { width: 1440, height: 900 });
    const page = await ctx.newPage();
    await signIn(page, inst.url, ADMIN);
    const problems = [];
    for (const locale of ['en', 'tr']) {
      await setLanguage(admin, page, locale);
      for (const width of [1024, 1440]) {
        await page.setViewportSize({ width, height: 900 });
        await page.goto(`${inst.url}/admin/users`);
        await page.getByTestId('side-menu').first().waitFor({ timeout: 20_000 });
        for (const id of GROUPS) {
          try {
            await openGroup(page, id, `${locale} ${width}px ${id}`);
          } catch (err) {
            problems.push(err.message);
          }
          for (const x of await layoutProblems(page)) problems.push(`${locale} ${width}px, ${id} open: ${x}`);
        }
      }
    }
    if (problems.length) throw new Error(`layout problems:\n  ${problems.join('\n  ')}`);
    log('every group fits at 1024 and 1440 px, in English and Turkish');

    // ── 1. People over Admin → Users, English, light ─────────────────────
    await setLanguage(admin, page, 'en');
    await page.setViewportSize({ width: 1440, height: 760 });
    await page.goto(`${inst.url}/admin/users`);
    await page.getByTestId('side-menu').first().waitFor({ timeout: 20_000 });
    await page.getByText('Deniz Kaya').first().waitFor({ timeout: 20_000 });
    const people = await openGroup(page, 'people', 'People');
    await mustSay(people, 'the People group', ['Users', 'Groups', 'Roles', 'Folder access']);
    await page.mouse.move(1300, 700);
    await sleep(300);
    await shot(page, SET, 'people-1440.png');
    await ctx.close();

    // ── 2. Security in Turkish, dark ──────────────────────────────────────
    const dark = await newContext(browser, { scheme: 'dark', width: 1440, height: 900 });
    const dpage = await dark.newPage();
    await signIn(dpage, inst.url, ADMIN);
    await setLanguage(admin, dpage, 'tr');
    await dpage.goto(`${inst.url}/admin/login-security`);
    await dpage.getByTestId('side-menu').first().waitFor({ timeout: 20_000 });
    const guvenlik = await openGroup(dpage, 'security', 'Güvenlik');
    await mustSay(guvenlik, 'the Turkish Security group', ['Oturum açma yöntemleri', 'Oturum açma sınırları', 'Bot koruması', 'Şifreleme', 'Veri koruma']);
    await dpage.mouse.move(1300, 700);
    await sleep(300);
    await shot(dpage, SET, 'security-dark-tr-1440.png');
    await setLanguage(admin, dpage, 'en');
    await dark.close();

    // ── 4. A phone: the drawer ────────────────────────────────────────────
    const phone = await newContext(browser, { width: 390, height: 844 });
    const ppage = await phone.newPage();
    await signIn(ppage, inst.url, ADMIN);
    await ppage.goto(`${inst.url}/admin/users`);
    const toggle = ppage.getByTestId('nav-drawer-toggle');
    await toggle.first().waitFor({ timeout: 20_000 });
    for (let i = 0; i < 50 && (await toggle.count()) !== 1; i++) await sleep(100);
    if ((await toggle.count()) !== 1) throw new Error(`expected one Menu button, found ${await toggle.count()}`);
    await sleep(400);
    await toggle.click();
    const drawer = ppage.getByTestId('nav-drawer');
    await drawer.waitFor({ state: 'visible', timeout: 10_000 });
    await sleep(500);
    await mustSay(drawer, 'the drawer', ['Open files', 'Files', 'People', 'Users', 'Groups', 'System']);
    const box = await drawer.boundingBox();
    if (!box || box.x < -0.5 || box.x + box.width > 390.5) throw new Error(`the drawer does not fit a 390 px phone: ${JSON.stringify(box)}`);
    const sideways = await layoutProblems(ppage);
    if (sideways.some((p) => p.startsWith('the page scrolls sideways'))) throw new Error(`the phone page scrolls sideways: ${sideways.join('; ')}`);
    await shot(ppage, SET, 'drawer-390.png');
    await phone.close();

    // ── 5. The panel's search (task #168): it fits, then "ldap" at 1440 ──
    const sctx = await newContext(browser, { width: 1440, height: 900 });
    const spage = await sctx.newPage();
    await signIn(spage, inst.url, ADMIN);
    const searchProblems = [];
    for (const locale of ['en', 'tr']) {
      await setLanguage(admin, spage, locale);
      for (const width of [1024, 1440]) {
        await spage.setViewportSize({ width, height: 900 });
        await spage.goto(`${inst.url}/admin/dashboard`);
        await spage.getByTestId('side-menu').first().waitFor({ timeout: 20_000 });
        await settled(spage);
        await spage.getByTestId('panel-search-open').click();
        const layer = spage.getByTestId('panel-search');
        await layer.waitFor({ state: 'visible', timeout: 10_000 });
        await spage.getByTestId('panel-search-input').fill('se');
        await sleep(700);
        const sbox = await layer.boundingBox();
        if (!sbox || sbox.x < 0 || sbox.x + sbox.width > width + 0.5 || sbox.y + sbox.height > 900.5) {
          searchProblems.push(`${locale} ${width}px: the search panel does not fit the window (${JSON.stringify(sbox)})`);
        }
        for (const x of await layoutProblems(spage)) searchProblems.push(`${locale} ${width}px, search open: ${x}`);
        await spage.keyboard.press('Escape');
        await sleep(200);
      }
    }
    if (searchProblems.length) throw new Error(`search layout problems:\n  ${searchProblems.join('\n  ')}`);
    log('the search panel fits at 1024 and 1440 px, in English and Turkish');

    await setLanguage(admin, spage, 'en');
    await spage.setViewportSize({ width: 1440, height: 760 });
    await spage.goto(`${inst.url}/admin/users`);
    await spage.getByTestId('side-menu').first().waitFor({ timeout: 20_000 });
    await settled(spage);
    await spage.getByTestId('panel-search-open').click();
    await spage.getByTestId('panel-search-input').fill('ldap');
    const found = spage.getByTestId('panel-search');
    await found.waitFor({ state: 'visible', timeout: 10_000 });
    await sleep(700);
    await mustSay(found, 'the search for "ldap"', ['Pages', 'Sign-in methods', 'LDAP / Active Directory']);
    await shot(spage, SET, 'search-ldap-1440.png');
    await spage.getByTestId('panel-search-input').fill('identity providers');
    await sleep(700);
    await mustSay(found, 'the search for an old name', ['Sign-in methods', 'Was called Identity providers']);
    await shot(spage, SET, 'search-old-name-1440.png');
    await sctx.close();

    // ── 6. A phone, in Turkish: the search over the whole window ─────────
    const sphone = await newContext(browser, { width: 390, height: 844 });
    const sppage = await sphone.newPage();
    await signIn(sppage, inst.url, ADMIN);
    await setLanguage(admin, sppage, 'tr');
    await sppage.goto(`${inst.url}/admin/dashboard`);
    const searchButton = sppage.getByTestId('panel-search-open');
    await searchButton.first().waitFor({ timeout: 20_000 });
    for (let i = 0; i < 50 && (await searchButton.count()) !== 1; i++) await sleep(100);
    if ((await searchButton.count()) !== 1) throw new Error(`expected one search button, found ${await searchButton.count()}`);
    await sleep(400);
    await searchButton.click();
    await sppage.getByTestId('panel-search-input').fill('kullanici');
    const over = sppage.getByTestId('panel-search');
    await over.waitFor({ state: 'visible', timeout: 10_000 });
    await sleep(700);
    await mustSay(over, 'the Turkish phone search', ['Sayfalar', 'Kullanıcılar']);
    const obox = await over.boundingBox();
    if (!obox || obox.x < -0.5 || obox.width < 389) throw new Error(`the phone's search does not cover the window: ${JSON.stringify(obox)}`);
    const phoneSideways = await layoutProblems(sppage);
    if (phoneSideways.some((p) => p.startsWith('the page scrolls sideways'))) throw new Error(`the phone page scrolls sideways: ${phoneSideways.join('; ')}`);
    await shot(sppage, SET, 'search-tr-390.png');
    await setLanguage(admin, sppage, 'en');
    await sphone.close();
    log('People beside Users, Security in Turkish dark, the phone drawer, the search at 1440 and on a phone');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
