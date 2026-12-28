import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

import { SYSTEM, inOpenVault, type VaultDeps } from '../src/open-vault.ts';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const SECRET = '0123456789abcdef0123456789abcdef';

const no = () => Promise.reject(new Error('not asked here'));
const on = (platform: NodeJS.Platform, more: Partial<VaultDeps> = {}): VaultDeps =>
  ({ platform, realpath: (f) => Promise.resolve(f), mounts: no, fsType: no, mapping: no, ...more });

const linux = (...lines: string[]) => on('linux', { mounts: () => Promise.resolve(['22 1 8:1 / / rw - ext4 /dev/sda1 rw', ...lines].join('\n')) });
const davfs = (at: string, from: string) => `90 22 0:50 / ${at} rw,nosuid shared:1 - fuse ${from} rw,user_id=0`;
const mac = (...lines: string[]) => on('darwin', { mounts: () => Promise.resolve(['/dev/disk3s1s1 on / (apfs, sealed, local)', ...lines].join('\n')) });

test('a vault attached with davfs2 is known by its address', async () => {
  const d = linux(davfs('/home/a/My\\040vault', `http://127.0.0.1:41233/${SECRET}/`));
  assert.equal(await inOpenVault('/home/a/My vault/Plan.docx', d), true);
  assert.equal(await inOpenVault('/home/a/My vault 2/Plan.docx', d), false);
  assert.equal(await inOpenVault('/home/a/Plan.docx', d), false);
});

test('through a link into it as well', async () => {
  const d = linux(davfs('/mnt/v', `http://127.0.0.1:41233/${SECRET}/`));
  assert.equal(await inOpenVault('/home/a/link.docx', { ...d, realpath: () => Promise.resolve('/mnt/v/Plan.docx') }), true);
});

test('other WebDAV drives are not vaults', async () => {
  for (const from of ['http://127.0.0.1:8080/dav/docs/', 'https://fm.example.com/dav/docs/', `https://fm.example.com/${SECRET}/`, `http://127.0.0.1:8080/${SECRET}ab/`, 'filex']) {
    assert.equal(await inOpenVault('/mnt/v/Plan.docx', linux(davfs('/mnt/v', from))), false, from);
  }
});

test('a vault GNOME or KDE attached is known by its folder', async () => {
  const gvfs = '/run/user/1000/gvfs/dav:host=127.0.0.1,port=41233,ssl=false';
  assert.equal(await inOpenVault(`${gvfs},prefix=%2F${SECRET}/Plan.docx`, linux()), true);
  assert.equal(await inOpenVault(`${gvfs},user=u,prefix=%2F${SECRET}/a/Plan.docx`, linux()), true);
  assert.equal(await inOpenVault(`${gvfs},prefix=%2Fdav/Plan.docx`, linux()), false);
  assert.equal(await inOpenVault(`/run/user/1000/kio-fuse-x/webdav/u@127.0.0.1:41233/${SECRET}/Plan.docx`, linux()), true);
});

test('where the mounts may not be read, a FUSE drive is not sent from', async () => {
  const snap = (type: number) => on('linux', { mounts: () => Promise.reject(new Error('EACCES')), fsType: () => Promise.resolve(type) });
  assert.equal(await inOpenVault('/home/a/v/Plan.docx', snap(0x65735546)), true);
  assert.equal(await inOpenVault('/home/a/Plan.docx', snap(0xef53)), false);
});

test('macOS', async () => {
  const d = mac(`http://127.0.0.1:50000/${SECRET}/ on /Users/a/filex-vaults/My vault (webdav, nodev, noexec, nosuid, mounted by a)`);
  assert.equal(await inOpenVault('/Users/a/filex-vaults/My vault/Plan.docx', d), true);
  assert.equal(await inOpenVault('/Users/a/Plan.docx', d), false);
  await assert.rejects(inOpenVault('/Users/a/Plan.docx', on('darwin')), 'an unknown place is not sent from');
});

test('Windows, by the path and by the drive letter', async () => {
  const unc = `\\\\127.0.0.1@49152\\DavWWWRoot\\${SECRET}`;
  assert.equal(await inOpenVault('Z:\\Plan.docx', on('win32', { realpath: () => Promise.resolve(`${unc}\\Plan.docx`) })), true);
  assert.equal(await inOpenVault(`\\\\localhost@49152\\${SECRET}\\Plan.docx`, on('win32')), true);
  for (const named of [unc, `http://127.0.0.1:49152/${SECRET}/`]) {
    const d = on('win32', { realpath: no, mapping: () => Promise.resolve(`Local name        Z:\r\nRemote name       ${named}\r\nResource type     Disk\r\n`) });
    assert.equal(await inOpenVault('Z:\\Plan.docx', d), true, named);
  }
  assert.equal(await inOpenVault('C:\\Users\\a\\Plan.docx', on('win32')), false, 'no network drive');
  assert.equal(await inOpenVault('Y:\\Plan.docx', on('win32', { mapping: () => Promise.resolve('Remote name       \\\\nas\\share\r\n') })), false);
});

test('an ordinary file of this computer is none', async () => {
  assert.equal(await inOpenVault(fileURLToPath(import.meta.url), SYSTEM), false);
});

test('every working copy is asked about before it is read', () => {
  const io = fs.readFileSync(path.join(ROOT, 'src', 'openwith-io.ts'), 'utf8');
  assert.match(io, /if \(await inOpenVault\(doc\.path\)\) throw new OpenVaultError\(doc\.path\);\s+const src = await openDocument\(/);
  assert.equal(io.match(/\bopenDocument\(/g)?.length, 1);
  const go = fs.readFileSync(path.join(ROOT, '..', 'backend', 'cmd', 'filex', 'vault_mount.go'), 'utf8');
  assert.match(go, /secret := make\(\[\]byte, 16\)/, 'the address open-vault.ts knows a vault by');
  assert.match(go, /"http:\/\/127\.0\.0\.1:%d\/%s\/", m\.port, m\.secret/);
});
