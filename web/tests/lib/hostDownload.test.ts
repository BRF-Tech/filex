// Task #491: `config.downloadFile`, a host that downloads one file itself.
//
// Red before: there was no door. The filex phone app signs in with a key in
// a header, and the explorer's Download is a new window on the download link,
// which carries no header: the phone app wrapped `window.open` and read the
// path back out of the URL (filex-mobile src/save.ts `interceptDownloads`).
//
// What must hold: without the hook nothing changes (the link opens, as on the
// web and in the desktop app); the hook is asked first and only a literal
// `true` takes the download; a broken hook never turns a click into nothing.
import { describe, expect, it, vi } from 'vitest';

import { startFileDownload, type ExplorerDownload } from '@brftech/filex-core/src/lib/hostDownload';

const file: ExplorerDownload = {
  path: 'docs://reports/q4.pdf',
  name: 'q4.pdf',
  size: 2048,
  mime: 'application/pdf',
  url: 'https://files.example.com/api/files/manager?action=download&path=docs%3A%2F%2Freports%2Fq4.pdf',
};

describe('startFileDownload', () => {
  it('opens the link when the host has no hook (the web and desktop apps)', () => {
    const open = vi.fn();
    expect(startFileDownload(file, undefined, open)).toBe('link');
    expect(open).toHaveBeenCalledWith(file.url);
  });

  it('leaves the download to the host when the hook says true', () => {
    const open = vi.fn();
    const hook = vi.fn(() => true);
    expect(startFileDownload(file, hook, open)).toBe('host');
    expect(open).not.toHaveBeenCalled();
    expect(hook).toHaveBeenCalledWith(file);
  });

  it('tells the host the path the download link reads, and an encrypted copy as such', () => {
    const seen: ExplorerDownload[] = [];
    startFileDownload({ ...file, encrypted: true }, (f) => void seen.push(f), vi.fn());
    expect(seen[0].path).toBe('docs://reports/q4.pdf');
    expect(new URL(seen[0].url).searchParams.get('path')).toBe(seen[0].path);
    expect(seen[0].encrypted).toBe(true);
  });

  it.each([
    ['nothing', undefined],
    ['false', false],
    ['a truthy non-true', 'yes'],
    // ⚠ An async hook is no answer: the link has to open inside the click,
    // before any promise could settle. Documented on ExplorerConfig.
    ['a promise', Promise.resolve(true)],
  ])('still opens the link when the hook returns %s', (_label, answer) => {
    const open = vi.fn();
    expect(startFileDownload(file, () => answer as never, open)).toBe('link');
    expect(open).toHaveBeenCalledWith(file.url);
  });

  it('reports a hook that throws and opens the link anyway', () => {
    const open = vi.fn();
    const onError = vi.fn();
    const boom = new Error('bridge gone');
    const out = startFileDownload(
      file,
      () => {
        throw boom;
      },
      open,
      onError,
    );
    expect(out).toBe('link');
    expect(onError).toHaveBeenCalledWith(boom);
    expect(open).toHaveBeenCalledWith(file.url);
  });

  it('hands the host a copy: what it does to it cannot change the link opened next', () => {
    const open = vi.fn();
    startFileDownload(
      file,
      (f) => {
        f.url = 'https://elsewhere.example/';
        return false;
      },
      open,
    );
    expect(open).toHaveBeenCalledWith(file.url);
  });
});
