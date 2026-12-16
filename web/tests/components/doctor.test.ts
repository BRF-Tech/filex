import { flushPromises, mount } from '@vue/test-utils';
import { createI18n } from 'vue-i18n';
import { beforeEach, expect, it, vi } from 'vitest';
import { DataTable } from '@brftech/filex-core';
import Checkbox from '@/components/ui/Checkbox.vue';
import Doctor from '@/views/Doctor.vue';
import { api } from '@/api/client';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

vi.mock('@/api/client', () => ({ api: { get: vi.fn(), post: vi.fn() } }));
vi.mock('@/api/screenLang', () => ({ langParam: () => ({ lang: 'en' }) }));

function mountDoctor() {
  const i18n = createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false });
  return mount(Doctor, { global: { plugins: [i18n] } });
}

beforeEach(() => {
  vi.mocked(api.get).mockReset();
  vi.mocked(api.post).mockReset();
});

it('only probes on demand, with a POST, and shows the server report, never raw request errors', async () => {
  const wrapper = mountDoctor();
  // The UI kit's checkbox, not a raw input of the page's own.
  expect(wrapper.findComponent(Checkbox).exists()).toBe(true);
  await wrapper.get('input[type=checkbox]').setValue(true);
  expect(api.post).not.toHaveBeenCalled();
  vi.mocked(api.post).mockResolvedValueOnce({ data: {
    version: '1.0.0', level: 'warning', checks: [
      { code: 'doctor.settings_drift', level: 'warning', message: 'Stored setting wins', subject: 'cache.max_gb' },
      { code: 'doctor.storage_ok', level: 'ok', message: 'Storage passed', subject: '7', name: 'Team files' },
    ],
  } });
  await wrapper.get('button').trigger('click');
  await flushPromises();
  // A run writes to every writable storage: never a GET a prefetch could start.
  expect(api.get).not.toHaveBeenCalled();
  expect(api.post).toHaveBeenCalledWith('/admin/doctor', null, expect.objectContaining({ params: { lang: 'en', offline: true } }));
  expect(wrapper.text()).toContain('Stored setting wins');
  expect(wrapper.text()).toContain('cache.max_gb');
  // A storage by its name, not its id.
  expect(wrapper.text()).toContain('Team files');
  vi.mocked(api.post).mockRejectedValueOnce(new Error('sensitive-placeholder'));
  await wrapper.get('button').trigger('click');
  await flushPromises();
  expect(wrapper.get('[role=alert]').text()).toBe('doctor.failed');
  expect(wrapper.text()).not.toContain('sensitive-placeholder');
  expect(wrapper.text()).not.toContain('Stored setting wins');
  wrapper.unmount();
});

it('says a run is already going on 429, in words of its own', async () => {
  const wrapper = mountDoctor();
  vi.mocked(api.post).mockRejectedValueOnce({ response: { status: 429 } });
  await wrapper.get('button').trigger('click');
  await flushPromises();
  expect(wrapper.get('[role=alert]').text()).toBe('doctor.busy');
  expect(en.doctor.busy).toBeTruthy();
  expect(tr.doctor.busy).toBeTruthy();
  expect(tr.doctor.busy).not.toBe(en.doctor.busy);
  wrapper.unmount();
});

it('sorts the status column by severity, not by its word', async () => {
  const wrapper = mountDoctor();
  vi.mocked(api.post).mockResolvedValueOnce({ data: {
    version: '1.0.0', level: 'error', checks: [
      { code: 'doctor.storage_error', level: 'error', message: 'Broken' },
      { code: 'doctor.apps_ok', level: 'ok', message: 'Fine' },
      { code: 'doctor.storage_skipped', level: 'warning', message: 'Skipped' },
    ],
  } });
  await wrapper.get('button').trigger('click');
  await flushPromises();
  const table = wrapper.findComponent(DataTable);
  const level = (table.props('columns') as Array<{ id: string; sortValue: (r: unknown) => unknown }>)
    .find((c) => c.id === 'level')!;
  const rows = table.props('rows') as Array<{ level: string }>;
  const ranked = [...rows].sort((a, b) => Number(level.sortValue(a)) - Number(level.sortValue(b))).map((r) => r.level);
  expect(ranked).toEqual(['ok', 'warning', 'error']);
  wrapper.unmount();
});
