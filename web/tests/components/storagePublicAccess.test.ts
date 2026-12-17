// PR #185 on the panel (the maintainer's decision of 2026-12-16, task #487):
// a storage is public or private. Turning it public asks first, in a dialog
// that says every file becomes readable by anybody and the access rules no
// longer protect reading; while it is public a large warning stays on the
// form; the switch is locked when the server says this caller may not change
// it (`can_set_public_access` false). The SERVER decides; this only draws it.
import { describe, expect, it } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createI18n } from 'vue-i18n';

import StoragePublicAccess from '@/components/StoragePublicAccess.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

// The panel's dialog is a native <dialog> (components/ui/Modal.vue), always
// in the page; "asked" is whether it is open. jsdom has no showModal.
if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function () { this.setAttribute('open', ''); };
  HTMLDialogElement.prototype.close = function () { this.removeAttribute('open'); };
}

/** The confirm dialog, when it is open; null otherwise. */
function openConfirm(): Element | null {
  const body = document.querySelector('[data-testid="storage-public-access-confirm"]');
  return body?.closest('dialog')?.hasAttribute('open') ? body : null;
}

function mountIt(
  props: { modelValue: boolean; locked?: boolean; activeContent?: boolean; activeLocked?: boolean },
  locale: 'en' | 'tr' = 'en',
) {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  return mount(StoragePublicAccess, { props, global: { plugins: [i18n] }, attachTo: document.body });
}

function switchOf(w: ReturnType<typeof mountIt>) {
  return w.get('[data-testid="storage-public-access-switch"] button[role="switch"]');
}

describe('StoragePublicAccess', () => {
  it('asks before turning a storage public, and turns it public only on confirm', async () => {
    const w = mountIt({ modelValue: false });
    expect(document.querySelector('[data-testid="storage-public-access-warning"]')).toBeNull();

    await switchOf(w).trigger('click');
    await flushPromises();
    expect(w.emitted('update:modelValue')).toBeUndefined();
    const dialog = openConfirm();
    expect(dialog).not.toBeNull();
    expect(dialog?.textContent).toContain(en.storages.publicAccess.warningTitle);
    expect(dialog?.textContent).toContain('RBAC');

    (document.querySelector('[data-testid="storage-public-access-cancel"]') as HTMLElement).click();
    await flushPromises();
    expect(w.emitted('update:modelValue')).toBeUndefined();
    expect(openConfirm()).toBeNull();

    await switchOf(w).trigger('click');
    await flushPromises();
    (document.querySelector('[data-testid="storage-public-access-confirm-button"]') as HTMLElement).click();
    await flushPromises();
    expect(w.emitted('update:modelValue')).toEqual([[true]]);
  });

  it('turns a public storage private without a question, and warns while it is public', async () => {
    const w = mountIt({ modelValue: true });
    const warn = document.querySelector('[data-testid="storage-public-access-warning"]');
    expect(warn?.getAttribute('role')).toBe('alert');
    expect(warn?.textContent).toContain(en.storages.publicAccess.warningBody);

    await switchOf(w).trigger('click');
    await flushPromises();
    expect(openConfirm()).toBeNull();
    expect(w.emitted('update:modelValue')).toEqual([[false]]);
  });

  it('is locked when the server says this caller may not change it', async () => {
    const w = mountIt({ modelValue: false, locked: true });
    expect(switchOf(w).attributes('disabled')).toBeDefined();
    expect(w.get('[data-testid="storage-public-access-locked"]').text()).toBe(en.storages.publicAccess.locked);
    await switchOf(w).trigger('click');
    await flushPromises();
    expect(w.emitted('update:modelValue')).toBeUndefined();
    expect(openConfirm()).toBeNull();
  });

  // PR #187 (the maintainer's decision of 2026-12-17, task #506): a public
  // storage's pages and scripts on the S3 address - a second switch, only
  // while the storage is public, off unless turned on, with the one warning
  // every setting that takes a protection away carries, at all times.
  it('offers the pages-on-the-S3-address switch only on a public storage, with its warning', async () => {
    const priv = mountIt({ modelValue: false });
    expect(priv.find('[data-testid="storage-public-active"]').exists()).toBe(false);
    priv.unmount();

    const w = mountIt({ modelValue: true });
    const box = w.get('[data-testid="storage-public-active"]');
    const sw = box.get('button[role="switch"]');
    expect(sw.attributes('aria-checked')).toBe('false');
    const note = box.get('[data-testid="security-off-note"]');
    expect(note.text()).toContain(en.securityOff.note);
    expect(note.text()).toContain(en.storages.publicAccess.activeContentRisk);
    expect(en.storages.publicAccess.activeContentRisk).toContain('same site');

    await sw.trigger('click');
    await flushPromises();
    expect(w.emitted('update:activeContent')).toEqual([[true]]);
    expect(w.emitted('update:modelValue')).toBeUndefined();
  });

  it('turns the switch off with the storage, and never asks to', async () => {
    const w = mountIt({ modelValue: true, activeContent: true });
    await w.get('[data-testid="storage-public-active-switch"] button[role="switch"]').trigger('click');
    await flushPromises();
    expect(w.emitted('update:activeContent')).toEqual([[false]]);

    const v = mountIt({ modelValue: true, activeContent: true });
    await switchOf(v).trigger('click');
    await flushPromises();
    expect(openConfirm()).toBeNull();
    expect(v.emitted('update:modelValue')).toEqual([[false]]);
    expect(v.emitted('update:activeContent')).toEqual([[false]]);
  });

  it('cannot turn it on when the server says this caller may not, but can turn it off', async () => {
    const w = mountIt({ modelValue: true, activeLocked: true });
    const sw = w.get('[data-testid="storage-public-active-switch"] button[role="switch"]');
    expect(sw.attributes('disabled')).toBeDefined();
    expect(w.get('[data-testid="storage-public-active-locked"]').text()).toBe(en.storages.publicAccess.activeContentLocked);
    await sw.trigger('click');
    await flushPromises();
    expect(w.emitted('update:activeContent')).toBeUndefined();

    const on = mountIt({ modelValue: true, activeContent: true, activeLocked: true });
    const onSwitch = on.get('[data-testid="storage-public-active-switch"] button[role="switch"]');
    expect(onSwitch.attributes('disabled')).toBeUndefined();
    await onSwitch.trigger('click');
    await flushPromises();
    expect(on.emitted('update:activeContent')).toEqual([[false]]);
  });

  it('says it in Turkish with Turkish letters', () => {
    mountIt({ modelValue: true }, 'tr');
    const warn = document.querySelector('[data-testid="storage-public-access-warning"]');
    expect(warn?.textContent).toContain('Bu depodaki tüm dosyalar herkese açık');
    expect(warn?.textContent).toContain('erişim kuralları (RBAC)');
    const active = document.querySelector('[data-testid="storage-public-active"]');
    expect(active?.textContent).toContain('S3 adresinde çalıştır');
    expect(active?.textContent).toContain('aynı sitedeyse');
  });
});
