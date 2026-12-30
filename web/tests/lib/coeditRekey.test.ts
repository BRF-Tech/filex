// #630 - an encrypted folder gets a new key while its files are open
// (lib/coeditRekey): the order of what is asked, what is sealed again, and
// what keeps the old key in the key file.
import { describe, expect, it } from 'vitest';
import { HeaderLog, moveSessions, type RekeySession, type RekeyTransport } from '../../../packages/core/src/lib/coeditRekey';
import { newSessionKey, unwrapSessionKey, wrapSessionKey } from '../../../packages/core/src/lib/e2eoffice';

const key = () => crypto.subtle.importKey('raw', crypto.getRandomValues(new Uint8Array(32)), 'AES-GCM', false, ['encrypt', 'decrypt']);
const DOC = 'e'.repeat(64);

async function folder(n: number) {
  const previous = await key();
  const fmk = await key();
  const did: string[] = [];
  const sessions: RekeySession[] = [];
  for (let i = 0; i < n; i++) {
    const session = `${i + 1}`.padStart(32, '0');
    const sealed_key = await wrapSessionKey(previous, newSessionKey(), { sid: session, file: DOC });
    sessions.push({ session, doc: DOC, path: `main://k/${i}.txt`, members: 1, unsaved: true, sealed_key });
  }
  const t: RekeyTransport = {
    state: async () => {
      did.push('state');
      return { sessions };
    },
    folder: async (op) => {
      did.push(op);
      if (op === 'close') for (const s of sessions) s.members = 0;
      return { sessions, until_ms: 5000 };
    },
    reseal: async (sid, body) => {
      const s = sessions.find((x) => x.session === sid)!;
      if (body.was !== s.sealed_key) throw new Error('changed');
      did.push(`reseal ${s.path} ${body.file?.from}>${body.file?.to}`);
      s.sealed_key = body.sealed;
    },
  };
  let clock = 0;
  const work = {
    root: 'main://k', previous, fmk,
    rewrap: async (path: string) => {
      did.push(`rewrap ${path}`);
      return { from: '1:1', to: '1:2' };
    },
    now: () => clock,
    sleep: async (ms: number) => void (clock += ms),
  };
  return { t, work, did, sessions, tick: () => clock };
}

describe('moveSessions', () => {
  it('asks, waits for the saves, closes, and seals each key again beside its file', async () => {
    const f = await folder(2);
    const state = f.t.state;
    let asked = 0;
    f.t.state = async (p) => {
      // Saved after the second look; the first session keeps unsaved work.
      if (++asked === 3) f.sessions[1].unsaved = false;
      if (asked === 4) f.sessions[0].unsaved = false;
      return state(p);
    };
    expect(await moveSessions(f.t, f.work)).toBe(0);
    expect(f.did.filter((x) => x !== 'state')).toEqual([
      'ask', 'close',
      'rewrap main://k/0.txt', 'reseal main://k/0.txt 1:1>1:2',
      'rewrap main://k/1.txt', 'reseal main://k/1.txt 1:1>1:2',
      'end',
    ]);
    expect(f.tick()).toBeLessThan(5000);
    for (const s of f.sessions) {
      const scope = { sid: s.session, file: DOC };
      expect(await unwrapSessionKey(f.work.fmk, s.sealed_key, scope)).not.toBeNull();
      expect(await unwrapSessionKey(f.work.previous, s.sealed_key, scope)).toBeNull();
    }
    // Once more, as after the files: nobody is disturbed.
    f.did.length = 0;
    expect(await moveSessions(f.t, f.work)).toBe(0);
    expect(f.did).toEqual(['state']);
  });

  it('does not wait for ever for somebody who does not save', async () => {
    const f = await folder(1);
    expect(await moveSessions(f.t, f.work)).toBe(0);
    expect(f.tick()).toBe(5000);
  });

  it('a session that could not be moved is counted, and nobody is let in', async () => {
    const f = await folder(2);
    const reseal = f.t.reseal;
    f.t.reseal = async (sid, b) => (sid === f.sessions[0].session ? Promise.reject(new Error('no')) : reseal(sid, b));
    expect(await moveSessions(f.t, f.work)).toBe(1);
    expect(f.did).not.toContain('end');
  });

  it('the second try tells the session of the header the first one wrote', async () => {
    const f = await folder(1);
    const log = new HeaderLog();
    let version = '1:1';
    const told: unknown[] = [];
    const work = {
      ...f.work,
      rewrap: async (path: string) => {
        if (version === '1:1') {
          log.wrote(path, version);
          version = '1:2';
        }
        return log.of(path, version);
      },
    };
    const reseal = f.t.reseal;
    f.t.reseal = async (sid, b) => {
      told.push(b.file);
      if (told.length === 1) throw new Error('the connection went');
      return reseal(sid, b);
    };
    expect(await moveSessions(f.t, work)).toBe(1);
    expect(await moveSessions(f.t, work)).toBe(0);
    expect(told).toEqual([{ from: '1:1', to: '1:2' }, { from: '1:1', to: '1:2' }]);
    expect(log.of('main://k/another.txt', '1:2')).toBeNull();
  });

  it('a server without sessions has none to move', async () => {
    const f = await folder(0);
    f.t.state = async () => {
      throw Object.assign(new Error('x'), { status: 404, code: 'not_found' });
    };
    expect(await moveSessions(f.t, f.work)).toBe(0);
    expect(await moveSessions(null, f.work)).toBe(0);
    f.t.state = async () => {
      throw Object.assign(new Error('x'), { status: 500, code: 'internal' });
    };
    await expect(moveSessions(f.t, f.work)).rejects.toThrow();
  });
});
