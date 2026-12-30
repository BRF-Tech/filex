// Admin -> Protection -> Damaged file check: what the card says about the
// check's state, what it sends, and where the server's refusal lands.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const sent: Record<string, unknown>[] = [];
let answer: (patch: Record<string, unknown>) => unknown;

vi.mock('@/api/client', () => ({
  extractError: (e: { response?: { data?: { message?: string } } }, f: string) => e?.response?.data?.message ?? f,
  api: {
    get: vi.fn(async () => ({ data: {} })),
    patch: vi.fn(async (_url: string, patch: Record<string, unknown>) => {
      sent.push(patch);
      return { data: answer(patch) };
    }),
  },
}));

import FileCheckCard from '@/components/settings/FileCheckCard.vue';
import type { ProtectionFileCheck } from '@/api/protection';

function check(over: Partial<ProtectionFileCheck> = {}): ProtectionFileCheck {
  return {
    enabled: false,
    mb_per_second: 10,
    mb_per_second_min: 1,
    mb_per_second_max: 1000,
    every_days: 30,
    every_days_min: 1,
    every_days_max: 365,
    running: false,
    files: 0,
    bytes: 0,
    recorded: 0,
    unread: 0,
    skipped: 0,
    left_out: [],
    damaged_total: 0,
    damaged: [],
    ...over,
  };
}

function open(c: ProtectionFileCheck, locale = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  return mount(FileCheckCard, { props: { modelValue: c }, global: { plugins: [i18n] } });
}

describe('the damaged file check card', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    sent.length = 0;
    answer = () => ({ file_check: check() });
  });

  it('is off and has never run on a fresh install, in both languages', () => {
    const w = open(check());
    expect(w.get('[data-testid="file-check-status"]').text()).toBe(en.protection.fileCheck.never);
    expect(w.find('[data-testid="file-check-damaged"]').exists()).toBe(false);
    expect(open(check(), 'tr').text()).toContain('Bozuk dosya denetimi');
  });

  it('says a pass switched off part way is waiting, not running', () => {
    const w = open(check({ started_at: '2026-12-01T10:00:00Z', files: 5 }));
    expect(w.get('[data-testid="file-check-status"]').text()).toBe(en.protection.fileCheck.paused);
  });

  it('names the storages the pass left out', () => {
    expect(open(check()).find('[data-testid="file-check-left-out"]').exists()).toBe(false);
    const w = open(check({ started_at: '2026-12-01T10:00:00Z', unread: 9, left_out: ['disk', 'bucket'] }));
    expect(w.get('[data-testid="file-check-left-out"]').text()).toContain('disk, bucket');
  });

  it('lists the damaged files, and counts all of them rather than the ones sent', () => {
    const w = open(
      check({
        started_at: '2026-12-01T10:00:00Z',
        finished_at: '2026-12-02T10:00:00Z',
        damaged_total: 250,
        damaged: [
          {
            id: 1, storage_id: 1, storage: 'disk', path: '/photos/a.jpg', name: 'a.jpg', size: 100,
            expected: 'aa', found: 'bb', found_at: '2026-12-02T10:00:00Z', checked_at: '2026-12-02T10:00:00Z',
          },
        ],
      }),
    );
    const text = w.get('[data-testid="file-check-damaged"]').text();
    expect(text).toContain('250 damaged files');
    expect(text).toContain('/photos/a.jpg');
    expect(text).toContain('disk');
    expect(w.text()).not.toContain(en.protection.fileCheck.none);
    expect(text).toContain(en.protection.fileCheck.versionNone);
  });

  it('names the version that can be restored, and whether it is the same content', () => {
    const row = {
      storage_id: 1, storage: 'disk', path: '/a', name: 'a', size: 1, expected: 'aa', found: 'bb',
      found_at: '2026-12-02T10:00:00Z', checked_at: '2026-12-02T10:00:00Z',
    };
    const w = open(
      check({
        damaged_total: 2,
        damaged: [
          { ...row, id: 1, version: { version_n: 3, created_at: '2026-12-01T10:00:00Z', same: true } },
          { ...row, id: 2, version: { version_n: 7, created_at: '2026-12-01T10:00:00Z', same: false } },
        ],
      }),
    );
    const text = w.get('[data-testid="file-check-damaged"]').text();
    expect(text).toContain('Version 3');
    expect(text).toContain(en.protection.fileCheck.versionSame);
    expect(text).toContain('Version 7');
    expect(text).toContain(en.protection.fileCheck.versionOlder);
  });

  it('saves both numbers and puts a refusal under the field the server names', async () => {
    answer = () => {
      throw { response: { data: { field: 'file_check_every_days', message: 'Enter a whole number from 1 to 365.' } } };
    };
    const w = open(check());
    await w.get('[data-testid="file-check-form"]').trigger('submit');
    await flushPromises();
    expect(sent).toEqual([{ file_check_mb_per_second: 10, file_check_every_days: 30 }]);
    const said = w.text().split('Enter a whole number from 1 to 365.').length - 1;
    expect(said).toBe(1);
  });
});
