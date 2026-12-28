// The two reset dialogs say what stays open on the account and end it when the
// box is ticked, never by themselves.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';

vi.mock('@/api/users', () => ({
  UsersApi: { resetTwoFactor: vi.fn(), resetPassword: vi.fn(), standingAccess: vi.fn() },
}));

import { UsersApi } from '@/api/users';
import { i18n } from '@/i18n';
import ResetPasswordModal from '@/components/ResetPasswordModal.vue';
import ResetTwoFactorModal from '@/components/ResetTwoFactorModal.vue';

const user = { id: 7, email: 'lost@example.com' };
const box = '[data-testid="user-end-all-access"] input';
const left = '[data-testid="user-access-left"]';

async function open(dialog: typeof ResetPasswordModal | typeof ResetTwoFactorModal) {
  const w = mount(dialog as never, {
    props: { user } as never,
    global: { plugins: [i18n], stubs: { teleport: true } },
  });
  await flushPromises();
  return w;
}

describe('ending all access with a reset', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    i18n.global.locale.value = 'en';
    vi.mocked(UsersApi.resetTwoFactor).mockReset().mockResolvedValue(undefined);
    vi.mocked(UsersApi.resetPassword).mockReset().mockResolvedValue({ new_password: 'fresh' });
    vi.mocked(UsersApi.standingAccess).mockReset().mockResolvedValue({ keys: 2, ssh_keys: 1, s3_keys: 0, nfs_exports: 1 });
  });

  for (const dialog of [ResetPasswordModal, ResetTwoFactorModal]) {
    it('says what stays, with the box not ticked', async () => {
      const w = await open(dialog);
      expect(UsersApi.standingAccess).toHaveBeenCalledWith(7);
      expect(w.get(left).text()).toContain('2 API keys and connected apps, 1 SSH key, 1 NFS export');
      expect(w.get(left).text()).not.toContain('S3');
      expect((w.get(box).element as HTMLInputElement).checked).toBe(false);
    });
  }

  it('still offers the box when the numbers do not come', async () => {
    vi.mocked(UsersApi.standingAccess).mockRejectedValue(new Error('no'));
    const w = await open(ResetPasswordModal);
    expect(w.find(left).exists()).toBe(false);
    expect(w.find(box).exists()).toBe(true);
  });

  it('sends the choice with a new password', async () => {
    const w = await open(ResetPasswordModal);
    await w.get(box).setValue(true);
    await w.findAll('button').find((b) => b.text() === 'Confirm')!.trigger('click');
    await flushPromises();
    expect(UsersApi.resetPassword).toHaveBeenCalledWith(7, true);
    expect(w.get('[data-testid="user-reset-password"]').text()).toBe('fresh');
  });

  it('sends the choice with a two-factor reset', async () => {
    const w = await open(ResetTwoFactorModal);
    await w.get(box).setValue(true);
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(UsersApi.resetTwoFactor).toHaveBeenCalledWith(7, '', true);
  });
});
