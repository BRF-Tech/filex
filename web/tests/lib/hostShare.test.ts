// Task #493: `config.shareFile`, a host that opens its own share sheet.
//
// Red before: there was no door. On the filex phone app (Galaxy A24, the
// phone round of 2026-12-16) Share opened filex's link dialog where the person
// expected Android's share sheet, and the shell had no way to take it.
//
// What must hold: without the hook nothing changes (the dialog opens, as on
// the web and in the desktop app); the hook is asked first and only a literal
// `true` takes the Share; a broken hook never turns a click into nothing; and
// only one plain file outside an encrypted folder or a vault goes to the host.
import { describe, expect, it, vi } from 'vitest';

import {
  hostTakesShare,
  startFileShare,
  type ExplorerShareFile,
  type ShareRow,
} from '@brftech/filex-core/src/lib/hostShare';

const file: ExplorerShareFile = {
  path: 'docs://photos/beach.jpg',
  name: 'beach.jpg',
  size: 252_211,
  mime: 'image/jpeg',
  url: 'https://files.example.com/api/files/manager?action=download&path=docs%3A%2F%2Fphotos%2Fbeach.jpg',
};

describe('startFileShare', () => {
  it('opens the dialog when the host has no hook (the web and desktop apps)', () => {
    const dialog = vi.fn();
    expect(startFileShare(file, undefined, dialog)).toBe('dialog');
    expect(dialog).toHaveBeenCalledTimes(1);
  });

  it('leaves the Share to the host when the hook says true', () => {
    const dialog = vi.fn();
    const hook = vi.fn(() => true);
    expect(startFileShare(file, hook, dialog)).toBe('host');
    expect(dialog).not.toHaveBeenCalled();
    expect(hook).toHaveBeenCalledWith(file);
  });

  it('tells the host the path the download link reads, its name and its type', () => {
    const seen: ExplorerShareFile[] = [];
    startFileShare(file, (f) => void seen.push(f), vi.fn());
    expect(seen[0].path).toBe('docs://photos/beach.jpg');
    expect(new URL(seen[0].url).searchParams.get('path')).toBe(seen[0].path);
    expect(seen[0].name).toBe('beach.jpg');
    expect(seen[0].mime).toBe('image/jpeg');
  });

  it.each([
    ['nothing', undefined],
    ['false', false],
    ['a truthy non-true', 'yes'],
    // ⚠ An async hook is no answer, as for downloadFile: documented on
    // ExplorerConfig. The dialog opens; the host's sheet may open too.
    ['a promise', Promise.resolve(true)],
  ])('still opens the dialog when the hook returns %s', (_label, answer) => {
    const dialog = vi.fn();
    expect(startFileShare(file, () => answer as never, dialog)).toBe('dialog');
    expect(dialog).toHaveBeenCalledTimes(1);
  });

  it('reports a hook that throws and opens the dialog anyway', () => {
    const dialog = vi.fn();
    const onError = vi.fn();
    const boom = new Error('share sheet gone');
    const out = startFileShare(
      file,
      () => {
        throw boom;
      },
      dialog,
      onError,
    );
    expect(out).toBe('dialog');
    expect(onError).toHaveBeenCalledWith(boom);
    expect(dialog).toHaveBeenCalledTimes(1);
  });

  it('hands the host a copy: what it does to it cannot reach the row', () => {
    const before = { ...file };
    startFileShare(
      file,
      (f) => {
        f.path = 'elsewhere://x';
        return true;
      },
      vi.fn(),
    );
    expect(file).toEqual(before);
  });
});

describe('hostTakesShare: which rows go to the host', () => {
  const hook = () => true;
  const plain: ShareRow = { type: 'file' };
  const opts = { insideEncrypted: false };

  it('never without a hook, so the menu is what it always was', () => {
    expect(hostTakesShare([plain], undefined, opts)).toBe(false);
    expect(hostTakesShare([plain], null, opts)).toBe(false);
    expect(hostTakesShare([plain], 'shareFile', opts)).toBe(false);
  });

  it('one plain file', () => {
    expect(hostTakesShare([plain], hook, opts)).toBe(true);
    // A single encrypted file (.fxe) carries its own key slots: a link may
    // send it, and so may the host's sheet.
    expect(hostTakesShare([{ type: 'file', encrypted: 'file' }], hook, opts)).toBe(true);
  });

  it('not a folder: a share sheet sends files', () => {
    expect(hostTakesShare([{ type: 'dir' }], hook, opts)).toBe(false);
  });

  it('not several rows: the fallback, a link, addresses one node', () => {
    expect(hostTakesShare([], hook, opts)).toBe(false);
    expect(hostTakesShare([plain, { type: 'file' }], hook, opts)).toBe(false);
  });

  it('not in an encrypted folder or a vault: the host would get ciphertext', () => {
    expect(hostTakesShare([plain], hook, { insideEncrypted: true })).toBe(false);
    expect(hostTakesShare([{ type: 'file', e2e_root: 'docs://secret' }], hook, opts)).toBe(false);
    expect(hostTakesShare([{ type: 'file', encrypted: 'folder' }], hook, opts)).toBe(false);
    expect(hostTakesShare([{ type: 'file', encrypted: 'vault' }], hook, opts)).toBe(false);
  });

  it('not a row the explorer skips (its storage rows, its vault rows)', () => {
    expect(hostTakesShare([plain], hook, { ...opts, skip: () => true })).toBe(false);
    expect(hostTakesShare([plain], hook, { ...opts, skip: () => false })).toBe(true);
  });
});
