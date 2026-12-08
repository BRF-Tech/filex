// Admin → Settings → New accounts (task #400, GitHub discussion #148):
// components/settings/NewAccountsCard and NewAccountsSummary.
//
// Pinned: the card reads the server's setting and says what it means; one
// Save sends every field as the server takes it (the role as '' / 'viewer' /
// `custom:<id>`, group ids, access rows); a refusal lands under the field and
// the access row it names; the notes for mail that cannot send and for
// password sign-in being off; groups that make administrators are not
// offered; the warning when a new account would be given nothing while
// storages keep per-item access control on, with one click to the setting;
// the own folder (off by default; a storage with access control on and the
// folder it is made in), said in the summary and counted by the warning;
// the starting storage quota (GitHub #152): Unlimited by default, a limit in
// GB, and a role's own, saved in bytes and said in the summary.
//
// Red before: there was no such card (and no way to say what an account a
// provider opens starts with), so these all fail on the old code. The quota
// tests fail on the card before #152: it had no quota field, sent no
// quota_bytes or role_quotas, and the summary said nothing of a quota.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import type { NewAccountsSummary as Summary } from '@/api/newAccounts';
import NewAccountsCard from '@/components/settings/NewAccountsCard.vue';
import NewAccountsSummary from '@/components/settings/NewAccountsSummary.vue';
import { formatBytes } from '@/lib/format';
import { chosenValue, optionLabels, pickOption, shownText } from '../helpers/choiceSelect';
import { teardownDom, unmountAll } from '../helpers/teardown';

const fx = vi.hoisted(() => ({
  settings: {} as Record<string, unknown>,
  puts: [] as Array<Record<string, unknown>>,
  refuse: null as null | { status: number; data: Record<string, unknown> },
}));

vi.mock('@/api/client', () => ({
  extractError: (_e: unknown, f: string) => f,
  api: {
    get: vi.fn(async (url: string) => {
      if (url === '/admin/new-accounts') return { data: structuredClone(fx.settings) };
      if (url === '/admin/roles') return { data: { rules: [{ id: 4, name: 'Auditor', names: { tr: 'Denetçi' } }] } };
      if (url === '/admin/groups') {
        return {
          data: {
            groups: [
              { id: 1, name: 'Staff', gives_admin: false },
              { id: 2, name: 'Admins', gives_admin: true },
              { id: 3, name: 'LDAP team', directory_id: 'cn=team' },
            ],
          },
        };
      }
      if (url === '/admin/storages') {
        return {
          data: [
            { id: 10, name: 'projects', rbac_enabled: true },
            { id: 11, name: 'public', rbac_enabled: false },
          ],
        };
      }
      throw new Error(`unexpected GET ${url}`);
    }),
    put: vi.fn(async (url: string, body: Record<string, unknown>) => {
      if (url !== '/admin/new-accounts') throw new Error(`unexpected PUT ${url}`);
      fx.puts.push(structuredClone(body));
      if (fx.refuse) throw Object.assign(new Error('refused'), { isAxiosError: true, response: fx.refuse });
      fx.settings = { ...fx.settings, ...body };
      return { data: structuredClone(fx.settings) };
    }),
  },
}));

const QUIET: Summary = {
  role: { kind: 'builtin', value: 'user' },
  groups: [],
  access: [],
  folder: null,
  quota: { bytes: 0, roles: [] },
  rbac_storages: 0,
  warn: false,
};

function settings(over: Record<string, unknown> = {}) {
  return {
    registration: { enabled: false, approval: true, verify_email: true },
    mail_ready: true,
    password_login: true,
    role: '',
    groups: [],
    access: [],
    folder: null,
    summary: QUIET,
    ...over,
  };
}

const mounted: VueWrapper[] = [];

/** Where the link with this test id goes (RouterLinkStub keeps its `to`). */
function linkTo(w: VueWrapper, testid: string): unknown {
  return w.findAllComponents(RouterLinkStub).find((c) => c.attributes('data-testid') === testid)?.props('to');
}

async function card(locale: 'en' | 'tr' = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(NewAccountsCard, { global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } }, attachTo: document.body });
  mounted.push(w);
  await flushPromises();
  return w;
}

async function summary(s: Summary, link: boolean, locale: 'en' | 'tr' = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(NewAccountsSummary, { props: { summary: s, link }, global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } } });
  mounted.push(w);
  return w;
}

beforeEach(() => {
  setActivePinia(createPinia());
  fx.settings = settings();
  fx.puts = [];
  fx.refuse = null;
});
afterEach(() => {
  unmountAll(mounted);
  teardownDom();
});

describe('the New accounts card', () => {
  it('reads the setting: sign-up off by default, approval and confirmation on, and what a new account starts with', async () => {
    const w = await card();
    expect(w.get('#new-accounts').exists()).toBe(true);
    expect(w.text()).toContain(en.newAccounts.title);
    const switches = w.findAll('[role="switch"]');
    expect(switches.map((s) => s.attributes('aria-checked'))).toEqual(['false', 'true', 'true', 'false']);
    expect(w.find('[data-testid="new-accounts-folder-storage"]').exists(), 'the own folder is off by default').toBe(false);
    expect(switches[1].attributes('disabled'), 'approval waits for sign-up').toBeDefined();
    expect(w.get('[data-testid="new-accounts-summary"]').text()).toContain(
      en.newAccounts.summary.role.replace('{role}', en.users.roles.user),
    );
    expect(w.find('[data-testid="new-accounts-change"]').exists(), 'no link to the card on the card').toBe(false);
  });

  it('offers the built-in roles and the custom ones, and no group that makes administrators', async () => {
    const w = await card('tr');
    expect(await optionLabels(w.get('[data-testid="new-accounts-role"]'))).toEqual([tr.users.roles.user, tr.users.roles.viewer, 'Denetçi']);
    const groups = w.get('[data-testid="new-accounts-groups"]').text();
    expect(groups).toContain('Staff');
    expect(groups).not.toContain('Admins');
    expect(groups).not.toContain('LDAP team');
  });

  it('saves every field in one request, as the server takes it', async () => {
    const w = await card();
    await w.findAll('[role="switch"]')[0].trigger('click');
    await w.findAll('[role="switch"]')[2].trigger('click');
    await pickOption(w.get('[data-testid="new-accounts-role"]'), 'custom:4');
    await w.get('[data-testid="new-accounts-group-1"]').trigger('click');
    await w.get('[data-testid="new-accounts-access-add"]').trigger('click');
    await w.get('input[name="new-accounts-access-0-path"]').setValue(' Reports/2026 ');
    await w.get('[data-testid="new-accounts-access-0-level-editor"]').trigger('click');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts).toEqual([
      {
        registration: { enabled: true, approval: true, verify_email: false },
        role: 'custom:4',
        groups: [1],
        access: [{ storage_id: 10, path: 'Reports/2026', level: 'editor' }],
        folder: null,
        quota_bytes: 0,
        role_quotas: [],
      },
    ]);
  });

  it('gives a folder of its own on a storage with access control on, in the folder chosen', async () => {
    const w = await card('tr');
    const folderSwitch = w.get('[data-testid="new-accounts-folder"] [role="switch"]');
    await folderSwitch.trigger('click');
    expect(await optionLabels(w.get('[data-testid="new-accounts-folder-storage"]')), 'no storage every account opens').toEqual(['projects']);
    await w.get('input[name="new-accounts-folder-parent"]').setValue(' Kişiler ');
    expect(w.get('[data-testid="new-accounts-folder-preview"]').text()).toBe('Her yeni hesap projects/Kişiler/‹kimlik› klasörünü alır.');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts.at(-1)?.folder).toEqual({ storage_id: 10, parent: 'Kişiler' });

    await w.get('[data-testid="new-accounts-folder"] [role="switch"]').trigger('click');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts.at(-1)?.folder, 'switched off').toBeNull();
  });

  it('says a refusal of the own folder under it', async () => {
    fx.settings = settings({ folder: { storage_id: 10, parent: 'People' } });
    fx.refuse = { status: 400, data: { error: 'rbac off', field: 'folder', code: 'rbac_off', message: 'Choose a storage with access control on.' } };
    const w = await card();
    expect(w.get('[data-testid="new-accounts-folder"] [role="switch"]').attributes('aria-checked'), 'read as on').toBe('true');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(w.get('[data-testid="new-accounts-folder-error"]').text()).toBe('Choose a storage with access control on.');
  });

  it('offers only storages with per-item access control on', async () => {
    const w = await card();
    await w.get('[data-testid="new-accounts-access-add"]').trigger('click');
    expect(await optionLabels(w.get('[data-testid="new-accounts-access-0"]'))).toEqual(['projects']);
  });

  it('says a refusal under the access row it names', async () => {
    fx.settings = settings({ access: [{ storage_id: 10, path: 'gone', level: 'viewer' }] });
    fx.refuse = { status: 400, data: { error: 'bad path', field: 'access', index: 0, code: 'bad_path', message: 'No such folder.' } };
    const w = await card();
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(w.get('[data-testid="new-accounts-access-0-error"]').text()).toBe('No such folder.');
  });

  it('says a confirmation cannot be mailed when mail is not working, with the way to set it up', async () => {
    fx.settings = settings({ registration: { enabled: true, approval: true, verify_email: true }, mail_ready: false });
    const w = await card();
    const note = w.get('[data-testid="new-accounts-mail-off"]');
    expect(note.text()).toContain(en.newAccounts.signup.mailOff);
    expect(note.find('a').exists()).toBe(true);
    expect(linkTo(w, 'new-accounts-mail-fix')).toEqual({ name: 'settings', hash: '#smtp' });
    await w.findAll('[role="switch"]')[2].trigger('click');
    expect(w.find('[data-testid="new-accounts-mail-off"]').exists(), 'no confirmation asked: nothing to say').toBe(false);
  });

  it('says sign-up is never offered on a multi-tenant install', async () => {
    fx.settings = settings({ registration: { enabled: true, approval: true, verify_email: true }, mail_ready: false, multi_tenant: true });
    const w = await card('tr');
    expect(w.get('[data-testid="new-accounts-multi-tenant"]').text()).toBe(tr.newAccounts.signup.multiTenant);
    expect(w.find('[data-testid="new-accounts-mail-off"]').exists(), 'no mail note for a sign-up that cannot happen').toBe(false);
  });

  it('warns under the approval switch while sign-ups open without one (#298)', async () => {
    fx.settings = settings({ registration: { enabled: true, approval: true, verify_email: true } });
    const w = await card('tr');
    expect(w.find('[data-testid="security-off-note"]').exists(), 'approval on: nothing taken away').toBe(false);
    await w.findAll('[role="switch"]')[1].trigger('click');
    const note = w.get('[data-testid="security-off-note"]');
    expect(note.text()).toContain(tr.securityOff.note);
    expect(note.text()).toContain(tr.newAccounts.signup.approvalRisk);
    await w.findAll('[role="switch"]')[0].trigger('click');
    expect(w.find('[data-testid="security-off-note"]').exists(), 'sign-up off: nobody comes in this way').toBe(false);
  });

  it('says sign-up is not offered while password sign-in is off', async () => {
    fx.settings = settings({ registration: { enabled: true, approval: true, verify_email: true }, password_login: false });
    const w = await card();
    expect(w.get('[data-testid="new-accounts-password-off"]').text()).toBe(en.newAccounts.signup.passwordOff);
  });
});

describe('the starting storage quota (GitHub #152)', () => {
  const GB = 1_000_000_000;
  const checked = (w: VueWrapper, id: string) => w.get(`[data-testid="${id}"]`).attributes('aria-checked');

  it('is Unlimited by default, a choice of its own, and a limit is saved in bytes', async () => {
    const w = await card();
    expect(w.get('[data-testid="new-accounts-quota"]').text()).toContain(en.newAccounts.quota.title);
    expect(checked(w, 'new-accounts-quota-all-unlimited')).toBe('true');
    expect(w.find('input[name="new-accounts-quota-all-gb"]').exists(), 'no size to type while unlimited').toBe(false);

    await w.get('[data-testid="new-accounts-quota-all-limit"]').trigger('click');
    await w.get('input[name="new-accounts-quota-all-gb"]').setValue('5');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts.at(-1)?.quota_bytes).toBe(5 * GB);
    expect(fx.puts.at(-1)?.role_quotas).toEqual([]);

    // Unlimited again: 0, chosen.
    await w.get('[data-testid="new-accounts-quota-all-unlimited"]').trigger('click');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts.at(-1)?.quota_bytes).toBe(0);
  });

  it('gives a role its own quota, which starts at the one for every new account', async () => {
    fx.settings = settings({ quota_bytes: 5 * GB });
    const w = await card('tr');
    expect((w.get('input[name="new-accounts-quota-all-gb"]').element as HTMLInputElement).value).toBe('5');

    await w.get('[data-testid="new-accounts-role-quota-add"]').trigger('click');
    const row = '[data-testid="new-accounts-role-quota-0"]';
    expect(await optionLabels(w.get(row)), 'every built-in role and the custom ones').toEqual([
      tr.users.roles.admin,
      tr.users.roles.user,
      tr.users.roles.viewer,
      'Denetçi',
    ]);
    await pickOption(w.get(row), 'viewer');
    expect((w.get('input[name="new-accounts-role-quota-0-size-gb"]').element as HTMLInputElement).value).toBe('5');
    await w.get('input[name="new-accounts-role-quota-0-size-gb"]').setValue('1.5');

    // A second row is not offered the role the first one holds.
    await w.get('[data-testid="new-accounts-role-quota-add"]').trigger('click');
    expect(await optionLabels(w.get('[data-testid="new-accounts-role-quota-1"]'))).not.toContain(tr.users.roles.viewer);
    await pickOption(w.get('[data-testid="new-accounts-role-quota-1"]'), 'custom:4');
    await w.get('[data-testid="new-accounts-role-quota-1-size-unlimited"]').trigger('click');

    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts.at(-1)?.quota_bytes).toBe(5 * GB);
    expect(fx.puts.at(-1)?.role_quotas).toEqual([
      { role: 'viewer', quota_bytes: 1.5 * GB },
      { role: 'custom:4', quota_bytes: 0 },
    ]);

    await w.get('[data-testid="new-accounts-role-quota-0-remove"]').trigger('click');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts.at(-1)?.role_quotas).toEqual([{ role: 'custom:4', quota_bytes: 0 }]);
  });

  it('reads the roles saved, and says a refusal under the row it names', async () => {
    fx.settings = settings({ quota_bytes: 0, role_quotas: [{ role: 'custom:4', quota_bytes: 2 * GB }, { role: 'custom:99', quota_bytes: GB }] });
    fx.refuse = { status: 400, data: { error: 'gone', field: 'role_quotas', index: 1, code: 'unknown_role', message: 'This role no longer exists.' } };
    const w = await card();
    expect(chosenValue(w.get('[data-testid="new-accounts-role-quota-0"]'))).toBe('custom:4');
    expect(shownText(w.get('[data-testid="new-accounts-role-quota-0"]'))).toBe('Auditor');
    expect((w.get('input[name="new-accounts-role-quota-0-size-gb"]').element as HTMLInputElement).value).toBe('2');
    expect(shownText(w.get('[data-testid="new-accounts-role-quota-1"]')), 'a role removed since is named as gone').toBe(
      en.newAccounts.quota.goneRole,
    );
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(w.get('[data-testid="new-accounts-role-quota-1-error"]').text()).toBe('This role no longer exists.');
    expect(w.find('[data-testid="new-accounts-role-quota-0-error"]').exists()).toBe(false);
  });

  it('sends nothing while a limit has no size, and says so under the box', async () => {
    const w = await card();
    await w.get('[data-testid="new-accounts-quota-all-limit"]').trigger('click');
    expect(w.find('[data-testid="new-accounts-quota"] [data-testid="field-error"]').exists(), 'not before a save is tried').toBe(false);
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts).toEqual([]);
    expect(w.get('[data-testid="new-accounts-quota"] [data-testid="field-error"]').text()).toBe(en.quota.sizeNeeded);

    await w.get('input[name="new-accounts-quota-all-gb"]').setValue('0');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(fx.puts, '0 is not a limit: Unlimited is').toEqual([]);
  });

  it('says the server refusing the quota under it', async () => {
    fx.refuse = { status: 400, data: { error: 'bad', field: 'quota', code: 'bad_quota', message: 'A quota is 0 (unlimited) or a larger size.' } };
    const w = await card();
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(w.get('[data-testid="new-accounts-quota-all-error"]').text()).toBe('A quota is 0 (unlimited) or a larger size.');
  });
});

describe('what a new account starts with, in words', () => {
  it('names the role, the groups and the places', async () => {
    const w = await summary(
      {
        role: { kind: 'custom', id: 4, name: 'Auditor' },
        groups: [{ id: 1, name: 'Staff' }],
        access: [
          { storage_id: 10, storage_name: 'projects', path: '', level: 'viewer' },
          { storage_id: 10, storage_name: 'projects', path: 'Reports', level: 'editor' },
        ],
        folder: null,
        quota: { bytes: 0, roles: [] },
        rbac_storages: 1,
        warn: false,
      },
      true,
    );
    const text = w.get('[data-testid="new-accounts-summary"]').text();
    expect(text).toContain('A new account starts as Auditor.');
    expect(text).toContain('It joins Staff.');
    expect(text).toContain('It gets projects (whole storage) (Viewer), projects://Reports (Editor).');
    expect(linkTo(w, 'new-accounts-change')).toEqual({ name: 'settings', hash: '#new-accounts' });
  });

  it('warns when a new account is given nothing while storages keep access control on, with one click to the setting', async () => {
    const w = await summary({ ...QUIET, rbac_storages: 2, warn: true }, true, 'tr');
    const warn = w.get('[data-testid="new-accounts-warn"]');
    expect(warn.attributes('role')).toBe('alert');
    expect(warn.text()).toContain(tr.newAccounts.summary.warnTitle);
    expect(warn.text()).toContain(tr.newAccounts.summary.warnBody.split(' | ')[1].replace('{count}', '2'));
    const one = await summary({ ...QUIET, rbac_storages: 1, warn: true }, false, 'tr');
    expect(one.text(), 'one storage: "bu depoyu", not "bu depoları"').toContain(
      tr.newAccounts.summary.warnBody.split(' | ')[0].replace('{count}', '1'),
    );
    expect(warn.text()).toContain(tr.newAccounts.summary.fix);
    expect(linkTo(w, 'new-accounts-warn-link')).toEqual({ name: 'settings', hash: '#new-accounts' });
  });

  it('names the own folder, and an account given only that is not "given nothing"', async () => {
    const w = await summary({ ...QUIET, folder: { storage_id: 10, storage_name: 'projects', parent: 'People' }, rbac_storages: 1 }, false, 'tr');
    const text = w.get('[data-testid="new-accounts-summary"]').text();
    expect(w.get('[data-testid="new-accounts-summary-folder"]').text()).toBe('projects://People içinde kendine ait bir klasör alır.');
    expect(text).not.toContain(tr.newAccounts.summary.nothingElse);
    const root = await summary({ ...QUIET, folder: { storage_id: 10, storage_name: 'projects', parent: '' }, rbac_storages: 1 }, false);
    expect(root.get('[data-testid="new-accounts-summary-folder"]').text()).toBe('It gets a folder of its own in projects://.');
  });

  it('says the storage quota a new account starts with, and the roles with their own', async () => {
    const quiet = await summary(QUIET, false);
    expect(quiet.get('[data-testid="new-accounts-summary-quota"]').text()).toBe(en.newAccounts.summary.quotaUnlimited);
    expect(quiet.find('[data-testid="new-accounts-summary-quota-roles"]').exists()).toBe(false);

    const w = await summary(
      {
        ...QUIET,
        quota: {
          bytes: 5_000_000_000,
          roles: [
            { role: { kind: 'builtin', value: 'viewer' }, bytes: 1_000_000_000 },
            { role: { kind: 'custom', id: 4, name: 'Auditor' }, bytes: 0 },
          ],
        },
      },
      false,
    );
    expect(w.get('[data-testid="new-accounts-summary-quota"]').text()).toBe(
      en.newAccounts.summary.quota.replace('{size}', formatBytes(5_000_000_000, 'en')),
    );
    expect(w.get('[data-testid="new-accounts-summary-quota-roles"]').text()).toBe(
      en.newAccounts.summary.quotaRoles.replace('{roles}', `${en.users.roles.viewer} (${formatBytes(1_000_000_000, 'en')}), Auditor (${en.quota.unlimited})`),
    );
  });

  it('counts the storages in English', async () => {
    const one = await summary({ ...QUIET, rbac_storages: 1, warn: true }, false);
    expect(one.text()).toContain('1 storage has per-item access control on');
    expect(one.findAllComponents(RouterLinkStub).length, 'no link on the card itself').toBe(0);
    const two = await summary({ ...QUIET, rbac_storages: 3, warn: true }, false);
    expect(two.text()).toContain('3 storages have per-item access control on');
  });
});
