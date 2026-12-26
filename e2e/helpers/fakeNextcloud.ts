/**
 * fakeNextcloud - the part of a Nextcloud an import talks to: the browser
 * sign-in (Login Flow v2), the account's name, and the files over WebDAV.
 * The real one is e2e/realenv's `import` stage; this one runs with the suite
 * and does on demand what a real one does rarely (a file it does not give, a
 * file that takes its time).
 *
 * ⚠ It answers on this machine's address in its network, not on 127.0.0.1:
 * filex never lets an import reach its own machine, and a private address only
 * where the administrator allowed it - which is a thing the spec measures.
 */
import { createServer, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import { networkInterfaces } from 'node:os';

const USER = 'ayse';
const LOGIN = 'ayse@example.test';
const PASSWORD = 'minted-for-filex';
const DAV = `/remote.php/dav/files/${USER}`;

interface Entry {
  /** Undefined: a folder. */
  data?: string;
  mtime: Date;
  etag: string;
}

export interface FakeNextcloud {
  /** `http://<address>:<port>`. */
  origin: string;
  login: string;
  put(path: string, data: string, mtime: Date): void;
  mkdir(path: string): void;
  /** Reading `path` answers 403, until called with false. */
  refuse(path: string, on: boolean): void;
  /** Reading `path` waits until the answered function is called. */
  hold(path: string): () => void;
  /** The files read since the last call. */
  reads(): string[];
  /** Requests that would have changed something. */
  writes: string[];
  stop(): Promise<void>;
}

/** This machine's address in a private network. */
function privateAddress(): string {
  for (const list of Object.values(networkInterfaces())) {
    for (const a of list ?? []) {
      if (a.family === 'IPv4' && !a.internal && /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(a.address)) return a.address;
    }
  }
  throw new Error('fakeNextcloud needs a private network address (10/8, 172.16/12 or 192.168/16) on this machine; there is none');
}

export async function startFakeNextcloud(): Promise<FakeNextcloud> {
  const files = new Map<string, Entry>([['', { mtime: new Date(), etag: 'root' }]]);
  const refused = new Set<string>();
  const held = new Map<string, { open: () => void; opened: Promise<void> }>();
  const writes: string[] = [];
  let read: string[] = [];
  let serial = 0;
  let allowed = false;

  const mkdir = (path: string) => {
    const parts = path.split('/').filter(Boolean);
    parts.forEach((_, i) => {
      const p = parts.slice(0, i + 1).join('/');
      if (!files.has(p)) files.set(p, { mtime: new Date(), etag: `d${++serial}` });
    });
  };
  const parent = (p: string) => p.split('/').slice(0, -1).join('/');

  const row = (p: string, e: Entry) => {
    const href = `${DAV}/${p.split('/').map(encodeURIComponent).join('/')}`;
    const props =
      e.data === undefined
        ? '<d:resourcetype><d:collection/></d:resourcetype>'
        : `<d:resourcetype/><d:getcontentlength>${Buffer.byteLength(e.data)}</d:getcontentlength><d:getcontenttype>text/plain</d:getcontenttype>`;
    return (
      `<d:response><d:href>${e.data === undefined && p ? `${href}/` : href}</d:href><d:propstat><d:prop>${props}` +
      `<d:getetag>&quot;${e.etag}&quot;</d:getetag><d:getlastmodified>${e.mtime.toUTCString()}</d:getlastmodified>` +
      '</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>'
    );
  };

  const json = (res: ServerResponse, status: number, body: unknown) => {
    res.writeHead(status, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(body));
  };
  const page = (res: ServerResponse, body: string) => {
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    res.end(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Nextcloud</title></head><body>${body}</body></html>`);
  };

  const server = createServer(async (req, res) => {
    const url = new URL(req.url ?? '/', 'http://cloud.invalid');
    let body = '';
    for await (const chunk of req) body += chunk;
    const at = `${req.method} ${url.pathname}`;
    if (at === 'POST /index.php/login/v2') {
      return json(res, 200, { poll: { token: 'poll-token', endpoint: `${origin}/index.php/login/v2/poll` }, login: `${origin}/index.php/login/v2/flow/abc` });
    }
    if (at === 'GET /index.php/login/v2/flow/abc') {
      return page(res, '<form method="post" action="/index.php/login/v2/grant"><button type="submit">Grant access</button></form>');
    }
    if (at === 'POST /index.php/login/v2/grant') {
      allowed = true;
      return page(res, '<p>Account connected</p>');
    }
    if (at === 'POST /index.php/login/v2/poll') {
      if (!allowed || new URLSearchParams(body).get('token') !== 'poll-token') return json(res, 404, []);
      allowed = false; // handed out once
      return json(res, 200, { server: origin, loginName: LOGIN, appPassword: PASSWORD });
    }
    if (req.headers.authorization !== `Basic ${Buffer.from(`${LOGIN}:${PASSWORD}`).toString('base64')}`) return json(res, 401, {});
    if (url.pathname === '/ocs/v2.php/cloud/user') return json(res, 200, { ocs: { meta: { status: 'ok' }, data: { id: USER } } });
    if (at === 'DELETE /ocs/v2.php/core/apppassword') return json(res, 200, {});
    if (!url.pathname.startsWith(DAV)) return json(res, 404, {});

    const p = decodeURIComponent(url.pathname.slice(DAV.length)).replace(/^\/+|\/+$/g, '');
    if (!['PROPFIND', 'GET', 'HEAD'].includes(req.method ?? '')) {
      writes.push(`${req.method} ${p}`);
      return json(res, 405, {});
    }
    const e = files.get(p);
    if (!e) return json(res, 404, {});
    if (req.method === 'PROPFIND') {
      const rows = [row(p, e)];
      if (req.headers.depth !== '0' && e.data === undefined) {
        for (const [q, f] of files) if (q !== '' && q !== p && parent(q) === p) rows.push(row(q, f));
      }
      res.writeHead(207, { 'Content-Type': 'application/xml; charset=utf-8' });
      return res.end(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">${rows.join('')}</d:multistatus>`);
    }
    if (e.data === undefined) return json(res, 405, {});
    if (req.method === 'GET') read.push(p);
    if (refused.has(p)) return json(res, 403, {});
    await held.get(p)?.opened;
    res.writeHead(200, {
      'Content-Type': 'text/plain',
      'Content-Length': Buffer.byteLength(e.data),
      ETag: `"${e.etag}"`,
      'Last-Modified': e.mtime.toUTCString(),
    });
    res.end(req.method === 'HEAD' ? undefined : e.data);
  });
  const address = privateAddress();
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, address, resolve);
  });
  const origin = `http://${address}:${(server.address() as AddressInfo).port}`;

  return {
    origin,
    login: LOGIN,
    writes,
    mkdir,
    put(path, data, mtime) {
      mkdir(parent(path));
      files.set(path, { data, mtime, etag: `f${++serial}` });
    },
    refuse(path, on) {
      if (on) refused.add(path);
      else refused.delete(path);
    },
    hold(path) {
      let open = () => {};
      const opened = new Promise<void>((resolve) => (open = resolve));
      held.set(path, { open, opened });
      return () => {
        held.delete(path);
        open();
      };
    },
    reads() {
      const out = read;
      read = [];
      return out.sort();
    },
    stop: () =>
      new Promise<void>((resolve) => {
        for (const h of held.values()) h.open();
        server.closeAllConnections();
        server.close(() => resolve());
      }),
  };
}
