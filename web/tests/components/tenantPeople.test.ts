// A tenant's people, from the platform operator's side (GitHub #189;
// docs/TENANT-ADMIN.md, docs/MULTI-TENANCY.md "Tenant lifecycle"). What is
// pinned:
//   1. Users says whose each account is (the Tenant column) and narrows to one
//      tenant from the address (`?tenant=`), for the operator only - a
//      tenant's administrator and a single-tenant install see none of it;
//   2. Add user asks the operator which tenant, starts at the list's tenant
//      or the platform's own, sends it as `provider_id`, and offers only the
//      groups and custom roles an account of that tenant can be given
//      (lib/tenancy inTenant); a tenant's administrator is not asked, and
//      nothing is sent for them;
//   3. `?add=admin` (the tenant page's "Add administrator") opens that same
//      form with the Administrator role and the address's tenant chosen, once;
//   4. a user's page moves the account to another tenant after a dialog that
//      says what the server does: the storages, the groups it leaves, a role
//      of another tenant switched off, the SSO bind, the sessions, a tenant
//      left without administrator - and only then PATCHes `provider_id`;
//   5. a tenant's page names its administrators (or says it has none) and
//      leads to its people and to "Add administrator".
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { createMemoryHistory, createRouter, type Router } from 'vue-router';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const { usersApi, groupsApi, rolesApi, tenantsApi, people } = vi.hoisted(() => {
  const people = [
    { id: 1, email: 'op@local', display_name: 'Operator', username: 'op', role: 'admin', auth_source: 'local', provider_id: 1 },
    { id: 2, email: 'ada@acme.example', display_name: 'Ada', username: 'ada', role: 'admin', auth_source: 'local', provider_id: 2 },
    { id: 3, email: 'bob@acme.example', display_name: 'Bob', username: 'bob', role: 'user', auth_source: 'local', provider_id: 2, sso_linked: true },
    { id: 4, email: 'cem@beta.example', display_name: 'Cem', username: 'cem', role: 'viewer', auth_source: 'local', provider_id: 3 },
  ];
  const tenants = [
    { id: 2, slug: 'acme', realm: 'acme', name: 'Acme', auth_type: 'local', is_supertenant: false, enabled: true, storage_ids: [5], user_count: 2 },
    { id: 1, slug: 'default', realm: '', name: 'Platform', auth_type: 'local', is_supertenant: true, enabled: true, storage_ids: [], user_count: 1 },
    { id: 3, slug: 'beta', realm: 'beta', name: 'Beta', auth_type: 'local', is_supertenant: false, enabled: true, storage_ids: [], user_count: 1 },
  ];
  return {
    people,
    usersApi: {
      list: vi.fn(async () => ({ items: structuredClone(people), total: people.length, page: 1, page_size: 25 })),
      get: vi.fn(async (id: number) => structuredClone(people.find((p) => p.id === id))),
      create: vi.fn(async (body: Record<string, unknown>) => ({ id: 9, ...body })),
      update: vi.fn(async () => ({ ok: true })),
      remove: vi.fn(),
      resetPassword: vi.fn(),
      suggest: vi.fn(async () => ({ username: '', name: '' })),
      startingQuota: vi.fn(async () => 0),
    },
    groupsApi: {
      // Finance is Acme's, Ops is Beta's, Everyone is install-wide.
      list: vi.fn(async () => [
        { id: 5, name: 'Finance', provider_id: 2, directory_id: null },
        { id: 6, name: 'Ops', provider_id: 3, directory_id: null },
        { id: 7, name: 'Everyone', provider_id: null, directory_id: null },
      ]),
      memberships: vi.fn(async () => ({})),
      forUser: vi.fn(async () => [
        { id: 5, name: 'Finance', role_id: null, source: 'manual' },
        { id: 7, name: 'Everyone', role_id: null, source: 'manual' },
      ]),
      addMembers: vi.fn(async () => undefined),
    },
    rolesApi: {
      allOverrides: vi.fn(async () => ({})),
      // Auditor is Acme's, Reviewer is install-wide.
      listRules: vi.fn(async () => ({
        rules: [
          { id: 11, name: 'Auditor', provider_id: 2, permissions: [], enabled: true },
          { id: 12, name: 'Reviewer', provider_id: null, permissions: [], enabled: true },
        ],
        assignments: { '3': 11 },
        groupAssignments: {},
      })),
      setUserRole: vi.fn(async () => ({ role_id: null })),
      userRoleDetail: vi.fn(async (id: number) => ({ role_id: id === 3 ? 11 : null, group_role: null })),
    },
    tenantsApi: {
      list: vi.fn(async () => ({ providers: structuredClone(tenants), multi_tenant: true })),
      get: vi.fn(async (id: number) => structuredClone(tenants.find((p) => p.id === id))),
    },
  };
});

vi.mock('@/api/users', () => ({ UsersApi: usersApi }));
vi.mock('@/api/groups', () => ({ GroupsApi: groupsApi }));
vi.mock('@/api/roles', () => ({ RolesApi: rolesApi }));
vi.mock('@/api/tenants', async (orig) => ({ ...(await orig<object>()), TenantsApi: tenantsApi }));
vi.mock('@/api/storages', () => ({ StoragesApi: { list: vi.fn(async () => [{ id: 5, name: 'acme-files' }]) } }));
vi.mock('@/api/quota', () => ({
  quotaApi: { adminGet: vi.fn(async () => ({ quota_bytes: 0, used_bytes: 0, percent_used: 0, unlimited: true })) },
}));
const checkAccount = vi.fn(async () => ({}));
vi.mock('@/api/auth', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/api/auth')>();
  return { ...real, AuthApi: { ...real.AuthApi, checkAccount: () => checkAccount() } };
});

import Users from '@/views/Users.vue';
import UserEdit from '@/views/UserEdit.vue';
import TenantEdit from '@/views/TenantEdit.vue';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { useAuthStore } from '@/stores/auth';
import type { User } from '@/api/types';
import { chosenValue, optionLabels, pickOption } from '../helpers/choiceSelect';

if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute('open', '');
  };
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute('open');
  };
}

const Blank = { template: '<div />' };

type Reader = 'operator' | 'tenantAdmin' | 'single';

/** The server's answer the pages follow (composables/useTenancy). */
function as(reader: Reader) {
  setActivePinia(createPinia());
  const caps = useCapabilitiesStore();
  caps.data = { ...caps.data, multi_tenant: reader !== 'single', caller_admin: reader !== 'tenantAdmin' };
  useAuthStore().user = { ...people[reader === 'tenantAdmin' ? 1 : 0] } as User;
}

const mounted: VueWrapper[] = [];
afterEach(() => {
  for (const w of mounted.splice(0)) w.unmount();
});

async function open(component: object, path: string, locale: 'en' | 'tr' = 'en'): Promise<{ w: VueWrapper; router: Router }> {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/users', name: 'users', component: Blank },
      { path: '/users/:id', name: 'users.edit', component: Blank },
      { path: '/tenants/:id', name: 'tenants.edit', component: Blank },
      { path: '/groups/:id', name: 'groups.edit', component: Blank },
      { path: '/auth-providers/:name', name: 'auth-providers.edit', component: Blank },
      { path: '/:p(.*)*', component: Blank },
    ],
  });
  await router.push(path);
  await router.isReady();
  const w = mount(component, {
    global: { plugins: [i18n, router], stubs: { UserRolesCard: true, UserGroupsCard: true, ResetPasswordModal: true, TenantSelfService: true } },
    attachTo: document.body,
  });
  mounted.push(w);
  await flushPromises();
  return { w, router };
}

const byTestId = (w: VueWrapper, id: string) => w.find(`[data-testid="${id}"]`);
const rowEmails = (w: VueWrapper) =>
  people.map((p) => p.email).filter((e) => w.text().includes(e));

async function openAdd(w: VueWrapper) {
  await byTestId(w, 'users-add').trigger('click');
  await flushPromises();
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe('Users, for the platform operator', () => {
  it('says whose each account is, and narrows to one tenant from the address', async () => {
    as('operator');
    const { w, router } = await open(Users, '/users');
    expect(tenantsApi.list).toHaveBeenCalled();
    expect(byTestId(w, 'user-tenant-1').text()).toBe('Platform (platform)');
    expect(byTestId(w, 'user-tenant-2').text()).toBe('Acme');
    expect(byTestId(w, 'user-tenant-4').text()).toBe('Beta');
    expect(rowEmails(w)).toHaveLength(4);

    // The filter offers every tenant, the platform's own first.
    expect(await optionLabels(byTestId(w, 'users-tenant-filter'))).toEqual(['All tenants', 'Platform (platform)', 'Acme', 'Beta']);
    await pickOption(byTestId(w, 'users-tenant-filter'), '2');
    await flushPromises();
    expect(router.currentRoute.value.query.tenant).toBe('2');
    expect(rowEmails(w)).toEqual(['ada@acme.example', 'bob@acme.example']);
  });

  it('opens on the tenant the address names', async () => {
    as('operator');
    const { w } = await open(Users, '/users?tenant=3');
    expect(chosenValue(byTestId(w, 'users-tenant-filter'))).toBe('3');
    expect(rowEmails(w)).toEqual(['cem@beta.example']);
  });

  it('Add user asks which tenant, offers only what that tenant’s account can be given, and sends it', async () => {
    as('operator');
    const { w } = await open(Users, '/users');
    await openAdd(w);
    // The platform's own tenant to start with.
    expect(chosenValue(byTestId(w, 'user-create-tenant'))).toBe('1');
    expect(byTestId(w, 'user-create-tenant').text()).toContain(en.users.tenant.addHint);
    // Picked Acme: its groups and the install-wide ones, not Beta's; its
    // custom role and the install-wide one.
    await pickOption(byTestId(w, 'user-create-tenant'), 2);
    await flushPromises();
    const groups = byTestId(w, 'user-create-groups').text();
    expect(groups).toContain('Finance');
    expect(groups).toContain('Everyone');
    expect(groups).not.toContain('Ops');
    const roleField = byTestId(w, 'user-create-role');
    expect(await optionLabels(roleField)).toEqual(['Administrator', 'User', 'Viewer', 'Auditor', 'Reviewer']);

    // A group chosen for Acme does not survive a switch to Beta, nor does
    // Acme's role.
    await byTestId(w, 'user-create-group-5').trigger('click');
    await pickOption(roleField, 'custom:11');
    await pickOption(byTestId(w, 'user-create-tenant'), 3);
    await flushPromises();
    expect(byTestId(w, 'user-create-groups').text()).not.toContain('Finance');
    expect(chosenValue(roleField)).toBe('viewer');
    expect(await optionLabels(roleField)).toEqual(['Administrator', 'User', 'Viewer', 'Reviewer']);

    await w.find('input[name="new-user-email"]').setValue('dan@beta.example');
    await byTestId(w, 'user-create-access-none').trigger('click');
    await byTestId(w, 'user-create').trigger('click');
    await flushPromises();
    expect(usersApi.create).toHaveBeenCalledWith(expect.objectContaining({ email: 'dan@beta.example', provider_id: 3, role: 'viewer' }));
    expect(groupsApi.addMembers).not.toHaveBeenCalled();
  });

  it('starts Add user on the tenant the list is narrowed to', async () => {
    as('operator');
    const { w } = await open(Users, '/users?tenant=2');
    await openAdd(w);
    expect(chosenValue(byTestId(w, 'user-create-tenant'))).toBe('2');
  });

  it('?add=admin opens Add user once, as Administrator of the address’s tenant', async () => {
    as('operator');
    const { w, router } = await open(Users, '/users?tenant=3&add=admin');
    expect(byTestId(w, 'user-create-form').isVisible()).toBe(true);
    expect(chosenValue(byTestId(w, 'user-create-tenant'))).toBe('3');
    expect(byTestId(w, 'user-create-role-hint').text()).toBe(en.users.add.roleHint.admin);
    // Taken out of the address: a reload or a step back does not open it again.
    expect(router.currentRoute.value.query).toEqual({ tenant: '3' });

    await w.find('input[name="new-user-email"]').setValue('first@beta.example');
    await byTestId(w, 'user-create-access-none').trigger('click');
    await byTestId(w, 'user-create').trigger('click');
    await flushPromises();
    expect(usersApi.create).toHaveBeenCalledWith(expect.objectContaining({ email: 'first@beta.example', role: 'admin', provider_id: 3 }));
  });

  it('says it in Turkish', async () => {
    as('operator');
    const { w } = await open(Users, '/users', 'tr');
    expect(await optionLabels(byTestId(w, 'users-tenant-filter'))).toEqual(['Tüm kiracılar', 'Platform (platform)', 'Acme', 'Beta']);
    expect(w.text()).toContain('Kiracı');
  });
});

describe('Users, for anybody else', () => {
  for (const reader of ['tenantAdmin', 'single'] as const) {
    it(`${reader}: no tenant column, filter or question, and no tenant sent`, async () => {
      as(reader);
      const { w } = await open(Users, '/users?tenant=3&add=admin');
      expect(tenantsApi.list).not.toHaveBeenCalled();
      expect(byTestId(w, 'users-tenant-filter').exists()).toBe(false);
      expect(w.find('[data-testid^="user-tenant-"]').exists()).toBe(false);
      // The address's tenant narrows nothing for them.
      expect(rowEmails(w)).toHaveLength(4);
      // `add` still opens the form (it names a role), without the question.
      expect(byTestId(w, 'user-create-tenant').exists()).toBe(false);
      await w.find('input[name="new-user-email"]').setValue('eve@acme.example');
      await byTestId(w, 'user-create-access-none').trigger('click');
      await byTestId(w, 'user-create').trigger('click');
      await flushPromises();
      expect(usersApi.create).toHaveBeenCalledTimes(1);
      expect((usersApi.create.mock.calls[0] as unknown as [Record<string, unknown>])[0].provider_id).toBeUndefined();
    });
  }
});

describe('a user’s page: moving the account to another tenant', () => {
  it('says what the move does before it is made, then makes it', async () => {
    as('operator');
    const { w } = await open(UserEdit, '/users/3');
    const card = byTestId(w, 'user-tenant');
    expect(card.exists()).toBe(true);
    expect(byTestId(w, 'user-tenant-current').text()).toBe('This account belongs to Acme.');
    // Its own tenant is not offered.
    expect(await optionLabels(byTestId(w, 'user-tenant-choice'))).toEqual(['Choose a tenant…', 'Platform (platform)', 'Beta']);
    expect(byTestId(w, 'user-tenant-move').attributes('disabled')).toBeDefined();

    await pickOption(byTestId(w, 'user-tenant-choice'), '3');
    await byTestId(w, 'user-tenant-move').trigger('click');
    await flushPromises();
    expect(usersApi.update).not.toHaveBeenCalled();
    const facts = byTestId(w, 'user-tenant-move-facts');
    expect(byTestId(w, 'user-tenant-move-reach').text()).toContain('storages linked to Beta');
    // Finance is Acme's: left. Everyone is install-wide: kept.
    expect(byTestId(w, 'user-tenant-move-groups').text()).toContain(': Finance.');
    expect(byTestId(w, 'user-tenant-move-role').text()).toContain('“Auditor”');
    expect(byTestId(w, 'user-tenant-move-sso').exists()).toBe(true);
    expect(byTestId(w, 'user-tenant-move-sessions').exists()).toBe(true);
    // Bob is no administrator: no tenant is left without one.
    expect(byTestId(w, 'user-tenant-move-last-admin').exists()).toBe(false);
    expect(facts.exists()).toBe(true);

    await byTestId(w, 'user-tenant-move-confirm').trigger('click');
    await flushPromises();
    expect(usersApi.update).toHaveBeenCalledWith(3, { provider_id: 3 });
  });

  it('warns when the account is its tenant’s only administrator, and says nothing it does not do', async () => {
    as('operator');
    groupsApi.forUser.mockResolvedValueOnce([]);
    const { w } = await open(UserEdit, '/users/2');
    await pickOption(byTestId(w, 'user-tenant-choice'), '1');
    await byTestId(w, 'user-tenant-move').trigger('click');
    await flushPromises();
    expect(byTestId(w, 'user-tenant-move-last-admin').text()).toContain('only administrator of Acme');
    expect(byTestId(w, 'user-tenant-move-groups').exists()).toBe(false);
    expect(byTestId(w, 'user-tenant-move-role').exists()).toBe(false);
    expect(byTestId(w, 'user-tenant-move-sso').exists()).toBe(false);
  });

  it('is not offered to a tenant’s administrator', async () => {
    as('tenantAdmin');
    const { w } = await open(UserEdit, '/users/3');
    expect(byTestId(w, 'user-tenant').exists()).toBe(false);
    expect(tenantsApi.list).not.toHaveBeenCalled();
  });

  it('says it in Turkish', async () => {
    as('operator');
    const { w } = await open(UserEdit, '/users/3', 'tr');
    expect(byTestId(w, 'user-tenant-current').text()).toBe('Bu hesap Acme kiracısına ait.');
    await pickOption(byTestId(w, 'user-tenant-choice'), '3');
    await byTestId(w, 'user-tenant-move').trigger('click');
    await flushPromises();
    expect(byTestId(w, 'user-tenant-move-reach').text()).toContain('Yalnızca Beta kiracısına bağlı depolara erişir');
  });
});

describe('a tenant’s page: its people', () => {
  it('names its administrators, and leads to its people and to Add administrator', async () => {
    as('operator');
    const { w, router } = await open(TenantEdit, '/tenants/2');
    expect(byTestId(w, 'tenant-admins').text()).toContain('Administered by');
    expect(byTestId(w, 'tenant-admins').text()).toContain('Ada');
    expect(byTestId(w, 'tenant-admins').text()).not.toContain('Bob');
    expect(byTestId(w, 'tenant-no-admin').exists()).toBe(false);

    await byTestId(w, 'tenant-people-link').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('users');
    expect(router.currentRoute.value.query).toEqual({ tenant: '2' });
  });

  it('says a tenant has no administrator yet, and Add administrator opens Users’ own form for it', async () => {
    as('operator');
    const { w, router } = await open(TenantEdit, '/tenants/3');
    expect(byTestId(w, 'tenant-admins').exists()).toBe(false);
    expect(byTestId(w, 'tenant-no-admin').text()).toBe(en.tenants.noAdmin);
    await byTestId(w, 'tenant-add-admin').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('users');
    expect(router.currentRoute.value.query).toEqual({ tenant: '3', add: 'admin' });
  });
});
