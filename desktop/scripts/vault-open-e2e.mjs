// A document in a vault that `filex vault mount` has open, opened with filex:
// the real app, the real command and the system's own WebDAV client.
//
// No copy of it may reach the server: there it would be plain text. The whole
// storage of the server is searched for the document's sentence.
//
// FILEX_EXPECT=plain turns the expectation round: a run against a release that
// still made the copy (0.75.0), with this file and lib/probe-app.mjs put into
// its desktop/scripts.
//
// FILEX_ONLY=open leaves out what is about synced folders, for a release that
// has no `filex sync add --not-filex` yet (0.75).
//
// Needs an empty filex instance started with FILEX_E2E_VAULT=1; on Linux root,
// /dev/fuse and davfs2 as well, on Windows the WebClient service:
//   FILEX_SERVER=http://127.0.0.1:8899 FILEX_EMAIL=... FILEX_PASSWORD=... \
//     node --experimental-strip-types desktop/scripts/vault-open-e2e.mjs

import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';

import { DESKTOP, REPO, EMAIL, PASSWORD, SERVER, _electron, check, finish, signIn, sleep } from './lib/harness.mjs';
import { installProbeApp } from './lib/probe-app.mjs';

const ELECTRON_BIN = createRequire(import.meta.url)('electron');
const FIXTURES = path.join(REPO, 'backend/internal/e2edecrypt/testdata/vault-web');
const VAULT_PASSWORD = JSON.parse(fs.readFileSync(path.join(FIXTURES, 'secrets.json'), 'utf8')).cases['web-vault'].password;
const SENTENCE = 'the password of the safe is 4711';
const PLAIN = process.env.FILEX_EXPECT === 'plain';
const LINUX = process.platform === 'linux';
const WINDOWS = process.platform === 'win32';
const FILEX = path.join(REPO, 'bin', WINDOWS ? 'filex.exe' : 'filex');

const until = async (fn, ms = 60_000) => {
  for (const end = Date.now() + ms; ;) {
    const got = await Promise.resolve().then(fn).catch(() => null);
    if (got || Date.now() > end) return got;
    await sleep(250);
  }
};

let token = null;
const api = (p, init = {}) => fetch(`${SERVER}${p}`, { ...init, headers: { ...(token ? { Authorization: `Bearer ${token}` } : {}), ...(init.headers ?? {}) } });
const login = await api('/api/auth/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ email: EMAIL, password: PASSWORD, remember: true }) });
if (!login.ok) throw new Error(`login: ${login.status}`);
token = (await login.json()).token;

const store = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-vault-store-'));
fs.cpSync(path.join(FIXTURES, 'web-vault'), path.join(store, 'Kasa'), { recursive: true });
const made = await api('/api/admin/storages', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify({ name: 'team', driver: 'local', mount_path: store, config: { path: store }, sync_mode: 'fsnotify', enabled: true, read_only: false }),
});
if (!made.ok) throw new Error(`storage: ${made.status} ${await made.text()}`);
await installProbeApp(api);

/** Files of the server's storage the sentence can be read in. */
// ⚠ Every storage: a working copy goes to the first one the account can write
// to, which need not be the vault's.
const listed = await (await api('/api/admin/storages')).json();
const roots = (Array.isArray(listed) ? listed : listed.storages).map((s) => s.config?.path).filter(Boolean);
check('every storage is searched', roots.includes(store), roots.join());
const readable = () => roots.flatMap((root) => fs.readdirSync(root, { recursive: true, withFileTypes: true }))
  .filter((e) => e.isFile()).map((e) => path.join(e.parentPath, e.name)).filter((f) => fs.readFileSync(f).includes(SENTENCE));

const home = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-vault-home-'));
const at = WINDOWS ? 'V:\\' : path.join(home, 'Kasa');
if (!WINDOWS) fs.mkdirSync(at);
const HOMES = { HOME: home, USERPROFILE: home };
const vault = spawn(FILEX, ['vault', 'mount', 'team://Kasa', WINDOWS ? 'V:' : at, '--password-stdin'], {
  env: { ...process.env, ...HOMES, FILEX_URL: SERVER, FILEX_TOKEN: token }, stdio: ['pipe', 'pipe', 'pipe'],
});
let said = '';
for (const out of [vault.stdout, vault.stderr]) out.on('data', (b) => { said += b; });
vault.stdin.end(`${VAULT_PASSWORD}\n`);

const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-vault-profile-'));
const env = { ...process.env, ...HOMES, FILEX_NO_BROWSER: '1', FILEX_NO_UPDATE: '1' };
const argv = [DESKTOP, `--user-data-dir=${profile}`, '--lang=en-US'];
/** What the system calls the vault's drive, "" while there is none. */
const mounted = () => {
  if (WINDOWS) return spawnSync('net', ['use', 'V:'], { encoding: 'utf8' }).stdout.split('\n')[1]?.trim() ?? '';
  const real = fs.realpathSync(home);
  const list = LINUX ? fs.readFileSync('/proc/self/mountinfo', 'utf8') : spawnSync('/sbin/mount', { encoding: 'utf8' }).stdout;
  return list.split('\n').find((l) => l.includes(` ${at} `) || l.includes(` ${path.join(real, 'Kasa')} `)) ?? '';
};
const app = await _electron.launch({ args: argv, cwd: DESKTOP, env });
try {
  await signIn(app, { label: 'vault-open-e2e' });
  const up = await until(() => mounted() !== '' && fs.readdirSync(at).length > 0);
  check('the vault is open as a folder', Boolean(up), said);
  console.log('the system calls it:', mounted());
  const plan = path.join(at, 'Plan.docx');
  fs.writeFileSync(plan, SENTENCE);
  check('it reads as plain text there', fs.readFileSync(plan, 'utf8') === SENTENCE);
  check('and nowhere on the server', readable().length === 0, readable().join());

  const second = spawn(ELECTRON_BIN, [...argv, plan], { cwd: DESKTOP, env, stdio: 'ignore' });
  await new Promise((r) => second.on('exit', r));
  if (PLAIN) {
    const copies = (await until(() => (readable().length ? readable() : null))) ?? [];
    check('MEASURED: a readable copy is on the server', copies.length > 0, copies.join());
  } else {
    const log = () => fs.readFileSync(path.join(profile, 'logs', 'filex-desktop.log'), 'utf8');
    // The words of 0.76, and those of 0.75.
    const refused = await until(() => /Plan\.docx (?:was not opened|is in a vault that is open)/.test(log()));
    check('it is not opened, and the person is told', Boolean(refused), refused ? '' : log().split('\n').slice(-12).join('\n'));
    await sleep(5000);
    check('no readable copy is on the server', readable().length === 0, readable().join());
    const usual = path.join(home, 'Usual.docx');
    fs.writeFileSync(usual, 'an ordinary document');
    const third = spawn(ELECTRON_BIN, [...argv, usual], { cwd: DESKTOP, env, stdio: 'ignore' });
    await new Promise((r) => third.on('exit', r));
    check('an ordinary document still opens', Boolean(await until(() => roots.some((root) => fs.readdirSync(root, { recursive: true }).some((f) => String(f).endsWith('Usual.docx'))))));
  }
  if (!PLAIN && process.env.FILEX_ONLY !== 'open') {
    const sync = async (...args) => {
      const p = spawn(FILEX, ['sync', ...args], { env: { ...process.env, ...HOMES }, stdio: ['ignore', 'pipe', 'pipe'] });
      let text = '';
      for (const out of [p.stdout, p.stderr]) out.on('data', (b) => { text += b; });
      return { code: await new Promise((r) => p.on('exit', r)), text };
    };
    const vaultAdded = await sync('add', at, 'team://Mirror');
    check('the vault is not taken as a synced folder', vaultAdded.code !== 0 && /open vault/.test(vaultAdded.text) && !/--not-filex/.test(vaultAdded.text), vaultAdded.text);
    const insisted = await sync('add', '--not-filex', at, 'team://Mirror');
    check('nor when the person says that it is none', insisted.code !== 0, insisted.text);

    // On Linux: a WebDAV drive of this computer that is not filex's own kind: the
    // server's address, attached with davfs2.
    if (LINUX) await ordinaryShare(sync);
  }
} catch (err) {
  check('the run', false, String(err?.stack ?? err));
} finally {
  await app.close().catch(() => {});
  if (vault.exitCode === null) vault.kill('SIGINT');
  await until(() => vault.exitCode !== null || vault.signalCode, 30_000);
}
finish();

async function ordinaryShare(sync) {
  const share = path.join(home, 'share');
  fs.mkdirSync(share);
  const mounted = spawn('mount', ['-t', 'davfs', `${SERVER}/dav/team/`, share], { stdio: ['pipe', 'ignore', 'pipe'] });
  let mountSaid = '';
  mounted.stderr.on('data', (b) => { mountSaid += b; });
  mounted.stdin.end(`${EMAIL}\n${PASSWORD}\n`);
  const mountCode = await new Promise((r) => mounted.on('exit', r));
  check('a WebDAV server of this computer is attached', mountCode === 0, mountSaid);
  try {
    const refused = await sync('add', share, 'team://Share');
    check('it is not synced unasked, and the way out is said', refused.code !== 0 && /--not-filex/.test(refused.text), refused.text);
    const allowed = await sync('add', '--not-filex', share, 'team://Share');
    check('with the word of the person it is', allowed.code === 0, allowed.text);
    const again = JSON.parse((await sync('check-folder', '--json', path.join(share, 'Kasa'))).text);
    check('the word is for that folder alone', again.ok === false && again.can_allow === true, JSON.stringify(again));
  } finally {
    await new Promise((r) => spawn('umount', [share], { stdio: 'ignore' }).on('exit', r));
  }
}
