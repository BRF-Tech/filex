// A start without the server, in a language pack's language. The explorer
// draws a pack's words and reads them from the server; opened with the server
// away it said all of it in English, the list of what waits too.
//
// The app is really closed and started again on the same profile. Then: the
// server is back and says other words, the kept file is damaged, and the
// account signs out.
//
//   FILEX_SERVER (http://) / FILEX_EMAIL / FILEX_PASSWORD / FILEX_STORAGE, as
//   for the other scripts here; the account administers the server (it
//   installs a small language pack). FILEX_LANGUAGE_PACK is a pack's
//   filex-app.json with German to use instead. FILEX_SHOTS_DIR saves
//   screenshots. scripts/chain/job/desktop.sh runs it after offline-e2e.mjs.

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

import { DIRECT, hangUp, line } from './lib/relay.mjs';

// After the address is set: the harness reads it when it is loaded.
const { STORAGE, arrived, check, failures, finish, launchApp, rowEvent, setAccountLanguage, signIn, skipTour, sleep } = await import('./lib/harness.mjs');

const RUN = `offlang-${Date.now()}`;
const SHOTS = process.env.FILEX_SHOTS_DIR || '';

const packOf = (version, away, open) => ({
  manifest_version: 1, name: 'lang-offline-e2e', version, label: { en: 'German for a test' }, description: { en: 'A few German words.' },
  permissions: [], ui_locales: { de: { 'offline.banner': away, 'offline.banner_work': away, 'offline.waiting': 'Wartend: {count}', 'desktop.tray.quit': open } },
});
const NOW = 'Der Server ist weg, sagt die zweite Fassung.';
const given = process.env.FILEX_LANGUAGE_PACK ? JSON.parse(fs.readFileSync(process.env.FILEX_LANGUAGE_PACK, 'utf8')) : null;
const FIRST = given ?? packOf('0.0.1', 'Der Server ist weg, sagt die erste Fassung.', 'Beenden');
const SECOND = given
  ? { ...given, version: '99.0.0', ui_locales: { de: { ...given.ui_locales.de, 'offline.banner': NOW, 'offline.banner_work': NOW } } }
  : packOf('0.0.2', NOW, 'Beenden');
const has = (text, pack) => ['offline.banner', 'offline.banner_work'].some((k) => text.includes(pack.ui_locales.de[k]));

async function until(what, ms = 60_000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(500)) if (await what()) return true;
  return false;
}

async function main() {
  const keptRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-offlang-'));
  const env = { FILEX_TEST_PICK_DIR: keptRoot, FILEX_TEST_NO_OPEN: '1' };
  let { app, home, profile } = await launchApp({ env });
  let { win, adminToken } = await signIn(app);
  await skipTour(win).catch(() => {});
  const direct = (p, init = {}) => fetch(DIRECT + p, { ...init, headers: { Authorization: `Bearer ${adminToken}`, ...(init.headers ?? {}) } });
  // Installed, or upgraded when an earlier version of it is there.
  const install = async (pack) => {
    const listed = await (await direct('/api/admin/app-plugins')).json();
    const there = [listed].flatMap((l) => (Array.isArray(l) ? l : Object.values(l).filter(Array.isArray).flat())).find((p) => p?.name === pack.name);
    const form = new FormData();
    form.append('manifest', new Blob([JSON.stringify(pack)]), 'filex-app.json');
    const res = await direct(`/api/admin/app-plugins${there ? `/${there.id}/upgrade` : ''}`, { method: 'POST', body: form });
    if (!res.ok) throw new Error(`installing the pack failed (${res.status}): ${(await res.text()).slice(0, 300)}`);
  };
  await install(FIRST);
  {
    const mk = await direct('/api/files/manager?action=newfolder', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: `${STORAGE}://`, name: RUN }) });
    if (!mk.ok) throw new Error(`seeding the folder failed (${mk.status})`);
  }
  const form = new FormData();
  form.append('path', `${STORAGE}://${RUN}/`);
  form.append('file[]', new Blob(['one'], { type: 'text/plain' }), 'bericht.txt');
  if (!(await direct('/api/files/manager?action=upload', { method: 'POST', body: form })).ok) throw new Error('seeding the file failed');

  const acc = await win.evaluate(async () => (await window.filexApp.getState()).accounts[0].id);
  await setAccountLanguage(win, 'de');
  check('the window speaks German', await until(async () => (await win.evaluate(() => document.documentElement.lang)) === 'de', 20_000));
  await win.evaluate(([a, r]) => window.filexApp.syncKeep(a, r), [acc, `${STORAGE}://${RUN}`]);
  const baselines = path.join(home, '.filex', 'sync', 'baseline');
  check('a folder is kept', await until(() => fs.existsSync(baselines) && fs.readdirSync(baselines).length > 0, 90_000));
  const dir = path.join(profile, 'explorer-languages');
  const files = () => (fs.existsSync(dir) ? fs.readdirSync(dir) : []);
  const keptText = () => { try { return fs.readFileSync(path.join(dir, files()[0]), 'utf8'); } catch { return ''; } };
  check('the account has one kept language', await until(() => files().length === 1 && has(keptText(), FIRST), 15_000), files().join(' '));

  const again = async () => {
    await app.close();
    ({ app } = await launchApp({ env, profile, home }));
    win = await arrived(await app.firstWindow(), /^app:\/\/filex/);
    await until(() => win.evaluate(() => !!document.querySelector('filex-explorer')), 40_000);
    await skipTour(win).catch(() => {});
  };
  const banner = () => win.locator('[data-testid="offline-banner"]');
  const told = () => banner().textContent({ timeout: 1000 }).catch(() => '');
  const shot = async (name) => {
    if (!SHOTS) return;
    fs.mkdirSync(SHOTS, { recursive: true });
    await win.screenshot({ path: path.join(SHOTS, `${name}.png`) });
  };

  // ── started without the server ──
  line(false);
  await again();
  check('started without the server, the window opens on what is kept', await until(() => banner().isVisible(), 40_000));
  await until(async () => has(await told(), FIRST), 5000);
  check('and the explorer speaks German', has(await told(), FIRST), await told());
  await rowEvent(win, STORAGE, ['dblclick']);
  await sleep(1500);
  await shot('offline-start-de');

  // ── the server is back, with other words ──
  await install(SECOND);
  line(true);
  check('the server is back', await until(async () => !(await banner().isVisible()), 60_000));
  await again();
  check('the kept words are the server’s of now', await until(() => has(keptText(), SECOND), 30_000));

  // ── a file nobody can read ──
  fs.writeFileSync(path.join(dir, files()[0]), '{"server":"x","strings":');
  line(false);
  await again();
  check('a damaged file does not keep the window from opening', await until(() => banner().isVisible(), 40_000));
  check('it speaks English then', (await told()).includes('The server cannot be reached'), await told());
  line(true);
  check('and the server’s answer mends it', await until(async () => {
    if (await banner().isVisible()) return false;
    return has(keptText(), SECOND);
  }, 100_000));

  // ── signed out ──
  await win.evaluate((a) => { void window.filexApp.signOut(a); }, acc).catch(() => {});
  check('signed out, nothing of it is left', await until(() => files().length === 0, 30_000), files().join(' '));

  await direct('/api/files/manager?action=delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ items: [{ path: `${STORAGE}://${RUN}`, type: 'dir' }] }) }).catch(() => {});
  await app.close();
  await hangUp();
  finish();
}

main().catch((e) => {
  console.error(e);
  process.exit(failures() || 1);
});
