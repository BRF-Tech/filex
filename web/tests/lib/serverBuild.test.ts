// core lib/serverBuild + the notice it raises: a page that is older than the
// server says so once, with a button, and never reloads by itself.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { createI18n } from 'vue-i18n';
import {
  __resetServerBuild,
  followMissingParts,
  noteServerBuild,
  pagePartMissing,
  serverMoved,
} from '@brftech/filex-core/src/lib/serverBuild';
import { useFileApi } from '@brftech/filex-core/src/composables/useFileApi';
import type { ExplorerConfig } from '@brftech/filex-core/src/types/ExplorerConfig';
import { __resetInstallPrompt, useUpdateNotice } from '@/composables/useInstallPrompt';
import UpdateNotice from '@/components/UpdateNotice.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

// The app reads the package as built, a second copy of the state these tests
// drive: hand it the source's.
vi.mock('@brftech/filex-core', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ...(await import('@brftech/filex-core/src/lib/serverBuild')),
}));

const answer = (build: string | null, cache = 'no-store') => (name: string) =>
  ({ 'X-Filex-Web-Build': build, 'Cache-Control': cache })[name] ?? null;

function loadedAs(build: string | null) {
  document.querySelector('meta[name="filex-build"]')?.remove();
  if (!build) return;
  const m = document.createElement('meta');
  m.name = 'filex-build';
  m.content = build;
  document.head.append(m);
}

let stop: () => void = () => {};
beforeEach(() => {
  __resetServerBuild();
  __resetInstallPrompt();
  loadedAs('aaaa');
});
afterEach(() => {
  stop();
  stop = () => {};
  loadedAs(null);
  vi.unstubAllGlobals();
});

describe('the server\'s build', () => {
  it('the same, or not said: nothing', () => {
    noteServerBuild(answer('aaaa'));
    noteServerBuild(answer(null));
    expect(serverMoved.value).toBe(false);
  });

  it('another one: behind until the reload, whatever a second server answers', () => {
    noteServerBuild(answer('bbbb'));
    noteServerBuild(answer('aaaa'));
    expect(serverMoved.value).toBe(true);
  });

  it('is not read off an answer the browser kept', () => {
    // A thumbnail cached before the update would call the page just reloaded
    // out of date.
    noteServerBuild(answer('old', 'private, max-age=86400'));
    noteServerBuild(answer('old', 'public, no-cache'));
    expect(serverMoved.value).toBe(false);
  });

  it('means nothing to a page filex did not serve: an embed, the desktop app', () => {
    loadedAs(null);
    noteServerBuild(answer('bbbb'));
    expect(serverMoved.value).toBe(false);
  });

  it('is read off every request the explorer makes, a refused one too', async () => {
    vi.stubGlobal('fetch', async () =>
      new Response('{}', { status: 403, headers: { 'X-Filex-Web-Build': 'bbbb', 'Cache-Control': 'no-store' } }));
    const api = useFileApi({ apiBase: '' } as ExplorerConfig);
    await api.capabilities().catch(() => undefined);
    expect(serverMoved.value).toBe(true);
  });
});

describe('a part of the page that cannot be loaded', () => {
  const lost = () => window.dispatchEvent(new Event('vite:preloadError'));

  it('asks the server which build it carries, and says nothing when it is the same', async () => {
    const ask = vi.fn(async () => noteServerBuild(answer('aaaa')));
    stop = followMissingParts(ask);
    lost();
    expect(ask).toHaveBeenCalledTimes(1);
    expect(useUpdateNotice().needRefresh.value).toBe(false);
    expect(pagePartMissing.value).toBe(true);
  });

  it('is told to a visitor of a public link only with the update behind it', async () => {
    const { partMissing, needRefresh } = useUpdateNotice();
    noteServerBuild(answer('bbbb'));
    expect(needRefresh.value).toBe(true);
    expect(partMissing.value).toBe(false);
    stop = followMissingParts(async () => {});
    lost();
    expect(partMissing.value).toBe(true);
  });

  it('brings a closed notice back once', () => {
    const { needRefresh, dismissUpdate } = useUpdateNotice();
    noteServerBuild(answer('bbbb'));
    dismissUpdate();
    expect(needRefresh.value).toBe(false);
    stop = followMissingParts(async () => {});
    lost();
    expect(needRefresh.value).toBe(true);
    dismissUpdate();
    lost();
    expect(needRefresh.value).toBe(false);
  });
});

describe('the notice', () => {
  const draw = (locale: string) =>
    mount(UpdateNotice, { global: { plugins: [createI18n({ legacy: false, locale, messages: { en, tr } })] } });

  it('says it in the reader\'s language and reloads only when asked', async () => {
    const reload = vi.fn();
    vi.stubGlobal('location', { reload });
    const w = draw('tr');
    expect(w.text()).toContain('filex güncellendi.');
    expect(draw('en').text()).toContain('filex was updated.');
    expect(reload).not.toHaveBeenCalled();
    await w.get('[data-testid="pwa-update-reload"]').trigger('click');
    expect(reload).toHaveBeenCalledTimes(1);
    await w.get('[data-testid="pwa-update-dismiss"]').trigger('click');
    expect(w.emitted('dismiss')).toHaveLength(1);
  });
});
