// The Devices tab - core's DevicesPanel: the filex apps signed in to the
// account, and "Connect a phone" with a QR code.
//
// Pinned here: a phone that scanned gets in only when the person picks its
// number out of three; a wrong pick ends the code and says why; closing or cancelling ends the code; a host that
// holds a key (the desktop app) and an old server get words instead of the
// button; Disconnect takes a second click.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';

import DevicesPanel from '@brftech/filex-core/src/components/DevicesPanel.vue';
import UserSettingsDialog from '@brftech/filex-core/src/components/UserSettingsDialog.vue';
import { connectedApps, userSettingsApi, type UserSettingsHost } from '@brftech/filex-core/src/lib/userSettingsHost';
import type { DevicePairing } from '@brftech/filex-core/src/types/Devices';
import { answerAccountPrefs } from '../helpers/accountPrefs';

answerAccountPrefs();

const pixel = { id: 4, label: 'filex Android - Pixel 8', scopes: 'read,write', source: 'desktop', created_at: '2026-12-24T10:00:00Z', last_used_at: null };

function host(over: { api?: object; capabilities?: object | null; loopback?: boolean } = {}) {
  let answer: DevicePairing = { id: 'p1', state: 'waiting', expires_in: 100 };
  const api = {
    devices: vi.fn(async () => [pixel]),
    disconnectDevice: vi.fn(async () => {}),
    startDevice: vi.fn(async () => ({
      id: 'p1',
      link: 'filex://connect?server=x&ticket=y',
      qr_svg: '<svg data-qr="1"></svg>',
      address: over.loopback ? 'http://localhost:5212' : 'https://files.example.com',
      loopback: over.loopback ?? false,
      expires_in: 120,
    })),
    deviceState: vi.fn(async () => answer),
    allowDevice: vi.fn(async (): Promise<DevicePairing> => ({ id: 'p1', state: 'allowed', name: 'Pixel 8' })),
    cancelDevice: vi.fn(async () => {}),
    ...over.api,
  };
  const h = {
    locale: 'en',
    user: { id: 7, email: 'ayse@example.com', role: 'user' },
    isAdmin: false,
    demoReadOnly: false,
    capabilities: over.capabilities === undefined ? { device_qr: true } : over.capabilities,
    api: {
      updateProfile: vi.fn(),
      changePassword: vi.fn(),
      enrollTotp: vi.fn(),
      verifyTotp: vi.fn(),
      disableTotp: vi.fn(),
      quota: vi.fn(async () => ({ used_bytes: 0, quota_bytes: 0, percent_used: 0, unlimited: true })),
      notificationSettings: vi.fn(async () => null),
      updateNotificationSettings: vi.fn(async () => null),
      ...api,
    },
    setUser: vi.fn(),
    toast: vi.fn(),
    errorText: (_e: unknown, fallback: string) => fallback,
    zone: { get: () => 'UTC', set: vi.fn() },
    mode: { get: () => 'dark' as const, set: vi.fn() },
  } as unknown as UserSettingsHost;
  return { h, api, say: (p: Partial<DevicePairing>) => (answer = { ...answer, ...p }) };
}

async function poll() {
  await vi.advanceTimersByTimeAsync(1600);
  await flushPromises();
}

describe('DevicesPanel', () => {
  beforeEach(() => void vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] }));
  afterEach(() => void vi.useRealTimers());

  it('lets a phone in only when the person picks its number', async () => {
    const { h, api, say } = host();
    const w = mount(DevicesPanel, { props: { host: h }, attachTo: document.body });
    await flushPromises();
    await w.get('[data-testid="devices-connect"]').trigger('click');
    await flushPromises();
    expect(w.get('[data-testid="devices-qr"]').html()).toContain('data-qr="1"');
    expect(w.get('[data-testid="devices-address"]').text()).toContain('https://files.example.com');
    expect(w.find('[data-testid="devices-choices"]').exists()).toBe(false);

    (w.get('[data-testid="devices-cancel"]').element as HTMLElement).focus();
    say({ state: 'claimed', name: 'Pixel 8', choices: ['17', '42', '80'] });
    await poll();
    // The keyboard stays at the step that changed under it.
    expect(document.activeElement).toBe(w.get('[data-testid="devices-pairing"]').element);
    expect(w.find('[data-testid="devices-qr"]').exists()).toBe(false);
    expect(w.get('[data-testid="devices-asks"]').text()).toBe('Pixel 8 wants to connect');
    const group = w.get('[data-testid="devices-choices"]');
    expect(group.attributes('role')).toBe('group');
    expect(document.getElementById(group.attributes('aria-labelledby') ?? '')?.textContent).toContain('Which number');
    expect(group.findAll('button').map((b) => b.text())).toEqual(['17', '42', '80']);
    expect(api.allowDevice).not.toHaveBeenCalled();

    await w.get('[data-testid="devices-choice-42"]').trigger('click');
    await flushPromises();
    expect(api.allowDevice).toHaveBeenCalledWith('p1', '42');

    say({ state: 'connected', token_id: 4 });
    await poll();
    expect(w.get('[data-testid="devices-ended"]').text()).toBe('Pixel 8 is connected.');
    expect(api.devices).toHaveBeenCalledTimes(2);
    const asked = api.deviceState.mock.calls.length;
    await poll();
    expect(api.deviceState).toHaveBeenCalledTimes(asked);
    w.unmount();
    expect(api.cancelDevice).not.toHaveBeenCalled();
  });

  it('ends the code on a wrong number, and says what it means', async () => {
    const { h, api, say } = host({
      api: { allowDevice: vi.fn(async (): Promise<DevicePairing> => ({ id: 'p1', state: 'refused', name: 'Pixel 8', reason: 'wrong_number' })) },
    });
    const w = mount(DevicesPanel, { props: { host: h } });
    await flushPromises();
    await w.get('[data-testid="devices-connect"]').trigger('click');
    await flushPromises();
    say({ state: 'claimed', name: 'Pixel 8', choices: ['17', '42', '80'] });
    await poll();
    await w.get('[data-testid="devices-choice-17"]').trigger('click');
    await flushPromises();
    expect(w.find('[data-testid="devices-choices"]').exists()).toBe(false);
    expect(w.get('[data-testid="devices-ended"]').text()).toBe('The phone was not connected.');
    expect(w.get('[data-testid="devices-wrong"]').text()).toContain('another number');
    expect(w.find('[data-testid="devices-again"]').exists()).toBe(true);
    const asked = api.deviceState.mock.calls.length;
    await poll();
    expect(api.deviceState).toHaveBeenCalledTimes(asked);
    w.unmount();
  });

  it('ends the code on Cancel and when it is closed', async () => {
    const { h, api, say } = host();
    const w = mount(DevicesPanel, { props: { host: h } });
    await flushPromises();
    await w.get('[data-testid="devices-connect"]').trigger('click');
    await flushPromises();
    say({ state: 'claimed', name: 'Somebody', choices: ['11', '12', '13'] });
    await poll();
    await w.get('[data-testid="devices-cancel"]').trigger('click');
    expect(api.cancelDevice).toHaveBeenCalledTimes(1);
    expect(w.find('[data-testid="devices-pairing"]').exists()).toBe(false);

    await w.get('[data-testid="devices-connect"]').trigger('click');
    await flushPromises();
    w.unmount();
    expect(api.cancelDevice).toHaveBeenCalledTimes(2);
  });

  it('offers a new code when one ran out, also when the server forgot it', async () => {
    const { h, api } = host({ api: { deviceState: vi.fn(async () => Promise.reject({ response: { status: 410 } })) } });
    const w = mount(DevicesPanel, { props: { host: h } });
    await flushPromises();
    await w.get('[data-testid="devices-connect"]').trigger('click');
    await flushPromises();
    await poll();
    expect(w.get('[data-testid="devices-ended"]').text()).toBe('The code ran out.');
    await w.get('[data-testid="devices-again"]').trigger('click');
    await flushPromises();
    expect(api.startDevice).toHaveBeenCalledTimes(2);
    expect(w.find('[data-testid="devices-qr"]').exists()).toBe(true);
    w.unmount();
  });

  it('says so when the address is one no phone reaches', async () => {
    const { h } = host({ loopback: true });
    const w = mount(DevicesPanel, { props: { host: h } });
    await flushPromises();
    await w.get('[data-testid="devices-connect"]').trigger('click');
    await flushPromises();
    expect(w.get('[data-testid="devices-loopback"]').text()).toContain('http://localhost:5212');
    w.unmount();
  });

  it('sends a host without a session to the browser, and an old server is named', async () => {
    const key = mount(DevicesPanel, { props: { host: host({ api: { startDevice: undefined } }).h } });
    expect(key.find('[data-testid="devices-connect"]').exists()).toBe(false);
    expect(key.find('[data-testid="devices-in-browser"]').exists()).toBe(true);
    const old = mount(DevicesPanel, { props: { host: host({ capabilities: {} }).h } });
    expect(old.find('[data-testid="devices-old-server"]').exists()).toBe(true);
    expect(old.find('[data-testid="devices-connect"]').exists()).toBe(false);
    // The explorer's own client carries a key: it never offers the button.
    expect(userSettingsApi(vi.fn(), 'https://x').startDevice).toBeUndefined();
    key.unmount();
    old.unmount();
  });

  it('disconnects on the second press', async () => {
    const { h, api } = host();
    const w = mount(DevicesPanel, { props: { host: h }, attachTo: document.body });
    await flushPromises();
    const press = () => w.getComponent({ name: 'DataTable' }).vm.$emit('row-action', 'disconnect', pixel);
    press();
    await flushPromises();
    expect(api.disconnectDevice).not.toHaveBeenCalled();
    const actions = w.getComponent({ name: 'DataTable' }).props('rowActions') as (d: typeof pixel) => { label: string }[];
    expect(actions(pixel)[0].label).toContain('the folders it keeps stop syncing');
    press();
    await flushPromises();
    expect(api.disconnectDevice).toHaveBeenCalledWith(4);
    w.unmount();
  });

  it('lists the apps, not the person\'s other keys', () => {
    expect(connectedApps([pixel, { ...pixel, id: 5, source: '' }, { ...pixel, id: 6, source: 'connect' }]).map((k) => k.id)).toEqual([4]);
    expect(connectedApps(null)).toEqual([]);
  });

  it('is a tab of the settings where the host gives it', async () => {
    const { h } = host();
    const w = mount(UserSettingsDialog, { props: { modelValue: true, host: h, initialSection: 'devices' }, attachTo: document.body });
    await flushPromises();
    expect(document.querySelector('[data-testid="user-settings-tab-devices"]')).not.toBeNull();
    expect(document.querySelector('[data-testid="devices-panel"]')).not.toBeNull();
    w.unmount();
  });
});
