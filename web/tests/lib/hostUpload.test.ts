// Task #555: `config.startUpload`, a host that uploads files itself.
//
// Red before: there was no door. The explorer's Upload in the phone app ran
// inside the page, so a large file stopped when the app was closed, while the
// app's own background upload (files shared to it) went on.
//
// What must hold: without the hook nothing changes; the hook is asked first
// and only a literal `true` takes the upload; a broken hook never turns a
// click into nothing; and what the host reports is drawn in the operations
// center and has the folder read again.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useOperations } from '@brftech/filex-core/src/composables/useOperations';
import {
  SILENT_HOST_MS,
  createHostUploads,
  uploadOfTree,
  type ExplorerUpload,
  type HostUploadReport,
  type StartUploadHook,
} from '@brftech/filex-core/src/lib/hostUpload';

const pick: ExplorerUpload = { path: 'docs://reports', files: null, folders: [] };

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

function setup() {
  const center = useOperations();
  const refresh = vi.fn();
  const onHookError = vi.fn();
  const made = createHostUploads({ center, refresh, onHookError });
  const plain = () => false;
  const uploads = {
    dispose: made.dispose,
    offer: (hook: StartUploadHook | undefined, upload: ExplorerUpload, encrypted: (p: string) => boolean = plain) =>
      made.offer(hook, upload, encrypted),
  };
  /** Take an upload and hand back its report. */
  const take = (upload = pick): HostUploadReport => {
    let report!: HostUploadReport;
    expect(uploads.offer((_u, r) => ((report = r), true), upload)).toBe(true);
    return report;
  };
  return { center, refresh, onHookError, uploads, take };
}

describe('who uploads', () => {
  it('the explorer, without a hook', () => {
    const { uploads } = setup();
    expect(uploads.offer(undefined, pick)).toBe(false);
  });

  it('the host, when it says true, told where to and what', () => {
    const { uploads } = setup();
    const hook = vi.fn<StartUploadHook>(() => true);
    expect(uploads.offer(hook, pick)).toBe(true);
    expect(hook.mock.calls[0][0]).toEqual(pick);
  });

  it.each([
    ['nothing', undefined],
    ['false', false],
    ['a truthy non-true', 'yes'],
  ])('the explorer, when the hook returns %s', (_label, answer) => {
    const { uploads } = setup();
    expect(uploads.offer(() => answer as never, pick)).toBe(false);
  });

  it('the explorer, when the hook throws, and the failure is reported', () => {
    const { uploads, onHookError } = setup();
    const boom = new Error('no plugin');
    expect(
      uploads.offer(() => {
        throw boom;
      }, pick),
    ).toBe(false);
    expect(onHookError).toHaveBeenCalledWith(boom);
  });

  it('the explorer, when the hook is async, and the developer is told why', async () => {
    const { uploads, onHookError } = setup();
    expect(uploads.offer((async () => true) as never, pick)).toBe(false);
    expect(onHookError.mock.calls[0][0].message).toContain('returned a promise');
    // Its own failure is reported as well, not left unhandled.
    const boom = new Error('no plugin');
    uploads.offer((() => Promise.reject(boom)) as never, pick);
    await Promise.resolve();
    await Promise.resolve();
    expect(onHookError).toHaveBeenCalledWith(boom);
  });

  // The review of 24 December: only the folder dropped on was looked at, and a
  // tree whose `Vault` met the vault of that name went to the host, in
  // plaintext, below the vault.
  it.each([
    ['the folder itself', { path: 'docs://Vault', files: null, folders: [] }],
    ['a folder below it', { path: 'docs://Vault/in', files: null, folders: [] }],
    ['a folder of the tree', { path: 'docs://', files: [], folders: ['Album', 'Album/x', 'Vault'] }],
    ['a folder a file goes into', { path: 'docs://', files: [{ file: new File(['a'], 'a'), folder: 'Vault/in' }], folders: [] }],
    ['a folder below an open folder', { path: 'docs://team', files: [], folders: ['Vault'] }],
  ])('the explorer, when an encrypted folder is %s: the host is not asked', (_label, upload) => {
    const { uploads } = setup();
    const roots = ['docs://Vault', 'docs://team/Vault'];
    const hook = vi.fn<StartUploadHook>(() => true);
    expect(uploads.offer(hook, upload, (p) => roots.some((r) => p === r || p.startsWith(`${r}/`)))).toBe(false);
    expect(hook).not.toHaveBeenCalled();
  });

  it('a host that declines leaves no row behind and its report goes quiet', () => {
    const { uploads, center, refresh } = setup();
    let kept!: HostUploadReport;
    uploads.offer((_u, r) => {
      kept = r;
      r.file({ id: 1, name: 'a.mp4', size: 10 });
      return false;
    }, pick);
    kept.file({ id: 1, name: 'a.mp4', size: 10, status: 'done' });
    kept.done();
    vi.runAllTimers();
    expect(center.active.value).toEqual([]);
    expect(refresh).not.toHaveBeenCalled();
  });
});

describe('a dropped tree, as the host is told it', () => {
  it('keeps each file’s folder, and the empty folders', () => {
    const a = new File(['a'], 'a.jpg');
    const b = new File(['b'], 'b.jpg');
    const upload = uploadOfTree('docs://', {
      dirs: ['Album', 'Album/2024', 'Empty'],
      files: [
        { file: a, dir: '' },
        { file: b, dir: 'Album/2024' },
      ],
    });
    expect(upload).toEqual({
      path: 'docs://',
      files: [
        { file: a, folder: '' },
        { file: b, folder: 'Album/2024' },
      ],
      folders: ['Album', 'Album/2024', 'Empty'],
    });
  });
});

describe('what the host reports', () => {
  it('is one row per file, moved by later reports', () => {
    const { center, take } = setup();
    const report = take();
    report.file({ id: 'x', name: 'film.mp4', size: 200, status: 'waiting' });
    expect(center.active.value[0]).toMatchObject({ kind: 'upload', name: 'film.mp4', status: 'running', queued: true, percent: 0 });
    report.file({ id: 'x', name: 'film.mp4', size: 200, sent: 50 });
    expect(center.active.value).toHaveLength(1);
    expect(center.active.value[0]).toMatchObject({ percent: 25, uploadedBytes: 50, totalBytes: 200, queued: false });
  });

  it('has no percent for a file of unknown size', () => {
    const { center, take } = setup();
    take().file({ id: 1, name: 'cloud.bin', sent: 5 });
    expect(center.active.value[0]).toMatchObject({ percent: null, uploadedBytes: 5 });
  });

  it('keeps two uploads with the same file ids apart', () => {
    const { center, take } = setup();
    take().file({ id: 1, name: 'a', size: 1 });
    take().file({ id: 1, name: 'b', size: 1 });
    expect(center.active.value.map((o) => o.name).sort()).toEqual(['a', 'b']);
  });

  it('offers Stop only while the host can stop it, and calls the host', () => {
    const { center, take } = setup();
    const report = take();
    const cancel = vi.fn();
    report.file({ id: 1, name: 'a', size: 9 });
    expect(center.active.value[0].cancellable).toBe(false);
    report.file({ id: 1, name: 'a', size: 9, cancel });
    expect(center.active.value[0].cancellable).toBe(true);
    center.cancel(center.active.value[0].key);
    expect(cancel).toHaveBeenCalledTimes(1);
    report.file({ id: 1, name: 'a', size: 9, status: 'cancelled', cancel });
    expect(center.active.value[0]).toMatchObject({ status: 'aborted', cancellable: false });
  });

  it('keeps a failed file on screen, in the host’s words, after done', () => {
    const { center, take } = setup();
    const report = take();
    report.file({ id: 1, name: 'a', size: 9, status: 'error', error: 'Kota dolu' });
    report.done();
    expect(center.active.value[0]).toMatchObject({ status: 'error', error: 'Kota dolu' });
  });

  it('reads the folder again as files arrive, once for a burst, and at the end', () => {
    const { refresh, take } = setup();
    const report = take();
    for (let i = 0; i < 20; i++) report.file({ id: i, name: `${i}`, size: 1, status: 'done' });
    // The same word twice is not a second arrival.
    vi.advanceTimersByTime(400);
    expect(refresh.mock.calls).toEqual([['docs://reports']]);
    report.file({ id: 3, name: '3', size: 1, status: 'done' });
    vi.advanceTimersByTime(5000);
    expect(refresh).toHaveBeenCalledTimes(1);
    report.done();
    expect(refresh).toHaveBeenCalledTimes(2);
  });

  it('done takes off the rows left on their way, and is said once', () => {
    const { center, refresh, take } = setup();
    const report = take();
    report.file({ id: 1, name: 'a', size: 9, sent: 3 });
    report.done();
    report.done();
    report.file({ id: 1, name: 'a', size: 9, sent: 4 });
    expect(center.active.value).toEqual([]);
    expect(refresh).toHaveBeenCalledTimes(1);
  });

  it('a picker closed with nothing picked is only a done', () => {
    const { center, take } = setup();
    take().done();
    expect(center.active.value).toEqual([]);
  });

  it('draws a second try under the same id once the failed row was closed', () => {
    const { center, take } = setup();
    const report = take();
    report.file({ id: 1, name: 'a', size: 9, status: 'error', error: 'Kota dolu' });
    center.dismiss(center.active.value[0].key);
    expect(center.active.value).toEqual([]);
    report.file({ id: 1, name: 'a', size: 9, sent: 2 });
    expect(center.active.value[0]).toMatchObject({ name: 'a', status: 'running' });
  });

  it.each([
    ['a finished row that closed by itself', 'done', undefined],
    ['a failed row the person closed', 'error', 'Kota dolu'],
  ] as const)('%s stays closed when the host says the same again', (_label, status, error) => {
    const { center, take } = setup();
    const report = take();
    const say = () => report.file({ id: 1, name: 'a', size: 9, status, error });
    say();
    if (status === 'error') center.dismiss(center.active.value[0].key);
    vi.advanceTimersByTime(4_000);
    expect(center.active.value).toEqual([]);
    const past = center.history.value.length;
    for (let i = 0; i < 3; i++) {
      say();
      vi.advanceTimersByTime(4_000);
    }
    expect(center.active.value).toEqual([]);
    expect(center.history.value).toHaveLength(past);
    report.file({ id: 1, name: 'a', size: 9, status: 'waiting' });
    expect(center.active.value).toHaveLength(1);
  });

  it('tells the developer of a host that took an upload and never says a word', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    const { take, uploads } = setup();
    take().file({ id: 1, name: 'a', size: 9 });
    take().done();
    vi.advanceTimersByTime(SILENT_HOST_MS * 2);
    expect(warn).not.toHaveBeenCalled();
    take();
    vi.advanceTimersByTime(SILENT_HOST_MS);
    expect(warn).toHaveBeenCalledTimes(1);
    expect(warn.mock.calls[0][0]).toContain('report.done()');
    take();
    uploads.dispose();
    vi.advanceTimersByTime(SILENT_HOST_MS * 2);
    expect(warn).toHaveBeenCalledTimes(1);
    warn.mockRestore();
  });

  it('does nothing once the explorer is gone', () => {
    const { center, refresh, uploads, take } = setup();
    const report = take();
    report.file({ id: 1, name: 'a', size: 1, status: 'done' });
    uploads.dispose();
    report.file({ id: 2, name: 'b', size: 1 });
    report.done();
    vi.runAllTimers();
    expect(refresh).not.toHaveBeenCalled();
    expect(center.active.value.some((o) => o.name === 'b')).toBe(false);
  });
});
