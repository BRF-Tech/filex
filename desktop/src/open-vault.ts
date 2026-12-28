// Whether a document lies in a vault that `filex vault mount` has open.
//
// ⚠⚠ There it reads as plain text. "Open with filex" uploads a working copy of
// the document, and such a copy would put the plain text on the server, which
// a vault never does. So openwith-io.ts sendWorkingCopy asks here first.
//
// The command serves the vault over WebDAV at `http://127.0.0.1:<port>/<128
// random bits in hex>/` (backend/cmd/filex/vault_mount.go url), and that
// address is in what each system says of a mounted drive. No other drive has
// one like it. A drive of `filex mount` shows an encrypted file encrypted.
//
// ⚠ No `electron` import, so node:test can drive it. What the system says is
// injected.

import { execFile } from 'node:child_process';
import fs from 'node:fs';

export interface VaultDeps {
  platform: NodeJS.Platform;
  /** The path with its links and mapped drive resolved. */
  realpath: (file: string) => Promise<string>;
  /** Linux: /proc/self/mountinfo. macOS: what `mount` prints. */
  mounts: () => Promise<string>;
  /** Linux, where that list may not be read (a snap): statfs's type. */
  fsType: (file: string) => Promise<number>;
  /** Windows: what `net use <letter>` prints. */
  mapping: (letter: string) => Promise<string>;
}

const run = (file: string, args: string[]): Promise<string> =>
  new Promise((resolve, reject) => {
    execFile(file, args, { windowsHide: true, timeout: 10_000, maxBuffer: 4 * 1024 * 1024 }, (err, out) => (err ? reject(err) : resolve(String(out))));
  });

export const SYSTEM: VaultDeps = {
  platform: process.platform,
  realpath: (file) => fs.promises.realpath(file),
  mounts: () => (process.platform === 'darwin' ? run('/sbin/mount', []) : fs.promises.readFile('/proc/self/mountinfo', 'utf8')),
  fsType: async (file) => (await fs.promises.statfs(file)).type,
  mapping: (letter) => run('net.exe', ['use', letter]),
};

/** The document is in an open vault: no copy of it is uploaded. */
export class OpenVaultError extends Error {
  constructor(file: string) {
    super(`${file} is in a vault that is open on this computer; no copy of it is uploaded`);
    this.name = 'OpenVaultError';
  }
}

const HERE = String.raw`(?:127\.0\.0\.1|localhost)`;
const SECRET = String.raw`[0-9a-f]{32}(?![0-9a-f])`;
/** davfs2 and macOS. */
const URL_OF = new RegExp(String.raw`^http://${HERE}:\d+/${SECRET}`, 'i');
/** Windows, by the path or by the drive letter: `\\127.0.0.1@49152\DavWWWRoot\<secret>`. */
const UNC_OF = new RegExp(String.raw`(?:\\|http://)${HERE}[@:]\d+[\\/](?:DavWWWRoot\\)?${SECRET}`, 'i');
/** GNOME (`dav:host=127.0.0.1,port=…,prefix=%2F<secret>`) and KDE (`webdav/127.0.0.1:…/<secret>`). */
const DESKTOP_OF = new RegExp(String.raw`/dav:(?=[^/]*\bhost=${HERE}\b)[^/]*\bprefix=%(?:25)?2F${SECRET}|/webdav/(?:[^/@]*@)?${HERE}:\d+/${SECRET}`, 'i');

const FUSE = 0x65735546;

/** The mounts of `listed`: where each lies and what it is of. */
function mountsOf(listed: string, platform: NodeJS.Platform): { at: string; from: string }[] {
  // A space, a tab, a line end and the backslash itself are written in octal.
  const plain = (s: string) => s.replace(/\\([0-7]{3})/g, (_m, o: string) => String.fromCharCode(parseInt(o, 8)));
  return listed.split('\n').flatMap((line) => {
    if (platform === 'darwin') {
      const m = /^(\S+) on (\/.*) \([^()]*\)$/.exec(line);
      return m ? [{ from: m[1]!, at: m[2]! }] : [];
    }
    const [head = '', tail = ''] = line.split(' - ');
    const at = head.split(' ')[4];
    return at ? [{ at: plain(at), from: plain(tail.split(' ')[1] ?? '') }] : [];
  });
}

/** Rejects when the system does not say what a document lies on: it is not
 *  uploaded then either. */
export async function inOpenVault(file: string, d: VaultDeps = SYSTEM): Promise<boolean> {
  if (d.platform === 'win32') {
    const real = await d.realpath(file).catch(() => '');
    if (UNC_OF.test(file) || UNC_OF.test(real)) return true;
    // A mapped drive Windows does not resolve; one that is no network drive is an error of `net use`.
    const letter = /^(?:\\\\\?\\)?([a-z]:)/i.exec(real || file)?.[1];
    return Boolean(letter) && UNC_OF.test(await d.mapping(letter!).catch(() => ''));
  }
  const real = await d.realpath(file);
  if (DESKTOP_OF.test(real)) return true;
  let listed: string;
  try {
    listed = await d.mounts();
  } catch (err) {
    if (d.platform !== 'linux') throw err;
    return (await d.fsType(real)) === FUSE;
  }
  // macOS tells names with accents in another form than a path may have them.
  const one = (s: string) => (d.platform === 'darwin' ? s.normalize('NFC').toLowerCase() : s);
  return mountsOf(listed, d.platform).some((m) => URL_OF.test(m.from) && one(real).startsWith(one(m.at) + '/'));
}
