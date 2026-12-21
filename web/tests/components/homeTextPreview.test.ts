import { mount } from '@vue/test-utils';
import { expect, it, vi } from 'vitest';
import HomeView from '@brftech/filex-core/src/components/HomeView.vue';

it('shows the browser text preview in both Home grids', async () => {
  const fetch = vi.fn(async (_url: string, _init: RequestInit) =>
    new Response('첫 번째 줄\n中文\n日本語\n'),
  );
  class VisibleObserver {
    constructor(private readonly callback: (entries: { target: Element; isIntersecting: boolean }[]) => void) {}
    observe(target: Element) {
      this.callback([{ target, isIntersecting: true }]);
    }
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal('fetch', fetch);
  vi.stubGlobal('IntersectionObserver', VisibleObserver);
  const file = (id: number, name: string) => ({
    id,
    path: 'local://' + name + '.txt',
    basename: name + '.txt',
    extension: 'txt',
    size: 40,
    type: 'file' as const,
  });
  const wrapper = mount(HomeView, {
    props: {
      storages: [],
      recent: [file(1, 'recent')],
      starred: [file(2, 'starred')],
      locale: 'en',
      apiBase: '/api',
      authHeaders: async () => ({ 'X-Filex-Test': 'preview' }),
      authCredentials: 'include',
    },
  });
  try {
    await vi.waitFor(() => {
      for (const section of ['recent', 'starred']) {
        const preview = wrapper.get('[data-testid="home-' + section + '"] .fe-fprev');
        expect(preview.text()).toContain('첫 번째 줄');
        expect(preview.text()).toContain('中文');
        expect(preview.text()).toContain('日本語');
      }
    });
    expect(fetch).toHaveBeenCalledTimes(2);
    for (const [, init] of fetch.mock.calls) {
      expect(init.headers).toMatchObject({ Range: 'bytes=0-8191', 'X-Filex-Test': 'preview' });
      expect(init.credentials).toBe('include');
    }
    expect(wrapper.find('.fe-grid__star').exists()).toBe(false);
  } finally {
    wrapper.unmount();
    vi.unstubAllGlobals();
  }
});
