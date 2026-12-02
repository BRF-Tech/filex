import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import Login from '@/views/Login.vue';
import { useAuthStore } from '@/stores/auth';
import { useCapabilitiesStore } from '@/stores/capabilities';
import en from '@/locales/en.json';

vi.mock('@/api/captcha', () => ({ CaptchaPublicApi: { config: async () => null } }));
vi.mock('@/api/branding', () => ({ BrandingApi: { get: async () => ({}) } }));
const state = vi.hoisted(() => ({ query: {} as Record<string, unknown>, push: vi.fn(), navigate: vi.fn() }));
vi.mock('vue-router', () => ({ useRoute: () => ({ query: state.query }), useRouter: () => ({ push: state.push }) }));
vi.mock('@/lib/realmHandoff', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/realmHandoff')>()),
  navigateTo: (target: string) => state.navigate(target),
}));

function mountLogin() {
  return mount(Login, { global: {
    plugins: [createI18n({ legacy: false, locale: 'en', messages: { en } })],
    stubs: { LogoMark: true, Input: true, Checkbox: true, RouterLink: true },
  } });
}

const target = '/api/oauth/authorize?request=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';

describe('OAuth login continuation', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    const caps = useCapabilitiesStore();
    caps.loaded = true;
    caps.data = { ...caps.data, auth_drivers: ['local'] };
    state.query = { redirect: target };
    state.push.mockClear();
    state.navigate.mockClear();
    window.history.replaceState({}, '', '/admin/login');
  });
  afterEach(() => window.history.replaceState({}, '', '/'));

  it('leaves the SPA for backend authorization after a password login', async () => {
    vi.spyOn(useAuthStore(), 'login').mockResolvedValue(true);
    const wrapper = mountLogin();
    await flushPromises();
    await wrapper.get('#email').setValue('alex');
    await wrapper.get('#password').setValue('pw');
    await wrapper.get('form').trigger('submit');
    await flushPromises();
    expect(state.navigate).toHaveBeenCalledWith(target);
    expect(state.push).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it('leaves the SPA for the authorization the server moved here after redeeming a handoff', async () => {
    window.location.hash = '#handoff=ticket';
    const moved = '/api/oauth/authorize?request=' + 'fedcba9876543210'.repeat(4);
    const auth = useAuthStore();
    vi.spyOn(auth, 'redeemHandoff').mockImplementation(async () => {
      auth.handoffResume = moved;
      return true;
    });
    const wrapper = mountLogin();
    await flushPromises();
    expect(state.navigate).toHaveBeenCalledWith(moved);
    expect(state.push).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  // ?redirect= named the authorization waiting on the address the person
  // signed in at: its cookie is not this address's, so it is not followed.
  it("does not follow the other address's authorization after a handoff that carried none", async () => {
    window.location.hash = '#handoff=ticket';
    vi.spyOn(useAuthStore(), 'redeemHandoff').mockResolvedValue(true);
    const wrapper = mountLogin();
    await flushPromises();
    expect(state.navigate).not.toHaveBeenCalled();
    expect(state.push).toHaveBeenCalledWith('/');
    wrapper.unmount();
  });

  // #372: a single sign-on another application started with return_to, handed
  // to this address, goes back there - before any resume.
  it('goes back to the return_to a redeemed handoff carried', async () => {
    window.location.hash = '#handoff=ticket';
    const auth = useAuthStore();
    vi.spyOn(auth, 'redeemHandoff').mockImplementation(async () => {
      auth.handoffReturnTo = 'https://portal.example.com/go/mail';
      auth.handoffResume = '/api/oauth/authorize?request=' + 'fedcba9876543210'.repeat(4);
      return true;
    });
    const assign = vi.spyOn(window.location, 'assign').mockImplementation(() => {});
    try {
      const wrapper = mountLogin();
      await flushPromises();
      expect(assign).toHaveBeenCalledWith('https://portal.example.com/go/mail');
      expect(state.navigate).not.toHaveBeenCalled();
      expect(state.push).not.toHaveBeenCalled();
      wrapper.unmount();
    } finally {
      assign.mockRestore();
    }
  });

  it('refuses a resume path the server did not shape', async () => {
    window.location.hash = '#handoff=ticket';
    const auth = useAuthStore();
    vi.spyOn(auth, 'redeemHandoff').mockImplementation(async () => {
      auth.handoffResume = 'https://evil.test/api/oauth/authorize?request=' + '0'.repeat(64);
      return true;
    });
    const wrapper = mountLogin();
    await flushPromises();
    expect(state.navigate).not.toHaveBeenCalled();
    expect(state.push).toHaveBeenCalledWith('/');
    wrapper.unmount();
  });
});
