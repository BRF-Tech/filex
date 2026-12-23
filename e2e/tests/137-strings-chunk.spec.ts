/**
 * 137 - the panel's strings are a chunk of their own (web/vite.config.ts
 * `strings`), and nobody notices:
 *
 *   1. the first paint is in words: no key of the catalogue (`login.title`)
 *      and no empty heading is ever on the page, in English and in Turkish;
 *   2. the chunk is in the worker's precache beside the main one, and the
 *      panel opened with the network gone still has its words.
 *
 * ⚠ The words are read from the first mutation on, not once the page has
 * settled: a chunk that came late would show its keys for a moment only.
 */
import { test, expect, type Page } from '@playwright/test';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
type Catalogue = Record<string, unknown> & { login: { title: string; subtitle: string } };
const strings = (lang: string) =>
  JSON.parse(fs.readFileSync(path.resolve(HERE, `../../web/src/locales/${lang}.json`), 'utf8')) as Catalogue;
const ROOTS = Object.keys(strings('en'));

async function open(page: Page, lang: string) {
  await page.addInitScript(
    ({ lang, roots }) => {
      localStorage.setItem('filex.locale', lang);
      const key = new RegExp(`^(${roots.join('|')})(\\.[A-Za-z0-9_-]+)+$`);
      const w = window as unknown as { seen: string[] };
      w.seen = [];
      new MutationObserver(() => {
        for (const el of document.querySelectorAll('h1, h2, p, label, button, a, span')) {
          const text = el.textContent?.trim() ?? '';
          if (key.test(text) || (el.tagName === 'H1' && text === '')) w.seen.push(`${el.tagName} "${text}"`);
        }
      }).observe(document, { childList: true, subtree: true, characterData: true });
    },
    { lang, roots: ROOTS },
  );
  await page.goto('/admin/login');
}

async function inWords(page: Page, lang: string, when: string) {
  const { login } = strings(lang);
  await expect(page.getByRole('heading', { name: login.title, exact: true }).first(), when).toBeVisible({ timeout: 20_000 });
  await expect(page.getByText(login.subtitle, { exact: true }), when).toBeVisible();
  expect(await page.evaluate(() => (window as unknown as { seen: string[] }).seen), `${when}: keys or empty headings painted`).toEqual([]);
}

for (const lang of ['en', 'tr']) {
  test(`the first paint is in words (${lang})`, async ({ page }) => {
    await open(page, lang);
    await inWords(page, lang, 'first visit');
  });

  test.describe('with the network gone', () => {
    test.use({ serviceWorkers: 'allow' });

    test(`the panel still has its words (${lang})`, async ({ page, context, browserName }) => {
      test.skip(browserName !== 'chromium', 'only Chromium takes a worker offline with its page');
      test.setTimeout(120_000);
      await open(page, lang);
      const kept = () =>
        page.evaluate(async () => {
          const out: string[] = [];
          for (const name of await caches.keys()) {
            for (const r of await (await caches.open(name)).keys()) out.push(new URL(r.url).pathname);
          }
          return out;
        });
      // The precache is whole once the worker is active; the first load is not
      // under it, so the page is opened again before the network goes.
      await page.evaluate(() => navigator.serviceWorker.ready.then(() => true));
      await expect.poll(async () => (await kept()).some((u) => /\/assets\/strings-[^/]+\.js$/.test(u)), { timeout: 60_000 }).toBe(true);
      expect((await kept()).some((u) => /\/assets\/index-[^/]+\.js$/.test(u)), 'the main chunk').toBe(true);
      await page.reload();
      await context.setOffline(true);
      await page.goto('/admin/login');
      expect(await page.evaluate(() => !!navigator.serviceWorker.controller)).toBe(true);
      await inWords(page, lang, 'offline');
    });
  });
}
