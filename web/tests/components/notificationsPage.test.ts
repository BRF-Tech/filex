// The admin Notifications page: the explorer's table (feat/043-tables) with
// the columns saying what the release-candidate sweep made them say
// (feat/043-internal).
//
// ⚠ Merge seam. Internal changed what the cells SAY — the kind of event in
// the reader's language instead of the raw id, a person's name instead of
// `user #2` — and tables replaced the table they sit in with DataTable. The
// two met in one file, and either half could have been dropped without a
// conflict: the merged page must be DataTable AND say the words, and a
// sortable column must order by the words it shows.
//
// #191: the title and body cells are the SERVER's sentence (backend notify
// say.go), said in the language of the reader's account, and the page
// prints them as they are. The mock below replaces NotificationsApi whole,
// so its rows carry the words the server says to the language each test's
// account reads in.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
// ⚠ The PACKAGE, as the page imports it: `foreignText` asks the registry in
// `@brftech/filex-core` whether a language is right to left, so the Arabic
// row below has to be registered in that same copy, not in `/src/`.
import { DataTable, registerLocale, resetLocales } from '@brftech/filex-core';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

/** The history as the server says it to a Turkish reader (the default page). */
const items = [
  {
    id: 11,
    event: 'share.created',
    severity: 'info',
    title: 'Paylaşım bağlantısı oluşturuldu',
    body: '/Belgeler/rapor.pdf',
    meta: { node: { name: 'rapor.pdf', path: '/Belgeler/rapor.pdf' } },
    user_id: 2,
    user_name: 'Ayşe Yılmaz',
    webhook_status: 'skipped',
    created_at: '2026-09-21T10:00:00Z',
  },
  {
    id: 12,
    event: 'file.uploaded',
    severity: 'info',
    title: 'Yeni dosya: bütçe.xlsx',
    body: '/bütçe.xlsx',
    meta: { node: { name: 'bütçe.xlsx', path: '/bütçe.xlsx' } },
    user_id: null,
    webhook_status: 'sent',
    created_at: '2026-09-21T11:00:00Z',
  },
];

/** What the list answers with — the rows above unless a test says otherwise. */
let rows: Array<Record<string, unknown>> = items;

vi.mock('@/api/notifications', () => ({
  NotificationsApi: {
    adminList: vi.fn(async () => ({ items: rows, total: rows.length })),
    getSettings: vi.fn(async () => ({ in_app_enabled: true, muted_events: [] })),
    // The digest's defaults card on the same page (components/DigestPolicyCard).
    getDigestPolicy: vi.fn(async () => ({
      window_minutes: 1,
      urgent_events: ['file.infected'],
      saved: false,
      scope: 'instance',
      tenant: null,
      defaults: { window_minutes: 1, urgent_events: ['file.infected'] },
      events: ['file.uploaded', 'file.infected'],
      admin_events: [],
      window_min: 1,
      window_max: 15,
    })),
  },
}));

// The server's defaults card (components/settings/InstanceSettingsCard, #258)
// shares the page: it reads its group as it mounts and draws a <form> of its
// own. It is not what this file tests.
vi.mock('@/components/settings/InstanceSettingsCard.vue', () => ({ default: { template: '<div />' } }));

const opened = vi.hoisted(() => vi.fn());
vi.mock('@/lib/notificationNav', () => ({ openNotificationTarget: (_r: unknown, target: unknown) => opened(target) }));

import Notifications from '@/views/Notifications.vue';

function mountPage(locale = 'tr') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  return mount(Notifications, {
    global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } },
    attachTo: document.body,
  });
}

describe('admin Notifications — the shared table, saying the words', () => {
  beforeEach(() => setActivePinia(createPinia()));

  it('is DataTable under its own table id', async () => {
    const w = mountPage();
    await flushPromises();
    const table = w.findComponent(DataTable);
    expect(table.exists()).toBe(true);
    expect(table.props('tableId')).toBe('admin.notifications');
    w.unmount();
  });

  it('names the event and the person in the reader’s language, and prints the server’s sentence as it is', async () => {
    const w = mountPage();
    await flushPromises();
    const column = (id: string) =>
      [...w.element.querySelectorAll(`.fe-list__row .fe-list__cell[data-col="${id}"]`)].map((c) => c.textContent!.trim()).sort();
    // ⚠ The event is the table's LEAD column (the first one), and a row's
    // lead cell is `.fe-list__col--lead`, not a `[data-col]` cell.
    const lead = () =>
      [...w.element.querySelectorAll('.fe-list__row .fe-list__cell.fe-list__col--lead')].map((c) => c.textContent!.trim()).sort();
    // The kind of event: this page's own label, the raw id only in its tooltip.
    expect(lead()).toEqual([tr.notifications.kinds.share_created, tr.notifications.kinds.file_uploaded].sort());
    // The sentence: the server's words, byte for byte.
    expect(column('title')).toEqual(items.map((n) => n.title).sort());
    expect(column('body')).toEqual(items.map((n) => n.body).sort());
    const text = w.text();
    expect(text).not.toContain('share.created');
    expect(text).toContain('Ayşe Yılmaz');
    expect(text).toContain(tr.notifications.scopeEveryone);
    w.unmount();
  });

  it('opens what a row is about, and offers nothing for a pane of somebody else or this page', async () => {
    const app = { kind: 'admin', id: 'app', record: 'sign' };
    rows = [
      { ...items[0], id: 21, target: app, opens: true },
      { ...items[0], id: 22, target: { kind: 'settings', id: 'devices' }, opens: true },
      { ...items[0], id: 23, target: { kind: 'admin', id: 'notifications' }, opens: true },
      { ...items[0], id: 24, opens: false },
    ];
    const w = mountPage();
    await flushPromises();
    rows = items;
    expect(w.findAll('[data-testid^="notif-lead-"]').length).toBe(1);
    await w.get('[data-testid="notif-lead-21"]').trigger('click');
    expect(opened).toHaveBeenCalledWith(app);
    w.unmount();
  });

  it('sorts the event and scope columns by the words they show', async () => {
    const w = mountPage();
    await flushPromises();
    const cols = w.findComponent(DataTable).props('columns') as Array<{
      id: string;
      sortValue?: (r: unknown) => unknown;
    }>;
    const byId = Object.fromEntries(cols.map((c) => [c.id, c]));
    const row = { ...items[0], text: { title: '', body: '' } };
    expect(byId.event.sortValue?.(row)).toBe(tr.notifications.kinds.share_created);
    expect(byId.scope.sortValue?.(row)).toBe('Ayşe Yılmaz');
    expect(byId.scope.sortValue?.({ ...row, user_id: null })).toBe(tr.notifications.scopeEveryone);
    w.unmount();
  });

  // ⚠ PR #42 (Berk Başarır) + v0.43.0: who a broadcast reaches is the bells'
  // own rule, said by the server (`audience`). "Everyone" beside a drop notice
  // (administrators only), an antivirus hit (those who can see the file) or a
  // legacy upload row (no bell at all) would be a lie on the audit page.
  it('says who a broadcast reaches, by the server’s audience', async () => {
    const w = mountPage();
    await flushPromises();
    const cols = w.findComponent(DataTable).props('columns') as Array<{
      id: string;
      sortValue?: (r: unknown) => unknown;
    }>;
    const scope = Object.fromEntries(cols.map((c) => [c.id, c])).scope;
    const row = { ...items[1], text: { title: '', body: '' } };
    expect(scope.sortValue?.({ ...row, audience: 'everyone' })).toBe(tr.notifications.scopeEveryone);
    expect(scope.sortValue?.({ ...row, audience: 'viewers' })).toBe(tr.notifications.scopeViewers);
    expect(scope.sortValue?.({ ...row, audience: 'admins', admins_only: true })).toBe(tr.notifications.scopeAdmins);
    expect(scope.sortValue?.({ ...row, audience: 'nobody' })).toBe(tr.notifications.scopeNobody);
    // A server from before `audience` still said admins_only.
    expect(scope.sortValue?.({ ...row, admins_only: true })).toBe(tr.notifications.scopeAdmins);
    w.unmount();
  });
});

/* ── two defects the pack agent's last look found on this page (v0.43.0) ── */

const LRI = String.fromCharCode(0x2066);
const PDI = String.fromCharCode(0x2069);

/** First strong isolate: what the SERVER wraps a value in, in a right-to-left sentence (notify say.go). */
const FSI = String.fromCharCode(0x2068);

/**
 * A row with a failed delivery and a file at the ROOT of a storage, as the
 * server says it in `lang`. ⚠ In a right-to-left language the server wraps
 * every value it places in the sentence in FSI ... PDI (backend notify say.go,
 * "RIGHT TO LEFT"), so `/informe.pdf` cannot read `informe.pdf/`; the page
 * prints that as it is.
 */
function rootFileFailed(lang: 'tr' | 'ar') {
  const rtl = lang === 'ar';
  const isolated = (v: string) => (rtl ? `${FSI}${v}${PDI}` : v);
  return {
    id: 21,
    event: 'file.uploaded',
    severity: 'info',
    title: rtl ? `ملف جديد: ${isolated('informe.pdf')}` : 'Yeni dosya: informe.pdf',
    body: isolated('/informe.pdf'),
    user_id: null,
    meta: { node: { path: '/informe.pdf', name: 'informe.pdf' } },
    webhook_status: 'failed',
    webhook_error: 'Post "https://hooks.example.test/filex": dial tcp 10.0.0.1:443: connect: connection refused',
    created_at: '2026-09-24T09:00:00Z',
  };
}

/**
 * ⚠ Every page these tests open is torn down in `afterEach`, and every query
 * is scoped to THAT page. A test that fails before its own `unmount()` would
 * otherwise leave its table in the document, and the next test's
 * `document.querySelector` reads the previous page — measured while
 * break-testing this file: one mutant turned five tests red, three of them
 * reading an Arabic table left behind by the first (lesson #387).
 */
let open: ReturnType<typeof mountPage> | null = null;
function openPage(locale = 'tr') {
  open = mountPage(locale);
  return open;
}
afterEach(() => {
  open?.unmount();
  open = null;
  rows = items;
});

describe('admin Notifications — the Webhook cell is ONE box', () => {
  beforeEach(() => setActivePinia(createPinia()));

  /* ⚠⚠ A DataTable cell is a flex ROW whose children may shrink below their
     content. The badge and the reason were two of them: when the reason
     wrapped, the badge was squeezed narrower than its label and the label
     spilled under the reason (es / ar, and English in a narrow column).
     jsdom has no layout, so the overlap itself is measured in a browser
     (e2e/tests/133); what is held here is the SHAPE that makes it
     impossible — one element per cell (lesson #373). */
  it('every Webhook cell holds exactly one element, with the badge and the reason inside it', async () => {
    rows = [...items, rootFileFailed('tr')];
    const w = openPage();
    await flushPromises();
    const cells = [...w.element.querySelectorAll('.fe-list__row .fe-list__cell[data-col="webhook"]')];
    expect(cells.length, 'the scan found the column').toBe(rows.length);
    for (const c of cells) {
      expect(c.children.length, c.innerHTML.slice(0, 200)).toBe(1);
      expect(c.children[0].getAttribute('data-testid')).toBe('notif-webhook');
    }
    // …and the reason is IN it, not beside it.
    const failed = cells.find((c) =>
      c.querySelector('[data-testid="notif-webhook-reason"]')?.textContent?.includes('dial tcp'),
    );
    expect(failed, 'the failed row says why').toBeTruthy();
  });
});

describe('admin Notifications — machine text in a right-to-left panel', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    // The SERVER is the one that says Arabic is right to left; here the
    // offered-language list is what it would have sent.
    registerLocale({ code: 'ar', label: 'العربية', source: 'plugin', plugin: 'lang-ar', rtl: true, strings: {} });
  });
  afterEach(() => resetLocales());

  it('prints the server’s isolated ROOT path in the body as it is - `/informe.pdf` must not read `informe.pdf/`', async () => {
    /* The isolation is the SERVER's since #191 (it says the sentence, and
       wraps the values it places in a right-to-left one). What is held here
       is that the page neither drops it nor wraps it a second time. */
    rows = [rootFileFailed('ar')];
    const w = openPage('ar');
    await flushPromises();
    const body = w.element.querySelector('.fe-list__row .fe-list__cell[data-col="body"]')?.textContent?.trim() ?? '';
    expect(body, JSON.stringify(body)).toBe(`${FSI}/informe.pdf${PDI}`);
    expect(body).not.toContain(LRI);
  });

  it('isolates the RECEIVER’s error in the Webhook cell — the one text cell that was never routed', async () => {
    rows = [rootFileFailed('ar')];
    const w = openPage('ar');
    await flushPromises();
    const reason = w.element.querySelector('[data-testid="notif-webhook-reason"]')?.textContent ?? '';
    expect(reason, JSON.stringify(reason)).toContain(LRI);
    expect(reason).toContain(PDI);
  });

  it('leaves a left-to-right panel byte for byte as it was', async () => {
    rows = [rootFileFailed('tr')];
    const w = openPage('tr');
    await flushPromises();
    const row = w.element.querySelector('.fe-list__row')?.textContent ?? '';
    expect(row).not.toContain(LRI);
    expect(row).not.toContain(FSI);
    expect(row).toContain('Yeni dosya: informe.pdf');
    expect(row).toContain('/informe.pdf');
  });
});

describe('admin Notifications - why a delivery was skipped is the server’s sentence', () => {
  beforeEach(() => setActivePinia(createPinia()));

  /* 0.54 (audit A6): the row keeps a CODE (no_destination, digest_unnamed,
     sibling, stopped) and the server says it in the screen's language
     (`webhook_reason`, notify/webhook_reason.go). The page printed "no
     webhook is set up" for every skipped row - wrong for two of the four. */
  it('prints webhook_reason as the server said it, never a word of its own', async () => {
    rows = [{ ...items[0], webhook_error: 'sibling', webhook_reason: 'Webhook bu olayı başka bir satırıyla aldı.' }];
    const w = openPage('tr');
    await flushPromises();
    const reason = w.element.querySelector('[data-testid="notif-webhook-reason"]')?.textContent ?? '';
    expect(reason).toContain('Webhook bu olayı başka bir satırıyla aldı.');
    expect(reason).not.toContain('tanımlı webhook yok');
    expect(reason).not.toContain('sibling');
  });
});
