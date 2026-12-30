// What an encrypted folder holds never goes to a server as plain text through
// "Open with filex" (src/filex-place.ts).
//
// ⚠⚠ Every row uploads for real, through the door sendWorkingCopy uses and
// the app's own sendDocument, and looks for a known sentence in the bodies
// that left. The control rows and the first test show that the instrument
// sees one: without the question, each of these documents went up whole.
//
// Run:  node --experimental-strip-types --test desktop/test/filex-place.test.ts

import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import { HeldDocument, encryptedSource, isFilexServer, isLoopback, linuxMounts, macMounts, mountSource, openForServer, placeOf, uncSource, type HeldWhy, type Place, type PlaceDeps } from '../src/filex-place.ts';
import { hashLocalVersion, openDocument, type DocumentReader } from '../src/openwith.ts';
import { sendDocument } from '../src/transfer.ts';

const SENTENCE = 'the password of the safe is 4711';
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-place-'));
const real = path.join(dir, 'Plan.docx');
fs.writeFileSync(real, `PK ${SENTENCE}`);

const never = () => Promise.reject(new Error('not on this system'));
const ACCOUNTS = [
  { id: 'a1', serverUrl: 'https://fm.example.com' },
  { id: 'a2', serverUrl: 'https://fm.example.com/' },
  { id: 'sub', serverUrl: 'https://example.com:8443/filex' },
  { id: 'dev', serverUrl: 'http://localhost:8080' },
];

const deps = (over: Partial<PlaceDeps>): PlaceDeps => ({
  platform: 'linux',
  accounts: () => ACCOUNTS,
  ownDrive: async () => null,
  status: async () => '[]',
  storages: async () => ['docs'],
  realpath: async (p) => p,
  mounts: async () => '',
  fsType: never,
  volume: never,
  mapping: never,
  ask: never,
  filexServer: async () => false,
  ...over,
});

/** The bodies an upload of the document at `file` sends. */
async function bodies(file: string, d: PlaceDeps | null): Promise<{ sent: string; held: Place | null }> {
  let sent = '';
  let src: DocumentReader;
  const version = (await hashLocalVersion(real))!;
  try {
    // The row's path is another system's: what lies there is read from here.
    src = d ? await openForServer(real, version, () => placeOf(file, d)) : await openDocument(real, version);
  } catch (err) {
    if (err instanceof HeldDocument) return { sent, held: err.place };
    throw err;
  }
  try {
    await sendDocument(
      { staged: {} as never, whole: async (b) => void (sent += Buffer.from(b).toString('utf8')), streamed: never },
      src, { dir: 'docs://.filex-open', name: 'x', mime: 'x/y', sha256: version.sha256 },
    );
  } finally {
    await src.close();
  }
  return { sent, held: null };
}

const LINUX = [
  '22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw',
  '40 22 0:35 / /home/ada/filex rw,nosuid,nodev - fuse.filex filex rw,user_id=1000',
  '41 22 0:36 / /home/ada/my\\040drive rw - fuse.filex filex rw',
  '42 22 0:37 / /run/user/1000/gvfs rw - fuse.gvfsd-fuse gvfsd-fuse rw',
  '43 22 0:38 / /mnt/kasa rw - fuse http://127.0.0.1:41234/9f3c/ rw',
  '44 22 0:39 / /mnt/dav rw - fuse https://fm.example.com/dav/ rw',
  '45 22 0:40 / /mnt/nas rw - cifs //nas/share rw',
  '46 22 0:41 / /mnt/share rw - cifs //localhost/docs rw',
  '47 22 0:42 / /run/user/1000/kio-fuse-ab rw - fuse.kio-fuse kio-fuse rw',
  '48 22 0:43 / /mnt/cloud rw - fuse https://cloud.example.org/remote.php/dav/ rw',
].join('\n');
const MAC = [
  '/dev/disk3s5 on /System/Volumes/Data (apfs, local, journaled)',
  '/dev/disk3s1s1 on / (apfs, sealed, local, read-only, journaled)',
  'http://localhost:52011/5c1e/ on /Users/ada/filex-vaults/Kasa (webdav, nodev, noexec, nosuid, mounted by ada)',
  '//filex@localhost:52012/docs on /Users/ada/filex-drives/docs (smbfs, nodev, nosuid, soft, mounted by ada)',
  'https://fm.example.com/dav/ on /Users/ada/filex-drives/filex (webdav, nodev, mounted by ada)',
  '//ada@nas._smb._tcp.local/Media on /Volumes/Media (smbfs, nodev, mounted by ada)',
].join('\n');

const linux = (over: Partial<PlaceDeps> = {}) => deps({ mounts: async () => LINUX, ...over });
const mac = (over: Partial<PlaceDeps> = {}) => deps({ platform: 'darwin', mounts: async () => MAC, ...over });
/** Windows, where a mapped drive resolves to its server. */
const win = (to: string | null, over: Partial<PlaceDeps> = {}) =>
  deps({ platform: 'win32', realpath: to === null ? never : async () => to, volume: async () => 'Volume Name : \r\nFile System Name : NTFS\r\n', ...over });
const status = (s: Record<string, unknown>) => async () => JSON.stringify([{ path: '/home/ada/filex', where: 'docs', server: 'https://fm.example.com/', control: '/run/s', ...s }]);
const FILEX_VOLUME = async () => 'Volume Name : filex\r\nVolume Serial Number : 0x1\r\nFile System Name : FUSE\r\n';

const held = (why: HeldWhy) => why;
/** A place of the server; whether it is encrypted is the send tests' matter. */
const at = (remote: string, ...accountIds: string[]) => ({ at: 'server', accountIds, remote });

const ROWS: [string, string, PlaceDeps, HeldWhy | ReturnType<typeof at>][] = [
  // ── drives of this version ──
  ['a drive of the app', '/home/ada/d/Plan.docx', linux({ ownDrive: async () => ({ accountId: 'a1', remote: 'docs://A/Plan.docx', encrypted: true }) }), at('docs://A/Plan.docx', 'a1')],
  ['a drive of the app that does not answer', '/home/ada/d/Plan.docx', linux({ ownDrive: never }), held('silent')],
  ['`filex mount` in a terminal: the stored name, for every account of its server', '/home/ada/filex/A/Plan.docx',
    linux({ status: status({}), ask: async () => ({ stored: 'docs://A/q8.fxe', dir: false, encrypted: true }) }), at('docs://A/q8.fxe', 'a1', 'a2')],
  ['the same, on a drive letter', 'z:\\A\\Plan.docx',
    win('Z:\\A\\Plan.docx', { status: status({ path: 'Z:\\' }), ask: async () => ({ stored: 'docs://A/Plan.docx', dir: false, encrypted: true }) }), at('docs://A/Plan.docx', 'a1', 'a2')],
  ['the same, that does not answer', '/home/ada/filex/A/Plan.docx', linux({ status: status({}) }), held('silent')],
  ['the same, without a channel', '/home/ada/filex/A/Plan.docx', linux({ status: status({ control: '' }) }), held('silent')],
  ['the same, of a server this app is not signed in to', '/home/ada/filex/A/Plan.docx',
    linux({ status: status({ server: 'https://other.example.com' }), ask: async () => ({ stored: 'docs://A/Plan.docx', dir: false, encrypted: true }) }), held('account')],
  ['a link in an ordinary folder to a file on it', '/home/ada/Desktop/Plan.docx',
    linux({ status: status({}), realpath: async (p) => p.replace('/home/ada/Desktop', '/home/ada/filex/A'), ask: async (_c, f) => (f.startsWith('/home/ada/filex/') ? { stored: 'docs://A/Plan.docx', dir: false, encrypted: true } : null) }),
    at('docs://A/Plan.docx', 'a1', 'a2')],

  ['a drive attached inside another: the inner one is asked', '/home/ada/filex/in/Plan.docx',
    linux({
      status: async () => JSON.stringify([
        { path: '/home/ada/filex', where: 'out', server: 'https://fm.example.com', control: '/run/out' },
        { path: '/home/ada/filex/in', where: 'in', server: 'https://fm.example.com', control: '/run/in' },
      ]),
      ask: async (c) => ({ stored: c === '/run/in' ? 'in://Plan.docx' : 'out://in/Plan.docx', dir: false, encrypted: true }),
    }), at('in://Plan.docx', 'a1', 'a2')],

  // ── `filex mount` of an older version, or one that is not listed ──
  ['an older `filex mount`, Linux', '/home/ada/filex/A/Plan.docx', linux(), held('older')],
  ['the same, a folder with a space', '/home/ada/my drive/Plan.docx', linux(), held('older')],
  ['the same, when the drives cannot be asked for', '/home/ada/filex/A/Plan.docx', linux({ status: never }), held('older')],
  ['an older `filex mount`, Windows (WinFsp)', 'Z:\\A\\Plan.docx', win('Z:\\A\\Plan.docx', { volume: FILEX_VOLUME }), held('older')],
  ['the same, which Windows cannot resolve', 'Z:\\A\\Plan.docx', win(null, { volume: FILEX_VOLUME }), held('older')],
  ['the same, at a folder', 'C:\\mnt\\filex\\Plan.docx',
    win(null, { realpath: async (p) => { if (p === 'C:\\') return p; throw new Error('EINVAL'); } }), held('unknown')],

  // ── vaults, and what else this computer serves ──
  ['`filex vault mount`, Windows', 'Y:\\Plan.docx', win('\\\\127.0.0.1@49152\\DavWWWRoot\\9f3c\\Plan.docx'), held('loopback')],
  ['the same, as localhost and without DavWWWRoot', 'Y:\\Plan.docx', win('\\\\localhost@49152\\9f3c\\Plan.docx'), held('loopback')],
  ['the same, known by `net use` alone', 'Y:\\Plan.docx',
    win(null, { mapping: async () => 'Local name        Y:\r\nRemote name       \\\\localhost@49152\\9f3c\r\nResource type     Disk\r\n' }), held('loopback')],
  ['a drive over SMB, Windows', 'Y:\\Plan.docx', win('\\\\localhost\\docs\\Plan.docx'), held('loopback')],
  ['`filex vault mount`, macOS', '/Users/ada/filex-vaults/Kasa/Plan.docx', mac(), held('loopback')],
  ['a drive over SMB, macOS', '/Users/ada/filex-drives/docs/Plan.docx', mac(), held('loopback')],
  ['`filex vault mount`, davfs2', '/mnt/kasa/Plan.docx', linux(), held('loopback')],
  ['`filex vault mount`, GNOME', '/run/user/1000/gvfs/dav:host=127.0.0.1,port=41234,ssl=false,prefix=%2F9f3c/Plan.docx', linux(), held('loopback')],
  ['a vault opened by hand in KDE', '/run/user/1000/kio-fuse-ab/webdav/u@localhost:41234/9f3c/Plan.docx', linux(), held('loopback')],
  ['a share of this computer, Linux', '/mnt/share/Plan.docx', linux(), held('loopback')],

  // ── the server's own WebDAV, attached by the system or the older app ──
  ['the older app’s drive, Windows', 'Z:\\docs\\A\\Plan.docx', win('\\\\fm.example.com@SSL\\DavWWWRoot\\dav\\docs\\A\\Plan.docx'), at('docs://A/Plan.docx', 'a1', 'a2')],
  ['the same below a path and on a port', 'Z:\\A\\Plan.docx', win('\\\\example.com@SSL@8443\\filex\\dav\\docs\\A\\Plan.docx'), at('docs://A/Plan.docx', 'sub')],
  ['the older app’s drive, macOS, names taken apart', '/Users/ada/filex-drives/filex/docs/Bu\u0308tc\u0327e.docx', mac(), at('docs://B\u00fct\u00e7e.docx', 'a1', 'a2')],
  ['the older app’s drive, GNOME', '/run/user/1000/gvfs/dav:host=fm.example.com,ssl=true,user=ada,prefix=%2Fdav/docs/A/Plan.docx', linux(), at('docs://A/Plan.docx', 'a1', 'a2')],
  ['davfs2', '/mnt/dav/docs/Plan.docx', linux(), at('docs://Plan.docx', 'a1', 'a2')],
  ['a server on this computer is not a vault', '/x/Plan.docx',
    linux({ mounts: async () => '9 1 0:9 / /x rw - fuse http://localhost:8080/dav/docs/ rw' }), at('docs://Plan.docx', 'dev')],
  ['a storage named by its id', '/mnt/dav/7c1e/Plan.docx', linux(), held('silent')],

  // ── the system says nothing ──
  ['no mount list, macOS', '/Users/ada/Plan.docx', mac({ mounts: never }), held('unknown')],
  ['no mount list, Linux, a served file system', '/home/ada/filex/Plan.docx', linux({ mounts: never, fsType: async () => 0x65735546 }), held('unknown')],
  ['a path that cannot be resolved', '/home/ada/filex/Plan.docx', linux({ realpath: never }), held('unknown')],
];

const ORDINARY: [string, string, PlaceDeps][] = [
  ['a folder, Linux', '/home/ada/Plan.docx', linux()],
  ['a folder beside a drive of nearly the same name', '/home/ada/filex2/Plan.docx', linux({ status: status({}) })],
  ['a folder in the snap, which reads no mount list', '/home/ada/Plan.docx', linux({ mounts: never, fsType: async () => 0xef53 })],
  ['a folder, macOS', '/Users/ada/Plan.docx', mac()],
  ['a folder, Windows', 'C:\\Users\\ada\\Plan.docx', win('C:\\Users\\ada\\Plan.docx')],
  ['a folder, Windows without fsutil', 'C:\\Users\\ada\\Plan.docx', win('C:\\Users\\ada\\Plan.docx', { volume: never })],
  ['a USB stick somebody named filex', 'E:\\Plan.docx', win('E:\\Plan.docx', { volume: async () => 'Volume Name : filex\r\nFile System Name : exFAT\r\n' })],
  ['a RAM disk', 'R:\\Plan.docx', win(null)],
  ['a share of another computer', '/mnt/nas/Plan.docx', linux()],
  ['the same, Windows', 'N:\\Plan.docx', win('\\\\nas\\share\\Plan.docx')],
  ['the same, macOS', '/Volumes/Media/Plan.docx', mac()],
  ['a folder of WSL', '\\\\wsl.localhost\\Ubuntu\\home\\ada\\Plan.docx', win('\\\\wsl.localhost\\Ubuntu\\home\\ada\\Plan.docx')],
  // What it keeps encrypted is not readable over it either.
  ['another WebDAV server', '/mnt/cloud/files/Plan.docx', linux()],
];

test('the instrument: without the question the sentence is in the body', async () => {
  assert.ok((await bodies(real, null)).sent.includes(SENTENCE));
});

for (const [name, file, d, want] of ROWS) {
  test(`no copy goes up: ${name}`, async () => {
    const { sent, held: place } = await bodies(file, d);
    assert.equal(sent.includes(SENTENCE), false, 'the sentence was sent');
    assert.equal(sent, '');
    if (typeof want === 'string') assert.equal(place?.at === 'held' ? place.why : place, want);
    else assert.deepEqual({ ...place, encrypted: undefined }, { ...want, encrypted: undefined });
  });
}

for (const [name, file, d] of ORDINARY) {
  test(`a working copy, as before: ${name}`, async () => {
    const { sent, held: place } = await bodies(file, d);
    assert.equal(place, null);
    assert.ok(sent.includes(SENTENCE));
  });
}

// ── "Send to filex": which files need the person's word ──
test('a file to be sent is known for what it is', async () => {
  const drive = (encrypted: boolean) => linux({ status: status({}), ask: async () => ({ stored: 'docs://A/x', dir: false, encrypted }) });
  const of = async (files: string[], d: PlaceDeps) => (await encryptedSource(files, d))?.why ?? null;
  assert.equal(await of(['/home/ada/filex/A/Plan.docx'], drive(true)), 'encrypted');
  assert.equal(await of(['/home/ada/filex/A/Plan.docx'], drive(false)), null);
  assert.equal(await of(['/home/ada/filex/A/Plan.docx'], linux({ status: status({}) })), 'unknown');
  assert.equal(await of(['/home/ada/filex/A/Plan.docx'], linux()), 'unknown', 'an older drive');
  assert.equal(await of(['/mnt/kasa/Plan.docx'], linux()), 'served');
  assert.equal(await of(['/mnt/dav/docs/Plan.docx'], linux()), null, 'the server\u2019s own bytes');
  assert.equal(await of(['/home/ada/Plan.docx', '/mnt/nas/x'], linux()), null);
  // One in a folder of its own among many, and the system asked once.
  let asked = 0;
  const d = linux({ status: async () => { asked++; return '[]'; } });
  assert.equal(await of(['/home/ada/1/a', '/home/ada/2/a', '/home/ada/2/b', '/mnt/kasa/x'], d), 'served');
  assert.equal(asked, 1);
});

test('nothing is sent before the question, and Cancel is what Enter does', () => {
  const main = fs.readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8');
  const take = main.slice(main.indexOf('async function takeSend('), main.indexOf('async function mayBeReadable('));
  assert.ok(take.indexOf('await mayBeReadable(') > 0 && take.indexOf('await mayBeReadable(') < take.indexOf('sendPlans.set('));
  assert.match(main, /ipcMain\.handle\('upload:allowed'[\s\S]{0,600}return mayBeReadable\(/);
  const ask = main.slice(main.indexOf('async function askSendReadable('), main.indexOf('async function fillSendInput('));
  assert.match(ask, /buttons: \[driveText\('sendCancel'\), driveText\('sendAnyway'\)\],\s*defaultId: 0,\s*cancelId: 0,/);
  for (const why of ['encrypted', 'served', 'unknown']) assert.match(main, new RegExp(`\\n  send_${why}: \\[`), why);
});

test('a sync folder is asked about before anything is moved into it', () => {
  const main = fs.readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8');
  const pick = main.slice(main.indexOf('async function pickSyncFolder('));
  assert.ok(pick.indexOf('await maySync(dir)') > 0 && pick.indexOf('await maySync(dir)') < pick.indexOf('syncFolderAdvice('));
  // What is known to be filex's is refused before anybody is asked, and
  // Cancel is what Enter does.
  const may = main.slice(main.indexOf('async function maySync('), main.indexOf('async function explainRemovableMedia('));
  assert.ok(may.indexOf("place.why !== 'loopback'") < may.indexOf('await askChoice('));
  assert.ok(may.indexOf('if (!check.canAllow)') < may.indexOf('await askChoice('));
  assert.match(may, /buttons: \[driveText\('syncAskCancel'\), driveText\('syncAskAllow'\)\],\s*defaultId: 0,\s*cancelId: 0,/);
  // Every pair the app makes or moves was asked about.
  assert.equal(main.match(/await addPair\(/g)?.length, main.match(/await addPair\([^;]*(?:notFilex|may === 'said')\);/g)?.length);
  assert.equal(main.match(/await movePair\(/g)?.length, main.match(/await movePair\([^;]*notFilex\);/g)?.length);
});

test('what the systems print is read right', () => {
  assert.deepEqual(linuxMounts(LINUX)[2], { at: '/home/ada/my drive', type: 'fuse.filex', from: 'filex' });
  assert.equal(macMounts(MAC).length, 6);
  assert.deepEqual(mountSource('/a/b', []), { kind: 'unknown' });
  // The one that was attached last lies on top.
  const two = '1 0 0:1 / /m rw - ext4 /dev/a rw\n2 0 0:2 / /m rw - fuse.filex filex rw';
  assert.deepEqual(mountSource('/m/x', linuxMounts(two)), { kind: 'filex' });
  assert.deepEqual(uncSource('\\\\?\\UNC\\nas\\s\\x'), { kind: 'smb', host: 'nas', share: 's' });
  assert.equal(uncSource('\\\\?\\C:\\x'), null);
  assert.equal(uncSource('C:\\x'), null);
  for (const h of ['localhost', '127.0.0.1', '127.9.0.2', '[::1]']) assert.ok(isLoopback(h), h);
  for (const h of ['localhost.example.com', 'wsl.localhost', '10.0.0.1', '128.0.0.1']) assert.equal(isLoopback(h), false, h);
});

test('the app has no other way up, and asks for every document', () => {
  const src = (f: string) => fs.readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8');
  const io = src('openwith-io.ts');
  const main = src('main.ts');
  assert.doesNotMatch(io, /\bopenDocument\(/);
  assert.doesNotMatch(main, /\bopenDocument\(/);
  assert.equal(main.match(/await sendWorkingCopy\(/g)?.length, main.match(/placeOf: placeOnThisComputer \}\)/g)?.length);
  const open = main.slice(main.indexOf('async function openDocuments('));
  assert.ok(open.indexOf('await placeOnThisComputer(doc)') < open.indexOf('openOneDocument(acc, doc'));
  // Every reason has its sentence.
  for (const why of ['silent', 'account', 'older', 'vault', 'loopback', 'unknown']) assert.match(main, new RegExp(`\\n  held_${why}: \\[`), why);
});

test('a server of this computer that is filex says so', async () => {
  const asked: string[] = [];
  const filexServer = async (host: string, port: number) => (asked.push(`${host}:${port}`), true);
  const kasa = await placeOf('/mnt/kasa/Plan.docx', linux({ filexServer }));
  assert.deepEqual({ ...kasa, where: '' }, { at: 'held', why: 'vault', where: '' });
  assert.deepEqual(asked, ['127.0.0.1:41234']);
  assert.equal((await encryptedSource(['/mnt/kasa/a/1', '/mnt/kasa/b/2'], linux({ filexServer })))?.why, 'encrypted');
  // SMB cannot be asked, and an ordinary file asks nobody.
  asked.length = 0;
  await placeOf('/mnt/share/Plan.docx', linux({ filexServer }));
  await placeOf('/home/ada/Plan.docx', linux({ filexServer }));
  assert.deepEqual(asked, []);
});

test('the answer by which filex is known', async () => {
  const answers: Array<[boolean, number, Record<string, string>]> = [
    [true, 401, { 'X-Filex-Drive': '1' }],
    [true, 200, { DAV: '1, 2', 'MS-Author-Via': 'DAV', Allow: 'OPTIONS' }], // 0.75.0
    [false, 200, { DAV: '1, 2', 'MS-Author-Via': 'DAV', Allow: 'OPTIONS, GET, PROPFIND' }],
    [false, 401, {}],
  ];
  for (const [want, status, headers] of answers) {
    const server = http.createServer((_req, res) => res.writeHead(status, headers).end());
    await new Promise<void>((done) => server.listen(0, '127.0.0.1', done));
    const { port } = server.address() as { port: number };
    assert.equal(await isFilexServer('127.0.0.1', port), want, JSON.stringify(headers));
    await new Promise((done) => server.close(done));
    assert.equal(await isFilexServer('127.0.0.1', port), false);
  }
});
