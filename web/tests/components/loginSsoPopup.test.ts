// #371 - the sign-in page inside a frame (another application's sidebar app):
// the SSO button signs in in a window of its own that ends on the server's
// done page, nothing starts by itself (a window needs a click), a blocked
// window leaves a link to the same sign-in, and the session the window opened
// continues the page as a password sign-in would. Frameless, the page is as
// it always was.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

vi.mock('@/api/captcha', () => ({ CaptchaPublicApi: { config: async () => null } }));
vi.mock('@/api/branding', () => ({ BrandingApi: { get: vi.fn().mockResolvedValue({}) } }));
let published: Record<string, unknown> = {};
vi.mock('@/api/capabilities', () => ({ CapabilitiesApi: { fetch: vi.fn(async () => published) } }));
const push = vi.fn();
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({ push }) }));

const frame = vi.hoisted(() => ({ framed: true }));
vi.mock('@/lib/framed', () => ({ isFramed: () => frame.framed }));

const authApi = vi.hoisted(() => ({
  methods: vi.fn(),
  oidcStartUrl: vi.fn((_p: string, r: string, pick: { instance?: string; realm?: string } = {}) =>
    `#sso-${pick.instance ?? ''}-${encodeURIComponent(r)}`),
  login: vi.fn(),
  me: vi.fn(),
  handoff: vi.fn(),
  logout: vi.fn(),
}));
vi.mock('@/api/auth', () => ({ AuthApi: authApi }));

import Login from '@/views/Login.vue';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { useAuthStore } from '@/stores/auth';

let open: ReturnType<typeof vi.spyOn>;

function mountLogin() {
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en, tr } });
  return mount(Login, { global: { plugins: [i18n], stubs: { LogoMark: true, Input: true, Checkbox: true, RouterLink: true } } });
}

function withCaps(extra: Record<string, unknown>) {
  const caps = useCapabilitiesStore();
  caps.data = { ...caps.data, auth_drivers: ['local', 'oidc'], auth_sso: [{ id: 'oidc', label: '' }], ...extra };
  published = caps.data;
}

beforeEach(() => {
  setActivePinia(createPinia());
  vi.clearAllMocks();
  frame.framed = true;
  authApi.me.mockRejectedValue(Object.assign(new Error('401'), { isAxiosError: true, response: { status: 401, data: {} } }));
  open = vi.spyOn(window, 'open').mockReturnValue({} as Window);
});
afterEach(() => {
  open.mockRestore();
  vi.useRealTimers();
});

describe('signing in with SSO inside a frame', () => {
  it('opens a window of its own that ends on the done page, and waits', async () => {
    withCaps({});
    const w = mountLogin();
    await flushPromises();
    await w.get('[data-testid="login-sso-oidc"]').trigger('click');
    expect(authApi.oidcStartUrl).toHaveBeenLastCalledWith('oidc', '/api/auth/oidc/done', { instance: 'oidc', realm: undefined });
    expect(open).toHaveBeenCalledWith(`#sso-oidc-${encodeURIComponent('/api/auth/oidc/done')}`, 'filex-sso', 'popup,width=520,height=720');
    const box = w.get('[data-testid="login-sso-popup"]');
    expect(box.attributes('data-phase')).toBe('waiting');
    expect(box.text()).toContain(en.login.popup.waiting);
    expect(w.find('[data-testid="login-sso-popup-retry"]').exists()).toBe(true);
    w.unmount();
  });

  it('never starts SSO by itself in a frame, even SSO-first (a window needs a click)', async () => {
    withCaps({ oidc_auto_redirect: true });
    const w = mountLogin();
    await flushPromises();
    expect(authApi.oidcStartUrl).not.toHaveBeenCalled();
    expect(open).not.toHaveBeenCalled();
    expect(w.find('[data-testid="login-sso-oidc"]').exists()).toBe(true);
    // ...and the password form is offered as on any page that does not redirect.
    expect(w.find('#login-form').exists()).toBe(true);
    w.unmount();
  });

  it('a blocked window leaves a link to the same sign-in, in a new tab', async () => {
    withCaps({});
    open.mockReturnValue(null);
    const w = mountLogin();
    await flushPromises();
    await w.get('[data-testid="login-sso-oidc"]').trigger('click');
    expect(w.get('[data-testid="login-sso-popup"]').attributes('data-phase')).toBe('blocked');
    const link = w.get('[data-testid="login-sso-popup-link"]');
    expect(link.attributes('href')).toBe(`#sso-oidc-${encodeURIComponent('/api/auth/oidc/done')}`);
    expect(link.attributes('target')).toBe('_blank');
    expect(link.attributes('rel')).not.toContain('noopener');
    expect(link.text()).toBe(en.login.popup.newTab);
    w.unmount();
  });

  it('continues like a password sign-in once the window opened the session', async () => {
    vi.useFakeTimers();
    withCaps({});
    const w = mountLogin();
    await vi.runOnlyPendingTimersAsync();
    await w.get('[data-testid="login-sso-oidc"]').trigger('click');
    authApi.me.mockResolvedValue({ user: { id: 7, email: 'me@example.com', role: 'user' }, permissions: [] });
    // The store's own question would also load the person's view settings.
    const auth = useAuthStore();
    const fetchMe = vi.spyOn(auth, 'fetchMe').mockImplementation(async () => {
      auth.user = { id: 7, email: 'me@example.com', role: 'user' } as never;
      return auth.user;
    });
    window.dispatchEvent(new MessageEvent('message', { origin: window.location.origin, data: { type: 'filex-sso', ok: true } }));
    await vi.advanceTimersByTimeAsync(50);
    await flushPromises();
    expect(fetchMe).toHaveBeenCalled();
    expect(push).toHaveBeenCalledWith('/');
    w.unmount();
  });

  it('a signal from another origin moves nothing', async () => {
    vi.useFakeTimers();
    withCaps({});
    const w = mountLogin();
    await vi.runOnlyPendingTimersAsync();
    await w.get('[data-testid="login-sso-oidc"]').trigger('click');
    window.dispatchEvent(new MessageEvent('message', { origin: 'https://evil.example', data: { type: 'filex-sso', ok: true } }));
    await vi.advanceTimersByTimeAsync(5000);
    expect(push).not.toHaveBeenCalled();
    expect(w.get('[data-testid="login-sso-popup"]').attributes('data-phase')).toBe('waiting');
    w.unmount();
  });

  it('says so when the window signed in but this frame still has no session (cookies kept apart)', async () => {
    vi.useFakeTimers();
    withCaps({});
    const w = mountLogin();
    await vi.runOnlyPendingTimersAsync();
    await w.get('[data-testid="login-sso-oidc"]').trigger('click');
    window.dispatchEvent(new MessageEvent('message', { origin: window.location.origin, data: { type: 'filex-sso', ok: true } }));
    await vi.advanceTimersByTimeAsync(4000);
    await flushPromises();
    expect(w.get('[data-testid="login-sso-popup"]').attributes('data-phase')).toBe('apart');
    expect(w.text()).toContain(en.login.popup.apart);
    const tab = w.get('[data-testid="login-sso-open-tab"]');
    expect(tab.attributes('target')).toBe('_blank');
    expect(tab.attributes('rel')).toBe('noopener');
    w.unmount();
  });
});

describe('frameless, as it always was', () => {
  it('navigates this window to the IdP, with the page own return address', async () => {
    frame.framed = false;
    withCaps({});
    const w = mountLogin();
    await flushPromises();
    await w.get('[data-testid="login-sso-oidc"]').trigger('click');
    expect(authApi.oidcStartUrl).toHaveBeenLastCalledWith('oidc', '/admin/', { instance: 'oidc', realm: undefined });
    expect(open).not.toHaveBeenCalled();
    expect(w.find('[data-testid="login-sso-popup"]').exists()).toBe(false);
    w.unmount();
  });

  it('still starts SSO by itself on an SSO-first page', async () => {
    frame.framed = false;
    withCaps({ oidc_auto_redirect: true });
    const w = mountLogin();
    await flushPromises();
    expect(authApi.oidcStartUrl).toHaveBeenCalledTimes(1);
    expect(open).not.toHaveBeenCalled();
    w.unmount();
  });
});
