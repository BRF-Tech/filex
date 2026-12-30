// Working without the server (docs/DESKTOP.md → Working without the server):
//
//   node e2e/shots/offline.mjs     (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/offline/ (or SHOTS_OUT):
//
//   offline-folder-1280.png    a kept folder while the server is away: the
//                              strip with the number of changes that wait, and
//                              the clock on the rows they are about
//   offline-waiting-1280.png   the list behind that number
//
// ⚠ The desktop app is an Electron window and the test chain's shots job has
// no Electron. What it shows here is the explorer itself, so the scene mounts
// that component the way the app does (`<filex-explorer>` from this build's
// /embed.js, with `config.desktopSync`), and plays the app's half: what the
// computer keeps and what waits. The window's own frame is not in the picture.
// The app and its engine doing it are measured by
// desktop/scripts/offline-e2e.mjs.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { chromium } from '@playwright/test';
import { SCENE_NOW } from './clock.mjs';
import { bootInstance, client, log, mustSay, newContext, shot, sleep } from './scene.mjs';

const SET = 'offline';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const DIR = 'Team://Field work';
const HOUR = 3_600_000;
const file = (name, size, hoursAgo) => ({ path: `${DIR}/${name}`, basename: name, type: 'file', size, modified: SCENE_NOW - hoursAgo * HOUR, here: true });
const folder = (name, hoursAgo) => ({ ...file(name, 0, hoursAgo), type: 'dir' });
const ITEMS = [
  folder('Photos', 30),
  folder('Site visit September', 1),
  file('harbour-hall-measurements.xlsx', 48_230, 2),
  file('inspection-report.docx', 91_400, 1),
  file('offer-final.docx', 63_120, 26),
  file('parts-list.csv', 5_310, 75),
  file('safety-checklist.pdf', 214_800, 120),
];
const wait = (kind, name, more = {}) => ({ pair: 'field', path: `${DIR}/${name}`, kind, dir: false, since: SCENE_NOW - HOUR, ...more });
const PENDING = {
  paused: false,
  total: 5,
  items: [
    wait('new', 'Site visit September', { dir: true }),
    wait('changed', 'harbour-hall-measurements.xlsx', { since: SCENE_NOW - 2 * HOUR }),
    wait('new', 'inspection-report.docx'),
    wait('move', 'offer-final.docx', { from: `${DIR}/offer-draft-3.docx` }),
    wait('remove', 'old-price-list.csv', { since: SCENE_NOW - 2 * HOUR }),
  ],
};

const HOST = (url) => `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>filex</title>
<style>html, body { margin: 0; height: 100%; } filex-explorer { display: block; height: 100vh; }</style></head>
<body><filex-explorer id="fx"></filex-explorer>
<script type="module">
  const done = async () => {};
  document.getElementById('fx').config = {
    apiBase: ${JSON.stringify(url)},
    auth: { kind: 'none' },
    locale: 'en',
    theme: 'light',
    sideNav: false,
    initialPath: ${JSON.stringify(DIR)},
    storages: [{ name: 'Team' }],
    desktopSync: {
      kept: async () => [{ remote: ${JSON.stringify(DIR)}, local: '/home/dana/filex/Field work' }],
      status: async () => ({ running: false, active: null }),
      keep: done, unkeep: done, reveal: done,
      offline: async (dir) => (dir.replace(/\\/+$/, '') === ${JSON.stringify(DIR)}
        ? { kind: 'here', whole: true, can_write: true, items: ${JSON.stringify(ITEMS)} }
        : { kind: 'not_here' }),
      openOffline: async () => 'opened',
      offlineDo: async () => ({ ok: true }),
      offlinePending: async () => (${JSON.stringify(PENDING)}),
      online: () => {},
    },
  };
  await import('/embed.js');
</script></body></html>`;

async function main() {
  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0' } });
  const browser = await chromium.launch();
  try {
    await client(inst.url).login(ADMIN.email, ADMIN.password);
    const ctx = await newContext(browser, { width: 1280, height: 640 });
    const page = await ctx.newPage();
    const host = `${inst.url}/desktop-window.html`;
    // The server is away: only the page and the component's own files answer.
    await page.route(/\/api\//, (r) => r.abort('connectionrefused'));
    await page.route(host, (r) => r.fulfill({ contentType: 'text/html', body: HOST(inst.url) }));
    await page.goto(host);
    const banner = page.getByTestId('offline-banner');
    await banner.waitFor({ timeout: 30_000 });
    await page.getByTestId('offline-waiting-open').waitFor({ timeout: 20_000 });
    await mustSay(banner, 'the strip', ['The server cannot be reached', '5 waiting']);
    await mustSay(page.locator('filex-explorer'), 'the folder', ['inspection-report.docx', 'offer-final.docx']);
    await page.mouse.move(4, 630);
    await sleep(900);
    await shot(page, SET, 'offline-folder-1280.png');

    await page.getByTestId('offline-waiting-open').click();
    const list = page.getByTestId('offline-waiting');
    await list.waitFor({ timeout: 10_000 });
    await mustSay(list, 'the list', ['old-price-list.csv', 'offer-draft-3.docx']);
    await page.evaluate(() => document.activeElement?.blur());
    await page.mouse.move(4, 630);
    await sleep(700);
    await shot(page, SET, 'offline-waiting-1280.png');
    await ctx.close();
    log('the folder and the list of what waits');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
