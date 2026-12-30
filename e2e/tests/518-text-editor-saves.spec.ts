/**
 * 518 - GitHub #190: the built-in text editor saved, every answer was 200,
 * and the file was 0 bytes.
 *
 * The reporter (v0.70.1, PostgreSQL, per-item access control on) saved a .txt
 * with Ctrl+S and the Save button, some saves in quick pairs, closed the
 * editor and opened it again: it showed the text from before the saves, and a
 * second account saw an empty file. Two faults, both in the one viewer every
 * host mounts (packages/core PreviewModal):
 *
 *   - the autosave a keystroke starts was not cancelled when the editor went
 *     away, and it read `monacoEditor ? getValue() : ''` after the editor was
 *     disposed: closing within 1.5 s of the last keystroke saved an EMPTY file;
 *   - the text was read through the preview's minute of browser cache, so the
 *     file opened again showed the older text, and the next save wrote it back.
 *
 * Measured here in a real browser against a real binary, on a storage with
 * access control on, with a writer (editor grant) and a second account:
 *
 *   1. a burst of Ctrl+S, the Save button and Ctrl+S, then more typing and the
 *      viewer closed at once: every save the page sent carries the text, none
 *      is empty, the file holds the last text, and the file opened again shows
 *      it (not the browser's older copy);
 *   2. the second account reads the same text, in the editor and through the
 *      API (Turkish, dark);
 *   3. a file changed elsewhere while the editor holds older text: the file
 *      keeps the newer bytes, and the person's text is saved beside it under
 *      the name the notice says (English dark, Turkish light).
 *
 * Pictures: E2E_SHOTS_DIR, when set.
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { apiLogin, openSignedIn } from '../helpers/auth';
import { dropStorageByName, seedLocalStorage } from '../helpers/seed';

const STORE = `e2e-190-${Date.now()}`;
const FILE = 'notes.txt';
const QUALIFIED = `${STORE}://${FILE}`;
const SHOTS = process.env.E2E_SHOTS_DIR || '';

const WRITER = { email: 'writer-190@e2e.test', password: 'Writer-190-pass-word', name: 'Writer', locale: 'en' };
const READER = { email: 'okur-190@e2e.test', password: 'Okur-190-parola-uzun', name: 'Okur', locale: 'tr' };

const NBSP = String.fromCharCode(160);

test.describe.configure({ mode: 'serial' });

/** The file as the server holds it, read through the API as `api`'s account. */
async function fileText(api: APIRequestContext): Promise<string> {
  const r = await api.get(`/api/files/manager?action=preview&path=${encodeURIComponent(QUALIFIED)}`);
  expect(r.ok(), `preview: ${r.status()}`).toBe(true);
  return r.text();
}

/** The size of the file every save of the page left (…/coedit/{sid}/save). The
 *  request's own body is a Blob, which Playwright does not show. */
function recordSaves(page: Page): number[] {
  const sent: number[] = [];
  page.on('response', async (res) => {
    if (res.ok() && res.request().method() === 'PUT' && /\/coedit\/[0-9a-f]+\/save$/.test(new URL(res.url()).pathname)) {
      sent.push(Number(((await res.json()) as { size?: number }).size ?? -1));
    }
  });
  return sent;
}

async function openExplorer(page: Page, who: { email: string; password: string }, theme: 'light' | 'dark') {
  await page.addInitScript((mode) => localStorage.setItem('filex.theme', mode), theme);
  await openSignedIn(page, `/admin/explore?storage=${encodeURIComponent(STORE)}`, who);
  await expect(page.locator(`[data-fe-path="${QUALIFIED}"]`).first()).toBeVisible({ timeout: 20_000 });
}

/** Opens the file (one click: the suite's open trigger) and waits for Monaco. */
async function openEditor(page: Page) {
  await page.locator(`[data-fe-path="${QUALIFIED}"]`).first().click();
  await expect(page.locator('.fe-together')).toBeVisible();
  await expect(page.locator('.fe-together .fe-code-editor .view-lines'), 'the editor mounts').toBeVisible({ timeout: 20_000 });
}

/**
 * The key Monaco's Ctrl+S and select-all take. Monaco reads its keymap from
 * the user agent, and Playwright's WebKit says Macintosh: there both are Meta
 * (Control+A only goes to the line's start), as 314-templates found.
 */
function mod(page: Page): 'Meta' | 'Control' {
  return page.context().browser()?.browserType().name() === 'webkit' ? 'Meta' : 'Control';
}

/** Ctrl+S (Cmd+S) in the editor. */
async function saveKey(page: Page) {
  await page.keyboard.press(`${mod(page)}+s`);
}

/** The text Monaco shows (its spaces are no-break spaces on screen). */
async function editorText(page: Page): Promise<string> {
  const raw = (await page.locator('.fe-together .fe-code-editor .view-lines').textContent()) ?? '';
  return raw.split(NBSP).join(' ');
}

/** Replaces the editor's text the way a person does. */
async function replaceText(page: Page, text: string) {
  await page.locator('.fe-together .fe-code-editor .view-lines').click();
  await page.keyboard.press(`${mod(page)}+a`);
  await page.keyboard.type(text);
}

async function closeViewer(page: Page) {
  await page.getByTestId('viewer-close').first().click();
  await expect(page.getByTestId('viewer-close')).toHaveCount(0);
}

test.describe('the text editor saves what it holds (#190)', () => {
  let admin: APIRequestContext;
  let reader: APIRequestContext;

  test.beforeAll(async ({ request, playwright, baseURL }) => {
    await dropStorageByName(request, STORE);
    await seedLocalStorage(request, STORE, `/tmp/filex-${STORE}`, { rbac_enabled: true });
    await apiLogin(request);
    const up = await request.post('/api/files/manager?action=upload', {
      multipart: { path: `${STORE}://`, 'file[]': { name: FILE, mimeType: 'text/plain', buffer: Buffer.from('first words') } },
    });
    expect(up.ok(), `upload: ${up.status()} ${await up.text()}`).toBe(true);

    for (const u of [WRITER, READER]) {
      await request.post('/api/admin/users', {
        data: { email: u.email, password: u.password, display_name: u.name, role: 'user', locale: u.locale },
      });
    }
    const raw = (await (await request.get('/api/admin/users')).json()) as
      | { id: number; email: string }[]
      | { users?: { id: number; email: string }[]; items?: { id: number; email: string }[] };
    const list = Array.isArray(raw) ? raw : (raw.users ?? raw.items ?? []);
    for (const u of [WRITER, READER]) {
      const row = list.find((x) => x.email === u.email);
      expect(row, `${u.email} exists`).toBeTruthy();
      const g = await request.post('/api/files/permissions', {
        data: { path: `${STORE}://`, user_id: row!.id, level: 'editor', is_dir: true },
      });
      expect(g.ok(), `grant ${u.email}: ${g.status()} ${await g.text()}`).toBe(true);
    }

    admin = await playwright.request.newContext({ baseURL });
    await apiLogin(admin);
    reader = await playwright.request.newContext({ baseURL });
    await apiLogin(reader, READER.email, READER.password);
  });

  test.afterAll(async ({ request }) => {
    await admin?.dispose();
    await reader?.dispose();
    await apiLogin(request);
    await dropStorageByName(request, STORE);
  });

  test('a burst of saves, then closing at once: every save carries the text, and the file keeps the last', async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    const sent = recordSaves(page);
    await openExplorer(page, WRITER, 'light');
    await openEditor(page);
    // Polled: the editor shows before its text is drawn (WebKit on the
    // PostgreSQL run read the lines in between and saw none).
    await expect.poll(() => editorText(page)).toContain('first words');

    await replaceText(page, 'saved by');
    // Ctrl+S, more words and Ctrl+S while the first is on its way, then the
    // Save button: as fast as a person can.
    await saveKey(page);
    await page.keyboard.type(' the writer');
    await saveKey(page);
    await page.getByTestId('together-save').click({ timeout: 2_000 }).catch(() => undefined) // saved already: nothing to press;
    await expect.poll(() => fileText(admin)).toBe('saved by the writer');
    if (SHOTS) await page.screenshot({ path: `${SHOTS}/190-en-light-saved.png` });

    // More text, and the viewer closed at once.
    await page.locator('.fe-together .fe-code-editor .view-lines').click();
    await page.keyboard.press(mod(page) === 'Meta' ? 'Meta+ArrowDown' : 'Control+End');
    await page.keyboard.type(' and a tail');
    await closeViewer(page);
    await expect.poll(() => fileText(admin)).toBe('saved by the writer and a tail');
    // Past the moment the old autosave went off with an empty editor.
    await page.waitForTimeout(2500);
    expect(await fileText(admin)).toBe('saved by the writer and a tail');

    expect(sent.length, 'saves were sent').toBeGreaterThan(0);
    for (const size of sent) expect(size, 'an empty save').toBeGreaterThan(0);

    // Opened again at once: the text it was closed with, not the browser's
    // copy from the first opening.
    await openEditor(page);
    await expect.poll(() => editorText(page)).toContain('saved by the writer and a tail');
    await closeViewer(page);
  });

  test('the second account reads the same text, in the editor and through the API', async ({ page }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    expect(await fileText(reader)).toBe('saved by the writer and a tail');
    await openExplorer(page, READER, 'dark');
    await openEditor(page);
    await expect.poll(() => editorText(page)).toContain('saved by the writer and a tail');
    await expect(page.locator('html')).toHaveAttribute('lang', 'tr');
    if (SHOTS) await page.screenshot({ path: `${SHOTS}/190-tr-dark-second-account.png` });
    await closeViewer(page);
  });

  for (const c of [
    { who: WRITER, theme: 'dark' as const, lang: 'en', said: /The file was changed elsewhere/ },
    { who: READER, theme: 'light' as const, lang: 'tr', said: /başka yerde değişti/ },
  ]) {
    test(`a file changed elsewhere is not written over (${c.lang}, ${c.theme})`, async ({ page }) => {
      test.setTimeout(90_000);
      await page.setViewportSize({ width: 1280, height: 800 });
      await openExplorer(page, c.who, c.theme);
      await openEditor(page);
      const before = await fileText(admin);
      await expect.poll(() => editorText(page)).toContain(before);

      // Somebody else saves the file meanwhile.
      const other = await admin.post('/api/files/save-text', { data: { path: QUALIFIED, content: `changed by someone else (${c.lang})` } });
      expect(other.ok(), `the other save: ${other.status()}`).toBe(true);

      await replaceText(page, `older text, edited (${c.lang})`);
      await saveKey(page);
      const conflict = page.getByTestId('together-note');
      await expect(conflict).toBeVisible();
      await expect(conflict).toContainText(c.said);
      expect(await fileText(admin), 'the newer file keeps its bytes').toBe(`changed by someone else (${c.lang})`);
      if (SHOTS) await page.screenshot({ path: `${SHOTS}/190-${c.lang}-${c.theme}-conflict.png` });

      // The person's text is beside it, under the name the notice says.
      const listed = await admin.get(`/api/files/manager?action=index&path=${encodeURIComponent(`${STORE}://`)}`);
      const names = ((await listed.json()).files as Array<{ basename: string }>).map((f) => f.basename);
      const said = (await conflict.textContent()) ?? '';
      const copy = names.find((n) => n !== FILE && said.includes(n));
      expect(copy, `a copy the notice names, of ${names.join(', ')}`).toBeTruthy();
      const kept = await admin.get(`/api/files/manager?action=preview&path=${encodeURIComponent(`${STORE}://${copy}`)}`);
      expect(await kept.text()).toBe(`older text, edited (${c.lang})`);
      await closeViewer(page);
    });
  }
});
