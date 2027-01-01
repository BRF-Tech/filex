// "Show recent files" turned off (GitHub #227): Home has no Recent block and the side
// menu no Recent row, on every surface of the account (lib/recentShown).
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { readFileSync } from 'node:fs';
import path from 'node:path';

import HomeView from '@brftech/filex-core/src/components/HomeView.vue';
import SideNav from '@brftech/filex-core/src/components/SideNav.vue';
import UserSettingsDialog from '@brftech/filex-core/src/components/UserSettingsDialog.vue';
import * as prefs from '@brftech/filex-core/src/lib/prefs';
import { HIDE_RECENT_LS_KEY, recentHidden, recentSettable, setRecentHidden } from '@brftech/filex-core/src/lib/recentShown';
import type { UserSettingsHost } from '@brftech/filex-core/src/lib/userSettingsHost';
import { en } from '@brftech/filex-core/src/locales/en';

// The account on the server, and what was asked of it.
let hidden = false;
let refuses = false;
let calls: string[] = [];
const server = vi.fn(async (url: string, init: { method: string; body?: string }) => {
  calls.push(`${init.method} ${url} ${init.body ?? ''}`.trim());
  if (refuses) return { ok: false, status: 503, json: async () => ({}) };
  if (url.endsWith('/api/me/recent')) hidden = JSON.parse(init.body!).hidden;
  return { ok: true, status: 200, json: async () => ({ prefs: { theme: 'dark', ...(hidden ? { hideRecent: 'on' } : {}) } }) };
});

// ⚠ Never `resetPrefs`: it would drop the listener the module has for good.
beforeEach(async () => {
  hidden = refuses = false;
  prefs.configurePrefs({ surface: 'desktop', fetchImpl: server as unknown as typeof fetch });
  await prefs.hydratePrefs();
  calls = [];
});

describe('the setting', () => {
  it('goes to the account by its own route, and never with a surface document', async () => {
    expect(recentHidden()).toBe(false);
    expect(await setRecentHidden(true)).toBe(true);
    expect(recentHidden()).toBe(true);
    expect(calls).toEqual(['PUT /api/me/recent {"hidden":true}']);
    prefs.savePref('palette', 'ocean');
    await prefs.flushPrefs();
    expect(calls[1]).toContain('/api/me/prefs?surface=desktop');
    expect(calls[1]).not.toContain('hideRecent');
  });

  it('is read from the account, whichever surface changed it, and kept for the first paint', async () => {
    hidden = true;
    await prefs.hydratePrefs();
    expect(recentHidden()).toBe(true);
    expect(localStorage.getItem(HIDE_RECENT_LS_KEY)).toBe('on');
    hidden = false;
    await prefs.hydratePrefs();
    expect(recentHidden()).toBe(false);
    expect(localStorage.getItem(HIDE_RECENT_LS_KEY)).toBeNull();
  });

  it('goes back when the account does not take it', async () => {
    refuses = true;
    expect(await setRecentHidden(true)).toBe(false);
    expect(recentHidden()).toBe(false);
  });

  it('is forgotten at a sign-out', async () => {
    await setRecentHidden(true);
    prefs.forgetPersonalPrefs();
    expect(localStorage.getItem(HIDE_RECENT_LS_KEY)).toBeNull();
    expect(recentHidden()).toBe(false);
  });
});

describe('what is drawn', () => {
  it('Home keeps its storages and starred files', () => {
    const home = (extra: object) => mount(HomeView, { props: { storages: [], recent: [], starred: [], locale: 'en', ...extra } });
    expect(home({}).find('[data-testid="home-recent"]').exists()).toBe(true);
    const w = home({ hideRecent: true });
    expect(w.find('[data-testid="home-recent"]').exists()).toBe(false);
    expect(w.find('[data-testid="home-starred"]').exists()).toBe(true);
  });

  it('the side menu keeps its other rows', () => {
    const nav = (extra: object) =>
      mount(SideNav, { props: { expanded: true, activeView: '', storages: [], locale: 'en', showIdentitySurfaces: true, trashVisible: true, ...extra } })
        .findAll('[data-testid^="sidenav-view-"]')
        .map((b) => b.attributes('data-testid'));
    const all = nav({});
    expect(all).toContain('sidenav-view-recent');
    expect(nav({ hideRecent: true })).toEqual(all.filter((v) => v !== 'sidenav-view-recent'));
  });

  it('the explorer hands both the same answer', () => {
    const src = readFileSync(path.resolve(__dirname, '../../../packages/core/src/FileExplorer.vue'), 'utf8');
    expect(src).toMatch(/<SideNav[\s\S]*?:hide-recent="recentHidden\(\)"/);
    expect(src).toMatch(/<HomeView[\s\S]*?:hide-recent="recentHidden\(\)"/);
  });
});

describe('the switch in User settings', () => {
  const toast = vi.fn();
  async function open() {
    const host = {
      locale: 'en',
      user: { id: 7, email: 'a@example.com', username: 'a', display_name: 'A', role: 'user' },
      isAdmin: false,
      demoReadOnly: false,
      capabilities: { caller_admin: false },
      api: {
        quota: async () => ({ used_bytes: 0, quota_bytes: 0, percent_used: 0, unlimited: true }),
        checkAccount: async () => ({}),
        notificationSettings: async () => ({ in_app_enabled: true, muted_events: [] }),
      },
      setUser: vi.fn(),
      toast,
      errorText: (_: unknown, fb: string) => fb,
      zone: { get: () => '', set: vi.fn() },
      mode: { get: () => 'auto', set: vi.fn() },
    } as unknown as UserSettingsHost;
    const w = mount(UserSettingsDialog, { props: { modelValue: true, host }, attachTo: document.body });
    await flushPromises();
    await w.find('[data-testid="user-settings-tab-preferences"]').trigger('click');
    return w;
  }

  it('is on until the person turns it off', async () => {
    expect(recentSettable()).toBe(true);
    const w = await open();
    const sw = w.get('[data-testid="user-settings-recent"]');
    expect(sw.attributes('aria-checked')).toBe('true');
    await sw.trigger('click');
    await flushPromises();
    expect(hidden).toBe(true);
    expect(sw.attributes('aria-checked')).toBe('false');
    await sw.trigger('click');
    await flushPromises();
    expect(hidden).toBe(false);
  });

  it('says it when it was not saved', async () => {
    const w = await open();
    refuses = true;
    await w.get('[data-testid="user-settings-recent"]').trigger('click');
    await flushPromises();
    expect(toast).toHaveBeenCalledWith('error', en['userSettings.prefs.showRecentFailed']);
    expect(w.get('[data-testid="user-settings-recent"]').attributes('aria-checked')).toBe('true');
  });
});
