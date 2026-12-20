// A multi-tenant install on the panel (0.73, GitHub #193; docs/TENANT-ADMIN.md
// → Allowed email domains, A tenant's people):
//
//   node e2e/shots/tenants.mjs     (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/tenants/ (or SHOTS_OUT):
//
//   tenant-page-1440.png        a tenant's page as the platform operator opens
//                               it: who administers it, its name and slug, and
//                               the email domains it accepts
//   groups-by-tenant-1440.png   the operator's Groups page: the Tenant column,
//                               the whole installation's group among the
//                               tenants', and the tenant filter
//   add-user-refused-1440.png   Add user as the tenant's own administrator
//                               sees it: an address outside the list, refused
//                               under the box with the accepted domains
//
// It also MEASURES, in a real browser and in both languages (jsdom has no
// layout): at 1440 px the two operator pages have no horizontal scroll and
// none of their controls sits on another. A failed measurement throws; the
// pictures are only written by a run that passed it.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { chromium } from '@playwright/test';
import { bootInstance, client, layoutProblems, log, mustSay, newContext, setLanguage, shot, signIn, sleep } from './scene.mjs';

const SET = 'tenants';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const ECE = { email: 'ece@acme.example', password: 'ece-shots-2026', display_name: 'Ece Aydın' };
const DOMAINS = ['acme.example', 'acme.co.uk', 'bücher.example'];

async function main() {
  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0', FILEX_MULTI_TENANT: '1' } });
  const browser = await chromium.launch();
  try {
    const admin = client(inst.url);
    await admin.login(ADMIN.email, ADMIN.password);
    await admin.patch('/api/auth/profile', { locale: 'en', display_name: 'Dana Reyes' });

    const acme = await admin.post('/api/admin/providers', { slug: 'acme', name: 'Acme Studio', auth_type: 'local', allowed_email_domains: DOMAINS });
    const beta = await admin.post('/api/admin/providers', { slug: 'beta', name: 'Beta Works', auth_type: 'local' });
    await admin.post('/api/admin/users', { ...ECE, role: 'admin', locale: 'en', provider_id: acme.id });
    for (const [name, tenant] of [
      ['Acme designers', acme.id],
      ['Acme editors', acme.id],
      ['Beta accounting', beta.id],
      ['Everyone', undefined],
    ]) {
      await admin.post('/api/admin/groups', { name, ...(tenant ? { provider_id: tenant } : {}) });
    }
    await admin.post('/api/notifications/read-all', {});

    const ctx = await newContext(browser, { width: 1440, height: 900 });
    const page = await ctx.newPage();
    await signIn(page, inst.url, ADMIN);
    const openTenant = async () => {
      await page.goto(`${inst.url}/admin/tenants/${acme.id}`);
      await page.getByTestId('tenant-email-domains').getByTestId('chip').nth(DOMAINS.length - 1).waitFor({ timeout: 20_000 });
      await page.mouse.move(4, 4);
      await sleep(500);
    };
    const openGroups = async () => {
      await page.goto(`${inst.url}/admin/groups`);
      await page.locator('[data-testid^="group-tenant-"]').nth(3).waitFor({ timeout: 20_000 });
      await page.mouse.move(4, 4);
      await sleep(500);
    };

    // ── measure: both pages, both languages ─────────────────────────────────
    const problems = [];
    for (const locale of ['en', 'tr']) {
      await setLanguage(admin, page, locale);
      await openTenant();
      for (const x of await layoutProblems(page)) problems.push(`${locale} tenant page: ${x}`);
      await openGroups();
      for (const x of await layoutProblems(page)) problems.push(`${locale} Groups: ${x}`);
    }
    if (problems.length) throw new Error(`layout problems:\n  ${problems.join('\n  ')}`);
    log('both pages fit at 1440 px, in English and Turkish');
    await setLanguage(admin, page, 'en');

    // ── 1. the tenant's page ────────────────────────────────────────────────
    await openTenant();
    await mustSay(page.locator('main'), "the tenant's page", ['Acme Studio', 'Ece Aydın', 'Add administrator', 'Allowed email domains', ...DOMAINS]);
    await shot(page, SET, 'tenant-page-1440.png');

    // ── 2. whose each group is ──────────────────────────────────────────────
    await page.setViewportSize({ width: 1440, height: 620 });
    await openGroups();
    await mustSay(page.locator('main'), 'Groups', ['Acme designers', 'Beta accounting', 'Acme Studio', 'Beta Works', 'Whole installation', 'Tenant']);
    await shot(page, SET, 'groups-by-tenant-1440.png');
    await ctx.close();

    // ── 3. the tenant's administrator, refused ──────────────────────────────
    const own = await newContext(browser, { width: 1440, height: 900 });
    const epage = await own.newPage();
    await epage.goto(`${inst.url}/admin/login?local=1`);
    await epage.locator('#realm').waitFor({ timeout: 20_000 });
    await epage.fill('#realm', 'acme');
    await epage.fill('#email', ECE.email);
    await epage.fill('#password', ECE.password);
    await epage.click('button[type="submit"]');
    await epage.waitForURL(/\/admin\/(home|dashboard)([?#]|$)/, { timeout: 20_000 });
    await epage.goto(`${inst.url}/admin/users`);
    await epage.getByTestId('users-add').click();
    const form = epage.getByTestId('user-create-form');
    await form.waitFor({ timeout: 20_000 });
    await form.locator('input[name="new-user-email"]').fill('sam@globex.example');
    await form.getByText('is not one of the email domains this tenant accepts').waitFor({ timeout: 10_000 });
    await mustSay(form, 'Add user', ['globex.example is not one of the email domains this tenant accepts', 'acme.co.uk']);
    await epage.evaluate(() => document.activeElement?.blur());
    // The dialog is taller than a 900 px window: v0.73.0's first take cut its
    // Cancel / Create row in half. The window grows until the whole card and
    // the margin above it fit, and is measured before the shutter.
    const card = epage.locator('div[role="dialog"]').filter({ has: form }); // the card, not the <dialog> around it
    for (let i = 0; i < 4; i++) {
      const box = await card.boundingBox();
      const view = epage.viewportSize();
      if (!box || !view) throw new Error('Add user: the dialog has no box to measure');
      if (box.y >= 0 && box.y + box.height + Math.min(box.y, 40) <= view.height) break;
      await epage.setViewportSize({ width: 1440, height: Math.ceil(box.y + box.height + Math.max(box.y, 24)) });
      await sleep(300);
    }
    const fitted = await card.boundingBox();
    if (!fitted || fitted.y < 0 || fitted.y + fitted.height > (epage.viewportSize()?.height ?? 0)) {
      throw new Error('Add user: the dialog still runs past the window');
    }
    await epage.mouse.move(4, 4);
    await sleep(500);
    await shot(epage, SET, 'add-user-refused-1440.png');
    await own.close();
    log("a tenant's page, Groups by tenant, and an address its administrator is refused");
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
