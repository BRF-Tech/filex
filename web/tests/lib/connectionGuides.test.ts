// The generated "how to connect" instructions.
//
// ⚠ The builder lives in
// @brftech/filex-core (the desktop app, the admin panel and the explorer
// overlay all render it, and the point of putting it there is that they
// cannot drift), the core package has no test runner of its own, and this
// is a pure function — so it is exercised here, in the app that ships it.
//
// A wrong command here is worse than no command: it is pasted into a
// terminal or a Windows address bar on someone else's machine, where the
// failure is invisible to us and looks like a filex bug.
import { describe, it, expect } from 'vitest';
import {
  buildFtpsGuide,
  buildGuide,
  buildMountGuide,
  buildWebdavGuide,
  guideProtocols,
  guideUser,
  GUIDE_NAMES,
  hostOf,
  isPlainHttp,
  type GuideContext,
} from '@brftech/filex-core/src/lib/connectionGuides';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';

/** Identity translator: the assertions below are about the GENERATED parts
 *  (host, storage, username), not about the prose, so the key is enough. */
const t = (key: string, vars: Record<string, string | number> = {}) =>
  Object.entries(vars).reduce((acc, [k, v]) => acc.replaceAll(`{${k}}`, String(v)), key);

const ctx: GuideContext = {
  origin: 'https://files.example.com',
  user: 'ada@example.com',
  storages: ['depo', 'photos'],
};

const codeOf = (guide: ReturnType<typeof buildWebdavGuide>, clientId: string) =>
  (guide.clients.find((c) => c.id === clientId)?.blocks ?? [])
    .map((b) => `${b.code ?? ''}\n${(b.steps ?? []).join('\n')}\n${b.text ?? ''}`)
    .join('\n');

describe('buildWebdavGuide', () => {
  it('names the real deployment and the real account', () => {
    const g = buildWebdavGuide(ctx, t);
    const address = g.facts[0];
    expect(address.value).toBe('https://files.example.com/dav/');
    expect(g.facts[1].value).toBe('ada@example.com');
    // The password is never a value we hold — only a hint.
    expect(g.facts[2].placeholderOnly).toBe(true);
  });

  it('scopes the address to one storage when one is chosen', () => {
    const g = buildWebdavGuide({ ...ctx, storage: 'depo' }, t);
    expect(g.facts[0].value).toBe('https://files.example.com/dav/depo/');
    expect(codeOf(g, 'windows')).toContain('net use Z: "https://files.example.com/dav/depo/"');
    expect(codeOf(g, 'rclone')).toContain('rclone lsl filex:depo');
  });

  // filex under a sub-path (FILEX_BASE_PATH): every address in the guide is
  // under it, including the one guide that asks for host and path apart.
  it('keeps the prefix of a sub-path deployment in every address', () => {
    const g = buildWebdavGuide({ ...ctx, origin: 'https://example.com/filex', storage: 'depo' }, t);
    expect(g.facts[0].value).toBe('https://example.com/filex/dav/depo/');
    expect(codeOf(g, 'windows')).toContain('net use Z: "https://example.com/filex/dav/depo/"');
    // Cyberduck asks for the host and the path apart: the prefix is the path's.
    // (A translator that shows its arguments — the key alone hides them.)
    const withVars = (key: string, vars: Record<string, string | number> = {}) => `${key} ${JSON.stringify(vars)}`;
    const duck = codeOf(buildWebdavGuide({ ...ctx, origin: 'https://example.com/filex', storage: 'depo' }, withVars), 'cyberduck');
    expect(duck).toContain('conn.guide.webdav.duck.s2 {"host":"example.com"}');
    expect(duck).toContain('conn.guide.webdav.duck.s3 {"path":"/filex/dav/depo/"}');
    // …and at the root the path is what it always was.
    const rootDuck = codeOf(buildWebdavGuide({ ...ctx, storage: 'depo' }, withVars), 'cyberduck');
    expect(rootDuck).toContain('conn.guide.webdav.duck.s3 {"path":"/dav/depo/"}');
  });

  it('carries the three Windows limits that look like filex bugs', () => {
    const win = codeOf(buildWebdavGuide(ctx, t), 'windows');
    // 4 GB, not the 50,000,000-byte default that stops transfers at ~47.7 MB.
    expect(win).toContain('FileSizeLimitInBytes /t REG_DWORD /d 4294967295');
    // ~1,000 entries per folder without this.
    expect(win).toContain('FileAttributesLimitInBytes');
    // The service must be bounced or neither takes effect.
    expect(win).toContain('net stop webclient && net start webclient');
    // ⚠ BasicAuthLevel is never SET — telling a user to put it to 2 is
    // telling them to send Basic credentials over cleartext.
    expect(win).not.toContain('BasicAuthLevel /t');
  });

  it('gives rclone a config it can actually load', () => {
    const rc = codeOf(buildWebdavGuide(ctx, t), 'rclone');
    expect(rc).toContain('type = webdav');
    expect(rc).toContain('url = https://files.example.com/dav');
    expect(rc).toContain('user = ada@example.com');
    // The password is obscured, never inlined: rclone rejects a plain one.
    expect(rc).toContain('rclone obscure');
  });

  it('turns the address into a davs:// URL for GNOME/KDE', () => {
    const linux = codeOf(buildWebdavGuide(ctx, t), 'linux');
    expect(linux).toContain('sudo mount -t davfs https://files.example.com/dav/');
    expect(linux).toContain('gio mount davs://files.example.com/dav/');
    // davfs2 hangs against in-memory locks; the guide must say so.
    expect(linux + JSON.stringify(buildWebdavGuide(ctx, t).clients)).toContain('use_locks 0');
  });

  it('warns when the deployment is on plain http', () => {
    const secure = buildWebdavGuide(ctx, t);
    const plain = buildWebdavGuide({ ...ctx, origin: 'http://192.168.1.10:5212' }, t);
    const warnKey = 'conn.guide.webdav.note.http';
    expect(secure.notes.some((n) => n.text === warnKey)).toBe(false);
    expect(plain.notes[0]).toEqual({ kind: 'warn', text: warnKey });
  });

  it('stays readable before /api/auth/me answers', () => {
    const g = buildWebdavGuide({ ...ctx, user: '' }, t);
    // A placeholder, never `undefined` in the middle of a command line.
    expect(g.facts[1].value).toBe('conn.guide.userPlaceholder');
    expect(codeOf(g, 'windows')).not.toContain('undefined');
  });
});

// What FTPS says about TLS follows the server (#298): a guide that says plain
// FTP is refused on a server that allows it, or the other way round, is a lie
// about somebody's password.
describe('buildFtpsGuide', () => {
  const said = (g: ReturnType<typeof buildFtpsGuide>) =>
    JSON.stringify([g.summary, g.facts, g.notes, g.clients.map((c) => c.blocks)]);

  it('says TLS is required on a server that requires it', () => {
    const text = said(buildFtpsGuide(ctx, t));

    expect(text).toContain('conn.guide.ftps.note.tls"');
    expect(text).toContain('conn.guide.ftps.fact.modeValue"');
    expect(text).toContain('conn.guide.ftps.printer.noTLS');
    expect(text).not.toContain('Plain');
    expect(text).not.toContain('plainAllowed');
  });

  it('says plain FTP is allowed on a server that allows it', () => {
    const text = said(buildFtpsGuide({ ...ctx, ftpsAllowPlain: true }, t));

    expect(text).toContain('conn.guide.ftps.note.tlsPlain');
    expect(text).toContain('conn.guide.ftps.fact.modeValuePlain');
    expect(text).toContain('conn.guide.ftps.fact.modeHintPlain');
    expect(text).toContain('conn.guide.ftps.summaryPlain');
    expect(text).toContain('conn.guide.ftps.printer.plainAllowed');
    expect(text).not.toContain('conn.guide.ftps.printer.noTLS');
    expect(text).not.toContain('conn.guide.ftps.note.tls"');
  });
});

describe('the registry', () => {
  // ⚠ The invariant is that the PICKER and the BUILDERS agree. GUIDE_NAMES is
  // what a user can choose; a name with no builder behind it renders a chosen
  // protocol as an empty panel, which reads as "filex cannot do this" rather
  // than as a missing page. Asserting the two sets match catches that at the
  // moment a protocol is added to one and not the other — which is how this
  // test came to assert that S3 returns null two releases after S3 shipped.
  it('has a builder behind every protocol the picker offers', () => {
    const offered = Object.keys(GUIDE_NAMES).sort();
    expect(guideProtocols().sort()).toEqual(offered);
    for (const id of offered) {
      expect(buildGuide(id, ctx, t)?.id, `${id} has no builder`).toBe(id);
    }
  });

  it('is honest about a protocol it does not know', () => {
    // null, not a half-rendered page.
    expect(buildGuide('gopher', ctx, t)).toBeNull();
  });
});

// Every protocol moves what a client deletes to the trash (docs/WEBDAV.md,
// docs/PROTOCOLS.md). The WebDAV guide said "permanent" long after it did.
describe('what a delete does', () => {
  it.each([
    ['en', en, 'trash'],
    ['tr', tr, 'çöp kutusu'],
  ] as const)('is said the same way in every guide (%s)', (_lang, messages, trash) => {
    const said = (key: string) => messages[key];
    for (const key of ['webdav.note.delete', 's3.note.trash', 'sftp.note.trash', 'ftps.note.trash', 'nfs.note.trash', 'mount.note.trash']) {
      expect(said(`conn.guide.${key}`), key).toContain(trash);
      expect(said(`conn.guide.${key}`), key).toBe(said('conn.guide.s3.note.trash'));
    }
  });
});

describe('helpers', () => {
  it('extracts a host and survives a malformed origin', () => {
    expect(hostOf('https://files.example.com')).toBe('files.example.com');
    expect(hostOf('files.example.com/')).toBe('files.example.com');
  });

  it('detects cleartext', () => {
    expect(isPlainHttp('http://x.local')).toBe(true);
    expect(isPlainHttp('https://x.local')).toBe(false);
  });
});

// A tenant's account on a multi-tenant server signs in to the password-carrying
// protocols as `realm/name` where no address names its tenant (#128); the guide
// prints it that way. A server with no realms is unchanged.
describe('guideUser', () => {
  it('puts a tenant account realm in front of the e-mail', () => {
    expect(guideUser('alice@example.com', 'acme')).toBe('acme/alice@example.com');
  });
  it('is the e-mail alone with no realm', () => {
    expect(guideUser('alice@example.com', null)).toBe('alice@example.com');
    expect(guideUser('alice@example.com', '')).toBe('alice@example.com');
    expect(guideUser('alice@example.com')).toBe('alice@example.com');
  });
  it('invents nothing without an e-mail', () => {
    expect(guideUser('', 'acme')).toBe('');
  });
  it('reaches the WebDAV guide as its user name', () => {
    const t = (k: string) => k;
    const g = buildWebdavGuide(
      { origin: 'https://files.acme.test', user: guideUser('alice@example.com', 'acme'), storages: ['main'] } as GuideContext,
      t,
    );
    expect(JSON.stringify(g)).toContain('acme/alice@example.com');
  });
});

describe('the filex mount guide', () => {
  const code = (id: string) => {
    const client = buildMountGuide({ origin: 'https://files.example.com', storages: ['docs'], user: '' } as never, t).clients.find((c) => c.id === id);
    return (client?.blocks ?? []).map((b) => ('code' in b ? b.code : 'text' in b ? b.text : '')).join('\n');
  };

  it('has a command on every system', () => {
    expect(code('linux')).toContain('filex mount ~/filex');
    expect(code('windows')).toContain('filex mount Z:');
    expect(code('macos')).toContain('filex mount ~/filex');
  });

  // Fedora, Arch and openSUSE have fusermount3 and no fusermount.
  it('names the unmount command every distribution has', () => {
    expect(code('linux')).toContain('fusermount3 -u ~/filex');
    expect(code('linux')).not.toMatch(/fusermount /);
  });

  // Without both lines systemd tries five times within a second and gives up:
  // a laptop that starts without a network never got its drive.
  it('gives a systemd unit that keeps trying', () => {
    const unit = code('linux').split('\n');
    expect(unit).toContain('RestartSec=10');
    expect(unit.indexOf('StartLimitIntervalSec=0')).toBeGreaterThan(unit.indexOf('[Unit]'));
    expect(unit.indexOf('StartLimitIntervalSec=0')).toBeLessThan(unit.indexOf('[Service]'));
  });
});
