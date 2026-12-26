// Sign-up on the sign-in page (task #400, GitHub discussion #148):
// views/Login.vue at `/register`, composables/useRegistration.
//
// Pinned: the sign-in form offers "Create an account" only while the server
// says sign-up is open; `/register` says when it is closed (and so does a 403
// `registration_closed`); a sign-up sends the address, the name, the password
// and the form's language, and the page says what happened for each answer
// (a mail to confirm, an administrator to wait for, or sign in now); a
// refusal about one field is said under that field; the confirmation mail's
// `#verify=<token>` leaves the address bar and asks for the password of the
// sign-up before anything is confirmed, and a link that does not work offers
// the form again; a sign-in refused because the address is
// not confirmed says so.
//
// Red before: none of it existed - no link, no route, no form, and the
// `email_unconfirmed` refusal read as a bare failure.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import Login from '@/views/Login.vue';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { AuthApi } from '@/api/auth';
import { readVerifyFragment } from '@/composables/useRegistration';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const fx = vi.hoisted(() => ({
  route: { name: 'register' as string, query: {} as Record<string, string> },
  registerAnswer: null as null | { ok: true; data: Record<string, unknown> } | { ok: false; status: number; data: Record<string, unknown> },
  verifyAnswer: null as null | { ok: true; data: Record<string, unknown> } | { ok: false; status: number; data: Record<string, unknown> },
  loginRefusal: null as null | { status: number; data: Record<string, unknown> },
}));

const refusal = (status: number, data: Record<string, unknown>) =>
  Object.assign(new Error('refused'), { isAxiosError: true, response: { status, data, headers: {} } });

vi.mock('@/api/captcha', () => ({ CaptchaPublicApi: { config: async () => null } }));
vi.mock('@/api/branding', () => ({ BrandingApi: { get: vi.fn().mockResolvedValue({}) } }));
vi.mock('vue-router', () => ({
  useRoute: () => fx.route,
  useRouter: () => ({ push: vi.fn() }),
}));
vi.mock('@/api/auth', () => ({
  AuthApi: {
    login: vi.fn(async () => {
      throw refusal(fx.loginRefusal!.status, fx.loginRefusal!.data);
    }),
    me: vi.fn(async () => {
      throw refusal(401, {});
    }),
    oidcStartUrl: vi.fn(() => '#sso-started'),
    register: vi.fn(async () => {
      const a = fx.registerAnswer!;
      if (a.ok) return a.data;
      throw refusal(a.status, a.data);
    }),
    verifyRegistration: vi.fn(async () => {
      const a = fx.verifyAnswer!;
      if (a.ok) return a.data;
      throw refusal(a.status, a.data);
    }),
  },
}));
vi.mock('@/api/client', () => ({
  extractError: (e: unknown, f: string) =>
    (e as { response?: { data?: { error?: string } } }).response?.data?.error ?? f,
  api: { get: vi.fn(), post: vi.fn() },
}));
vi.mock('axios', async (orig) => {
  const real = await orig<typeof import('axios')>();
  const isAxiosError = (e: unknown) => !!(e as { isAxiosError?: boolean })?.isAxiosError;
  return { ...real, isAxiosError, default: { ...real.default, isAxiosError } };
});

const mounted: VueWrapper[] = [];

/** Where the link with this test id goes (RouterLinkStub keeps its `to`). */
function linkTo(w: VueWrapper, testid: string): unknown {
  return w.findAllComponents(RouterLinkStub).find((c) => c.attributes('data-testid') === testid)?.props('to');
}

async function page(opts: { name?: 'login' | 'register'; open?: boolean | null; locale?: 'en' | 'tr' } = {}) {
  fx.route.name = opts.name ?? 'register';
  const caps = useCapabilitiesStore();
  caps.data = {
    ...caps.data,
    auth_drivers: ['local'],
    ...(opts.open === null ? {} : { registration: { open: opts.open ?? true } }),
  };
  caps.loaded = true;
  const i18n = createI18n({ legacy: false, locale: opts.locale ?? 'en', fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(Login, { global: { plugins: [i18n], stubs: { LogoMark: true, RouterLink: RouterLinkStub } } });
  mounted.push(w);
  await flushPromises();
  return w;
}

async function signUp(w: VueWrapper) {
  await w.get('[data-testid="register-email"]').setValue('  ada@example.com ');
  await w.get('[data-testid="register-name"]').setValue('Ada');
  await w.get('[data-testid="register-password"]').setValue('long-enough-pw');
  await w.get('form#register-form').trigger('submit');
  await flushPromises();
}

beforeEach(() => {
  setActivePinia(createPinia());
  vi.clearAllMocks();
  fx.route = { name: 'register', query: {} };
  fx.registerAnswer = null;
  fx.verifyAnswer = null;
  fx.loginRefusal = null;
});
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
  window.history.replaceState(null, '', '/');
});

describe('the sign-in form', () => {
  it('offers "Create an account" only while the server has sign-up open', async () => {
    const open = await page({ name: 'login', open: true });
    const offer = open.get('[data-testid="login-register-offer"]');
    expect(offer.text()).toContain(en.login.register.offer);
    expect(linkTo(open, 'login-register-link')).toEqual({ name: 'register', query: {} });
    open.unmount();

    const closed = await page({ name: 'login', open: false });
    expect(closed.find('[data-testid="login-register-offer"]').exists()).toBe(false);
    closed.unmount();

    const older = await page({ name: 'login', open: null });
    expect(older.find('[data-testid="login-register-offer"]').exists(), 'a server that does not say is closed').toBe(false);
  });

  it('says why a sign-up that has not confirmed its address cannot sign in', async () => {
    fx.loginRefusal = { status: 403, data: { error: 'account not confirmed', disabled: true, reason: 'email_unconfirmed' } };
    const w = await page({ name: 'login', locale: 'tr' });
    await w.get('input#email').setValue('ada@example.com');
    await w.get('input#password').setValue('pw');
    await w.get('form#login-form').trigger('submit');
    await flushPromises();
    expect(w.get('p.lg-alert--form[role="alert"]').text()).toBe(tr.login.ssoRefused.email_unconfirmed);
  });
});

describe('the sign-up page', () => {
  it('says sign-up is closed, and offers no form', async () => {
    const w = await page({ open: false });
    expect(w.get('h1').text()).toBe(en.login.register.title);
    expect(w.get('[data-testid="register-closed"]').text()).toBe(en.login.register.closed);
    expect(w.find('form#register-form').exists()).toBe(false);
    expect(linkTo(w, 'register-to-sign-in')).toEqual({ name: 'login', query: {} });
  });

  it('sends the address, the name, the password and the form language', async () => {
    fx.registerAnswer = { ok: true, data: { status: 'verify_email', email: 'ada@example.com' } };
    const w = await page({ locale: 'tr' });
    await signUp(w);
    expect(AuthApi.register).toHaveBeenCalledWith(
      { email: 'ada@example.com', password: 'long-enough-pw', display_name: 'Ada', locale: 'tr' },
      'tr',
    );
    const done = w.get('[data-testid="register-result-verify_email"]');
    expect(done.text()).toContain(tr.login.register.done.verify_email.title);
    expect(done.text()).toContain(tr.login.register.done.verify_email.body.replace('{email}', 'ada@example.com'));
    expect(w.find('form#register-form').exists()).toBe(false);
    expect(w.find('[data-testid="register-sign-in"]').exists(), 'nothing to sign in with yet').toBe(false);
  });

  it.each([
    ['pending_approval', false],
    ['active', true],
  ] as const)('says what happened when the answer is %s', async (status, signIn) => {
    fx.registerAnswer = { ok: true, data: { status, email: 'ada@example.com' } };
    const w = await page();
    await signUp(w);
    const done = w.get(`[data-testid="register-result-${status}"]`);
    expect(done.text()).toContain(en.login.register.done[status].title);
    expect(done.text()).toContain(en.login.register.done[status].body);
    expect(w.find('[data-testid="register-sign-in"]').exists()).toBe(signIn);
  });

  it('says a refusal about the address under the address', async () => {
    fx.registerAnswer = { ok: false, status: 409, data: { error: 'directory_email', field: 'email', message: 'This address belongs to the directory.' } };
    const w = await page();
    await signUp(w);
    expect(w.get('[data-testid="register-email-error"]').text()).toBe('This address belongs to the directory.');
    expect(w.get('[data-testid="register-email"]').attributes('aria-invalid')).toBe('true');
    expect(w.find('[data-testid="register-error"]').exists()).toBe(false);
  });

  it('says the password refusal under the password', async () => {
    fx.registerAnswer = { ok: false, status: 400, data: { error: 'weak password', field: 'password', message: 'At least 12 characters.' } };
    const w = await page();
    await signUp(w);
    expect(w.get('[data-testid="register-password-error"]').text()).toBe('At least 12 characters.');
  });

  it('says the server’s words when too many sign-ups came at once', async () => {
    fx.registerAnswer = { ok: false, status: 429, data: { error: 'too many sign-ups', message: 'Too many sign-ups from your network. Try again later.' } };
    const w = await page();
    await signUp(w);
    expect(w.get('[data-testid="register-error"]').text()).toBe('Too many sign-ups from your network. Try again later.');
  });

  it('says sign-up is closed when the server refuses it so', async () => {
    fx.registerAnswer = { ok: false, status: 403, data: { error: 'registration closed', reason: 'registration_closed' } };
    const w = await page();
    await signUp(w);
    expect(w.get('[data-testid="register-closed"]').text()).toBe(en.login.register.closed);
  });
});

describe('the confirmation link', () => {
  async function confirm(w: VueWrapper, password = 'long-enough-pw') {
    await w.get('[data-testid="register-confirm-password"]').setValue(password);
    await w.get('form#register-confirm-form').trigger('submit');
    await flushPromises();
  }

  it('reads the token from the fragment and nothing else', () => {
    expect(readVerifyFragment('#verify=abc.DEF-1')).toBe('abc.DEF-1');
    expect(readVerifyFragment('#verify=a%2Bb')).toBe('a+b');
    expect(readVerifyFragment('#handoff=abc')).toBeNull();
    expect(readVerifyFragment('#verify=')).toBeNull();
    expect(readVerifyFragment('')).toBeNull();
  });

  // Anybody can sign up with somebody else's address: the mail then lies in
  // front of that person, and opening it must not vouch for the account.
  it('confirms nothing by being opened: it asks for the password of the sign-up', async () => {
    window.history.replaceState(null, '', '/drive/register#verify=tok123');
    const w = await page({ open: false });
    expect(AuthApi.verifyRegistration).not.toHaveBeenCalled();
    expect(w.get('h1').text()).toBe(en.login.register.confirm.title);
    expect(w.get('[data-testid="register-confirm"]').text()).toContain(en.login.register.confirm.body);
    expect(window.location.hash).toBe('');
  });

  it('keeps the link when the password is wrong, and says so under the box', async () => {
    window.history.replaceState(null, '', '/drive/register#verify=tok123');
    fx.verifyAnswer = { ok: false, status: 403, data: { error: 'password_wrong', reason: 'password_wrong', field: 'password', message: 'That password is not right.' } };
    const w = await page();
    await confirm(w, 'nope');
    expect(w.get('[data-testid="register-confirm-password-error"]').text()).toBe('That password is not right.');
    fx.verifyAnswer = { ok: true, data: { status: 'active' } };
    await confirm(w);
    expect(AuthApi.verifyRegistration).toHaveBeenLastCalledWith('tok123', 'long-enough-pw', 'en');
    expect(w.find('[data-testid="register-result-verified-active"]').exists()).toBe(true);
  });

  it('confirms the address, takes the token out of the address bar, and says the account is ready', async () => {
    window.history.replaceState(null, '', '/drive/register#verify=tok123');
    fx.verifyAnswer = { ok: true, data: { status: 'active' } };
    const w = await page({ open: false });
    await confirm(w);
    expect(AuthApi.verifyRegistration).toHaveBeenCalledWith('tok123', 'long-enough-pw', 'en');
    expect(window.location.hash).toBe('');
    const done = w.get('[data-testid="register-result-verified-active"]');
    expect(done.text()).toContain(en.login.register.verified.title);
    expect(w.find('[data-testid="register-sign-in"]').exists()).toBe(true);
    expect(w.find('[data-testid="register-closed"]').exists(), 'a link works after sign-up closed').toBe(false);
  });

  it('says when the account still waits for an administrator', async () => {
    window.history.replaceState(null, '', '/drive/register#verify=tok123');
    fx.verifyAnswer = { ok: true, data: { status: 'pending_approval' } };
    const w = await page({ locale: 'tr' });
    await confirm(w);
    expect(w.get('[data-testid="register-result-verified-pending_approval"]').text()).toContain(tr.login.register.done.pending_approval.body);
    expect(w.find('[data-testid="register-sign-in"]').exists()).toBe(false);
  });

  it('says a link that does not work, and offers the form again', async () => {
    window.history.replaceState(null, '', '/drive/register#verify=spent');
    fx.verifyAnswer = { ok: false, status: 400, data: { error: 'invalid link', reason: 'verify_invalid' } };
    const w = await page();
    await confirm(w);
    const bad = w.get('[data-testid="register-result-invalid"]');
    expect(bad.text()).toContain(en.login.register.verified.invalidTitle);
    expect(bad.text()).toContain(en.login.register.verified.invalidBody);
    await w.get('[data-testid="register-again"]').trigger('click');
    expect(w.find('form#register-form').exists()).toBe(true);
  });
});
