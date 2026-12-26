// The link mailed to an address an account asks for (views/ConfirmEmail.vue,
// docs/SSO.md "Changing an email address").
//
// Pinned: opening the link changes nothing by itself; the page names the
// account that is signed in and waits for a click; with nobody signed in it
// sends the reader to the sign-in page and signs nobody in; the token leaves
// the address bar and never rides in `?redirect=`; a link of another account
// is refused and can be taken to that account; a spent link says so.
//
// ⚠⚠ The case it exists for: somebody types an address that is not theirs and
// its owner opens the mail. Red before: opening the mail was all it took.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { createMemoryHistory, createRouter, type Router } from 'vue-router';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const fx = vi.hoisted(() => ({
  refusal: null as null | { status: number; data: Record<string, unknown> },
  me: null as null | Record<string, unknown>,
}));

vi.mock('@/api/auth', () => ({
  AuthApi: {
    me: vi.fn(async () => ({ user: fx.me, permissions: [] })),
    confirmEmail: vi.fn(async () => {
      if (fx.refusal) {
        throw Object.assign(new Error('refused'), { isAxiosError: true, response: { ...fx.refusal, headers: {} } });
      }
      return { email: 'new@example.com' };
    }),
    logout: vi.fn(async () => ({})),
  },
}));

// The account read again after the click attaches its view document, which core
// reads with a raw fetch. Nothing here reaches the network.
vi.mock('@brftech/filex-core', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@brftech/filex-core')>()),
  attachViewPrefsHttp: vi.fn(),
}));

import ConfirmEmail from '@/views/ConfirmEmail.vue';
import { AuthApi } from '@/api/auth';
import { keptConfirmToken, readConfirmFragment } from '@/lib/confirmEmailLink';
import { useAuthStore } from '@/stores/auth';
import type { User } from '@/api/types';

const mounted: VueWrapper[] = [];

async function open(at: string, who: Record<string, unknown> | null, locale: 'en' | 'tr' = 'en'): Promise<{ w: VueWrapper; router: Router }> {
  const router = createRouter({
    history: createMemoryHistory('/drive/'),
    routes: [
      { path: '/confirm-email', name: 'confirm-email', component: ConfirmEmail },
      { path: '/login', name: 'login', component: { template: '<div />' } },
      { path: '/', name: 'root', component: { template: '<div />' } },
    ],
  });
  await router.push(at);
  await router.isReady();
  fx.me = who;
  useAuthStore().user = who as unknown as User;
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(ConfirmEmail, { global: { plugins: [i18n, router] } });
  mounted.push(w);
  await flushPromises();
  return { w, router };
}

const mallory = { id: 9, email: 'mallory@example.com', username: 'mallory', role: 'user' };

beforeEach(() => {
  setActivePinia(createPinia());
  vi.clearAllMocks();
  sessionStorage.clear();
  fx.refusal = null;
});
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
});

describe('the link mailed to an address', () => {
  it('reads the token from the fragment and nothing else', () => {
    expect(readConfirmFragment('#confirm=7.abc.DEF')).toBe('7.abc.DEF');
    expect(readConfirmFragment('#verify=7.abc.DEF')).toBeNull();
    expect(readConfirmFragment('#confirm=')).toBeNull();
    expect(readConfirmFragment('#confirm=%E0%A4%A')).toBeNull();
    expect(readConfirmFragment('')).toBeNull();
  });

  it('changes nothing by being opened: it names the account and waits for a click', async () => {
    const { w, router } = await open('/confirm-email#confirm=9.n.mac', mallory);
    expect(AuthApi.confirmEmail).not.toHaveBeenCalled();
    expect(w.get('[data-testid="confirm-email-who"]').text()).toContain('mallory@example.com');
    expect(router.currentRoute.value.fullPath, 'the token leaves the address bar').toBe('/confirm-email');
    await w.get('[data-testid="confirm-email-confirm"]').trigger('click');
    await flushPromises();
    expect(AuthApi.confirmEmail).toHaveBeenCalledWith('9.n.mac');
    expect(w.get('[data-testid="confirm-email-done"]').text()).toContain('new@example.com');
    expect(keptConfirmToken(), 'used up').toBeNull();
  });

  it('with nobody signed in asks to sign in to the account that asked, and sends nothing', async () => {
    const { w, router } = await open('/confirm-email#confirm=9.n.mac', null, 'tr');
    expect(w.get('[data-testid="confirm-email-sign-in"]').text()).toContain(tr.confirmEmail.signIn);
    expect(w.text()).toContain(tr.confirmEmail.notYou);
    expect(w.find('[data-testid="confirm-email-confirm"]').exists()).toBe(false);
    await w.get('[data-testid="confirm-email-to-sign-in"]').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query).toEqual({ redirect: '/confirm-email' });
    expect(router.currentRoute.value.fullPath, 'never the token').not.toContain('9.n.mac');
    expect(AuthApi.confirmEmail).not.toHaveBeenCalled();
    expect(keptConfirmToken(), 'this tab comes back with it').toBe('9.n.mac');
  });

  it('comes back from the sign-in page with the link it was opened with', async () => {
    sessionStorage.setItem('filex.confirmEmail', '9.n.mac');
    const { w } = await open('/confirm-email', mallory);
    await w.get('[data-testid="confirm-email-confirm"]').trigger('click');
    await flushPromises();
    expect(AuthApi.confirmEmail).toHaveBeenCalledWith('9.n.mac');
  });

  it('says a link of another account does nothing here', async () => {
    const { w } = await open('/confirm-email#confirm=9.n.mac', { id: 3, email: 'alice@example.com', role: 'user' });
    fx.refusal = { status: 403, data: { error: 'other_account', reason: 'other_account', message: 'This link belongs to another account.' } };
    await w.get('[data-testid="confirm-email-confirm"]').trigger('click');
    await flushPromises();
    expect(w.get('[data-testid="confirm-email-error"]').text()).toContain('This link belongs to another account.');
    expect(w.get('[data-testid="confirm-email-confirm"]').attributes('disabled')).toBeDefined();
    expect(w.find('[data-testid="confirm-email-switch"]').exists()).toBe(true);
    expect(w.find('[data-testid="confirm-email-done"]').exists()).toBe(false);
  });

  it('says a link that is spent, replaced or too old', async () => {
    const { w } = await open('/confirm-email#confirm=old', mallory);
    fx.refusal = { status: 400, data: { error: 'verify_invalid', reason: 'verify_invalid' } };
    await w.get('[data-testid="confirm-email-confirm"]').trigger('click');
    await flushPromises();
    expect(w.get('[data-testid="confirm-email-dead"]').text()).toContain(en.confirmEmail.deadBody);
    expect(keptConfirmToken()).toBeNull();
  });
});
