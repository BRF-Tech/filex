// A 3D model under a sign-in that travels in a header (task #558): the phone
// app's `<model-viewer>` asked for the model's address without it and got a
// 401, so no model opened there.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';

// The element itself wants WebGL; here it is a tag with an address.
vi.mock('@brftech/filex-core/src/lib/modelViewerLoader', () => ({ loadModelViewer: async () => {} }));

import Viewer3D from '@brftech/filex-core/src/viewers/Viewer3D.vue';
import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const URL_ = '/preview?path=docs://part.glb';
const mounted: VueWrapper[] = [];
let revoked: string[];
let fetchFn: ReturnType<typeof vi.fn>;

beforeEach(() => {
  revoked = [];
  let made = 0;
  URL.createObjectURL = vi.fn(() => `blob:test/${++made}`);
  URL.revokeObjectURL = vi.fn((u: string) => void revoked.push(u));
  fetchFn = vi.fn(async () => ({
    ok: true,
    status: 200,
    headers: new Headers({ 'content-type': 'model/gltf-binary' }),
    text: async () => '',
    json: async () => ({}),
    blob: async () => new Blob(['glTF'], { type: 'model/gltf-binary' }),
  }));
  vi.stubGlobal('fetch', fetchFn);
});
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
  vi.unstubAllGlobals();
});

function viewer(props: Record<string, unknown> = {}) {
  const w = mount(Viewer3D, {
    props: { url: URL_, ext: 'glb', fetchMedia: true, authHeaders: async () => ({ Authorization: 'Bearer k' }), ...props },
  });
  mounted.push(w);
  return w;
}
const model = (w: VueWrapper) => w.find('model-viewer');
const drawn = (w: VueWrapper) => vi.waitFor(() => expect(model(w).exists()).toBe(true));

describe('a 3D model under a header sign-in', () => {
  it('is fetched with the sign-in and drawn from memory, and let go with the viewer', async () => {
    const w = viewer();
    await drawn(w);
    expect(fetchFn).toHaveBeenCalledTimes(1);
    expect(fetchFn.mock.calls[0]![0]).toBe(URL_);
    expect((fetchFn.mock.calls[0]![1] as RequestInit).headers).toMatchObject({ Authorization: 'Bearer k' });
    expect(model(w).attributes('src')).toBe('blob:test/1');
    mounted.pop()!.unmount();
    expect(revoked).toEqual(['blob:test/1']);
  });

  it('the next file replaces it', async () => {
    const w = viewer();
    await drawn(w);
    await w.setProps({ url: '/preview?path=docs://other.glb' });
    await vi.waitFor(() => expect(model(w).exists() && model(w).attributes('src')).toBe('blob:test/2'));
    expect(revoked).toEqual(['blob:test/1']);
  });

  it('a refused model says so', async () => {
    fetchFn.mockResolvedValue({ ok: false, status: 401, headers: new Headers(), text: async () => '{}' });
    const w = viewer();
    await vi.waitFor(() => expect(w.text()).toContain('Failed to load file'));
    expect(model(w).exists()).toBe(false);
  });

  it('a sign-in the browser carries, or a model already in memory, is not fetched', async () => {
    const cookie = viewer({ fetchMedia: false });
    await drawn(cookie);
    expect(model(cookie).attributes('src')).toBe(URL_);
    const memory = viewer({ url: 'blob:vault/1' });
    await drawn(memory);
    expect(model(memory).attributes('src')).toBe('blob:vault/1');
    expect(fetchFn).not.toHaveBeenCalled();
    while (mounted.length) mounted.pop()!.unmount();
    expect(revoked, 'the address belongs to whoever made it').toEqual([]);
  });

  it('the preview window hands it the sign-in', async () => {
    const w = mount(PreviewModal, {
      attachTo: document.body,
      props: {
        open: true,
        locale: 'en',
        file: { path: 'docs://part.glb', basename: 'part.glb', type: 'file', extension: 'glb', size: 4 } as FileNode,
        previewUrl: (p: string) => `/preview?path=${p}`,
        downloadUrl: (p: string) => `/download?path=${p}`,
        authHeaders: async () => ({ Authorization: 'Bearer k' }),
        fetchMedia: true,
      },
    });
    mounted.push(w);
    await vi.waitFor(() => expect(document.querySelector('model-viewer')?.getAttribute('src')).toBe('blob:test/1'));
    await flushPromises();
  });
});
