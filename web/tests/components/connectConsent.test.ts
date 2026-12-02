// #370 - the one question an application connecting to filex gets
// (components/ConnectConsent): asked of the server first, drawn with the
// server's names in both languages, Allow and Cancel each sending the browser
// back once, and a refusal said with nothing left that could send anything.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createI18n } from 'vue-i18n';
import { AxiosError, AxiosHeaders } from 'axios';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const h = vi.hoisted(() => ({
  check: vi.fn(),
  allow: vi.fn(),
  clear: vi.fn(),
}));
vi.mock('@/lib/desktopHandoff', async (orig) => ({
  ...(await orig<typeof import('@/lib/desktopHandoff')>()),
  checkConnect: h.check,
  allowConnect: h.allow,
  clearHandoff: h.clear,
}));

import ConnectConsent from '@/components/ConnectConsent.vue';

const REQ = {
  mode: 'connect' as const,
  state: 'st',
  challenge: 'ch',
  redirectUri: 'https://mail.example.com/cb',
  name: 'From the link',
  scope: 'read,write',
};

const ANSWER = {
  host: 'mail.example.com',
  origin: 'https://mail.example.com',
  name: 'Bulwark Mail',
  scope: 'read,write',
  verbs: ['read', 'write'],
  comments: false,
  email: 'me@example.com',
  deny_url: 'https://mail.example.com/cb?error=access_denied&state=st',
};

let assign: ReturnType<typeof vi.fn>;
const realLocation = window.location;

function view(locale: 'en' | 'tr' = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  return mount(ConnectConsent, { props: { request: REQ }, global: { plugins: [i18n] } });
}

beforeEach(() => {
  h.check.mockReset();
  h.allow.mockReset();
  h.clear.mockReset();
  assign = vi.fn();
  Object.defineProperty(window, 'location', { configurable: true, value: { ...realLocation, assign } });
});
afterEach(() => {
  Object.defineProperty(window, 'location', { configurable: true, value: realLocation });
});

describe('the connect question', () => {
  it('asks the server first and draws its names, not the link', async () => {
    h.check.mockResolvedValue(ANSWER);
    const w = view();
    expect(w.find('[data-testid="connect-checking"]').exists()).toBe(true);
    await flushPromises();
    expect(h.check).toHaveBeenCalledWith(REQ);
    expect(w.get('[data-testid="connect-title"]').text()).toBe('Connect Bulwark Mail to filex?');
    const body = w.get('[data-testid="connect-body"]').text();
    expect(body).toBe(
      'Bulwark Mail wants to use your filex account me@example.com. It will be able to see, upload and share your files as you. After you allow it you will go back to mail.example.com.',
    );
    expect(w.text()).not.toContain('From the link');
    expect(w.get('[data-testid="connect-warning"]').text()).toContain('started it from Bulwark Mail just now');
    expect(w.get('[data-testid="connect-allow"]').text()).toBe('Allow');
    expect(w.get('[data-testid="connect-cancel"]').text()).toBe('Cancel');
    w.unmount();
  });

  it('says it in Turkish, and a read-only key promises reading only', async () => {
    h.check.mockResolvedValue({ ...ANSWER, verbs: ['read'], scope: 'read' });
    const w = view('tr');
    await flushPromises();
    expect(w.get('[data-testid="connect-title"]').text()).toBe("Bulwark Mail filex'e bağlansın mı?");
    expect(w.get('[data-testid="connect-body"]').text()).toBe(
      'Bulwark Mail, me@example.com filex hesabınızı kullanmak istiyor. Dosyalarınızı sizin adınıza görebilecek. İzin verdiğinizde mail.example.com adresine döneceksiniz.',
    );
    expect(w.get('[data-testid="connect-allow"]').text()).toBe('İzin ver');
    expect(w.get('[data-testid="connect-cancel"]').text()).toBe('Vazgeç');
    w.unmount();
  });

  it('Allow: one code, the stash spent, then back to the application', async () => {
    h.check.mockResolvedValue(ANSWER);
    h.allow.mockResolvedValue({ code: 'k', email: 'me@example.com', redirect: 'https://mail.example.com/cb?code=k&state=st' });
    const w = view();
    await flushPromises();
    await w.get('[data-testid="connect-allow"]').trigger('click');
    await w.get('[data-testid="connect-allow"]').trigger('click');
    await flushPromises();
    expect(h.allow).toHaveBeenCalledTimes(1);
    expect(h.clear).toHaveBeenCalled();
    expect(assign).toHaveBeenCalledTimes(1);
    expect(assign).toHaveBeenCalledWith('https://mail.example.com/cb?code=k&state=st');
    w.unmount();
  });

  it('Cancel: nothing is minted; back with access_denied', async () => {
    h.check.mockResolvedValue(ANSWER);
    const w = view();
    await flushPromises();
    await w.get('[data-testid="connect-cancel"]').trigger('click');
    expect(h.allow).not.toHaveBeenCalled();
    expect(h.clear).toHaveBeenCalled();
    expect(assign).toHaveBeenCalledWith('https://mail.example.com/cb?error=access_denied&state=st');
    w.unmount();
  });

  it('a refused check says the server words, offers no Allow, and can be dismissed', async () => {
    h.check.mockRejectedValue(new Error('boom'));
    const w = view();
    await flushPromises();
    expect(w.get('[data-testid="connect-error"]').text()).toBe(en.desktop.connect.error);
    expect(w.find('[data-testid="connect-allow"]').exists()).toBe(false);
    expect(w.find('[data-testid="connect-cancel"]').exists()).toBe(false);
    expect(h.clear).toHaveBeenCalled();
    await w.get('[data-testid="connect-dismiss"]').trigger('click');
    expect(w.emitted('dismiss')).toHaveLength(1);
    expect(assign).not.toHaveBeenCalled();
    w.unmount();
  });

  // Secure by default (0.63, the owner's decision on #370): a filex with no
  // trusted return address connects no app. The server refuses the check
  // (403 connect_not_enabled) and the page says ITS sentence - who turns it
  // on, and where - and asks nothing.
  it('a filex that trusts no return address says so in the server words, and asks nothing', async () => {
    const said = 'This filex connects no app with Allow yet: it trusts no return address. An administrator adds mail.example.com under Identity providers → Trusted return addresses, and connecting works from then on.';
    h.check.mockRejectedValue(
      new AxiosError('Request failed with status code 403', 'ERR_BAD_REQUEST', undefined, undefined, {
        status: 403,
        statusText: 'Forbidden',
        headers: {},
        config: { headers: new AxiosHeaders() },
        data: { error: 'connect_not_enabled', message: said, params: { host: 'mail.example.com' } },
      }),
    );
    const w = view();
    await flushPromises();
    expect(w.get('[data-testid="connect-error"]').text()).toBe(said);
    expect(w.find('[data-testid="connect-title"]').exists()).toBe(false);
    expect(w.find('[data-testid="connect-allow"]').exists()).toBe(false);
    expect(h.allow).not.toHaveBeenCalled();
    expect(h.clear).toHaveBeenCalled();
    expect(assign).not.toHaveBeenCalled();
    w.unmount();
  });

  it('a refused Allow is said, and nothing navigates', async () => {
    h.check.mockResolvedValue(ANSWER);
    h.allow.mockRejectedValue(new Error('nope'));
    const w = view();
    await flushPromises();
    await w.get('[data-testid="connect-allow"]').trigger('click');
    await flushPromises();
    expect(w.find('[data-testid="connect-error"]').exists()).toBe(true);
    expect(assign).not.toHaveBeenCalled();
    w.unmount();
  });

  it('an answer that is no web address is never followed', async () => {
    h.check.mockResolvedValue(ANSWER);
    h.allow.mockResolvedValue({ code: 'k', email: '', redirect: 'javascript:alert(1)' });
    const w = view();
    await flushPromises();
    await w.get('[data-testid="connect-allow"]').trigger('click');
    await flushPromises();
    expect(assign).not.toHaveBeenCalled();
    expect(w.find('[data-testid="connect-error"]').exists()).toBe(true);
    w.unmount();
  });
});
