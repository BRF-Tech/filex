/**
 * An explorer that is the page (task #501): the web component in a host page
 * of its own, on a phone upright and on its side, light and dark, in English
 * and Turkish.
 *
 * Red before: the box was always framed and at least 420 px tall, so on a
 * phone on its side (under 420 px) its end was off the screen; a host had to
 * watch the explorer's class list to learn light or dark; and the first-use
 * tour opened in the browser's language while the account's was being read.
 *
 * And the print page in the phone apps (task #456): framed from the Android
 * app's origin it loads, every other page of filex is refused.
 */
import fs from 'node:fs';
import path from 'node:path';
import { test, expect, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { readWebPrefs, restoreWebPrefs } from '../helpers/prefs';
import { dropStorageByName, seedLocalStorage, storageRoot } from '../helpers/seed';

const STORE = `e2e-fill-${Date.now()}`;
const MOUNT = `/tmp/filex-${STORE}`;
const BAR = 56;

test.beforeAll(async ({ request }) => {
  const root = storageRoot(MOUNT);
  fs.mkdirSync(path.join(root, 'Reports'), { recursive: true });
  for (let i = 1; i <= 12; i++) fs.writeFileSync(path.join(root, `note-${i}.txt`), `note ${i}\n`);
  await seedLocalStorage(request, STORE, MOUNT);
});
test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORE);
});

/** The host page: a bar, and the explorer in the rest of the window. */
async function mount(page: Page, config: Record<string, unknown>, opts: { tour?: boolean } = {}) {
  await page.route('**/e2e-host-501', (route) =>
    route.fulfill({
      contentType: 'text/html',
      body: `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<style>html,body{margin:0;height:100%}body{display:flex;flex-direction:column}
#bar{flex:none;height:${BAR}px;background:#777}#slot{flex:1;min-height:0;overflow:auto}</style></head>
<body><div id="bar"></div><div id="slot"></div><script type="module" src="/embed.js"></script></body></html>`,
    }),
  );
  await page.goto('/e2e-host-501');
  await page.evaluate(
    ({ config, tour }) => {
      if (!tour) localStorage.setItem('filex.tourDone', '1');
      const w = window as unknown as { themes: unknown[] };
      w.themes = [];
      const el = document.createElement('filex-explorer') as HTMLElement & { config?: unknown };
      el.style.cssText = 'display:block;height:100%';
      el.addEventListener('theme-change', (e) => w.themes.push((e as CustomEvent).detail[0]));
      el.config = { apiBase: location.origin, auth: { kind: 'none' }, pathPersist: 'none', ...config };
      document.querySelector('#slot')!.append(el);
    },
    { config, tour: !!opts.tour },
  );
}

const themes = (page: Page) => page.evaluate(() => (window as unknown as { themes: unknown[] }).themes);

for (const view of [
  { name: 'upright', width: 390, height: 844 },
  { name: 'on its side', width: 740, height: 340 },
]) {
  for (const locale of ['en', 'tr']) {
    for (const theme of ['light', 'dark']) {
      test(`fill: ${view.name}, ${locale}, ${theme}`, async ({ page }, testInfo) => {
        await page.setViewportSize({ width: view.width, height: view.height });
        await loginAs(page);
        await page.evaluate((l) => localStorage.setItem('filex.embed.locale', l), locale);
        await mount(page, { fill: true, locale, theme, defaultAdapter: STORE, initialPath: `${STORE}://` });
        await expect(page.locator('#slot').getByText('Reports', { exact: true }).first()).toBeVisible({ timeout: 15_000 });
        const m = await page.evaluate(() => {
          const slot = document.querySelector('#slot')!;
          const fe = document.querySelector('#slot .fe') as HTMLElement;
          const body = document.querySelector('#slot .fe__body') as HTMLElement;
          const cs = getComputedStyle(fe);
          const box = (e: Element) => {
            const r = e.getBoundingClientRect();
            return [r.left, r.top, r.width, r.height].map(Math.round);
          };
          return {
            slot: box(slot), fe: box(fe), body: box(body),
            border: cs.borderTopWidth, radius: cs.borderTopLeftRadius,
            scrolls: slot.scrollHeight - slot.clientHeight,
            sideways: document.documentElement.scrollWidth - window.innerWidth,
          };
        });
        const file = testInfo.outputPath('fill.png');
        await page.screenshot({ path: file });
        await testInfo.attach('fill', { path: file, contentType: 'image/png' });
        expect(m.fe, 'the explorer is its slot, edge to edge').toEqual(m.slot);
        expect([m.border, m.radius]).toEqual(['0px', '0px']);
        expect(m.scrolls, 'nothing runs off the end').toBe(0);
        expect(m.sideways).toBeLessThanOrEqual(0);
        expect(m.body[3], `room for the files (${JSON.stringify(m)})`).toBeGreaterThanOrEqual(100);
        expect(await themes(page)).toEqual([{ mode: theme, dark: theme === 'dark' }]);
      });
    }
  }
}

test('without fill it keeps its frame, and is never taller than the window', async ({ page }) => {
  await page.setViewportSize({ width: 740, height: 340 });
  await loginAs(page);
  await mount(page, { locale: 'en', initialPath: `${STORE}://` });
  const fe = page.locator('#slot .fe').first();
  await expect(fe).toBeVisible();
  const box = () => fe.evaluate((e) => ({ h: Math.round(e.getBoundingClientRect().height), b: getComputedStyle(e).borderTopWidth }));
  expect(await box()).toEqual({ h: 340, b: '1px' });
  await page.setViewportSize({ width: 740, height: 460 });
  expect(await box()).toEqual({ h: 420, b: '1px' });
});

test('auto follows the device while it is open, and says so', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' });
  await loginAs(page);
  await mount(page, { fill: true, theme: 'auto', locale: 'en', initialPath: `${STORE}://` });
  await expect.poll(() => themes(page)).toEqual([{ mode: 'auto', dark: false }]);
  const ground = () => page.locator('#slot .fe').first().evaluate((e) => getComputedStyle(e).backgroundColor);
  const light = await ground();
  await page.emulateMedia({ colorScheme: 'dark' });
  await expect.poll(() => themes(page)).toEqual([{ mode: 'auto', dark: false }, { mode: 'auto', dark: true }]);
  expect(await ground()).not.toBe(light);
});

test('the tour opens in the account’s language, not in the browser’s first', async ({ page }) => {
  await loginAs(page);
  await page.evaluate(() => {
    localStorage.removeItem('filex.tourDone');
    localStorage.removeItem('filex.embed.locale');
  });
  // The account may have been offered the tour by a spec before this one: it
  // depends on which specs share the server (a shard).
  const { tour: _seen, ...prefs } = await readWebPrefs(page.request);
  await restoreWebPrefs(page.request, prefs);
  // The account speaks Turkish and answers later than the tour would open.
  await page.route('**/api/auth/me', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    if (body.user) body.user.locale = 'tr';
    await new Promise((r) => setTimeout(r, 2500));
    await route.fulfill({ response: res, json: body });
  });
  await page.addInitScript(() => {
    const w = window as unknown as { titles: string[] };
    w.titles = [];
    new MutationObserver(() => {
      const t = document.querySelector('.fe-tour')?.textContent?.trim();
      if (t && !w.titles.includes(t)) w.titles.push(t);
    }).observe(document, { subtree: true, childList: true, characterData: true });
  });
  await mount(page, { fill: true, initialPath: `${STORE}://` }, { tour: true });
  await expect(page.locator('.fe-tour')).toBeVisible({ timeout: 10_000 });
  const titles = await page.evaluate(() => (window as unknown as { titles: string[] }).titles);
  expect(titles.length).toBeGreaterThan(0);
  for (const t of titles) expect(t).toMatch(/İleri|Geç|Sonraki|Atla/);
});

test('the Android app’s origin may frame the print page and no other page', async ({ page, baseURL }) => {
  const refused: string[] = [];
  page.on('console', (m) => {
    if (/frame-ancestors/.test(m.text())) refused.push(m.text());
  });
  await page.route('https://localhost/**', (route) =>
    route.fulfill({ contentType: 'text/html', body: '<!doctype html><title>app</title><body></body>' }),
  );
  // The server under a public https name, answered by the real one: Chromium
  // lets no page frame 127.0.0.1 from another host, WebKit no http from https.
  await page.route('https://files.example.test/**', async (route) => {
    const u = new URL(route.request().url());
    await route.fulfill({ response: await route.fetch({ url: `${baseURL}${u.pathname}` }) });
  });
  const server = 'https://files.example.test';
  await page.goto('https://localhost/');
  const ready = await page.evaluate(
    (src) =>
      new Promise<boolean>((resolve) => {
        window.addEventListener('message', (e) => {
          if ((e.data as { type?: string })?.type === 'filex:print-ready') resolve(true);
        });
        setTimeout(() => resolve(false), 8000);
        const f = document.createElement('iframe');
        f.src = src;
        document.body.append(f);
      }),
    `${server}/_print/`,
  );
  expect(ready, 'the print page did not start in the app’s frame').toBe(true);
  expect(refused).toEqual([]);
  await page.evaluate((src) => {
    const f = document.createElement('iframe');
    f.src = src;
    document.body.append(f);
  }, `${server}/admin/`);
  await expect.poll(() => refused.length, { message: 'filex’s own pages stay refused' }).toBeGreaterThan(0);
});
