// The last directory sync on an LDAP provider's card (docs/LDAP.md →
// Groups from the directory).
//
// Task #429: with `group_attr: off` (FILEX_LDAP_GROUP_ATTR=off) and no
// `group_filter`, sync brings the directory's groups in but reads nobody's
// groups, so the groups stay empty and a role or a folder given to one
// reaches nobody. The report carries `group_members_unread` and the panel
// says it, in the reader's language; before 0.67 it said nothing.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const fx = vi.hoisted(() => ({ last: null as Record<string, unknown> | null }));

vi.mock('@/api/auth-providers', () => ({
  AuthProvidersApi: {
    syncStatus: vi.fn(async () => ({ name: 'ldap', available: true, running: false, interval_seconds: 0, last: fx.last })),
    syncStart: vi.fn(async () => undefined),
  },
}));

import DirectorySyncPanel from '@/components/DirectorySyncPanel.vue';

function report(extra: Record<string, unknown> = {}) {
  return {
    provider: 'ldap',
    trigger: 'manual',
    started_at: '2026-12-09T08:00:00Z',
    finished_at: '2026-12-09T08:00:02Z',
    found: 12,
    created: 0,
    updated: 0,
    skipped: 0,
    missing: 0,
    disabled: 0,
    groups_found: 4,
    groups_created: 4,
    groups_renamed: 0,
    groups_restored: 0,
    groups_removed: 0,
    groups_linked_by_hand: 0,
    ...extra,
  };
}

async function panel(locale: 'en' | 'tr') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(DirectorySyncPanel, { props: { name: 'ldap' }, global: { plugins: [i18n] } });
  await flushPromises();
  return w;
}

beforeEach(() => {
  setActivePinia(createPinia());
  fx.last = null;
});

describe('the members of groups brought in empty', () => {
  it('are said to be unread, in the reader’s language', async () => {
    fx.last = report({ group_members_unread: true });
    for (const [locale, words] of [
      ['en', 'their members are not read'],
      ['tr', 'üyeleri okunmuyor'],
    ] as const) {
      const w = await panel(locale);
      const line = w.find('[data-testid="directory-sync-members-unread"]');
      expect(line.exists(), locale).toBe(true);
      expect(line.text()).toContain(words);
      expect(line.text()).toContain('group_attr');
      w.unmount();
    }
  });

  it('say nothing when the groups are read', async () => {
    fx.last = report();
    const w = await panel('en');
    expect(w.find('[data-testid="directory-sync-members-unread"]').exists()).toBe(false);
  });
});
