// Rules - core's RulesPanel, drawn by the Rules tab of the user settings, by a
// folder's menu and by the administrator's Rules page.
//
// What is pinned here:
//   1. No rule is saved before its preview was on screen, and what is saved is
//      exactly what was previewed.
//   2. A rule that puts files in the trash says that it waits for an
//      administrator, before it is saved and in the list.
//   3. An administrator sees everybody's rules, narrows them to the ones
//      waiting, answers the version they looked at, and cannot refuse without
//      a word.
//   4. An administrator's stop is not the owner's to end; deleting takes a
//      second click.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';

import RulesPanel from '@brftech/filex-core/src/components/RulesPanel.vue';
import DataTable from '@brftech/filex-core/src/components/DataTable.vue';
import DestinationPickerModal from '@brftech/filex-core/src/modals/DestinationPickerModal.vue';
import { listOf, ruleFile, ruleFolder, rulePlace, rulesClient, weekdayName, type Rule } from '@brftech/filex-core/src/lib/rules';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import { answerAccountPrefs } from '../helpers/accountPrefs';

answerAccountPrefs();

function rule(extra: Partial<Rule> = {}): Rule {
  return {
    id: 7, name: 'Tidy scans', enabled: true, revision: 3, status: 'on', paused: null, deletes: false, approval: null,
    trigger: { type: 'schedule', folder: 'main://Scans', every: 'week', at: '03:00', weekday: 1, time_zone: 'Europe/Istanbul' },
    conditions: { extensions: ['pdf'], older_than_days: 30 },
    actions: [{ type: 'move', folder: 'main://Archive' }],
    runs: 4, files: 12, failed: 1, last_run: { at: '2026-12-28T00:00:00Z', message: 'Finished.' }, next_run: '2027-01-04T00:00:00Z',
    created_at: '2026-12-01T10:00:00Z', ...extra,
  };
}

type Answers = Record<string, unknown | ((body: unknown) => unknown)>;
let open: VueWrapper | null = null;
async function setup(answers: Answers, o: { admin?: boolean; locale?: 'en' | 'tr'; startAt?: string; show?: { id: number } } = {}) {
  const call = vi.fn(async (method: string, path: string, body?: unknown) => {
    const key = `${method} ${path}`;
    if (!(key in answers)) throw new Error(`unexpected ${key}`);
    const a = answers[key];
    return typeof a === 'function' ? (a as (b: unknown) => unknown)(body) : a;
  });
  const w = mount(RulesPanel, {
    props: {
      client: rulesClient(call as never, o.admin), locale: o.locale ?? 'en', startAt: o.startAt, show: o.show,
      errorText: (e: unknown, f: string) => (e as Error).message || f,
    },
    attachTo: document.body,
  });
  open = w;
  await flushPromises();
  return { w, call };
}
afterEach(() => {
  open?.unmount();
  open = null;
});

const id = (name: string) => `[data-testid="${name}"]`;
const list = (rules: Rule[], extra = {}) => ({ rules, allowed: true, limits: { rules: 50, actions: 3, tags: 20, per_hour: 500 }, ...extra });
const everybody = (rules: Rule[], waiting = 0) => ({ rules, enabled: true, waiting });
const saves = (call: ReturnType<typeof vi.fn>) => call.mock.calls.filter(([m, p]) => m !== 'GET' && p !== '/rules/preview');

describe('RulesPanel, a rule a notification named', () => {
  it('opens its details; one that is gone leaves the list', async () => {
    const answers = { 'GET /rules': everybody([rule()]), 'GET /rules/7/runs?before=0': { runs: [], next: 0 } };
    const { w } = await setup(answers, { admin: true, show: { id: 7 } });
    expect(w.find(id('rules-open-7')).exists(), 'not the list').toBe(false);
    expect(w.text()).toContain(rule().name);
    w.unmount();
    const gone = await setup(answers, { admin: true, show: { id: 99 } });
    expect(gone.w.find(id('rules-open-7')).exists()).toBe(true);
  });
});

describe('RulesPanel, a person', () => {
  it('saves only what was previewed, after the preview', async () => {
    const { w, call } = await setup(
      {
        'GET /rules': list([]),
        'POST /rules/preview': {
          matches: [{ path: 'main://Inbox/a.pdf', size: 10, modified: '2026-12-01T00:00:00Z', actions: [{ type: 'move', dest: 'main://Done/a.pdf' }] }],
          total: 37, size: 2048, capped: true,
        },
        'POST /rules': { rule: rule() },
      },
      { startAt: 'main://Inbox' },
    );
    // Opened from a folder's menu: the form, on that folder.
    expect(w.get(id('rules-folder')).text()).toBe('main/Inbox');
    expect(w.find('select').exists()).toBe(false);
    const look = () => w.get(id('rules-preview')).element as HTMLButtonElement;
    expect(look().disabled, 'no name, no destination').toBe(true);
    await w.get(id('rules-name')).setValue('  Sort PDFs ');
    await w.get(id('rules-extensions')).setValue('.pdf, *.docx pdf');
    await w.get(id('rules-min')).setValue('1.5');
    w.getComponent(DestinationPickerModal).vm.$emit('pick', 'main://nowhere');
    await flushPromises();
    expect(look().disabled, 'a pick nobody asked for changes nothing').toBe(true);

    call.mockImplementationOnce(async () => ({ storages: ['main'], files: [] }) as never);
    await w.get(id('rules-dest-pick-0')).trigger('click');
    await flushPromises();
    w.getComponent(DestinationPickerModal).vm.$emit('pick', 'main://Done');
    await flushPromises();
    expect(w.get(id('rules-dest-0')).text()).toBe('main/Done');
    expect(w.find(id('rules-save')).exists()).toBe(false);

    await w.get(id('rules-form')).trigger('submit');
    await flushPromises();
    expect(w.get(id('rules-total')).text()).toMatch(/37 files match right now, 2(\.\d+)? KB in all/);
    expect(w.text()).toContain('Move to Done');
    expect(w.text()).toContain('a.pdf');
    expect(saves(call), 'looking saves nothing').toEqual([]);

    await w.get(id('rules-save')).trigger('click');
    await flushPromises();
    const sent = {
      name: 'Sort PDFs', enabled: true, trigger: { type: 'arrive', folder: 'main://Inbox', subfolders: false },
      conditions: { extensions: ['pdf', 'docx'], min_size: 1572864 }, actions: [{ type: 'move', folder: 'main://Done' }],
    };
    expect(call).toHaveBeenCalledWith('POST', '/rules/preview', sent);
    expect(saves(call)).toEqual([['POST', '/rules', sent]]);
    expect(w.find(id('rules-new')).exists(), 'back at the list').toBe(true);
  });

  it('a change is previewed again, and goes out with the revision that was read', async () => {
    const { w, call } = await setup({
      'GET /rules': list([rule()]),
      'POST /rules/preview': { matches: [], total: 0, size: 0, capped: false },
      'PUT /rules/7': { rule: rule({ revision: 4 }) },
    });
    w.getComponent(DataTable).vm.$emit('row-action', 'edit', rule());
    await flushPromises();
    expect((w.get(id('rules-older')).element as HTMLInputElement).value).toBe('30');
    await w.get(id('rules-form')).trigger('submit');
    await flushPromises();
    expect(w.get(id('rules-total')).text()).toBe(en['rules.matchesNone']);
    await w.get(id('rules-save')).trigger('click');
    await flushPromises();
    expect(call).toHaveBeenCalledWith('PUT', '/rules/7', expect.objectContaining({ revision: 3, trigger: rule().trigger && { ...rule().trigger, subfolders: false } }));
  });

  it('a preview the server refuses is said, and there is nothing to save', async () => {
    const { w } = await setup({
      'GET /rules': list([rule()]),
      'POST /rules/preview': () => { throw new Error('This folder is encrypted.'); },
    });
    w.getComponent(DataTable).vm.$emit('row-action', 'edit', rule());
    await flushPromises();
    await w.get(id('rules-form')).trigger('submit');
    await flushPromises();
    expect(w.get(id('rules-error')).text()).toBe('This folder is encrypted.');
    expect(w.find(id('rules-save')).exists()).toBe(false);
  });

  it('a rule that puts files in the trash says that it waits for an administrator', async () => {
    const waits = rule({ deletes: true, status: 'awaiting_approval', actions: [{ type: 'trash' }], approval: { state: 'pending' } });
    const { w } = await setup({ 'GET /rules': list([waits]), 'POST /rules/preview': { matches: [], total: 0, size: 0, capped: false } }, { locale: 'tr' });
    expect(w.get(id('rules-status-7')).text()).toBe(tr['rules.status.awaiting_approval']);
    w.getComponent(DataTable).vm.$emit('row-action', 'edit', waits);
    await flushPromises();
    expect(w.get(id('rules-trash-note')).text()).toBe(tr['rules.form.trashNote']);
    await w.get(id('rules-form')).trigger('submit');
    await flushPromises();
    expect(w.get(id('rules-trash-note')).text()).toBe(tr['rules.form.trashNote']);
    expect(w.get(id('rules-save')).text()).toBe(tr['rules.saveAsk']);
  });

  it('cannot end an administrator’s stop, and reads why', async () => {
    const stopped = rule({ status: 'paused', paused: { code: 'admin_off', message: 'An administrator switched this rule off.', at: '2026-12-28T00:00:00Z' } });
    const { w } = await setup({ 'GET /rules': list([stopped]), 'GET /rules/7/runs?before=0': { runs: [], next: 0 } });
    const verbs = (w.getComponent(DataTable).props('rowActions') as (r: Rule) => { key: string; disabled?: boolean; hidden?: boolean }[])(stopped);
    expect(verbs.find((v) => v.key === 'resume')).toMatchObject({ disabled: true });
    expect(verbs.find((v) => v.key === 'run')).toMatchObject({ hidden: true });
    await w.get(id('rules-open-7')).trigger('click');
    await flushPromises();
    expect(w.get(id('rules-standing')).text()).toBe('An administrator switched this rule off.');
  });

  it('deletes at the second click', async () => {
    let rules = [rule()];
    const { w, call } = await setup({ 'GET /rules': () => list(rules), 'DELETE /rules/7': () => void (rules = []) });
    const press = async () => {
      w.getComponent(DataTable).vm.$emit('row-action', 'delete', rule());
      await flushPromises();
    };
    await press();
    expect(saves(call)).toEqual([]);
    await press();
    expect(saves(call)).toEqual([['DELETE', '/rules/7']]);
    expect(w.text()).toContain(en['rules.empty']);
  });

  it('says that rules are switched off, and offers no new one', async () => {
    const { w } = await setup({ 'GET /rules': list([rule()], { allowed: false }) }, { startAt: 'main://Inbox' });
    expect(w.get(id('rules-off')).text()).toBe(en['rules.off']);
    expect((w.get(id('rules-new')).element as HTMLButtonElement).disabled).toBe(true);
  });
});

describe('RulesPanel, an administrator', () => {
  const waiting = rule({
    id: 8, name: 'Empty old', revision: 5, deletes: true, status: 'awaiting_approval', actions: [{ type: 'trash' }],
    approval: { state: 'pending' }, owner: { id: 2, name: 'alice', tenant: 'acme' }, decidable: true,
  });
  const theirs = rule({ id: 9, name: 'Elsewhere', status: 'awaiting_approval', deletes: true, owner: { id: 3, name: 'bob', tenant: 'globex' }, decidable: false });
  const affected = {
    matches: [{ path: 'main://Scans/old/x.log', size: 900, modified: '2026-12-01T00:00:00Z', actions: [{ type: 'trash' }] }],
    total: 7, size: 25200, capped: false, hidden: 6,
  };
  const runs = {
    runs: [{ id: 41, path: 'main://Scans/a.pdf', state: 'failed', message: 'The file is locked.', at: '2026-12-28T00:00:00Z' }],
    next: 0,
  };

  it('sees everybody’s, narrows to the waiting ones, reads the history and approves the version on screen', async () => {
    let show = (_: unknown) => {};
    const looking = new Promise((r) => (show = r));
    const { w, call } = await setup(
      {
        'GET /rules': everybody([rule({ owner: { id: 2, name: 'alice' } }), waiting, theirs], 1),
        'GET /rules/8/runs?before=0': runs,
        'GET /rules/8/preview': () => looking,
        'POST /rules/8/approve': {},
      },
      { admin: true },
    );
    expect(w.find(id('rules-new')).exists()).toBe(false);
    expect(w.findAll('[data-testid^="rules-open-"]')).toHaveLength(3);
    expect(w.text()).toContain('alice (acme)');
    await w.get(id('rules-filter-waiting')).trigger('click');
    expect(w.findAll('[data-testid^="rules-open-"]').map((b) => b.text())).toEqual(['Empty old']);

    await w.get(id('rules-open-8')).trigger('click');
    await flushPromises();
    expect(w.text()).toContain('The file is locked.');
    expect(w.get(id('rules-facts')).text()).toContain('main/Scans');
    expect((w.get(id('rules-reject')).element as HTMLButtonElement).disabled, 'a refusal needs a word').toBe(true);
    const approve = () => w.get(id('rules-approve')).element as HTMLButtonElement;
    expect(approve().disabled, 'not before they saw what it takes').toBe(true);
    show(affected);
    await flushPromises();
    expect(w.get(id('rules-total')).text()).toContain('7 files match right now');
    expect(w.get(id('rules-hidden')).text()).toContain('6');
    expect(w.get(id('rules-decide')).text()).toContain('old/x.log');
    expect(approve().disabled).toBe(false);
    await w.get(id('rules-approve')).trigger('click');
    await flushPromises();
    expect(call).toHaveBeenCalledWith('POST', '/rules/8/approve', { revision: 5 });
  });

  it('rejects with the reason, and is offered no answer to a rule another administrator decides', async () => {
    const { w, call } = await setup(
      {
        'GET /rules': everybody([waiting, theirs], 1), 'GET /rules/8/runs?before=0': runs, 'GET /rules/8/preview': () => { throw new Error('The account is closed.'); }, 'GET /rules/9/runs?before=0': { runs: [], next: 0 },
        'POST /rules/8/reject': {},
      },
      { admin: true },
    );
    await w.get(id('rules-open-9')).trigger('click');
    await flushPromises();
    expect(w.find(id('rules-decide')).exists()).toBe(false);
    expect(w.text()).toContain(en['rules.notDecidable']);
    await w.get(id('rules-back')).trigger('click');
    await flushPromises();
    await w.get(id('rules-open-8')).trigger('click');
    await flushPromises();
    expect(w.get(id('rules-affected-error')).text()).toBe('The account is closed.');
    await w.get(id('rules-note')).setValue(' Keep these. ');
    await w.get(id('rules-reject')).trigger('click');
    await flushPromises();
    expect(call).toHaveBeenCalledWith('POST', '/rules/8/reject', { revision: 5, note: 'Keep these.' });
  });

  it('may stop any rule and delete it, and edit none', async () => {
    const { w } = await setup({ 'GET /rules': everybody([waiting]) }, { admin: true });
    const verbs = (w.getComponent(DataTable).props('rowActions') as (r: Rule) => { key: string; hidden?: boolean }[])(waiting);
    expect(verbs.filter((v) => !v.hidden).map((v) => v.key)).toEqual(['details', 'pause', 'delete']);
  });
});

describe('the words', () => {
  it('folders, lists and days', () => {
    expect(ruleFolder('main://Scans/')).toBe('main/Scans');
    expect(ruleFile('main://Scans/2026/a.pdf', 'main://Scans/')).toBe('2026/a.pdf');
    expect(ruleFile('main://a.pdf', 'main://')).toBe('a.pdf');
    expect(ruleFile('main://Scans old/a.pdf', 'main://Scans'), 'another folder').toBe('main/Scans old/a.pdf');
    expect(ruleFolder(undefined)).toBe('');
    expect(rulePlace('main://Work/Invoices/a.pdf')).toBe('Invoices');
    expect(rulePlace('main://a.pdf'), 'at the top of a storage').toBe('main');
    expect(rulePlace('')).toBe('');
    expect(listOf(' a, b,,a ')).toEqual(['a', 'b']);
    expect(weekdayName(1, 'en')).toBe('Monday');
    expect(weekdayName(7, 'tr')).toBe('Pazar');
  });
});
