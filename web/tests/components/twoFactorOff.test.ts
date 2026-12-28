// GitHub #206 and #207: what each dialog sends when two-factor is turned off.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';

vi.mock('@/api/users', () => ({ UsersApi: { resetTwoFactor: vi.fn() } }));

import { userSettingsApi } from '@brftech/filex-core/src/lib/userSettingsHost';
import { UsersApi } from '@/api/users';
import { useAuthStore } from '@/stores/auth';
import { i18n } from '@/i18n';
import ResetTwoFactorModal from '@/components/ResetTwoFactorModal.vue';

describe('two-factor turned off', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    vi.mocked(UsersApi.resetTwoFactor).mockReset().mockResolvedValue(undefined);
  });

  it('sends the password with the code', async () => {
    const fetched: Array<[string, RequestInit | undefined]> = [];
    const api = userSettingsApi((async (u: string, i?: RequestInit) => {
      fetched.push([u, i]);
      return {};
    }) as never, 'https://files.example/');
    await api.disableTotp('secret', '123456');
    expect(fetched[0][0]).toBe('https://files.example/api/auth/totp/disable');
    expect(JSON.parse(String(fetched[0][1]?.body))).toEqual({ password: 'secret', code: '123456' });
  });

  const open = () =>
    mount(ResetTwoFactorModal, {
      props: { user: { id: 7, email: 'lost@example.com' } },
      global: { plugins: [i18n], stubs: { teleport: true } },
    });

  it('asks the administrator for their own password', async () => {
    const w = open();
    await flushPromises();
    expect(w.text()).toContain('lost@example.com');
    await w.find('input[type="password"]').setValue('mine');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(UsersApi.resetTwoFactor).toHaveBeenCalledWith(7, 'mine', false);
    expect(w.emitted('done')).toEqual([[7]]);
    expect(w.emitted('close')).toHaveLength(1);
  });

  it('stays open when the server refuses', async () => {
    vi.mocked(UsersApi.resetTwoFactor).mockRejectedValue(new Error('no'));
    const w = open();
    await flushPromises();
    await w.find('input[type="password"]').setValue('wrong');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(w.emitted('done')).toBeUndefined();
    expect(w.emitted('close')).toBeUndefined();
  });

  it('does not ask an administrator who signs in through SSO', async () => {
    useAuthStore().user = { id: 1, email: 'a@example.com', has_password: false } as never;
    const w = open();
    await flushPromises();
    expect(w.find('input[type="password"]').exists()).toBe(false);
  });
});
