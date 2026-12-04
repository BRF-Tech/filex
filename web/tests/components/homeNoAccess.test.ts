// An account with no storage yet (task #400, GitHub discussion #148).
//
// A person who signed in through SSO for the first time saw "Nothing has been
// shared with you yet. Ask whoever runs this server for access." - which read
// as a share somebody forgot, not as an account that has not been given a
// storage. The words now say what is so: the ACCOUNT has no storage yet, and
// an administrator gives it one (or a folder in one). The explorer's Home
// block says it for an ordinary account (core HomeView `ordinaryAccount`,
// from the capabilities' `caller_admin`), and the admin bundle's empty page
// (web views/Explore.vue) says the same sentences from the same catalogue.
//
// Red before: HomeView told every account that "an administrator adds"
// storages, and Explore.vue said `explore.noAccess`.
import { describe, expect, it } from 'vitest';
import { mount } from '@vue/test-utils';
import { readFileSync } from 'node:fs';
import path from 'node:path';

import HomeView from '@brftech/filex-core/src/components/HomeView.vue';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import webEn from '@/locales/en.json';

function home(props: Record<string, unknown>) {
  return mount(HomeView, { props: { storages: [], recent: [], starred: [], locale: 'en', ...props } });
}

describe('the empty storage block on Home', () => {
  it('tells an ordinary account it has been given no storage yet, in English and Turkish', () => {
    const w = home({ ordinaryAccount: true });
    const empty = w.get('[data-testid="home-storages-empty"]');
    expect(empty.text()).toContain(en['home.storages.no_access']);
    expect(empty.text()).toContain(en['home.storages.no_access_hint']);
    expect(empty.text()).not.toContain(en['home.storages.hint']);

    const t = home({ ordinaryAccount: true, locale: 'tr' });
    expect(t.get('[data-testid="home-storages-empty"]').text()).toContain(tr['home.storages.no_access']);
    expect(tr['home.storages.no_access']).toMatch(/[ıİşŞğĞüÜöÖçÇ]/);
  });

  it('keeps the general sentence for an administrator, and for an embedder that does not say', () => {
    for (const w of [home({ ordinaryAccount: false }), home({})]) {
      const text = w.get('[data-testid="home-storages-empty"]').text();
      expect(text).toContain(en['home.storages.empty']);
      expect(text).not.toContain(en['home.storages.no_access']);
    }
  });

  it('is told by the explorer from the capabilities, not guessed', () => {
    const src = readFileSync(path.resolve(__dirname, '../../../packages/core/src/FileExplorer.vue'), 'utf8');
    expect(src).toMatch(/<HomeView[\s\S]*?:ordinary-account="!!capabilitiesData && !callerAdmin/);
  });
});

describe('the admin bundle’s empty page', () => {
  const explore = readFileSync(path.resolve(__dirname, '../../src/views/Explore.vue'), 'utf8');

  it('says the explorer’s sentences to a non-admin, not "nothing has been shared"', () => {
    expect(explore).toContain("translate(String(locale), 'home.storages.no_access')");
    expect(explore).toContain("translate(String(locale), 'home.storages.no_access_hint')");
    expect(explore).not.toContain('explore.noAccess');
    expect((webEn as { explore: Record<string, unknown> }).explore.noAccess, 'the old sentence is gone from the catalogue').toBeUndefined();
  });
});
