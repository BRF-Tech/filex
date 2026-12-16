import { expect, it, vi } from 'vitest';
import { createArchiveDragLinks, selectionKey, type DragItem } from '../../../packages/core/src/lib/dragOut';
import { requestArchiveDragLink } from '../../../packages/core/src/lib/downloadSelection';

const dir: DragItem = { path: 'main://docs', basename: 'docs', type: 'dir' };
const file: DragItem = { path: 'main://a', basename: 'a', type: 'file' };
const link = { url: 'https://example.org/filex/z/ticket', ttlMs: 60000, name: 'docs.zip' };
const tick = () => new Promise((done) => setTimeout(done, 0));
/** What the server says one ZIP link may name (`capabilities.drag_zip.max_paths`). */
const MAX = 20000;
const maxPaths = () => MAX;

it('prepares a lazy ticket via the configured manager, never an eager ZIP fallback', async () => {
  const jsonFetch = vi.fn().mockResolvedValue({ mode: 'drag-zip', url: '/z/ticket', ttl_seconds: 60, name: link.name });
  const api = { jsonFetch, endpoints: { manager: 'https://example.org/filex/api/files/manager' } } as unknown as Parameters<typeof requestArchiveDragLink>[0];
  expect(await requestArchiveDragLink(api, [dir.path])).toEqual(link);
  expect(jsonFetch).toHaveBeenCalledWith('https://example.org/filex/api/files/archive/download', expect.objectContaining({
    method: 'POST', body: JSON.stringify({ paths: [dir.path], mode: 'drag-zip' }),
  }));
  jsonFetch.mockResolvedValue({ mode: 'zip', url: '/z/other' });
  expect(await requestArchiveDragLink(api, [dir.path])).toBeNull();
});

it('takes the right selection synchronously once, never late or expired', async () => {
  let now = 0;
  const mint = vi.fn(async () => link);
  const links = createArchiveDragLinks(mint, { now: () => now, maxPaths });
  const setData = vi.fn();
  const ev = { dataTransfer: { setData } } as unknown as DragEvent;
  links.warm([dir]);
  links.warm([dir]);
  expect(links.attach(ev, [dir])).toBe(false);
  await tick();
  expect(mint).toHaveBeenCalledTimes(1);
  expect(links.attach(ev, [dir, file])).toBe(false);
  expect(links.attach(ev, [dir])).toBe(true);
  expect(setData).toHaveBeenCalledWith('DownloadURL', `application/zip:docs.zip:${link.url}`);
  expect(links.attach(ev, [dir])).toBe(false);
  links.warm([dir, file]);
  await tick();
  expect(mint).toHaveBeenLastCalledWith([dir.path, file.path]);
  now += 60000;
  expect(links.attach(ev, [dir, file])).toBe(false);
  expect(setData).toHaveBeenCalledTimes(1);
});

it('does not post vault, encrypted, trash or single-file paths', () => {
  const mint = vi.fn(async () => link);
  const links = createArchiveDragLinks(mint, { maxPaths });
  links.warm([file]);
  links.warm([dir], true);
  links.warm([dir, { ...file, vault_root: 'main://private' }]);
  links.warm([{ ...dir, e2e_root: 'main://docs' }]);
  links.warm([{ ...dir, basename: '.trash' }]);
  expect(mint).not.toHaveBeenCalled();
});

// #235 b — a server that mints no drag ZIP (an older one, or nobody signed
// in: `capabilities.drag_zip` absent) is not asked at all.
it('asks nothing of a server that says no drag ZIP', () => {
  const mint = vi.fn(async () => link);
  createArchiveDragLinks(mint).warm([dir]);
  createArchiveDragLinks(mint, { maxPaths: () => undefined }).warm([dir, file]);
  expect(mint).not.toHaveBeenCalled();
});

// #235 b — past the server's member limit the answer is a 413, and it used to
// be asked again every 30 seconds with every path in the body.
it('asks nothing for a selection larger than the server allows', async () => {
  const mint = vi.fn(async () => link);
  const links = createArchiveDragLinks(mint, { maxPaths: () => 3 });
  const many = Array.from({ length: 4 }, (_, i): DragItem => ({ path: `main://f${i}`, basename: `f${i}`, type: 'file' }));
  links.warm(many);
  await tick();
  expect(mint).not.toHaveBeenCalled();
  links.warm(many.slice(0, 3));
  await tick();
  expect(mint).toHaveBeenCalledTimes(1);
});

// #235 b — the cache is keyed by a short fingerprint, not the paths: 32
// selections of thousands of rows were megabytes of strings.
it('keys a selection by a short fingerprint of its paths', () => {
  const big = Array.from({ length: 5000 }, (_, i) => ({ path: `main://projects/archive/2026/${i}/report-${i}.pdf` }));
  const key = selectionKey(big);
  expect(key.length).toBeLessThan(24);
  expect(key.startsWith('5000:')).toBe(true);
  expect(selectionKey(big.map((x) => ({ ...x })))).toBe(key);
  expect(selectionKey(big.slice(1))).not.toBe(key);
  // The boundary between two paths counts: ['ab', 'c'] is not ['a', 'bc'].
  expect(selectionKey([{ path: 'ab' }, { path: 'c' }])).not.toBe(selectionKey([{ path: 'a' }, { path: 'bc' }]));
  expect(selectionKey([{ path: 'main://x' }])).not.toBe(selectionKey([{ path: 'main://y' }]));
});

// #235 a — one request per selection: pressing the same selection again,
// while its link is fresh, costs nothing.
it('mints once per selection, however often it is pressed', async () => {
  let now = 0;
  const mint = vi.fn(async () => link);
  const links = createArchiveDragLinks(mint, { now: () => now, maxPaths });
  links.warm([dir, file]);
  await tick();
  links.warm([dir, file]);
  links.warm([dir, file]);
  await tick();
  expect(mint).toHaveBeenCalledTimes(1);
  // An ageing link is renewed on the next press.
  now += 45_000;
  links.warm([dir, file]);
  await tick();
  expect(mint).toHaveBeenCalledTimes(2);
});

it('switches itself off once the server shows it mints no drag ZIP', async () => {
  const onUnsupported = vi.fn();
  const mint = vi.fn(async () => null);
  const links = createArchiveDragLinks(mint, { maxPaths, onUnsupported });
  links.warm([dir]);
  await tick();
  expect(links.supported).toBe(false);
  expect(onUnsupported).toHaveBeenCalledTimes(1);
  links.warm([dir, file]);
  await tick();
  expect(mint).toHaveBeenCalledTimes(1);
});
