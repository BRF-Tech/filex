// An installed app in each tenant (0.74, GitHub Discussion #136;
// docs/MULTI-TENANCY.md → Apps in a tenant):
//
//   node e2e/shots/tenantapps.mjs     (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/tenantapps/ (or SHOTS_OUT):
//
//   tenant-apps-1440.png    My tenant → Apps as the tenant's own administrator
//                           sees it: one app with its settings open - an
//                           address and a key of the tenant's own, the
//                           platform's currency, one the platform locked - and
//                           one the tenant switched off
//   app-tenants-1440.png    the same app's page → Tenants as the platform
//                           operator sees it: where it may run, who switched it
//                           off, whose settings are their own, and the settings
//                           a tenant may change
//
// The app is an example made for the picture: the module of
// backend/examples/app-pkglist, compiled here, under a manifest of its own
// (MANIFEST below) whose settings are what an app would let a tenant have. The
// manifest keeps the module's own name and version: filex refuses a module
// that describes itself as another app (describe_mismatch). Neither picture
// prints them, the label is what both show.
//
// It also MEASURES, in a real browser and in both languages (jsdom has no
// layout): at 1440 px both pages have no horizontal scroll and none of their
// controls sits on another. A failed measurement throws; the pictures are only
// written by a run that passed it.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium } from '@playwright/test';
import { goBuild } from '../../scripts/lib/go-build.mjs';
import { packBoardApp } from './board-app/pack.mjs';
import { growUntilShown } from './frame.mjs';
import { bootInstance, client, installReviewed, layoutProblems, log, mustSay, newContext, REPO, setLanguage, shot, signIn, sleep } from './scene.mjs';

const SET = 'tenantapps';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const ECE = { email: 'ece@acme.example', password: 'ece-shots-2026', display_name: 'Ece Aydın' };
const APP = 'pkglist';
const PLATFORM = { server: 'https://books.example.com', token: 'platform-key-not-a-real-secret', currency: 'eur', keep_pdf: 'true' };
const ACME = { server: 'https://books.acme.example', token: 'acme-key-not-a-real-secret' };

const MANIFEST = {
  manifest_version: 1,
  name: APP,
  version: '0.1.0',
  label: { en: 'Accounting inbox' },
  description: { en: "Hands e-invoices to your accounting system. An example app for filex's screenshots; it is not published." },
  languages: ['en'],
  permissions: ['settings'],
  thumbnails: { applies: { kind: 'file', ext: ['einvoice'] } },
  settings: [
    { key: 'server', type: 'string', label: { en: 'Accounting server' }, tenant_scoped: true },
    { key: 'token', type: 'password', secret: true, label: { en: 'API key' }, tenant_scoped: true },
    {
      key: 'currency',
      type: 'select',
      label: { en: 'Currency' },
      options: [
        { value: 'eur', label: { en: 'Euro' } },
        { value: 'gbp', label: { en: 'Pound sterling' } },
        { value: 'usd', label: { en: 'US dollar' } },
      ],
      tenant_scoped: true,
    },
    { key: 'keep_pdf', type: 'bool', label: { en: 'Keep the PDF beside the e-invoice' }, tenant_scoped: true },
  ],
};

async function main() {
  const tmp = mkdtempSync(join(tmpdir(), 'filex-shots-tenantapps-'));
  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0', FILEX_MULTI_TENANT: '1' } });
  const browser = await chromium.launch();
  try {
    const admin = client(inst.url);
    const put = (path, body) => admin.json(path, { method: 'PUT', body: JSON.stringify(body) });
    await admin.login(ADMIN.email, ADMIN.password);
    await admin.patch('/api/auth/profile', { locale: 'en', display_name: 'Dana Reyes' });

    const tenant = {};
    for (const [slug, name] of [
      ['acme', 'Acme Studio'],
      ['beta', 'Beta Works'],
      ['cedar', 'Cedar Clinic'],
    ]) {
      tenant[slug] = (await admin.post('/api/admin/providers', { slug, name, auth_type: 'local' })).id;
    }
    await admin.post('/api/admin/users', { ...ECE, role: 'admin', locale: 'en', provider_id: tenant.acme });

    // ── the apps, and what each side decided ────────────────────────────────
    const wasm = join(tmp, 'accounting.wasm');
    goBuild({ cwd: join(REPO, 'backend'), pkg: './examples/app-pkglist', out: wasm, goos: 'wasip1', goarch: 'wasm', buildmode: 'c-shared', log });
    const manifest = join(tmp, 'accounting.json');
    writeFileSync(manifest, `${JSON.stringify(MANIFEST, null, 2)}\n`);
    await installReviewed(admin, { manifest, wasm });
    const board = packBoardApp(tmp);
    await installReviewed(admin, { manifest: board.manifestPath, ui: board.uiZip });
    const app = (await admin.json('/api/admin/app-plugins')).plugins.find((p) => p.name === APP);
    if (!app) throw new Error(`${APP} is not in /api/admin/app-plugins after installing it`);

    // The operator: the platform's values, one setting nobody changes, and a
    // tenant the app may not run in.
    await put(`/api/admin/app-plugins/${app.id}/settings`, { values: PLATFORM });
    await put(`/api/admin/app-plugins/${app.id}/setting-locks`, { keys: ['keep_pdf'] });
    await put(`/api/admin/app-plugins/${app.id}/tenants/${tenant.cedar}`, { allowed: false });
    // The tenants: Acme's own server and key, Beta without the app, and Acme
    // without the other one.
    await put(`/api/admin/tenant/apps/${APP}/settings?tenant=${tenant.acme}`, { values: ACME });
    await put(`/api/admin/tenant/apps/${APP}/enabled?tenant=${tenant.beta}`, { enabled: false });
    await put(`/api/admin/tenant/apps/board/enabled?tenant=${tenant.acme}`, { enabled: false });
    await admin.post('/api/notifications/read-all', {});

    // ── the two pages ───────────────────────────────────────────────────────
    const own = await newContext(browser, { width: 1440, height: 900 });
    const epage = await own.newPage();
    await epage.goto(`${inst.url}/admin/login?local=1`);
    await epage.locator('#realm').waitFor({ timeout: 20_000 });
    await epage.fill('#realm', 'acme');
    await epage.fill('#email', ECE.email);
    await epage.fill('#password', ECE.password);
    await epage.click('button[type="submit"]');
    await epage.waitForURL(/\/admin\/(home|dashboard)([?#]|$)/, { timeout: 20_000 });
    const card = epage.getByTestId('tenant-apps');
    const openCard = async () => {
      await epage.goto(`${inst.url}/admin/my-tenant`);
      await epage.getByTestId(`tenant-app-settings-${APP}`).click({ timeout: 20_000 });
      await epage.getByTestId(`tenant-app-form-${APP}`).waitFor({ timeout: 20_000 });
      await epage.mouse.move(4, 4);
      await sleep(500);
    };

    const ctx = await newContext(browser, { width: 1440, height: 900 });
    const page = await ctx.newPage();
    await signIn(page, inst.url, ADMIN);
    const section = page.getByTestId('app-tenants');
    const openSection = async () => {
      await page.goto(`${inst.url}/admin/plugins/apps/${APP}`);
      await section.getByText('Cedar Clinic').waitFor({ timeout: 20_000 });
      await section.scrollIntoViewIfNeeded();
      await page.mouse.move(4, 4);
      await sleep(500);
    };

    // ── measure: both pages, both languages ─────────────────────────────────
    const problems = [];
    // Ece's account is her tenant's, and client.login() names no realm: her
    // language is set as she sets it, with her own session.
    const asEce = async (method, path, data) => {
      const res = await epage.request.fetch(`${inst.url}${path}`, { method, data });
      if (!res.ok()) throw new Error(`${method} ${path}: ${res.status()} ${(await res.text()).slice(0, 300)}`);
    };
    const ece = {
      patch: (path, body) => asEce('PATCH', path, body),
      json: (path, init) => asEce(init.method, path, JSON.parse(init.body)),
    };
    for (const locale of ['tr', 'en']) {
      await setLanguage(ece, epage, locale);
      await openCard();
      for (const x of await layoutProblems(epage)) problems.push(`${locale} My tenant: ${x}`);
      await setLanguage(admin, page, locale);
      await openSection();
      for (const x of await layoutProblems(page)) problems.push(`${locale} the app's page: ${x}`);
    }
    if (problems.length) throw new Error(`layout problems:\n  ${problems.join('\n  ')}`);
    log('both pages fit at 1440 px, in Turkish and English');

    // ── 1. the tenant's administrator ───────────────────────────────────────
    await growUntilShown(epage, ['document'], { max: 4000, what: 'My tenant' });
    await mustSay(card, "the tenant's Apps card", [
      'Accounting inbox',
      'Accounting server: Own value',
      "The platform's value: Euro",
      'Set by the platform for every tenant',
      'Board',
      'Off',
    ]);
    const typed = await epage.getByTestId('tenant-app-field-server').locator('input').first().inputValue();
    if (typed !== ACME.server) throw new Error(`the tenant's own server reads "${typed}", not ${ACME.server}`);
    if ((await epage.content()).includes(PLATFORM.token)) throw new Error("the platform's key is on the tenant's page");
    await shot(card, SET, 'tenant-apps-1440.png');
    await own.close();

    // ── 2. the platform operator ────────────────────────────────────────────
    await growUntilShown(page, ['document'], { max: 4000, what: "the app's page" });
    await mustSay(section, "the app's Tenants section", [
      'Acme Studio',
      'Accounting server, API key',
      'Switched off by the tenant',
      'Not allowed',
      'Settings a tenant may change',
      'Keep the PDF beside the e-invoice',
    ]);
    await shot(section, SET, 'app-tenants-1440.png');
    await ctx.close();
    log('an app in each tenant: the tenant administrator and the operator');
  } finally {
    await browser.close();
    await inst.stop();
    rmSync(tmp, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
