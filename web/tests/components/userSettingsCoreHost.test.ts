// The user settings dialog as a CORE component — what the desktop app opens.
//
// 2026-09-27, owner: *"Kullanıcı ayarları uygulamanın İÇİNDE açılsın."* The
// dialog lived in web/src bound to the admin app's pinia stores, axios client
// and vue-i18n; it moved into packages/core and takes what it cannot know from
// a `host` (lib/userSettingsHost). What is pinned here:
//
//   1. It runs with NO pinia, NO router, NO vue-i18n — a plain host object,
//      which is all the explorer can hand it.
//   2. A row only some surfaces have is drawn only when the host gives it:
//      the desktop app hands in its language, its click setting and its own
//      notifications (ExplorerConfig.account.settings as an object, task
//      #258), and has no start page, no download of itself and no browser
//      notification API — none of those may appear there.
//   3. The writes go through the host's endpoints and the host's own stores
//      (profile → setUser, appearance → host.mode, bell switches → the
//      notification settings endpoint, whole document).
//   4. It speaks the explorer catalogue: Turkish with Turkish characters.
//
// (The admin app's binding keeps its own, older suite: userSettings.test.ts.)
import { describe, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { flushPromises, mount } from '@vue/test-utils';

import UserSettingsDialog from '@brftech/filex-core/src/components/UserSettingsDialog.vue';
import type { UserSettingsHost, SettingsUser } from '@brftech/filex-core/src/lib/userSettingsHost';
import { WEBHOOK_EVENTS, userEventKey } from '@brftech/filex-core/src/lib/webhookEvents';
import { en as coreEn } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import { answerAccountPrefs } from '../helpers/accountPrefs';
import { ACCOUNT_CHECK_DELAY_MS } from '@brftech/filex-core/src/lib/accountRules';
import { currentPrefs } from '@brftech/filex-core/src/lib/prefs';
import { REMOTE_IMAGES_EVENT, remoteImagesOn } from '@brftech/filex-core/src/lib/remoteImages';

// Picking a theme writes it to the account 400 ms later.
answerAccountPrefs();

function plainHost(extra: Partial<UserSettingsHost> = {}, locale = 'en') {
  let user: SettingsUser = { id: 7, email: 'ayse@example.com', username: 'ayse', display_name: 'Ayşe', role: 'user' };
  const calls = {
    updateProfile: vi.fn(async (patch: Partial<SettingsUser>) => ({ ...user, ...patch })),
    updateNotificationSettings: vi.fn(async (p: { in_app_enabled: boolean; muted_events: string[] }) => p),
    setUser: vi.fn((u: SettingsUser) => {
      user = u;
    }),
    toast: vi.fn(),
    modeSet: vi.fn(),
  };
  const host: UserSettingsHost = {
    locale,
    get user() {
      return user;
    },
    isAdmin: false,
    demoReadOnly: false,
    capabilities: { version: '0.47.0', caller_admin: false },
    api: {
      updateProfile: calls.updateProfile,
      changePassword: vi.fn(async () => {}),
      enrollTotp: vi.fn(async () => ({ secret: 'S', qr_svg: '<svg></svg>' })),
      verifyTotp: vi.fn(async () => {}),
      disableTotp: vi.fn(async () => {}),
      quota: vi.fn(async () => ({ used_bytes: 1024, quota_bytes: 0, percent_used: 0, unlimited: true })),
      // The server's account check (POST /api/auth/account/check): its code
      // and its sentence for what it would refuse.
      checkAccount: vi.fn(async (q: { email?: string }) =>
        q.email !== undefined && q.email !== user.email && !q.email.includes('@')
          ? { email: { error: 'email_invalid', message: `“${q.email}” is not an email address. Write it as name@example.com.` } }
          : {},
      ),
      notificationSettings: vi.fn(async () => ({ in_app_enabled: true, muted_events: ['file.moved'] })),
      updateNotificationSettings: calls.updateNotificationSettings,
    },
    setUser: calls.setUser,
    toast: calls.toast,
    errorText: (e, fb) => (e as Error)?.message || fb,
    zone: { get: () => '', set: vi.fn() },
    mode: { get: () => 'auto', set: calls.modeSet },
    ...extra,
  };
  return { host, calls };
}

function open(host: UserSettingsHost) {
  return mount(UserSettingsDialog, { props: { modelValue: true, host }, attachTo: document.body });
}

describe('the core settings dialog, with only what an explorer can give it', () => {
  it('draws none of the rows only some surfaces have', async () => {
    const { host } = plainHost();
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="user-settings-tab-preferences"]').trigger('click');
    for (const sel of [
      '[data-testid="user-settings-locale"]',
      '[data-testid^="user-settings-start-"]',
      '[data-testid^="user-settings-opentrigger-"]',
      '[data-testid="user-settings-desktop-app"]',
      '[data-testid="user-settings-install-app"]',
    ]) {
      expect(w.find(sel).exists(), sel).toBe(false);
    }
    // …and what every surface has is there.
    expect(w.find('[data-testid="user-settings-timezone"]').exists()).toBe(true);
    expect(w.find('[data-testid="user-settings-appearance"]').exists()).toBe(true);
    expect(w.find('[data-testid="user-settings-density"]').exists()).toBe(true);
    expect(w.find('[data-testid="user-settings-folder-view"]').exists()).toBe(true);
    await w.find('[data-testid="user-settings-tab-notifications"]').trigger('click');
    expect(w.find('[data-testid="user-settings-inapp"]').exists()).toBe(true);
    expect(w.find('[data-testid="user-settings-browser"]').exists(), 'the browser switch').toBe(false);
  });

  it('draws them when the host has them', async () => {
    const { host } = plainHost({
      language: { pick: vi.fn() },
      startPage: { options: ['home', 'files'], get: () => 'home', set: vi.fn() },
      openTrigger: { get: () => 'double', set: vi.fn() },
      browserNotifications: {
        desktopShell: false,
        permission: () => 'default',
        enabled: () => false,
        setEnabled: vi.fn(),
        ask: vi.fn(async () => 'granted' as const),
      },
    });
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="user-settings-tab-preferences"]').trigger('click');
    expect(w.find('[data-testid="user-settings-locale"]').exists()).toBe(true);
    expect(w.findAll('[data-testid^="user-settings-start-"]').length).toBe(2);
    expect(w.findAll('[data-testid^="user-settings-opentrigger-"]').length).toBe(2);
    await w.find('[data-testid="user-settings-tab-notifications"]').trigger('click');
    expect(w.find('[data-testid="user-settings-browser"]').exists()).toBe(true);
  });

  // docs/SSO.md, "Changing an email address": another address is only asked
  // for. Red before: the save said "Profile saved" and the address was the
  // account's at once.
  it('asks for the password beside another address, and shows the address that waits', async () => {
    const { host, calls } = plainHost();
    const verifyEmail = vi.fn(async () => ({ email_change: { email: 'new@example.com', mailed: true } }));
    const cancelEmail = vi.fn(async () => {});
    host.api.verifyEmail = verifyEmail;
    host.api.cancelEmail = cancelEmail;
    calls.updateProfile.mockResolvedValueOnce({ ...host.user, email_change: { email: 'new@example.com', mailed: true } });
    const w = open(host);
    await flushPromises();
    expect(w.find('[data-testid="profile-email-password"]').exists(), 'nothing changed yet').toBe(false);
    await w.find('[data-testid="profile-email"]').setValue('new@example.com');
    await w.find('[data-testid="profile-email-password"]').setValue('my password');
    await w.find('[data-testid="user-settings-save-profile"]').trigger('click');
    await flushPromises();
    expect(calls.updateProfile).toHaveBeenCalledWith(expect.objectContaining({ email: 'new@example.com', current_password: 'my password' }));
    expect((w.find('[data-testid="profile-email"]').element as HTMLInputElement).value, 'the account keeps its address').toBe('ayse@example.com');
    expect(calls.toast).toHaveBeenLastCalledWith('success', coreEn['profile.email.askedLink'].replace('{email}', 'new@example.com'));
    w.unmount();

    // Opened again: what waits, and the two ways on.
    const again = open(host);
    await flushPromises();
    expect(again.find('[data-testid="profile-email-waiting"]').text()).toContain('new@example.com');
    await again.find('[data-testid="profile-email-resend"]').trigger('click');
    await flushPromises();
    expect(verifyEmail).toHaveBeenCalledTimes(1);
    await again.find('[data-testid="profile-email-cancel"]').trigger('click');
    await flushPromises();
    expect(cancelEmail).toHaveBeenCalledTimes(1);
    expect(calls.setUser).toHaveBeenLastCalledWith(expect.objectContaining({ email_change: null }));
    again.unmount();
  });

  it('says a wrong password under its own box', async () => {
    const { host, calls } = plainHost();
    calls.updateProfile.mockRejectedValueOnce({
      response: { data: { error: 'password_wrong', field: 'current_password', message: 'That password is not right.' } },
    });
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="profile-email"]').setValue('new@example.com');
    await w.find('[data-testid="profile-email-password"]').setValue('nope');
    await w.find('[data-testid="user-settings-save-profile"]').trigger('click');
    await flushPromises();
    expect(w.find('[data-testid="profile-email-password-error"]').text()).toBe('That password is not right.');
    expect(calls.setUser).not.toHaveBeenCalled();
    w.unmount();
  });

  // An administrator's own address asks for the password too.
  it('asks an administrator for the password beside another address', async () => {
    const { host } = plainHost({ isAdmin: true });
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="profile-email"]').setValue('new@example.com');
    expect(w.find('[data-testid="profile-email-password"]').exists()).toBe(true);
    w.unmount();
  });

  it('says every refusal: the missing password at its box by the reason, one about an unknown field aloud', async () => {
    const { host, calls } = plainHost();
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="profile-email"]').setValue('new@example.com');
    // Core's own client carries the body as text, the admin app's as data.
    calls.updateProfile.mockRejectedValueOnce({
      message: 'HTTP 403',
      detail: JSON.stringify({ error: 'password_required', reason: 'password_required', message: 'Enter your current password.' }),
    });
    await w.find('[data-testid="user-settings-save-profile"]').trigger('click');
    await flushPromises();
    expect(w.find('[data-testid="profile-email-password-error"]').text()).toBe('Enter your current password.');
    expect(calls.toast).not.toHaveBeenCalled();

    for (const body of [
      { response: { data: { error: 'something', field: 'something_new', message: 'Not like this.' } } },
      { response: { data: { error: 'session_required', reason: 'session_required', message: 'Not like this.' } } },
      // A body longer than core's client keeps in `detail`.
      { detail: '{"error":"session_required","message":"Not like', server: 'Not like this.', reason: 'session_required' },
    ]) {
      calls.toast.mockClear();
      calls.updateProfile.mockRejectedValueOnce({ message: 'HTTP 403', ...body });
      await w.find('[data-testid="user-settings-save-profile"]').trigger('click');
      await flushPromises();
      expect(calls.toast).toHaveBeenCalledWith('error', expect.stringContaining('Not like this.'));
    }
    w.unmount();
  });

  // A paired app goes through a key, and the server confirms an address only
  // for a person signed in to it.
  it('sends a person who goes through a key to the browser to confirm an address', async () => {
    const { host } = plainHost({ capabilities: { version: '0.75.0', caller_session: false } });
    host.api.verifyEmail = vi.fn(async () => ({ email_change: { email: 'ayse@example.com', mailed: true } }));
    host.api.cancelEmail = vi.fn(async () => {});
    host.setUser({ ...host.user, email_change: { email: 'new@example.com', mailed: true } });
    const w = open(host);
    await flushPromises();
    expect(w.find('[data-testid="profile-email-resend"]').exists()).toBe(false);
    expect(w.find('[data-testid="profile-email-in-browser"]').text()).toBe(coreEn['profile.email.inBrowser']);
    expect(w.find('[data-testid="profile-email-cancel"]').exists(), 'taking it back works with a key').toBe(true);
    w.unmount();

    const { host: signedIn } = plainHost({ capabilities: { version: '0.75.0', caller_session: true } });
    signedIn.api.verifyEmail = vi.fn(async () => ({ email_change: { email: 'ayse@example.com', mailed: true } }));
    signedIn.setUser({ ...signedIn.user, email_unconfirmed: true });
    const web = open(signedIn);
    await flushPromises();
    expect(web.find('[data-testid="profile-email-resend"]').exists()).toBe(true);
    expect(web.find('[data-testid="profile-email-in-browser"]').exists()).toBe(false);
    web.unmount();
  });

  it('offers to confirm an address nobody confirmed, and says when an administrator decides', async () => {
    const { host } = plainHost({}, 'tr');
    host.api.verifyEmail = vi.fn(async () => ({ email_change: { email: 'ayse@example.com', mailed: true } }));
    host.api.cancelEmail = vi.fn(async () => {});
    host.setUser({ ...host.user, email_unconfirmed: true });
    const w = open(host);
    await flushPromises();
    expect(w.find('[data-testid="profile-email-waiting"]').text()).toContain(
      tr['profile.email.ownUnconfirmed']!.replace('{email}', 'ayse@example.com'),
    );
    expect(w.find('[data-testid="profile-email-resend"]').text()).toBe(tr['profile.email.verify']);
    expect(w.find('[data-testid="profile-email-cancel"]').exists(), 'nothing to take back').toBe(false);
    w.unmount();

    host.setUser({ ...host.user, email_unconfirmed: false, email_change: { email: 'new@example.com', mailed: false } });
    const waits = open(host);
    await flushPromises();
    expect(waits.find('[data-testid="profile-email-waiting"]').text()).toContain(
      tr['profile.email.waitsForAdmin']!.replace('{email}', 'new@example.com'),
    );
    expect(waits.find('[data-testid="profile-email-resend"]').exists(), 'no mail server: no link to send').toBe(false);
    expect(waits.find('[data-testid="profile-email-cancel"]').exists()).toBe(true);
    waits.unmount();
  });

  it('a profile save goes through the host and hands the answer back', async () => {
    const { host, calls } = plainHost();
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="profile-username"]').setValue('ayse.k');
    await w.find('[data-testid="user-settings-save-profile"]').trigger('click');
    await flushPromises();
    expect(calls.updateProfile).toHaveBeenCalledWith(
      expect.objectContaining({ username: 'ayse.k', email: 'ayse@example.com', display_name: 'Ayşe' }),
    );
    expect(calls.setUser).toHaveBeenCalledWith(expect.objectContaining({ username: 'ayse.k' }));
    expect(calls.toast).toHaveBeenCalledWith('success', expect.any(String));
  });

  // ⚠ 0.54 (#209, B15/A12): the words are the SERVER's, asked while typing;
  // the explorer catalogue keeps no copy of them.
  it('a problem under the box stops the save — in the server’s words', async () => {
    const { host, calls } = plainHost();
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="profile-email"]').setValue('bu-bir-eposta-degil');
    await new Promise((r) => setTimeout(r, ACCOUNT_CHECK_DELAY_MS + 50));
    await flushPromises();
    const err = w.find('[data-testid="profile-email-error"]');
    expect(err.text()).toBe('“bu-bir-eposta-degil” is not an email address. Write it as name@example.com.');
    expect(w.find('[data-testid="user-settings-save-profile"]').attributes('disabled')).toBeDefined();
    expect(calls.updateProfile).not.toHaveBeenCalled();
  });

  it('the mode and the bell switches go where the host keeps them', async () => {
    const { host, calls } = plainHost();
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="user-settings-tab-preferences"]').trigger('click');
    await w.find('[data-testid="user-settings-theme-dark"]').trigger('click');
    expect(calls.modeSet).toHaveBeenCalledWith('dark');

    await w.find('[data-testid="user-settings-tab-notifications"]').trigger('click');
    await w.find('[data-testid="user-settings-inapp"]').trigger('click');
    await flushPromises();
    // The WHOLE document: the mute the person already had travels with it.
    expect(calls.updateNotificationSettings).toHaveBeenCalledWith({ in_app_enabled: false, muted_events: ['file.moved'] });
  });

  it('speaks Turkish with Turkish characters', async () => {
    const { host } = plainHost({}, 'tr');
    const w = open(host);
    await flushPromises();
    const rail = w.findAll('[data-testid^="user-settings-tab-"]').map((b) => b.text());
    expect(rail.slice(0, 4)).toEqual([
      tr['userSettings.tabs.profile'],
      tr['userSettings.tabs.preferences'],
      tr['userSettings.tabs.notifications'],
      tr['userSettings.tabs.security'],
    ]);
    expect(w.text()).toContain('Kullanıcı ayarları');
    expect(w.text()).not.toMatch(/Kullanici|Guvenlik|Bildirimler olmadan/);
  });
});

// The two encryption request switches, as the explorer's own host draws them.
// Whether they can happen, and whether THIS caller could change that, is the
// server's answer (`capabilities.event_off`, #211 audit B16; the rule - the
// approval policy, a new request only for administrator accounts, the role and
// not `caller_admin` - is backend capabilities_rules.go eventsOff, tested in
// Go). The host's `isAdmin` decides nothing here any more.
describe('the encryption request switches, in the explorer’s host', () => {
  const VERSION = '0.49.0';
  const CREATED = 'e2e.request_created';
  const DECIDED = 'e2e.request_decided';
  const SAID_TR = 'Yalnız şifreleme politikası onay istediğinde.';

  async function notifications(extra: Partial<UserSettingsHost>, locale = 'en') {
    const { host } = plainHost(extra, locale);
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="user-settings-tab-notifications"]').trigger('click');
    return w;
  }
  const sw = (w: VueWrapper, ev: string) => w.find(`[data-testid="user-settings-event-${ev}"]`);

  it('offers both, switchable, when the server lists neither', async () => {
    const w = await notifications({ isAdmin: false, capabilities: { version: VERSION, event_off: {} } });
    for (const ev of [CREATED, DECIDED]) {
      expect(sw(w, ev).exists(), `${ev} offered`).toBe(true);
      expect(sw(w, ev).attributes('disabled'), `${ev} switchable`).toBeUndefined();
    }
  });

  it('greys what the caller could switch on, with the server’s sentence in the reader’s language', async () => {
    const said = { reason: 'e2e_approval', fixable: true, text: SAID_TR };
    const w = await notifications(
      { isAdmin: false, capabilities: { version: VERSION, event_off: { [CREATED]: said, [DECIDED]: said } } },
      'tr',
    );
    for (const ev of [CREATED, DECIDED]) {
      expect(sw(w, ev).attributes('disabled'), `${ev} cannot be switched`).toBeDefined();
      expect(w.find(`[data-testid="user-settings-event-off-${ev}"]`).text()).toBe(SAID_TR);
    }
  });

  it('does not offer what the caller cannot change, whatever the host says of the account', async () => {
    const w = await notifications({
      isAdmin: true,
      capabilities: {
        version: VERSION,
        event_off: { [CREATED]: { reason: 'e2e_approval', fixable: false, text: SAID_TR } },
      },
    });
    expect(sw(w, CREATED).exists()).toBe(false);
    expect(sw(w, DECIDED).exists()).toBe(true);
  });
});

// Every switch the dialog offers has a NAME — a sentence, never the key it is
// looked up by. ⚠ `e2e.password_changed` drew
// `userSettings.notifications.events.e2e_password_changed` in the explorer and
// the desktop app from v0.48.0 on: its label lived in the admin app's JSON
// only. This reads what a person sees; webhooks/eventCatalog names which table
// lacks a label.
describe('every switch the dialog offers has a name', () => {
  it.each(['en', 'tr'] as const)('in %s: no event is drawn as its raw key', async (locale) => {
    // A host that makes every event possible, so none is left out of the
    // list: the supertenant's administrator, every service on, and a tenant
    // whose policy asks for approval.
    const { host } = plainHost(
      {
        isAdmin: true,
        capabilities: {
          version: '0.49.0',
          caller_admin: true,
          antivirus: true,
          e2e_escrow: { enabled: true },
          app_plugins: { enabled: true },
          e2e_policy: { available: true, policy: 'approval' },
        },
      },
      locale,
    );
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="user-settings-tab-notifications"]').trigger('click');
    const table = locale === 'en' ? coreEn : tr;

    const drawn: Record<string, string> = {};
    for (const ev of WEBHOOK_EVENTS) {
      const sw = w.find(`[data-testid="user-settings-event-${ev}"]`);
      expect(sw.exists(), `${ev} is offered`).toBe(true);
      drawn[ev] = sw.element.closest('.fx-us__switch-row')?.querySelector('.fx-us__event-label')?.textContent?.trim() ?? '';
    }
    const raw = WEBHOOK_EVENTS.filter((ev) => !drawn[ev] || drawn[ev].includes('userSettings.') || drawn[ev] === userEventKey(ev));
    expect(raw, `drawn as a raw key or not at all: ${raw.join(', ')}`).toEqual([]);
    // …and each says what the explorer's catalogue says.
    for (const ev of WEBHOOK_EVENTS) expect(drawn[ev], ev).toBe(table[userEventKey(ev)]);
  });
});

/* ⚠ Measured in the desktop window AND on the web page the day the dialog
   moved: its root also carries `.fe` (for the palette), and base.css's `.fe`
   (display:flex, height:100%, a border) is written AFTER the dialog's rules in
   the package's one stylesheet. At equal weight it won — the rail stretched
   across the top with the pane under it. While the dialog lived in web/src,
   its stylesheet loaded after core's and nobody saw the tie. happy-dom does
   not lay out, so the rules themselves are held here. */
describe('the dialog’s own layout outweighs the explorer’s .fe', () => {
  const root = path.resolve(__dirname, '../../../packages/core/src');
  const css = readFileSync(path.join(root, 'components/UserSettingsDialog.vue'), 'utf8').split('<style>')[1] ?? '';

  it('base.css still makes .fe a flex column — the rule the dialog has to beat', () => {
    const base = readFileSync(path.join(root, 'styles/base.css'), 'utf8');
    expect(base).toMatch(/\n\.fe \{[^}]*display: flex;/);
  });

  it('the grid is declared on .fe.fx-us, never on a bare .fx-us', () => {
    expect(css).toMatch(/\n\.fe\.fx-us \{[^}]*display: grid;/);
    expect(css, 'a bare .fx-us rule ties with .fe and loses').not.toMatch(/(^|\n)\s*\.fx-us \{/);
  });

  it('the phone layout overrides the same selector', () => {
    const phone = css.split('@media (max-width: 640px)')[1] ?? '';
    expect(phone).toMatch(/\.fe\.fx-us \{[^}]*grid-template-columns/);
  });

  /* The desktop window styles every <button> (content centred) and every <h2>
     (an upper-case caption) on its own settings screen; the dialog lives in
     the same document. */
  it('a host’s button and heading rules do not reshape the rail or the title', () => {
    expect(css).toMatch(/\n\.fx-us__rail-item \{[^}]*justify-content: flex-start;/);
    expect(css).toMatch(/\n\.fx-us__title \{[^}]*text-transform: none;/);
  });
});

/* Owner, 2026-09-27: the desktop app's title bar works ALWAYS — with this
   dialog open too. It was a native <dialog> opened with showModal(): the
   browser's top layer, above every z-index, and the rest of the page inert,
   so the frameless window's minimise / maximise / close (page content) lay
   under its backdrop and their first click closed the dialog. It is core's
   Modal now (bare); what the native element gave for free is held here. */
describe('the settings dialog is a dialog in the page, not in the top layer', () => {
  it('draws no native <dialog>; the card is role=dialog, aria-modal, named by its own heading', async () => {
    const { host } = plainHost();
    open(host);
    await flushPromises();
    expect(document.querySelector('dialog'), 'a native <dialog> goes to the top layer').toBeNull();
    const card = document.querySelector('[role="dialog"]')!;
    expect(card.getAttribute('aria-modal')).toBe('true');
    const heading = document.getElementById(card.getAttribute('aria-labelledby') ?? '');
    expect(heading).toBe(document.querySelector('.fx-us__title'));
    expect(card.querySelector('[data-testid="user-settings-dialog"]')).not.toBeNull();
  });

  it('Escape closes it, and so does a click that starts and ends outside it', async () => {
    const { host } = plainHost();
    const w = open(host);
    await flushPromises();
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    expect(w.emitted('update:modelValue')?.[0]).toEqual([false]);
    const backdrop = document.querySelector('.fe-modal__backdrop')!;
    backdrop.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }));
    backdrop.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    expect(w.emitted('update:modelValue')?.[1]).toEqual([false]);
    // …and a click inside is not one of those.
    const inside = document.querySelector('.fx-us__head')!;
    inside.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }));
    inside.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    expect(w.emitted('update:modelValue')).toHaveLength(2);
  });

  it('takes the focus, and gives it back to whoever opened it', async () => {
    const opener = document.createElement('button');
    document.body.appendChild(opener);
    opener.focus();
    const { host } = plainHost();
    const w = open(host);
    await flushPromises();
    await new Promise((r) => setTimeout(r, 60));
    expect(document.querySelector('[role="dialog"]')!.contains(document.activeElement)).toBe(true);
    await w.setProps({ modelValue: false });
    await flushPromises();
    expect(document.activeElement).toBe(opener);
  });
});

/* ── installing the web app on a phone (#190) ─────────────────────────────
 *
 * ⚠⚠ A phone had no install row: the downloads group is the desktop app's,
 * drawn only for a PC (`desktopApp.platform` is null on a phone), and the
 * reminder that does offer the web app was closed for good or never drawn.
 * The host's `installApp` row is where the offer stays. */
describe('the web app’s install row, when the host has one', () => {
  async function preferences(installApp: UserSettingsHost['installApp'], extra: Partial<UserSettingsHost> = {}, locale = 'en') {
    const { host } = plainHost({ installApp, ...extra }, locale);
    const w = open(host);
    await flushPromises();
    await w.find('[data-testid="user-settings-tab-preferences"]').trigger('click');
    return w;
  }

  it('a browser that offered an install: one button opens its dialog', async () => {
    const install = vi.fn(async () => 'accepted' as const);
    const w = await preferences({ state: 'prompt', install });
    const row = w.find('[data-testid="user-settings-install-app"]');
    expect(row.exists()).toBe(true);
    expect(row.attributes('data-state')).toBe('prompt');
    await w.find('[data-testid="user-settings-install-app-button"]').trigger('click');
    await flushPromises();
    expect(install).toHaveBeenCalledTimes(1);
  });

  it('an iPhone: the Share sheet, in words, and no button', async () => {
    const w = await preferences({ state: 'ios', install: vi.fn() });
    expect(w.find('[data-testid="user-settings-install-app-ios"]').text()).toBe(coreEn['install.iosInstructions']);
    expect(w.find('[data-testid="user-settings-install-app-button"]').exists()).toBe(false);
  });

  it('a phone whose browser has not offered one: its own menu', async () => {
    const w = await preferences({ state: 'menu', install: vi.fn() });
    expect(w.find('[data-testid="user-settings-install-app-menu"]').text()).toBe(coreEn['install.menuInstructions']);
  });

  it('nothing to offer (a PC, the installed app): no row', async () => {
    const w = await preferences({ state: null, install: vi.fn() });
    expect(w.find('[data-testid="user-settings-install-app"]').exists()).toBe(false);
  });

  it('speaks Turkish with Turkish characters', async () => {
    const w = await preferences({ state: 'ios', install: vi.fn() }, {}, 'tr');
    const row = w.find('[data-testid="user-settings-install-app"]');
    expect(row.text()).toContain(tr['userSettings.prefs.installApp']);
    expect(row.text()).toContain('Ana Ekrana Ekle');
  });

  it('an iPhone’s browser tab is told where its notifications are: the Home Screen app', async () => {
    const w = await preferences(
      { state: 'ios', install: vi.fn() },
      {
        browserNotifications: {
          desktopShell: false,
          permission: () => 'unsupported',
          enabled: () => false,
          setEnabled: vi.fn(),
          ask: vi.fn(async () => 'unsupported' as const),
        },
      },
    );
    await w.find('[data-testid="user-settings-tab-notifications"]').trigger('click');
    expect(w.find('[data-testid="user-settings-browser-ios"]').text()).toBe(
      'On an iPhone or iPad, notifications work in filex added to the Home Screen (iOS 16.4 or later), not in a browser tab.',
    );
  });

  // #219: the installed app wears the installation's name (spa_brand.go writes
  // it into the manifest), so the row that offers it says that name. It said
  // "Put filex on this device's home screen" on an instance whose home screen
  // icon was going to read "BRF Teknoloji".
  it('names the app the installation is called, and filex where it is called nothing', async () => {
    const lead = (w: Awaited<ReturnType<typeof preferences>>) => w.find('[data-testid="user-settings-install-app"] .fx-us__readout').text();

    let w = await preferences({ state: 'prompt', install: vi.fn() }, { brandName: 'BRF Teknoloji' });
    expect(lead(w)).toBe("Put BRF Teknoloji on this device's home screen: it opens in a window of its own, like an app.");
    w.unmount();

    w = await preferences({ state: 'prompt', install: vi.fn() });
    expect(lead(w)).toBe("Put filex on this device's home screen: it opens in a window of its own, like an app.");
    w.unmount();

    w = await preferences({ state: 'ios', install: vi.fn() }, { brandName: 'BRF Teknoloji' }, 'tr');
    expect(lead(w)).toBe('Bu cihazın ana ekranına ekleyin: BRF Teknoloji bir uygulama gibi kendi penceresinde açılır.');
    w.unmount();

    w = await preferences(
      { state: 'ios', install: vi.fn() },
      {
        brandName: 'BRF Teknoloji',
        browserNotifications: {
          desktopShell: false,
          permission: () => 'unsupported',
          enabled: () => false,
          setEnabled: vi.fn(),
          ask: vi.fn(async () => 'unsupported' as const),
        },
      },
    );
    await w.find('[data-testid="user-settings-tab-notifications"]').trigger('click');
    expect(w.find('[data-testid="user-settings-browser-ios"]').text()).toContain('work in BRF Teknoloji added to the Home Screen');
    w.unmount();
  });
});

// Task #258 (the owner's grouping of 2026-10-15): Preferences and
// Notifications each say WHERE their rows are saved - the account's, the same
// wherever the person signs in, and this device's. A row sits in the part
// that tells the truth about its store.
describe('Account and This device', () => {
  async function pane(extra: Partial<UserSettingsHost>, tab: 'preferences' | 'notifications', locale = 'en') {
    const { host } = plainHost(extra, locale);
    const w = open(host);
    await flushPromises();
    await w.find(`[data-testid="user-settings-tab-${tab}"]`).trigger('click');
    return w;
  }
  const inPart = (w: ReturnType<typeof open>, part: string, sel: string) =>
    w.find(`[data-testid="${part}"]`).find(sel).exists();

  it('Preferences: the account keeps the language, the time zone, the look, the folder view, the default apps and the quota', async () => {
    const w = await pane(
      { language: { pick: vi.fn() }, openTrigger: { get: () => 'double', set: vi.fn() }, startPage: { options: ['home'], get: () => 'home', set: vi.fn() } },
      'preferences',
    );
    for (const sel of ['user-settings-locale', 'user-settings-timezone', 'user-settings-appearance', 'user-settings-density', 'user-settings-folder-view', 'user-settings-apps', 'user-settings-quota']) {
      expect(inPart(w, 'user-settings-prefs-account', `[data-testid="${sel}"]`), sel).toBe(true);
    }
    // ...and this device the start page, the click, the keyboard shortcuts.
    for (const sel of ['user-settings-start-home', 'user-settings-opentrigger-double', 'user-settings-shortcuts']) {
      expect(inPart(w, 'user-settings-prefs-device', `[data-testid="${sel}"]`), sel).toBe(true);
      expect(inPart(w, 'user-settings-prefs-account', `[data-testid="${sel}"]`), sel).toBe(false);
    }
    const heads = w.findAll('.fx-us__part-title').map((h) => h.text());
    expect(heads).toEqual([coreEn['userSettings.scope.account'], coreEn['userSettings.scope.device']]);
    w.unmount();
  });

  it('Notifications: My account keeps the bell and what it tells; This device is drawn only with a row of its own', async () => {
    let w = await pane({}, 'notifications');
    expect(inPart(w, 'user-settings-notify-account', '[data-testid="user-settings-inapp"]')).toBe(true);
    expect(w.find('[data-testid="user-settings-notify-device"]').exists()).toBe(false);
    w.unmount();

    const setEnabled = vi.fn();
    w = await pane({ deviceNotifications: { enabled: () => true, setEnabled } }, 'notifications');
    expect(inPart(w, 'user-settings-notify-device', '[data-testid="user-settings-device-notify"]')).toBe(true);
    expect(w.find('[data-testid="user-settings-device-notify"]').attributes('aria-checked')).toBe('true');
    await w.find('[data-testid="user-settings-device-notify"]').trigger('click');
    expect(setEnabled).toHaveBeenCalledWith(false);
    expect(w.find('[data-testid="user-settings-device-notify"]').attributes('aria-checked')).toBe('false');
    w.unmount();
  });

  it('says the parts in Turkish: Hesap, Bu cihaz, Hesabım, Düzenle…', async () => {
    let w = await pane({}, 'preferences', 'tr');
    expect(w.findAll('.fx-us__part-title').map((h) => h.text())).toEqual(['Hesap', 'Bu cihaz']);
    expect(w.find('[data-testid="user-settings-shortcuts-edit"]').text()).toBe('Düzenle…');
    w.unmount();
    w = await pane({ deviceNotifications: { enabled: () => false, setEnabled: vi.fn() } }, 'notifications', 'tr');
    expect(w.findAll('.fx-us__part-title').map((h) => h.text())).toEqual(['Hesabım', 'Bu cihaz']);
    expect(w.text()).toContain(tr['userSettings.notifications.device']);
    w.unmount();
  });

  it('the account keeps "Load remote images in previews": a switch, off until the person turns it on', async () => {
    const heard: unknown[] = [];
    const listen = (e: Event) => heard.push((e as CustomEvent).detail);
    window.addEventListener(REMOTE_IMAGES_EVENT, listen);
    try {
      const w = await pane({}, 'preferences');
      const row = w.find('[data-testid="user-settings-prefs-account"] [data-testid="user-settings-remote-images-row"]');
      expect(row.exists()).toBe(true);
      expect(row.text()).toContain(coreEn['userSettings.prefs.remoteImages']);
      expect(row.text()).toContain(coreEn['userSettings.prefs.remoteImagesHint']);
      const sw = w.find('[data-testid="user-settings-remote-images"]');
      expect(sw.attributes('role')).toBe('switch');
      expect(sw.attributes('aria-checked')).toBe('false');
      expect(sw.attributes('aria-label')).toBe(coreEn['userSettings.prefs.remoteImages']);
      expect(row.find('select').exists()).toBe(false);
      await sw.trigger('click');
      expect(sw.attributes('aria-checked')).toBe('true');
      expect(currentPrefs().remoteImages).toBe('on');
      expect(remoteImagesOn()).toBe(true);
      await sw.trigger('click');
      expect(currentPrefs().remoteImages).toBe('');
      expect(remoteImagesOn()).toBe(false);
      expect(heard).toEqual([true, false]);
      w.unmount();
    } finally {
      window.removeEventListener(REMOTE_IMAGES_EVENT, listen);
    }
    const t = await pane({}, 'preferences', 'tr');
    expect(t.find('[data-testid="user-settings-remote-images-row"]').text()).toContain('Önizlemelerde uzak görselleri yükle');
    t.unmount();
  });

  it('the account keeps "Open folders while dragging" (#230): off or one of three waits, the middle one by default', async () => {
    const w = await pane({}, 'preferences');
    const field = w.find('[data-testid="user-settings-prefs-account"] [data-testid="user-settings-springload"]');
    expect(field.exists()).toBe(true);
    expect(field.text()).toContain(coreEn['userSettings.prefs.springLoad']);
    expect(field.text()).toContain(coreEn['userSettings.prefs.springLoadHint']);
    expect(field.find('select').exists()).toBe(false);
    const seg = (o: string) => w.find(`[data-testid="user-settings-springload-${o}"]`);
    expect(['off', 'short', 'normal', 'long'].map((o) => seg(o).text())).toEqual([
      coreEn['userSettings.prefs.springLoad_off'],
      coreEn['userSettings.prefs.springLoad_short'],
      coreEn['userSettings.prefs.springLoad_normal'],
      coreEn['userSettings.prefs.springLoad_long'],
    ]);
    expect(seg('normal').attributes('aria-pressed')).toBe('true');
    await seg('off').trigger('click');
    expect(seg('off').attributes('aria-pressed')).toBe('true');
    expect(currentPrefs().springLoad).toBe('off');
    await seg('long').trigger('click');
    expect(currentPrefs().springLoad).toBe('long');
    // The default is stored as nothing, like every other preference's.
    await seg('normal').trigger('click');
    expect(currentPrefs().springLoad ?? '').toBe('');
    w.unmount();
    const t = await pane({}, 'preferences', 'tr');
    expect(t.find('[data-testid="user-settings-springload"]').text()).toContain('Sürüklerken klasörleri aç');
    t.unmount();
  });

  it('Edit… opens the keyboard shortcuts over the dialog; Escape closes that one first', async () => {
    const w = await pane({}, 'preferences');
    await w.find('[data-testid="user-settings-shortcuts-edit"]').trigger('click');
    await flushPromises();
    const titles = () => [...document.querySelectorAll('.fe-modal__backdrop')].map((b) => b.textContent ?? '');
    expect(titles().some((x) => x.includes(coreEn['shortcuts.settings.title']))).toBe(true);
    // The modal stack: Escape belongs to the one on top.
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    await flushPromises();
    expect(titles().some((x) => x.includes(coreEn['shortcuts.settings.title']))).toBe(false);
    expect(w.find('[data-testid="user-settings-dialog"]').exists()).toBe(true);
    expect(w.emitted('update:modelValue')).toBeUndefined();
    w.unmount();
  });
});
