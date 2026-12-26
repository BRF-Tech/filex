/**
 * 581 - AI search (docs/AI-SEARCH.md), end to end with a fake model server
 * (e2e/lib/fake-embed.mjs).
 *
 * Off by default: no "By meaning" in Advanced search, no Suggest button, and
 * not one request to the provider. Set up on Admin, Settings, AI search - the
 * page names the address first - a question finds the file that is about it
 * though they share no word, and a suggested tag is on the file only once the
 * person picks it.
 *
 * RED PROOF: before this feature the page, the scope and the button did not
 * exist; the "off" test is red when the capabilities say `ai_search` on
 * whatever the settings are.
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { dropStorageByName, findNodeIdByBasename, newAuthedRequest, seedLocalStorage } from '../helpers/seed';
import { settled } from '../helpers/stable';
import { startFakeEmbed, type FakeEmbed } from '../lib/fake-embed.mjs';

const STORAGE = `e2eaisearch${Date.now()}`;
const FILE = 'march.txt';
const OTHER = 'trip.txt';
const PAGE = '/api/admin/ai-search';

async function openExplorer(page: Page) {
  await page.goto('/drive/explore');
  await page.getByTestId(`sidenav-storage-${STORAGE}`).click();
  await expect(page.locator(`.fe__body [data-fe-path="${STORAGE}://${FILE}"]`).first()).toBeVisible();
}

async function openTags(page: Page) {
  await page.locator(`.fe__body [data-fe-path="${STORAGE}://${FILE}"]`).first().click({ button: 'right' });
  const entry = await settled(page.getByRole('menuitem', { name: /^(tags|etiketler)…?/i }), { samples: 5, interval: 150 });
  await entry.click();
  await entry.dispose();
  const picker = page.locator('.filex-tag-picker').last();
  await expect(picker).toBeVisible();
  await expect(picker).not.toHaveClass(/is-loading/);
  return picker;
}

test.describe.serial('AI search', () => {
  let api: APIRequestContext;
  let ai: FakeEmbed;
  let node = 0;

  test.beforeAll(async ({ playwright, baseURL, request }) => {
    ai = await startFakeEmbed({ tags: ['http://evil.example', 'Invoice'] });
    api = await newAuthedRequest(playwright, baseURL ?? '');
    await dropStorageByName(request, STORAGE);
    await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
    for (const [name, text] of [
      [FILE, 'Please settle the invoice for March.\n'],
      [OTHER, 'Our hotel is by the beach.\n'],
    ]) {
      const up = await api.post('/api/files/manager?action=upload', {
        multipart: { path: `${STORAGE}://`, 'file[]': { name, mimeType: 'text/plain', buffer: Buffer.from(text) } },
      });
      expect(up.ok(), `upload: ${up.status()}`).toBeTruthy();
    }
    // The text is extracted by a queue job; the AI search reads what it left.
    await expect
      .poll(async () => {
        const res = await api.get('/api/files/search?q=settle&scope=content');
        return ((await res.json()).results as { name: string }[]).map((r) => r.name);
      }, { timeout: 60_000 })
      .toContain(FILE);
    node = Number(await findNodeIdByBasename(api, `${STORAGE}://`, FILE));
  });

  test.afterAll(async ({ request }) => {
    await api.patch(PAGE, {
      data: {
        search_enabled: false, tags_enabled: false, provider: '', base_url: '', allow_private: false,
        embed_model: '', tag_model: '', index_per_minute: 60,
      },
    });
    await dropStorageByName(request, STORAGE);
    await api.dispose();
    await ai.close();
  });

  test.beforeEach(async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
    await loginAs(page);
  });

  test('off: nothing on the screen, and nobody is asked', async ({ page }) => {
    await openExplorer(page);
    await page.getByTestId('drive-search-advanced').first().click();
    await expect(page.getByTestId('advsearch-query')).toBeVisible();
    await expect(page.getByTestId('advsearch-scope-meaning')).toHaveCount(0);
    const caps = await (await api.get('/api/files/capabilities')).json();
    expect(caps.ai_search).toEqual({ meaning: false, tags: false });
    expect((await api.get('/api/files/search?q=owe&scope=meaning')).status()).toBe(409);
    expect((await api.post('/api/files/manager/tags/suggest', { data: { node_id: node } })).status()).toBe(409);
    expect(ai.requests).toEqual([]);
  });

  test('its page names the address, needs a word for a private one, and turns it on', async ({ page }) => {
    await page.goto('/admin/ai-search');
    await expect(page.getByTestId('ai-search-state')).toHaveText(/Off|Kapalı/);
    await page.getByTestId('ai-search-provider-openai').click();
    await page.locator('input[name="ai-search-base-url"]').fill(ai.url);
    await expect(page.getByTestId('ai-search-address')).toHaveText(ai.url);
    await page.locator('input[name="ai-search-embed_model"]').fill('fake-embed');
    await page.locator('input[name="ai-search-tag_model"]').fill('fake-chat');

    // The fake is on this machine: refused until the administrator says so.
    await page.getByTestId('ai-search-test').click();
    await expect(page.getByTestId('ai-search-test-result')).toContainText(/private network|özel/);
    expect(ai.requests).toEqual([]);
    await page.locator('input[name="ai-search-allow-private"]').check();
    await page.getByTestId('ai-search-test').click();
    await expect(page.getByTestId('ai-search-models-embed_model')).toContainText('fake-embed');

    await page.getByTestId('ai-search-save').click();
    // Saved; the two switches are thrown over the API, where their state is
    // read back in the same answer.
    await expect.poll(async () => (await (await api.get(PAGE)).json()).base_url).toBe(ai.url);
    const on = await api.patch(PAGE, { data: { search_enabled: true, tags_enabled: true, index_per_minute: 6000 } });
    expect(on.ok(), await on.text()).toBeTruthy();
    const body = await on.json();
    expect([body.search_state, body.tags_state]).toEqual(['on', 'on']);
    await expect
      .poll(async () => {
        const res = await api.get('/api/files/search?scope=meaning&q=what+do+I+owe');
        return ((await res.json()).results as { name: string }[]).map((r) => r.name);
      }, { timeout: 60_000 })
      .toContain(FILE);
  });

  test('a question finds the file it is about', async ({ page }) => {
    await openExplorer(page);
    await page.getByTestId('drive-search-advanced').first().click();
    await page.getByTestId('advsearch-scope-meaning').click();
    await page.getByTestId('advsearch-query').fill('which bill do I owe');
    await expect(page.getByTestId('advsearch-scope-hint')).toContainText(/AI provider|AI sağlayıcısına/);
    // Typing asks nobody; Search does. The count of results is asked 450 ms
    // after the last key, so "nobody" is only known once that has gone by.
    await page.waitForTimeout(1500);
    expect(ai.requests.some((r) => r.body.includes('which bill'))).toBe(false);
    await page.getByTestId('advsearch-submit').click();
    await expect(page.getByText(FILE, { exact: true }).first()).toBeVisible();
    await expect(page.getByText(OTHER, { exact: true })).toHaveCount(0);
    expect(ai.requests.some((r) => r.body.includes('which bill'))).toBe(true);
  });

  test('a suggested tag is on the file only when it is picked', async ({ page }) => {
    const tagsOf = async () => (await (await api.get(`/api/files/manager/tags?node_id=${node}`)).json()).tags ?? [];
    await openExplorer(page);
    const picker = await openTags(page);
    await picker.getByTestId('tag-suggest').click();
    await expect(picker.getByTestId('tag-suggestion-Invoice')).toBeVisible();
    // The model also answered an address: that is no tag.
    await expect(picker.getByTestId('tag-suggestions')).not.toContainText('evil');
    expect(await tagsOf()).toEqual([]);
    await picker.getByTestId('tag-suggestion-Invoice').click();
    await expect(picker.locator('.filex-tag')).toContainText('Invoice');
    await expect.poll(tagsOf).toEqual(['Invoice']);
  });
});
