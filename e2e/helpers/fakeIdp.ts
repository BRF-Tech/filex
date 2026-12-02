/**
 * A minimal OpenID Connect provider for a spec of its own, on 127.0.0.1: its
 * discovery document, a JWKS, an authorization endpoint that signs the
 * current person in without a form (what a provider does for somebody who has
 * a session there), and a token endpoint that answers an RS256-signed
 * id_token. The Go tests' twin is backend/internal/testutil/fakeidp.
 *
 * `signedOut(true)` makes it a provider where nobody has a session: a
 * `prompt=none` request is answered at once with `error=login_required`
 * (OpenID Connect Core 3.1.2.6); any other still signs the person in, as if
 * they had filled in the form.
 *
 * Node's own crypto only: nothing to install.
 */
import { createServer, type Server } from 'node:http';
import { createSign, generateKeyPairSync, randomBytes } from 'node:crypto';
import type { AddressInfo } from 'node:net';

export interface FakeIdp {
  issuer: string;
  clientId: string;
  clientSecret: string;
  /** The query of every authorization request, in order. */
  authorizes: URLSearchParams[];
  signedOut: (out: boolean) => void;
  signIn: (email: string, sub: string) => void;
  stop: () => Promise<void>;
}

const b64 = (b: Buffer | string) => Buffer.from(b).toString('base64url');

export async function startFakeIdp(): Promise<FakeIdp> {
  const { privateKey, publicKey } = generateKeyPairSync('rsa', { modulusLength: 2048 });
  const jwk = publicKey.export({ format: 'jwk' }) as { n: string; e: string };
  const clientId = 'filex-e2e';
  const clientSecret = 'e2e-client-secret-not-a-real-one';
  let email = 'ada@idp.example';
  let sub = 'ada-1';
  let out = false;
  const authorizes: URLSearchParams[] = [];
  const codes = new Map<string, { email: string; sub: string; nonce: string }>();
  let issuer = '';

  const sign = (claims: Record<string, unknown>) => {
    const input = `${b64(JSON.stringify({ alg: 'RS256', kid: 'e2e-1', typ: 'JWT' }))}.${b64(JSON.stringify(claims))}`;
    const s = createSign('RSA-SHA256');
    s.update(input);
    return `${input}.${b64(s.sign(privateKey))}`;
  };

  const server: Server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', issuer || 'http://127.0.0.1');
    const json = (status: number, body: unknown) => {
      res.writeHead(status, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(body));
    };
    if (url.pathname === '/.well-known/openid-configuration') {
      return json(200, {
        issuer,
        authorization_endpoint: `${issuer}/auth`,
        token_endpoint: `${issuer}/token`,
        jwks_uri: `${issuer}/keys`,
        response_types_supported: ['code'],
        subject_types_supported: ['public'],
        id_token_signing_alg_values_supported: ['RS256'],
      });
    }
    if (url.pathname === '/keys') {
      return json(200, { keys: [{ kty: 'RSA', use: 'sig', alg: 'RS256', kid: 'e2e-1', n: jwk.n, e: jwk.e }] });
    }
    if (url.pathname === '/auth') {
      const q = url.searchParams;
      authorizes.push(new URLSearchParams(q));
      const back = new URL(q.get('redirect_uri') ?? '');
      back.searchParams.set('state', q.get('state') ?? '');
      if (out && q.get('prompt') === 'none') {
        back.searchParams.set('error', 'login_required');
      } else {
        const code = randomBytes(16).toString('hex');
        codes.set(code, { email, sub, nonce: q.get('nonce') ?? '' });
        back.searchParams.set('code', code);
      }
      res.writeHead(302, { Location: back.toString() });
      return res.end();
    }
    if (url.pathname === '/token' && req.method === 'POST') {
      let body = '';
      req.on('data', (c) => (body += c));
      req.on('end', () => {
        const form = new URLSearchParams(body);
        const who = codes.get(form.get('code') ?? '');
        codes.delete(form.get('code') ?? '');
        if (!who) return json(400, { error: 'invalid_grant' });
        const now = Math.floor(Date.now() / 1000);
        const claims: Record<string, unknown> = {
          iss: issuer, aud: clientId, sub: who.sub, email: who.email, email_verified: true,
          iat: now, exp: now + 300,
        };
        if (who.nonce) claims.nonce = who.nonce;
        json(200, { access_token: `at-${who.sub}`, token_type: 'Bearer', expires_in: 300, id_token: sign(claims) });
      });
      return;
    }
    res.writeHead(404);
    res.end();
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  issuer = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  return {
    issuer,
    clientId,
    clientSecret,
    authorizes,
    signedOut: (v) => {
      out = v;
    },
    signIn: (e, s) => {
      email = e;
      sub = s;
    },
    stop: () => new Promise<void>((resolve) => server.close(() => resolve())),
  };
}

/** A small page server on 127.0.0.1 for a spec: a path → HTML table (asked
 *  again at every request), and the queries it was asked with. */
export interface PageHost {
  origin: string;
  hits: Array<{ path: string; query: URLSearchParams }>;
  stop: () => Promise<void>;
}

export async function startPageHost(pages: (origin: string) => Record<string, string>): Promise<PageHost> {
  const hits: PageHost['hits'] = [];
  let origin = '';
  const server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://127.0.0.1');
    hits.push({ path: url.pathname, query: url.searchParams });
    // Asked at every request: a page may name what was started after the host.
    const html = pages(origin)[url.pathname];
    if (html === undefined) {
      res.writeHead(404);
      return res.end();
    }
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' });
    res.end(html);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  origin = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  return { origin, hits, stop: () => new Promise<void>((resolve) => server.close(() => resolve())) };
}
