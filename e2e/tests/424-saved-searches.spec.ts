import { test, expect, type APIRequestContext } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { apiLogin, openSignedIn } from '../helpers/auth';
import { dropStorageByName, seedLocalStorage } from '../helpers/seed';

const drive = `e2e-smart-${Date.now()}`;
const endpoint = '/api/files/saved-searches';
async function upload(request: APIRequestContext, name: string, buffer: Buffer, mimeType = 'text/plain') {
  const res = await request.post('/api/files/manager?action=upload', {
    multipart: { path: `${drive}://`, 'file[]': { name, mimeType, buffer } },
  });
  expect(res.ok(), await res.text()).toBe(true);
}

test.beforeAll(async ({ request }) => {
  await seedLocalStorage(request, drive, `/tmp/filex-${drive}`);
  await apiLogin(request);
  await upload(request, 'unrelated.txt', Buffer.from('unrelated'));
  // A file the search finds from the start: "unrelated.txt is not there" is
  // only worth saying once the results are on screen.
  await upload(request, 'forecast-old.txt', Buffer.from('old'));
});
test.afterAll(async ({ request }) => { await dropStorageByName(request, drive); });

test('a personal folder saved in Advanced Search opens fresh results in a second browser', async ({ page, browser, request }) => {
  await apiLogin(request);
  const url = `/admin/explore?storage=${drive}`;
  // ⚠ The explorer reads the account's list once capabilities says the
  // server keeps one for this caller (`saved_searches`): waiting for that
  // read proves it (openSignedIn, not loginAs + goto: lesson #2129).
  await openSignedIn(page, url, { answer: endpoint });
  await page.getByTestId(`sidenav-storage-${drive}`).click();
  await page.getByTestId('drive-search-advanced').first().click();
  await page.getByTestId('advsearch-query').fill('forecast');
  await page.getByTestId('advsearch-save').click();
  // The name field opens ready to type over what it suggests (#700).
  await expect(page.getByTestId('saved-name')).toBeFocused();
  await page.getByTestId('saved-name').fill(drive);
  await expect(page.getByTestId('saved-name')).toHaveValue(drive);
  const response = page.waitForResponse(r => r.url().endsWith(endpoint) && r.request().method() === 'POST');
  await page.getByTestId('advsearch-save').click();
  const row = await (await response).json();
  expect(row.id).toBeTruthy();
  const second = await browser.newPage();
  try {
    await openSignedIn(second, url, { answer: endpoint });
    const folder = second.getByTestId('sidenav-saved-search').filter({ hasText: drive });
    await folder.click();
    // The results first, then what is not among them.
    await expect(second.getByText('forecast-old.txt', { exact: true }).first()).toBeVisible();
    await expect(second.getByText('unrelated.txt', { exact: true })).toHaveCount(0);
    // #224 e — the crumb says the search's own name, not the group's.
    await expect(second.locator('.fe-breadcrumb__crumb').last()).toContainText(drive);
    await upload(request, 'forecast.txt', Buffer.from('new'));
    await folder.click();
    await expect(second.getByText('forecast.txt', { exact: true }).first()).toBeVisible();
  } finally {
    await second.close();
    await request.delete(`${endpoint}/${row.id}`);
  }
});

// #224 c — a saved search that is gone (deleted elsewhere, or another
// account's) says so, instead of an empty listing that reads as "no results".
test('a saved search that is not there says so', async ({ page }) => {
  await openSignedIn(page, '/admin/explore#.search~0b5c2a4e-6f1d-4c8a-9e3b-2d7f1a6c9e40', { answer: endpoint });
  await expect(page.getByTestId('saved-search-problem')).toBeVisible();
  await expect(page.getByTestId('saved-search-problem')).toContainText('could not be found');
});

test('an image-only PDF is found by content after queued OCR', async ({ request }) => {
  test.setTimeout(150_000);
  await apiLogin(request);
  const settings = await request.get('/api/admin/search/settings');
  expect(settings.ok()).toBeTruthy();
  const { pdf_ocr_available, pdf_ocr, content } = await settings.json();
  test.skip(!pdf_ocr_available || !pdf_ocr || !content, 'requires content indexing, Poppler and Tesseract');
  const name = `${drive}.pdf`;
  await upload(request, name, readFileSync(new URL('../../backend/internal/search/testdata/orchard.pdf', import.meta.url)), 'application/pdf');
  await expect.poll(async () => {
    const answer = await request.get('/api/files/search?q=orchard&scope=content');
    return (await answer.json()).results.map((r: { name: string }) => r.name);
  }, { timeout: 125_000, intervals: [1000, 2000, 5000] }).toContain(name);
});
