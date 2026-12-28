// Changing the password in User settings → Security, and the phones and
// computers signed in to the account (core UserSettingsDialog, POST
// /api/auth/password `sign_out_devices`).
//
// Pinned here: the box is ticked when the pane opens and after every change;
// what is ticked is what is sent; the answer says how many devices are out and
// how many keys are not; a server that does not know the field is not reported
// as having done it.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';

import UserSettingsDialog from '@brftech/filex-core/src/components/UserSettingsDialog.vue';
import { userSettingsApi, type UserSettingsHost } from '@brftech/filex-core/src/lib/userSettingsHost';
import type { PasswordChanged } from '@brftech/filex-core/src/types/Devices';
import { answerAccountPrefs } from '../helpers/accountPrefs';

answerAccountPrefs();

const BOX = '[data-testid="user-settings-signout-devices"]';
let w: VueWrapper | undefined;
afterEach(() => {
  w?.unmount();
  w = undefined;
});

async function security(answer: PasswordChanged | undefined, locale = 'en', extra: Partial<UserSettingsHost> = {}) {
  const changePassword = vi.fn(async () => answer);
  const toast = vi.fn();
  const host = {
    locale,
    user: { id: 7, email: 'ayse@example.com', role: 'user' },
    isAdmin: false,
    demoReadOnly: false,
    capabilities: {},
    api: {
      updateProfile: vi.fn(),
      changePassword,
      enrollTotp: vi.fn(),
      verifyTotp: vi.fn(),
      disableTotp: vi.fn(),
      quota: vi.fn(async () => ({ used_bytes: 0, quota_bytes: 0, percent_used: 0, unlimited: true })),
      notificationSettings: vi.fn(async () => null),
      updateNotificationSettings: vi.fn(async () => null),
    },
    setUser: vi.fn(),
    toast,
    errorText: (_e: unknown, fallback: string) => fallback,
    zone: { get: () => 'UTC', set: vi.fn() },
    mode: { get: () => 'dark' as const, set: vi.fn() },
    ...extra,
  } as unknown as UserSettingsHost;
  w = mount(UserSettingsDialog, { props: { modelValue: true, host }, attachTo: document.body });
  await flushPromises();
  await w.get('[data-testid="user-settings-tab-security"]').trigger('click');
  return { pane: w.get('[data-testid="user-settings-security"]'), changePassword, toast };
}

async function change(pane: Awaited<ReturnType<typeof security>>['pane']) {
  const [current, next, again] = pane.findAll('input[type="password"]');
  await current.setValue('old-passw0rd');
  await next.setValue('new-passw0rd');
  await again.setValue('new-passw0rd');
  await pane.get('form').trigger('submit');
  await flushPromises();
}

describe('a changed password and the connected devices', () => {
  it('asks with the box ticked, and says what it ended and what it did not', async () => {
    const { pane, changePassword, toast } = await security({ devices_signed_out: 2, keys_left: 1, ssh_keys_left: 3 });
    expect((pane.get(BOX).element as HTMLInputElement).checked).toBe(true);
    await change(pane);
    expect(changePassword).toHaveBeenCalledWith('old-passw0rd', 'new-passw0rd', true, false);
    expect(toast).toHaveBeenCalledTimes(1);
    expect(toast.mock.calls[0][0]).toBe('success');
    expect(toast.mock.calls[0][1]).toContain('Password changed');
    expect(toast.mock.calls[0][1]).toContain('2 connected devices were signed out.');
    expect(toast.mock.calls[0][1]).toContain('1 API key still works');
    expect(toast.mock.calls[0][1]).toContain('3 SSH keys still work');
  });

  it('leaves them alone when it is unticked, and asks again the next time', async () => {
    const { pane, changePassword, toast } = await security({});
    await pane.get(BOX).setValue(false);
    await change(pane);
    expect(changePassword).toHaveBeenCalledWith('old-passw0rd', 'new-passw0rd', false, false);
    expect(toast).toHaveBeenCalledWith('success', 'Password changed');
    expect((pane.get(BOX).element as HTMLInputElement).checked).toBe(true);
  });

  it('says nothing of devices when there were none', async () => {
    const { pane, toast } = await security({ devices_signed_out: 0, keys_left: 0, ssh_keys_left: 0 });
    await change(pane);
    expect(toast).toHaveBeenCalledWith('success', 'Password changed');
  });

  it('turns push on again in this browser, which the change ended with the others', async () => {
    const reconcile = vi.fn(async () => undefined);
    const webPush = { reconcile, state: vi.fn(async () => null) } as unknown as UserSettingsHost['webPush'];
    const { pane, changePassword, toast } = await security({ devices_signed_out: 0 }, 'en', { webPush });
    expect(reconcile).not.toHaveBeenCalled();
    await change(pane);
    expect(reconcile).toHaveBeenCalledTimes(1);
    expect(reconcile.mock.invocationCallOrder[0]).toBeGreaterThan(changePassword.mock.invocationCallOrder[0]);
    expect(toast).toHaveBeenCalledWith('success', 'Password changed');
  });

  it('does not claim it on a server that does not know the field', async () => {
    const { pane, toast } = await security(undefined);
    await change(pane);
    expect(toast.mock.calls[0][0]).toBe('warn');
    expect(toast.mock.calls[0][1]).toContain('too old');
  });

  it('ends all other access only when it is ticked, and the devices with it', async () => {
    const { pane, changePassword, toast } = await security({
      devices_signed_out: 1,
      access_ended: { keys: 1, ssh_keys: 0, s3_keys: 0, nfs_exports: 0 },
    });
    const all = pane.get('[data-testid="user-settings-end-all-access"]');
    expect((all.element as HTMLInputElement).checked).toBe(false);
    await pane.get(BOX).setValue(false);
    await all.setValue(true);
    await change(pane);
    expect(changePassword).toHaveBeenCalledWith('old-passw0rd', 'new-passw0rd', true, true);
    expect(toast.mock.calls[0][0]).toBe('success');
    expect(toast.mock.calls[0][1]).toContain('were deleted');
    expect((all.element as HTMLInputElement).checked).toBe(false);
  });

  it('does not claim that on a server that only signs devices out', async () => {
    const { pane, toast } = await security({ devices_signed_out: 1, keys_left: 1 });
    await pane.get('[data-testid="user-settings-end-all-access"]').setValue(true);
    await change(pane);
    expect(toast.mock.calls[0][0]).toBe('warn');
  });

  it('asks in Turkish', async () => {
    const { pane } = await security({}, 'tr');
    expect(pane.text()).toContain('Bağlı telefon ve bilgisayarların da oturumunu kapat');
  });
});

describe('userSettingsApi.changePassword', () => {
  it('sends the choice and gives the answer back', async () => {
    const jsonFetch = vi.fn(async () => ({ ok: true, devices_signed_out: 3, keys_left: 0 }));
    const api = userSettingsApi(jsonFetch as never, 'https://files.example.com/');
    expect(await api.changePassword('a', 'b', true)).toMatchObject({ devices_signed_out: 3 });
    const [url, init] = jsonFetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe('https://files.example.com/api/auth/password');
    expect(JSON.parse(String(init.body))).toEqual({ current_password: 'a', new_password: 'b', sign_out_devices: true });
  });
});
