// Whether a document on this computer may go to a server as a working copy.
//
// ⚠⚠ What lies in an end-to-end encrypted folder reads as plain text on the
// drive or in the vault it is open on. "Open with filex" uploads a working
// copy of an ordinary document, and such a copy would put the plain text on
// the server. So a document is asked about first, and again at every upload
// (openForServer): an ordinary file is only what no sign calls filex's own.
//
//   on a drive that answers        → the server's document, no copy
//   on the server's own WebDAV     → the same: its address says which it is
//   on a drive that does not say   → held: nothing is uploaded, and the
//                                    person is told why
//
// Who attached the drive makes no difference: this app, `filex mount` in a
// terminal, an older version of either, `filex vault mount`, or the system.
//
// ⚠ No `electron` import, so node:test can drive it. What the system says is
// injected.

import http from 'node:http';
import nodePath from 'node:path';

import { DriveControl, type DrivePlace } from './drive-control.ts';
import { openDocument, localPathForm, type DocumentReader, type LocalVersion } from './openwith.ts';

export type HeldWhy =
  | 'silent' // a drive of filex that does not say which file it is
  | 'account' // a drive of a server this app is not signed in to
  | 'older' // a filex drive without a control channel: an older version
  | 'vault' // served by filex itself: a vault that is open on this computer
  | 'loopback' // served by a program of this computer that does not say what it is
  | 'unknown'; // the system does not say what it lies on

export type Place =
  | { at: 'here' }
  /** The accounts of its server, any of which can open it. `encrypted`: it
   *  reads as plain text here, and is stored encrypted there. */
  | { at: 'server'; accountIds: string[]; remote: string; encrypted: boolean }
  | { at: 'held'; why: HeldWhy; where: string };

export interface PlaceDeps {
  platform: NodeJS.Platform;
  accounts: () => { id: string; serverUrl: string }[];
  /** The app's own drives (Drives.resolve). Rejects when one cannot say. */
  ownDrive: (file: string) => Promise<{ accountId: string; remote: string; encrypted: boolean } | null>;
  /** `filex mount status --json`; rejects when there is no answer. */
  status: () => Promise<string>;
  /** The storages an account sees, by name. */
  storages: (accountId: string) => Promise<string[]>;
  /** The path with every link and mapped drive resolved; rejects when the
   *  system cannot say. */
  realpath: (file: string) => Promise<string>;
  /** Linux: /proc/self/mountinfo. macOS: what `mount` prints. */
  mounts: () => Promise<string>;
  /** Linux, where the list may not be read (a snap): the file system's number (statfs). */
  fsType: (file: string) => Promise<number>;
  /** Windows: `fsutil fsinfo volumeinfo <root>` and `net use <letter>`. */
  volume: (root: string) => Promise<string>;
  mapping: (letter: string) => Promise<string>;
  ask?: (control: string, file: string) => Promise<DrivePlace | null>;
  /** Whether the WebDAV server at this port of this computer is filex's. */
  filexServer?: (host: string, port: number) => Promise<boolean>;
  log?: (step: string, detail?: unknown) => void;
}

/** A document that is not uploaded, and why. */
export class HeldDocument extends Error {
  readonly place: Exclude<Place, { at: 'here' }>;
  constructor(place: Exclude<Place, { at: 'here' }>) {
    super(`the document is on a filex drive (${place.at === 'held' ? place.why : 'server'}); no copy of it is uploaded`);
    this.name = 'HeldDocument';
    this.place = place;
  }
}

/** The document, opened to be uploaded. ⚠ The only way to a working copy
 *  (openwith-io.ts sendWorkingCopy): what filex holds itself is refused here,
 *  also when the drive came after the editor was opened. */
export async function openForServer(
  file: string,
  version: LocalVersion,
  placeOf: (file: string) => Promise<Place>,
): Promise<DocumentReader> {
  const place = await placeOf(file);
  if (place.at !== 'here') throw new HeldDocument(place);
  return openDocument(file, version);
}

// ── what the system says ──

/** What a path lies on: the server and the path there, or a file system. */
export type Source =
  | { kind: 'dav'; host: string; port: number; ssl: boolean; segments: string[] }
  | { kind: 'smb'; host: string; share: string }
  | { kind: 'filex' }
  | { kind: 'local' }
  | { kind: 'unknown' };

// ⚠ wsl.localhost is no server: Windows shows WSL's disks under it.
const LOOPBACK = /^(localhost|127(\.\d{1,3}){3}|::1|0\.0\.0\.0|(?!wsl\.localhost$).*\.localhost)$/i;
export const isLoopback = (host: string): boolean => LOOPBACK.test(host.replace(/^\[|\]$/g, ''));

const decode = (s: string): string => {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
};
const pathParts = (p: string): string[] => p.split('/').filter(Boolean);

function davOf(address: string, rest: string[]): Source | null {
  let u: URL;
  try {
    u = new URL(address);
  } catch {
    return null;
  }
  const ssl = /^(https|davs|webdavs):$/.test(u.protocol);
  // ⚠ Of an address that is not http(s) the URL keeps the host as written.
  const host = u.hostname.toLowerCase();
  if (!host) return null;
  return { kind: 'dav', host, port: Number(u.port) || (ssl ? 443 : 80), ssl, segments: [...pathParts(u.pathname).map(decode), ...rest] };
}

/** `\\localhost@49152\DavWWWRoot\x\y`, `\\fm.example.com@SSL\dav\docs`, `\\nas\share`. */
export function uncSource(file: string): Source | null {
  const plain = file.replace(/\//g, '\\').replace(/^\\\\\?\\UNC\\/i, '\\\\');
  if (!/^\\\\[^\\?.]/.test(plain)) return null;
  const [server = '', ...parts] = plain.slice(2).split('\\').filter(Boolean);
  const [host = '', ...marks] = server.split('@');
  const root = parts[0]?.toLowerCase() === 'davwwwroot';
  if (!marks.length && !root) return { kind: 'smb', host: host.toLowerCase(), share: parts[0] ?? '' };
  const ssl = marks.some((m) => m.toLowerCase() === 'ssl');
  const port = Number(marks.find((m) => /^\d+$/.test(m))) || (ssl ? 443 : 80);
  return { kind: 'dav', host: host.toLowerCase(), port, ssl, segments: root ? parts.slice(1) : parts };
}

interface Attached {
  at: string;
  type: string;
  from: string;
}

export function linuxMounts(mountinfo: string): Attached[] {
  // A space, a tab, a line end and the backslash itself are written in octal.
  const plain = (s: string) => s.replace(/\\([0-7]{3})/g, (_m, o: string) => String.fromCharCode(parseInt(o, 8)));
  return mountinfo.split('\n').flatMap((line) => {
    const [head = '', tail = ''] = line.split(' - ');
    const at = head.split(' ')[4];
    const [type = '', from = ''] = tail.split(' ');
    return at && type ? [{ at: plain(at), type, from: plain(from) }] : [];
  });
}

export function macMounts(printed: string): Attached[] {
  return printed.split('\n').flatMap((line) => {
    const m = /^(.+?) on (\/.*) \(([^,)]+)[^)]*\)$/.exec(line);
    return m ? [{ from: m[1]!, at: m[2]!, type: m[3]! }] : [];
  });
}

/** What the mounts say `file` lies on, by the innermost of them. */
export function mountSource(file: string, mounts: readonly Attached[]): Source {
  const parts = pathParts(file);
  let on: Attached | null = null;
  let depth = -1;
  for (const m of mounts) {
    const at = pathParts(m.at);
    // Later ones lie over earlier ones.
    if (at.length >= depth && at.every((p, i) => p === parts[i])) {
      on = m;
      depth = at.length;
    }
  }
  if (!on) return { kind: 'unknown' };
  const rest = parts.slice(depth);
  if (on.type === 'fuse.filex' || (on.type.startsWith('fuse') && on.from === 'filex')) return { kind: 'filex' };
  // davfs2, and macOS's own.
  if (/^(https?|davs?):\/\//i.test(on.from)) return davOf(on.from, rest) ?? { kind: 'unknown' };
  if (on.type === 'fuse.gvfsd-fuse') return gvfsSource(rest);
  if (on.type === 'fuse.kio-fuse') {
    const [scheme = '', host = '', ...names] = rest;
    if (/^webdavs?$/.test(scheme)) return davOf(`${scheme === 'webdavs' ? 'https' : 'http'}://${host.replace(/^.*@/, '')}/`, names) ?? { kind: 'unknown' };
    return scheme === 'smb' ? { kind: 'smb', host: host.replace(/^.*@/, '').replace(/:\d+$/, '').toLowerCase(), share: names[0] ?? '' } : { kind: 'local' };
  }
  if (/^(cifs|smb3|smbfs)$/.test(on.type)) {
    const m = /^\/\/(?:[^@/]*@)?(\[[^\]]+\]|[^:/]+)(?::\d+)?(?:\/([^/]*))?/.exec(on.from);
    return m ? { kind: 'smb', host: m[1]!.toLowerCase(), share: decode(m[2] ?? '') } : { kind: 'unknown' };
  }
  return { kind: 'local' };
}

/** GNOME's folder of a WebDAV server: `dav:host=…,port=…,ssl=…,prefix=%2Fdav`. */
function gvfsSource(rest: string[]): Source {
  const [name = '', ...names] = rest;
  const [scheme = '', ...fields] = name.split(/[:,]/);
  const f = new Map(fields.map((x) => [x.slice(0, x.indexOf('=')), decode(x.slice(x.indexOf('=') + 1))]));
  const host = (f.get('host') ?? f.get('server') ?? '').toLowerCase();
  if (scheme === 'smb-share') return { kind: 'smb', host, share: f.get('share') ?? '' };
  if (!/^davs?$/.test(scheme)) return { kind: 'local' };
  const ssl = f.get('ssl') === 'true' || scheme === 'davs';
  // ⚠ The prefix is escaped twice: once as a path, once as a field.
  return { kind: 'dav', host, ssl, port: Number(f.get('port')) || (ssl ? 443 : 80), segments: [...pathParts(f.get('prefix') ?? '').map(decode), ...names] };
}

/** File systems with somebody behind them (statfs). */
const SERVED = [0x65735546 /* FUSE */, 0xff534d42 /* cifs */, 0xfe534d42 /* smb2 */, 0x517b /* smb */];

async function sourceOf(file: string, real: string | null, d: PlaceDeps): Promise<Source> {
  if (d.platform !== 'win32') {
    if (!real) return { kind: 'unknown' };
    let listed: string;
    try {
      listed = await d.mounts();
    } catch {
      if (d.platform !== 'linux') return { kind: 'unknown' };
      const type = await d.fsType(real).catch(() => null);
      return { kind: type === null || SERVED.includes(type >>> 0) ? 'unknown' : 'local' };
    }
    return mountSource(real, d.platform === 'darwin' ? macMounts(listed) : linuxMounts(listed));
  }
  const network = uncSource(real ?? '') ?? uncSource(file);
  if (network) return network;
  const letter = /^(?:\\\\\?\\)?([a-z]:)/i.exec(real ?? file)?.[1];
  if (!letter) return { kind: 'unknown' };
  const root = `${letter}\\`;
  if (!real) {
    // A mapped drive names its server here.
    const to = /\\\\[^\s\\][^\r\n]*?(?=\s*$)/m.exec(await d.mapping(letter).catch(() => ''))?.[0];
    const mapped = to ? uncSource(`${to.replace(/\\+$/, '')}\\${file.slice(file.indexOf(':') + 1).replace(/^\\+/, '')}`) : null;
    if (mapped) return mapped;
  }
  const volume = await d.volume(root).catch(() => null);
  // Every version of `filex mount` names its volume so (WinFsp).
  if (volume !== null && /:\s*filex\s*$/im.test(volume) && !/:\s*(NTFS|ReFS|exFAT|FAT\d*|CDFS|UDF)\s*$/im.test(volume)) return { kind: 'filex' };
  if (real) return { kind: 'local' };
  // The drive's own root cannot be resolved either: a volume Windows' mount
  // manager does not know (a RAM disk). A folder in a volume that can is
  // something attached there.
  const rootKnown = await d.realpath(root).then(() => true, () => false);
  return { kind: volume !== null && !rootKnown ? 'local' : 'unknown' };
}

// ── the place ──

const serverKey = (url: string): string => {
  try {
    const u = new URL(url);
    return `${u.protocol}//${u.host}${u.pathname.replace(/\/+$/, '')}`.toLowerCase();
  } catch {
    return '';
  }
};

interface StatusDrive {
  path: string;
  where: string;
  server: string;
  control: string;
}

function statusDrives(json: string): StatusDrive[] {
  const all: unknown = JSON.parse(json);
  if (!Array.isArray(all)) return [];
  const str = (v: unknown) => (typeof v === 'string' ? v : '');
  return all.map((s: Record<string, unknown>) => ({ path: str(s?.path), where: str(s?.where), server: str(s?.server), control: str(s?.control) }))
    .filter((s) => s.path)
    // One attached inside another: the inner one holds the file.
    .sort((a, b) => b.path.length - a.path.length);
}

async function askDrive(control: string, file: string): Promise<DrivePlace | null> {
  const c = new DriveControl(control, { notice: () => {}, changed: () => {}, uploads: () => {} });
  try {
    return await c.resolve(file);
  } finally {
    c.close();
  }
}

export async function placeOf(file: string, d: PlaceDeps): Promise<Place> {
  const held = (why: HeldWhy, where = ''): Place => {
    d.log?.('held', { why, where });
    return { at: 'held', why, where };
  };
  const real = await d.realpath(file).catch(() => null);
  // As the person named it, and where its links lead.
  const names = [...new Set(real ? [file, real] : [file])];

  for (const name of names) {
    try {
      const own = await d.ownDrive(name);
      if (own) return { at: 'server', accountIds: [own.accountId], remote: own.remote, encrypted: own.encrypted };
    } catch {
      return held('silent');
    }
  }

  // The drives of `filex mount`, whoever started them. ⚠ An address of a
  // channel comes from here only: another user can name a pipe like one.
  const drives = await d.status().then(statusDrives).catch((err: unknown) => {
    d.log?.('the drives of this computer are not known', String((err as Error)?.message ?? err));
    return [];
  });
  for (const s of drives) {
    // By its links too: the drive may lie behind one itself.
    const roots = [s.path, await d.realpath(s.path).catch(() => s.path)].map((r) => localPathForm(r, d.platform));
    const name = names.find((n) => {
      const parts = localPathForm(n, d.platform)?.keyParts;
      return parts && roots.some((r) => r?.keyParts.every((p, i) => p === parts[i]));
    });
    if (!name) continue;
    if (!s.control) return held('silent', s.where);
    let at: DrivePlace | null = null;
    for (const n of [name, ...names.filter((x) => x !== name)]) {
      at = await (d.ask ?? askDrive)(s.control, n).catch(() => null);
      if (at) break;
    }
    if (!at) return held('silent', s.where);
    const accountIds = d.accounts().filter((a) => serverKey(a.serverUrl) === serverKey(s.server)).map((a) => a.id);
    return accountIds.length ? { at: 'server', accountIds, remote: at.stored, encrypted: at.encrypted } : held('account', s.server);
  }

  const on = await sourceOf(file, real, d);
  if (on.kind === 'filex') return held('older');
  if (on.kind === 'unknown') return held('unknown');
  if (on.kind === 'smb') return isLoopback(on.host) && !/\$$/.test(on.share) ? held('loopback', on.host) : { at: 'here' };
  if (on.kind !== 'dav') return { at: 'here' };

  // The server's own WebDAV: `<server>/dav/<storage>/<path>`.
  const { rest, accountIds } = davAccounts(on, d.accounts());
  if (accountIds.length) {
    const [storage = '', ...path] = d.platform === 'darwin' ? rest.map((s) => s.normalize('NFC')) : rest;
    const see: string[] = [];
    for (const id of accountIds) {
      if ((await d.storages(id).catch(() => [] as string[])).includes(storage)) see.push(id);
    }
    return see.length && path.length ? { at: 'server', accountIds: see, remote: `${storage}://${path.join('/')}`,
      // As the server stores it, so an encrypted file is encrypted here too.
      encrypted: false } : held('silent', on.host);
  }
  // Any other server's: what filex keeps there encrypted is not readable
  // over it either, and an ordinary document may go up as one.
  if (!isLoopback(on.host)) return { at: 'here' };
  return held(!on.ssl && (await (d.filexServer ?? isFilexServer)(on.host, on.port).catch(() => false)) ? 'vault' : 'loopback', on.host);
}

/** Asks a WebDAV server of this computer whether it is `filex vault mount`,
 *  or a drive's (backend/internal/localdav Is: the header, and the answer by
 *  which one of an older version is known). */
export function isFilexServer(host: string, port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const req = http.request(
      { host: host.replace(/^\[|\]$/g, ''), port, method: 'OPTIONS', path: '/', headers: { host: `localhost:${port}` }, agent: false, timeout: 2000 },
      (res) => {
        res.resume();
        const h = res.headers;
        resolve(h['x-filex-drive'] !== undefined
          || (res.statusCode === 200 && h.allow === 'OPTIONS' && h.dav === '1, 2' && h['ms-author-via'] === 'DAV'));
      },
    );
    req.on('timeout', () => req.destroy());
    req.on('error', () => resolve(false));
    req.on('close', () => resolve(false));
    req.end();
  });
}

function davAccounts(on: Extract<Source, { kind: 'dav' }>, accounts: { id: string; serverUrl: string }[]): { rest: string[]; accountIds: string[] } {
  let rest: string[] = [];
  const accountIds = accounts.filter((a) => {
    const s = davOf(a.serverUrl, ['dav']);
    if (s?.kind !== 'dav' || s.host !== on.host || s.port !== on.port || s.ssl !== on.ssl) return false;
    if (!s.segments.every((p, i) => p.toLowerCase() === on.segments[i]?.toLowerCase())) return false;
    rest = on.segments.slice(s.segments.length);
    return true;
  }).map((a) => a.id);
  return { rest, accountIds };
}

// ── "Send to filex" ──

/** What a file to be sent comes from, when sending it needs the person's word. */
export type SendSource = 'encrypted' | 'served' | 'unknown';

/**
 * Whether any of `files` is one an encrypted folder holds, or may be one: the
 * first that is, and why. null when none is. Asked once for each folder.
 */
export async function encryptedSource(files: readonly string[], d: PlaceDeps): Promise<{ file: string; why: SendSource } | null> {
  const p = d.platform === 'win32' ? nodePath.win32 : nodePath.posix;
  const once = remembered(d);
  const seen = new Set<string>();
  for (const file of files) {
    const dir = p.dirname(file);
    if (seen.has(dir)) continue;
    seen.add(dir);
    const place = await placeOf(file, once);
    if ((place.at === 'server' && place.encrypted) || (place.at === 'held' && place.why === 'vault')) return { file, why: 'encrypted' };
    if (place.at === 'held') return { file, why: place.why === 'loopback' ? 'served' : 'unknown' };
  }
  return null;
}

/** The same answers for one look at many files: what does not depend on the
 *  file is asked of the system once. */
function remembered(d: PlaceDeps): PlaceDeps {
  const keep = <T>(ask: (key: string) => Promise<T>) => {
    const had = new Map<string, Promise<T>>();
    return (key = ''): Promise<T> => {
      let it = had.get(key);
      if (!it) had.set(key, (it = ask(key)));
      return it;
    };
  };
  const keepPort = (ask: (host: string, port: number) => Promise<boolean>) => {
    const one = keep((at) => ask(at.slice(at.indexOf(' ') + 1), Number.parseInt(at, 10)));
    return (host: string, port: number) => one(`${port} ${host}`);
  };
  return { ...d, status: keep(() => d.status()), mounts: keep(() => d.mounts()), filexServer: keepPort(d.filexServer ?? isFilexServer), volume: keep(d.volume), mapping: keep(d.mapping), storages: keep(d.storages) };
}
