// Folder colors and emblems (0.66, GitHub #157, task #424): a folder's look,
// kept by filex and set by an app, drawn the same way in every view.
//
//   node e2e/shots/folderlooks.mjs       (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/folderlooks/ (or SHOTS_OUT):
//
//   look-dialog-1440.png        an app's "Folder color…" dialog on a folder:
//                               who sees it, filex's colors with a HEX box,
//                               and filex's emblems, drawn by filex's own
//                               field renderer (the `color` and `emblem`
//                               field types)
//   looks-grid-1440.png         the grid with folder previews: each folder in
//                               its color, its emblem on the front, the
//                               newest files rising out of it; one folder
//                               left as filex draws it
//   looks-grid-dark-1440.png    the same grid in the dark theme
//   looks-list-1440.png         the list: the same colors and emblems on the
//   looks-list-dark-1440.png    rows' small folders, light and dark
//   looks-gallery-1440.png      the gallery, light and dark: the files fan
//   looks-gallery-dark-1440.png out in front of each folder, and its emblem
//                               is a badge on the front's corner, over them
//   looks-picker-1440.png       the folder chooser behind "Move to…": every
//                               row in its folder's color with its emblem,
//                               the plain folder as filex draws it (0.67,
//                               task #426; 0.66 drew every row plain)
//
// Before each view is taken, every emblem is checked to stand in front of
// the files rising from its folder (0.66.0's first gallery drew it behind
// them: the color showed, the emblem did not).
//
// The app is backend/examples/app-folderlook, the smallest app that sets a
// folder's look (the published one is filex-folder-colors): built here to
// wasip1 and installed, so the looks are written the way an app writes them,
// through its job (`folder_look_set`), the first one through its dialog.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from '@playwright/test';
import { goBuild } from '../../scripts/lib/go-build.mjs';
import { encodePNG } from './fixtures.mjs';
import { SHOTS_RELEASE } from './release.mjs';
import {
  addLocalStorage,
  bootInstance,
  client,
  index,
  installApp,
  log,
  mustSay,
  newContext,
  seenEndedJobs,
  shootWhole,
  shot,
  signIn,
  sleep,
  uploadTree,
  waitForThumbs,
} from './scene.mjs';

const SET = 'folderlooks';
const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = join(HERE, '..', '..');
const APP_DIR = join(REPO, 'backend', 'examples', 'app-folderlook');
const APP = 'folderlook';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const STORAGE = 'Team';

/** The folders and the look each is given; Archive keeps filex's own. */
const LOOKS = [
  ['Clients', { scope: 'team', color: '#3b82f6', icon: 'briefcase' }],
  ['Design', { scope: 'team', color: '#ec4899', icon: 'star' }],
  ['Finance', { scope: 'team', color: '#22c55e', icon: 'check' }],
  ['Invoices', { scope: 'mine', color: '#f59e0b', icon: 'flag' }],
  ['Music', { scope: 'team', color: '#8b5cf6', icon: 'music' }],
  ['Photos', { scope: 'team', color: '#06b6d4', icon: 'photo' }],
  ['Projects', { scope: 'mine', color: '#6366f1', icon: 'code' }],
];
const PLAIN = 'Archive';
/** The folder the dialog is photographed on. */
const DIALOG_ON = 'Clients';

/** A picture that reads as a picture in a thumbnail: a sky, a horizon, a sun. */
function picture(width, height, sky, ground, sun) {
  return encodePNG(width, height, (x, y) => {
    const h = y / height;
    const dx = x - width * sun[0];
    const dy = y - height * sun[1];
    if (dx * dx + dy * dy < (height * 0.11) ** 2) return [255, 214, 90];
    if (h > 0.62 + 0.05 * Math.sin(x / 37)) return ground.map((c) => Math.round(c * (0.8 + 0.2 * (1 - h))));
    return sky.map((c, i) => Math.round(c + (i === 2 ? 40 : 10) * (1 - h)));
  });
}

/** The tree the storage is filled with, through filex's upload. */
function writeTree(dir) {
  const put = (rel, data) => {
    const full = join(dir, rel);
    mkdirSync(dirname(full), { recursive: true });
    writeFileSync(full, data);
  };
  put('Clients/Harbour Club - brief.md', '# Harbour Club\n\nThe brief for the spring campaign.\n');
  put('Clients/North Trail - contract.txt', 'Contract, North Trail Outfitters\n');
  put('Design/poster.png', picture(480, 320, [240, 150, 110], [70, 50, 60], [0.45, 0.55]));
  put('Design/cover.png', picture(480, 320, [120, 180, 230], [226, 200, 150], [0.75, 0.3]));
  put('Finance/budget 2026.csv', 'month,amount\nJanuary,1200\nFebruary,980\n');
  put('Invoices/INV-2026-031.txt', 'Invoice 31\n');
  put('Music/rehearsal notes.md', '# Rehearsal\n\nTempo 96.\n');
  put('Photos/harbour.png', picture(480, 320, [90, 140, 200], [40, 80, 120], [0.5, 0.35]));
  put('Photos/forest.png', picture(480, 320, [150, 190, 210], [60, 120, 70], [0.2, 0.25]));
  put('Photos/beach.png', picture(480, 320, [120, 180, 230], [226, 200, 150], [0.75, 0.3]));
  put('Projects/roadmap.md', '# Roadmap\n\n- Spring\n- Summer\n');
  put(`${PLAIN}/2025 report.txt`, 'The 2025 report.\n');
  put('Team notes.md', '# Team notes\n');
}

/** Clicks the toolbar's view button whose title names `view`. */
async function chooseView(page, view) {
  await page.evaluate((v) => {
    const re = new RegExp(v, 'i');
    const real = [...document.querySelectorAll('.fe-toolbar__view button')].filter(
      (b) => !b.closest('.fe-toolbar__measure') && !b.closest('[aria-hidden="true"]'),
    );
    real.find((b) => re.test(b.getAttribute('title') ?? ''))?.click();
  }, view);
}

/** Waits until every folder that has a look shows its emblem. */
async function looksDrawn(page, what) {
  await page
    .waitForFunction((n) => document.querySelectorAll('[style*="--flook-emblem"]').length >= n, LOOKS.length, { timeout: 20_000 })
    .catch(async () => {
      const n = await page.evaluate(() => document.querySelectorAll('[style*="--flook-emblem"]').length);
      throw new Error(`${what}: ${n} folder(s) show their emblem, want ${LOOKS.length}`);
    });
}

/**
 * Every folder preview's emblem is drawn over its folder's files: the stage
 * is one stacking context, so the emblem's z-index must be above each print's
 * and the front's, and it must be a box with a size. In the gallery it is the
 * badge.
 */
async function emblemsInFront(page, what, badge) {
  const bad = await page.evaluate((wantBadge) => {
    const z = (el) => {
      const v = getComputedStyle(el).zIndex;
      return v === 'auto' ? 0 : Number(v);
    };
    const out = [];
    for (const em of document.querySelectorAll('.fe-fmosaic__emblem')) {
      const stage = em.parentElement;
      const prints = [...stage.querySelectorAll(':scope > .fe-fmosaic__print')];
      if (!prints.length) continue;
      const name = em.closest('[data-fe-path]')?.getAttribute('data-fe-path') ?? '?';
      const box = em.getBoundingClientRect();
      const front = stage.querySelector(':scope > .fe-fmosaic__front');
      const under = [...prints, front].filter(Boolean).filter((p) => z(p) >= z(em));
      if (under.length || box.width < 6 || box.height < 6) out.push(`${name}: z ${z(em)} vs ${under.map(z).join('/')}, ${box.width}x${box.height}`);
      if (wantBadge && !em.classList.contains('fe-fmosaic__emblem--badge')) out.push(`${name}: not a badge`);
    }
    return out;
  }, badge);
  if (bad.length) throw new Error(`${what}: an emblem is not in front of its folder's files - ${bad.join('; ')}`);
}

async function openTeam(page, url) {
  await page.goto(`${url}/admin/explore?path=${encodeURIComponent(`${STORAGE}://`)}`);
  await page.locator('.fe-grid__card, .fe-list__row, .fe-gal__card, [data-fe-path]').first().waitFor({ timeout: 20_000 });
}

async function main() {
  const tmp = mkdtempSync(join(tmpdir(), 'filex-shots-folderlooks-'));
  const wasm = join(tmp, 'folderlook.wasm');
  goBuild({ cwd: join(REPO, 'backend'), pkg: './examples/app-folderlook', out: wasm, goos: 'wasip1', goarch: 'wasm', buildmode: 'c-shared', log });
  // ⚠ As shortlinks.mjs: the binary is stamped with SHOTS_RELEASE, and the
  // example names the release it ships with; the scene installs the manifest
  // with the range of the binary it runs on.
  const manifest = JSON.parse(readFileSync(join(APP_DIR, 'filex-app.json'), 'utf8'));
  manifest.filex = `>=${SHOTS_RELEASE.replace(/^v/, '')}`;
  const manifestPath = join(tmp, 'filex-app.json');
  writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`);

  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0' } });
  const browser = await chromium.launch();
  try {
    const admin = client(inst.url);
    await admin.login(ADMIN.email, ADMIN.password);
    await admin.patch('/api/auth/profile', { locale: 'en', display_name: 'Dana Reyes' });
    const team = await addLocalStorage(admin, STORAGE, inst.storageRoot('team'));
    const src = join(tmp, 'tree');
    writeTree(src);
    await uploadTree(admin, `${STORAGE}://`, src);
    // One sync to its end, so the listing does not open on "this storage's
    // first sync has not finished" (0.66.0's first chain run).
    await admin.post(`/api/admin/storages/${team.id}/sync`, {});
    for (let i = 0; i < 120; i++) {
      const runs = await admin.json(`/api/admin/storages/${team.id}/sync-runs?limit=3`);
      if ((runs.entries ?? []).some((r) => r.finished_at)) break;
      await sleep(250);
    }
    await waitForThumbs(admin, `${STORAGE}://Photos`, 3);
    await waitForThumbs(admin, `${STORAGE}://Design`, 2);
    await index(admin, `${STORAGE}://`);
    await installApp(admin, { name: APP, wasm, manifestPath, manifest });
    await admin.post('/api/notifications/read-all', {});

    // ── the dialog, on one folder, through the right-click menu ─────────
    const ctx = await newContext(browser, { height: 900 });
    const page = await ctx.newPage();
    await signIn(page, inst.url, ADMIN);
    await openTeam(page, inst.url);
    await chooseView(page, 'grid');
    const card = page.locator('.fe-grid__card--folder', { hasText: DIALOG_ON }).first();
    await card.waitFor({ timeout: 15_000 });
    await card.click({ button: 'right' });
    await page.getByRole('menuitem', { name: /^Folder color/ }).click();
    const view = page.getByTestId('plugin-view');
    await view.locator('.fe-look-pick').first().waitFor({ timeout: 20_000 });
    await view.getByRole('radio', { name: '#3b82f6' }).click();
    await view.getByRole('radio', { name: 'Briefcase' }).click();
    await mustSay(view, 'the dialog', ['Who sees it', 'Just for me', 'Color', 'Emblem']);
    await page.mouse.move(4, 4);
    await sleep(500);
    await shootWhole(page, page.locator('.fe-modal__card').last(), SET, 'look-dialog-1440.png', { restore: { width: 1440, height: 900 } });
    // Its Apply writes the person's own look, through the app's job.
    const queued = page.waitForResponse((r) => r.request().method() === 'POST' && r.url().includes(`/plugins/views/${APP}/look/event`));
    await page.getByTestId('plugin-view-action-apply').click();
    const res = await queued;
    if (res.status() !== 202) throw new Error(`Apply answered ${res.status()}: ${(await res.text()).slice(0, 300)}`);
    await view.waitFor({ state: 'hidden', timeout: 15_000 });
    await ctx.close();

    // ── the rest, the way the dialog's Apply sends them ─────────────────
    for (const [name, values] of LOOKS) {
      const sent = await admin.call(`/api/files/plugins/views/${APP}/look/event`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ event: 'submit', path: `${STORAGE}://${name}`, paths: [`${STORAGE}://${name}`], data: { values } }),
      });
      if (sent.status !== 202) throw new Error(`the look of ${name}: ${sent.status} ${(await sent.text()).slice(0, 300)}`);
      const { op } = await sent.json();
      let row = { status: 'queued' };
      for (let i = 0; i < 100 && !['ok', 'failed', 'partial', 'done'].includes(row.status); i++) {
        await sleep(200);
        row = await admin.json(`/api/files/ops/${op.id}`);
      }
      if (row.status !== 'ok' && row.status !== 'done') throw new Error(`the look of ${name}: the job ended ${row.status} ${JSON.stringify(row).slice(0, 300)}`);
    }
    const listed = await index(admin, `${STORAGE}://`);
    const missing = LOOKS.filter(([name]) => !(listed.files ?? []).find((f) => f.basename === name)?.look);
    if (missing.length) throw new Error(`the listing gives no look for ${missing.map(([n]) => n).join(', ')}: ${JSON.stringify((listed.files ?? []).find((f) => f.basename === missing[0][0]) ?? {}).slice(0, 400)}`);
    if ((listed.files ?? []).find((f) => f.basename === PLAIN)?.look) throw new Error(`${PLAIN} was meant to keep filex's own look`);
    log(`${LOOKS.length} folders carry a look; ${PLAIN} keeps filex's`);

    // ── every view, light and dark ──────────────────────────────────────
    for (const scheme of ['light', 'dark']) {
      for (const v of ['grid', 'list', 'gallery']) {
        const vctx = await newContext(browser, { scheme, height: 900 });
        const vpage = await vctx.newPage();
        await signIn(vpage, inst.url, ADMIN);
        if (scheme === 'dark') await vpage.evaluate(() => localStorage.setItem('filex.thememode', 'dark'));
        await openTeam(vpage, inst.url);
        await chooseView(vpage, v);
        const shape = { grid: 'stack', list: 'mini', gallery: 'fan' }[v];
        if (v !== 'grid') {
          await vpage.waitForFunction((cls) => document.querySelectorAll(`.fe-fmosaic--${cls}`).length >= 5, shape, { timeout: 20_000 });
        } else {
          await vpage.locator('.fe-grid.has-folder-previews').waitFor({ timeout: 15_000 });
        }
        await vpage.waitForFunction(() => document.querySelectorAll('.fe-fmosaic__print img').length >= 3, null, { timeout: 30_000 });
        await looksDrawn(vpage, `${scheme} ${v}`);
        await emblemsInFront(vpage, `${scheme} ${v}`, v === 'gallery');
        await mustSay(vpage.locator('main'), `the ${scheme} ${v}`, [...LOOKS.map(([n]) => n), PLAIN]);
        if (await vpage.getByText('first sync has not finished').count()) throw new Error(`the ${scheme} ${v} still says the first sync has not finished`);
        if (scheme === 'dark') {
          const dark = await vpage.evaluate(() => {
            const n = (getComputedStyle(document.querySelector('.fe')).backgroundColor.match(/\d+/g) ?? []).map(Number);
            return n.length >= 3 && (n[0] + n[1] + n[2]) / 3 < 128;
          });
          if (!dark) throw new Error(`the dark ${v} came out light`);
        }
        await seenEndedJobs(vpage);
        await vpage.mouse.move(4, 4);
        await sleep(800);
        await shot(vpage, SET, `looks-${v}${scheme === 'dark' ? '-dark' : ''}-1440.png`);
        await vctx.close();
      }
    }

    // ── the folder chooser behind "Move to…" (task #426) ────────────────
    // Each row is measured, not only photographed: a looked folder's icon
    // carries its color and its emblem, drawn as a box with a size, and the
    // plain folder carries neither.
    const pctx = await newContext(browser, { height: 900 });
    const ppage = await pctx.newPage();
    await signIn(ppage, inst.url, ADMIN);
    await openTeam(ppage, inst.url);
    await chooseView(ppage, 'list');
    const notes = ppage.locator('[data-fe-path]', { hasText: 'Team notes.md' }).first();
    await notes.waitFor({ timeout: 15_000 });
    await notes.click({ button: 'right' });
    await ppage.getByRole('menuitem', { name: /^Move to/ }).click();
    const picker = ppage.getByTestId('destpicker');
    await picker.waitFor({ timeout: 15_000 });
    const firstRow = picker.getByTestId(`destpicker-row-${LOOKS[0][0]}`);
    if (!(await firstRow.isVisible().catch(() => false))) {
      const storageRow = picker.getByTestId(`destpicker-row-${STORAGE}`);
      if (await storageRow.count()) await storageRow.click();
    }
    await firstRow.waitFor({ timeout: 15_000 });
    const want = Object.fromEntries(LOOKS.map(([name, v]) => [name, v.color]));
    await ppage
      .waitForFunction(
        (names) => names.every((n) => (document.querySelector(`[data-testid="destpicker-row-${n}"] .fe-destpick__rowicon`)?.getAttribute('style') ?? '').includes('--flook-emblem')),
        Object.keys(want),
        { timeout: 20_000 },
      )
      .catch(() => {
        throw new Error('the folder chooser: not every looked folder shows its emblem');
      });
    const rows = await ppage.evaluate(
      ({ names, plain }) =>
        [...names, plain].map((n) => {
          const icon = document.querySelector(`[data-testid="destpicker-row-${n}"] .fe-destpick__rowicon`);
          const emblem = icon?.querySelector('.fe-ftile__emblem');
          const box = emblem?.getBoundingClientRect();
          const tile = icon?.querySelector('.fe-ftile');
          return {
            name: n,
            color: icon ? getComputedStyle(icon).getPropertyValue('--flook').trim().toLowerCase() : null,
            drawn: tile ? getComputedStyle(tile).color : null,
            looked: !!icon?.querySelector('.fe-ftile--look'),
            emblem: box ? `${Math.round(box.width)}x${Math.round(box.height)}` : null,
          };
        }),
      { names: Object.keys(want), plain: PLAIN },
    );
    const rgb = (hex) => `rgb(${[1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16)).join(', ')})`;
    const wrong = rows.filter((r) =>
      r.name === PLAIN
        ? r.color || r.looked || r.emblem
        : r.color !== want[r.name] || r.drawn !== rgb(want[r.name]) || !r.looked || !r.emblem || Number(r.emblem.split('x')[0]) < 6,
    );
    if (wrong.length) throw new Error(`the folder chooser draws ${JSON.stringify(wrong)}`);
    log(`the folder chooser: ${rows.map((r) => `${r.name} ${r.color || 'plain'}${r.emblem ? ` emblem ${r.emblem}` : ''}`).join(', ')}`);
    await ppage.mouse.move(4, 4);
    await sleep(500);
    await shootWhole(ppage, ppage.locator('.fe-modal__card').last(), SET, 'looks-picker-1440.png', { restore: { width: 1440, height: 900 } });
    await pctx.close();
    log('folder looks: the dialog, the grid, list and gallery in light and dark, and the folder chooser');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
