// `?settings=<pane>`: a notification about a new device opens the settings
// dialog on Devices, over the page the person is on.
import { describe, expect, it, vi } from 'vitest';
import { defineComponent, h, ref, type Ref } from 'vue';
import { flushPromises, mount } from '@vue/test-utils';
import { createMemoryHistory, createRouter } from 'vue-router';

vi.mock('@brftech/filex-core/style.css', () => ({}));

import { useSettingsDeepLink } from '@/composables/useSettingsDeepLink';
import { openNotificationTarget } from '@/lib/notificationNav';

async function page(at: string, openKeys?: () => void) {
  const open = ref(false);
  let pane!: Ref<string | undefined>;
  const Page = defineComponent({
    setup() {
      pane = useSettingsDeepLink(open, openKeys);
      return () => h('div');
    },
  });
  const router = createRouter({
    history: createMemoryHistory('/drive/'),
    routes: [
      { path: '/explore', name: 'explore', component: { render: () => null } },
      { path: '/users', name: 'users', component: { render: () => null } },
    ],
  });
  await router.push(at);
  const w = mount(Page, { global: { plugins: [router] } });
  await flushPromises();
  return { open, pane, router, w };
}

describe('useSettingsDeepLink', () => {
  it('opens on the pane the address names, once', async () => {
    const { open, pane, router, w } = await page('/explore?settings=devices#docs/Reports');
    expect(open.value).toBe(true);
    expect(pane.value).toBe('devices');
    expect(router.currentRoute.value.fullPath).toBe('/explore#docs/Reports');
    open.value = false;
    await flushPromises();
    expect(pane.value).toBeUndefined();
    w.unmount();
  });

  it('`?settings=1` opens on the first pane, as before', async () => {
    const { open, pane, w } = await page('/explore?settings=1');
    expect(open.value).toBe(true);
    expect(pane.value).toBeUndefined();
    w.unmount();
  });

  it('`?settings=api-keys` opens the explorer’s keys and not the dialog', async () => {
    const openKeys = vi.fn();
    const { open, router, w } = await page('/explore?settings=api-keys#docs/Reports', openKeys);
    expect(openKeys).toHaveBeenCalledTimes(1);
    expect(open.value).toBe(false);
    expect(router.currentRoute.value.fullPath).toBe('/explore#docs/Reports');
    w.unmount();
  });

  it('a page without the explorer leaves that address to the one that has it', async () => {
    const { open, router, w } = await page('/users');
    await openNotificationTarget(router, { kind: 'settings', id: 'api-keys' });
    await flushPromises();
    expect(open.value).toBe(false);
    expect(router.currentRoute.value.fullPath).toBe('/explore?settings=api-keys');
    w.unmount();
  });

  it('a clicked notice opens it where the person stands', async () => {
    const { open, pane, router, w } = await page('/explore#docs/Reports');
    await openNotificationTarget(router, { kind: 'settings', id: 'devices' });
    await flushPromises();
    expect(open.value).toBe(true);
    expect(pane.value).toBe('devices');
    expect(router.currentRoute.value.hash).toBe('#docs/Reports');
    w.unmount();
  });
});
