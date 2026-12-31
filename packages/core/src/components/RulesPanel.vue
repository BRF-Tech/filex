<script setup lang="ts">
/**
 * RulesPanel - what happens to files by itself, one component for two readers:
 * a person's own rules (a tab of the user settings, and a folder's menu), and
 * the administrator's page with everybody's (`client.admin`). Both see the
 * same rows, the same details and the same history.
 *
 * ⚠ No rule is saved before its preview was on screen: the form's button leads
 * to the files it fits now, and Save is there. A rule that puts files in the
 * trash then waits for an administrator, which the server decides and this
 * only says.
 */
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import DataTable, { type DataColumn } from './DataTable.vue';
import ChoiceButtons, { type ChoiceOption } from './ChoiceButtons.vue';
import ChoiceSelect, { type SelectOption } from './ChoiceSelect.vue';
import RuleMatches from './RuleMatches.vue';
import TimeZonePicker from './TimeZonePicker.vue';
import DestinationPickerModal from '../modals/DestinationPickerModal.vue';
import type { ContextAction } from './ContextMenu.vue';
import { localeTag, useLocale } from '../composables/useLocale';
import type { FileApi } from '../composables/useFileApi';
import type { LocaleCode } from '../types/ExplorerConfig';
import { deviceTimeZone, resolvedTimeZone } from '../lib/timezone';
import type { TagKind } from '../lib/tags';
import {
  listOf,
  ruleFile,
  ruleFolder,
  rulePlace,
  weekdayName,
  type Rule,
  type RuleActionType,
  type RuleEvery,
  type RuleInput,
  type RulePreview,
  type RuleRun,
  type RulesClient,
  type RulesList,
  type RuleTriggerType,
} from '../lib/rules';

const props = defineProps<{
  client: RulesClient;
  locale: LocaleCode;
  theme?: 'light' | 'dark' | 'auto';
  /** A failed request, said for a person. */
  errorText: (err: unknown, fallback: string) => string;
  /** A folder a new rule is offered for: the form opens on it. */
  startAt?: string;
  /** A rule to open the details of; a new object asks again. */
  show?: { id: number } | null;
  /** The explorer's own lister, which knows open vaults. Default: the client's. */
  lister?: Pick<FileApi, 'index'>;
}>();

const { t, formatDate, formatSize } = useLocale(() => props.locale);
const tag = computed(() => localeTag(props.locale));
const admin = computed(() => props.client.admin);

type Step = 'home' | 'details' | 'form' | 'preview';
const step = ref<Step>('home');
/** The next step starts at its top: the form is long, and the preview's count
 *  would come up above the edge. */
const root = ref<HTMLElement | null>(null);
watch(step, () => void nextTick(() => root.value?.scrollIntoView?.({ block: 'start' })));
const state = ref<RulesList | null>(null);
const busy = ref(false);
const error = ref('');

let alive = true;
let timer: ReturnType<typeof setTimeout> | undefined;
onBeforeUnmount(() => {
  alive = false;
  clearTimeout(timer);
});

async function attempt<T>(work: () => Promise<T>, fallback = 'rules.failed'): Promise<T | undefined> {
  busy.value = true;
  error.value = '';
  try {
    return await work();
  } catch (err) {
    if (alive) error.value = props.errorText(err, t(fallback));
    return undefined;
  } finally {
    busy.value = false;
  }
}

/* ── what there is ───────────────────────────────────────────────────── */
async function load() {
  try {
    state.value = await props.client.list();
  } catch (err) {
    if (alive && !state.value) error.value = props.errorText(err, t('rules.loadFailed'));
  }
  clearTimeout(timer);
  // The counts move while files are dealt with.
  if (alive && (step.value === 'home' || step.value === 'details')) timer = setTimeout(() => alive && void load(), 15_000);
}
onMounted(async () => {
  await load();
  if (props.startAt && !admin.value && state.value?.allowed) open(null, props.startAt);
});

function home() {
  step.value = 'home';
  error.value = '';
  chosen.value = null;
  confirming.value = 0;
  void load();
}

const filter = ref<'all' | 'waiting'>('all');
const filters = computed<ChoiceOption[]>(() => [
  { value: 'all', label: t('rules.filter.all') },
  { value: 'waiting', label: t('rules.filter.waiting', { n: state.value?.waiting ?? 0 }) },
]);
const awaits = (r: Rule) => r.status === 'awaiting_approval' && r.decidable !== false;
const rows = computed(() => (state.value?.rules ?? []).filter((r) => filter.value === 'all' || awaits(r)));

const statusOf = (r: Rule) => t(`rules.status.${r.status}`);

function whenOf(r: Pick<Rule, 'trigger'>): string {
  const tr = r.trigger;
  if (tr.type === 'arrive') return t('rules.when.arrive');
  const at = tr.at ?? '';
  if (tr.every === 'hour') return t('rules.when.hour', { minute: at.split(':')[1] ?? '00' });
  if (tr.every === 'week') return t('rules.when.week', { day: weekdayName(tr.weekday ?? 1, tag.value), at });
  return t('rules.when.day', { at });
}

function folderOf(r: Pick<Rule, 'trigger'>): string {
  return ruleFolder(r.trigger.folder) || t('rules.folderGone');
}

function actionText(a: { type: RuleActionType; tags?: { name: string }[]; folder?: string }): string {
  if (a.type === 'tag') return t('rules.does.tag', { tags: (a.tags ?? []).map((x) => x.name).join(', ') });
  if (a.type === 'copy' || a.type === 'move') return t(`rules.does.${a.type}`, { folder: ruleFolder(a.folder) || t('rules.folderGone') });
  return t(`rules.does.${a.type}`);
}
const actionsOf = (r: Pick<Rule, 'actions'>) => r.actions.map(actionText).join(', ');

function conditionsOf(r: Pick<Rule, 'conditions'>): string {
  const c = r.conditions;
  const out: string[] = [];
  if (c.name) out.push(t('rules.if.name', { name: c.name }));
  if (c.extensions?.length) out.push(t('rules.if.extensions', { list: c.extensions.join(', ') }));
  if (c.min_size) out.push(t('rules.if.min', { size: formatSize(c.min_size) }));
  if (c.max_size) out.push(t('rules.if.max', { size: formatSize(c.max_size) }));
  if (c.older_than_days) out.push(t('rules.if.older', { n: c.older_than_days }));
  return out.join(', ') || t('rules.if.none');
}

const ms = (v?: string | null) => (v ? new Date(v).getTime() : NaN);
function moment(v?: string | null): string {
  const n = ms(v);
  return Number.isNaN(n) ? '' : formatDate(n, { time: true });
}
const lastOf = (r: Rule) => moment(r.last_run?.at) || t('rules.never');

/** A person's own list is a settings pane's width: the folder, what the rule
 *  does and how many files are in its details, a click on its name away. */
const columns = computed<DataColumn<Rule>[]>(() => {
  const name: DataColumn<Rule> = { id: 'name', label: t('rules.col.name'), sortable: true, width: 170, format: (r) => r.name };
  const status: DataColumn<Rule> = { id: 'status', label: t('rules.col.status'), sortable: true, width: 150, min: 90, format: statusOf };
  const when: DataColumn<Rule> = { id: 'when', label: t('rules.col.when'), width: 170, min: 110, format: whenOf };
  const last: DataColumn<Rule> = {
    id: 'last',
    label: t('rules.col.last'),
    sortable: true,
    sortDir: 'desc',
    width: 170,
    min: 130,
    format: lastOf,
    sortValue: (r) => ms(r.last_run?.at) || null,
  };
  if (!admin.value) return [name, status, when, last];
  return [
    name,
    status,
    { id: 'owner', label: t('rules.col.owner'), sortable: true, width: 140, format: ownerOf },
    { id: 'folder', label: t('rules.col.folder'), sortable: true, width: 170, format: folderOf },
    when,
    { id: 'does', label: t('rules.col.does'), width: 220, format: actionsOf },
    { id: 'files', label: t('rules.col.files'), sortable: true, sortDir: 'desc', align: 'right', width: 80, format: (r) => r.files },
    last,
  ];
});

function ownerOf(r: Rule): string {
  if (!r.owner) return '';
  return r.owner.tenant ? `${r.owner.name} (${r.owner.tenant})` : r.owner.name;
}

/** The id whose delete was asked for once. */
const confirming = ref(0);
/** An administrator's stop is an administrator's to end. */
const stoppedByAdmin = (r: Rule) => r.paused?.code === 'admin_off';

function verbs(r: Rule): ContextAction[] {
  const off = busy.value;
  const running = r.enabled && !r.paused;
  const list: ContextAction[] = [{ key: 'details', label: t('rules.action.details'), icon: 'details' }];
  if (admin.value) {
    list.push(
      { key: 'pause', label: t('rules.action.pause'), icon: 'close', disabled: off, hidden: stoppedByAdmin(r) },
      { key: 'resume', label: t('rules.action.resume'), icon: 'refresh', disabled: off, hidden: !stoppedByAdmin(r) },
    );
  } else {
    list.push(
      { key: 'edit', label: t('rules.action.edit'), icon: 'rename', disabled: off || !state.value?.allowed },
      { key: 'run', label: t('rules.action.run'), icon: 'refresh', disabled: off || !state.value?.allowed, hidden: r.trigger.type !== 'schedule' || r.status !== 'on' },
      { key: 'pause', label: t('rules.action.pause'), icon: 'close', disabled: off, hidden: !running },
      {
        key: 'resume',
        label: t('rules.action.resume'),
        icon: 'refresh',
        hidden: running,
        disabled: off || stoppedByAdmin(r) || !state.value?.allowed,
        title: stoppedByAdmin(r) ? r.paused?.message : undefined,
      },
    );
  }
  list.push({
    key: 'delete',
    label: confirming.value === r.id ? t('rules.action.deleteConfirm') : t('rules.action.delete'),
    icon: 'delete',
    danger: true,
    disabled: off,
  });
  return list;
}

async function act(key: string, r: Rule) {
  if (key === 'details') return void details(r);
  if (key === 'edit') return open(r);
  if (key === 'delete' && confirming.value !== r.id) {
    confirming.value = r.id;
    return;
  }
  confirming.value = 0;
  const work: Record<string, () => Promise<void>> = {
    pause: () => props.client.pause(r.id),
    resume: () => props.client.resume(r.id),
    run: () => props.client.run(r.id),
    delete: () => props.client.remove(r.id),
  };
  const did = await attempt(async () => {
    await work[key]();
    return true;
  });
  if (!did) return;
  if (key === 'delete') return home();
  await load();
  if (step.value === 'details') void loadRuns();
}

/* ── one rule: what it says and what it did ──────────────────────────── */
const chosen = ref<number | null>(null);
const rule = computed(() => state.value?.rules.find((r) => r.id === chosen.value) ?? null);
const runs = ref<RuleRun[]>([]);
const next = ref(0);
const note = ref('');

function details(r: Rule) {
  chosen.value = r.id;
  runs.value = [];
  next.value = 0;
  note.value = '';
  error.value = '';
  step.value = 'details';
  void loadRuns();
}

// One that is gone, or not this reader's, leaves the list on screen.
watch(
  () => props.show,
  async (asked) => {
    if (!asked) return;
    await load();
    const r = state.value?.rules.find((x) => x.id === asked.id);
    if (alive && r && props.show === asked) details(r);
  },
  { immediate: true },
);

/** What an administrator is asked to say yes to, as files: worked out by the
 *  server as the rule's owner sees them, for the version on screen. The answer
 *  waits for it, as saving a rule waits for its preview. */
const affected = ref<RulePreview | null>(null);
const affectedError = ref('');
const looked = computed(() => !!affected.value || !!affectedError.value);
watch(
  () => (step.value === 'details' && admin.value && rule.value && awaits(rule.value) ? `${rule.value.id}:${rule.value.revision}` : ''),
  async (key, _, stale) => {
    affected.value = null;
    affectedError.value = '';
    if (!key || !rule.value) return;
    let old = false;
    stale(() => (old = true));
    try {
      const got = await props.client.affected(rule.value.id);
      if (!old && alive) affected.value = got;
    } catch (err) {
      if (!old && alive) affectedError.value = props.errorText(err, t('rules.previewFailed'));
    }
  },
);

async function loadRuns(more = false) {
  const id = chosen.value;
  if (id == null) return;
  const got = await attempt(() => props.client.runs(id, more ? next.value : 0), 'rules.loadFailed');
  if (!got || chosen.value !== id) return;
  runs.value = more ? [...runs.value, ...got.runs] : got.runs;
  next.value = got.next;
}

const facts = computed(() => {
  const r = rule.value;
  if (!r) return [];
  const list: { key: string; label: string; text: string }[] = [
    { key: 'folder', label: t('rules.col.folder'), text: r.trigger.subfolders ? t('rules.withSubfolders', { folder: folderOf(r) }) : folderOf(r) },
    { key: 'when', label: t('rules.col.when'), text: r.trigger.type === 'schedule' ? `${whenOf(r)} (${r.trigger.time_zone})` : whenOf(r) },
    { key: 'if', label: t('rules.form.conditions'), text: conditionsOf(r) },
    { key: 'does', label: t('rules.col.does'), text: actionsOf(r) },
    { key: 'counts', label: t('rules.counts'), text: t('rules.countsText', { runs: r.runs, files: r.files, failed: r.failed }) },
    { key: 'last', label: t('rules.col.last'), text: [lastOf(r), r.last_run?.message].filter(Boolean).join(': ') },
  ];
  if (r.next_run) list.push({ key: 'next', label: t('rules.next'), text: moment(r.next_run) });
  if (r.owner) list.unshift({ key: 'owner', label: t('rules.col.owner'), text: ownerOf(r) });
  if (r.approval && r.approval.state !== 'pending') {
    list.push({
      key: 'approval',
      label: t('rules.approval'),
      text: t(`rules.approval.${r.approval.state}`, { who: r.approval.decided_by ?? '', when: moment(r.approval.decided_at) }) +
        (r.approval.note ? `: ${r.approval.note}` : ''),
    });
  }
  return list;
});

/** Why it does not run, when it does not. */
function standing(r: Rule): string {
  if (r.paused) return r.paused.message;
  if (r.status === 'awaiting_approval') return admin.value ? t('rules.waitingAdmin') : t('rules.waiting');
  return '';
}

const runColumns = computed<DataColumn<RuleRun>[]>(() => [
  {
    id: 'file',
    label: t('rules.col.file'),
    width: 200,
    format: (x) => (x.path ? ruleFile(x.path, rule.value?.trigger.folder) : t('rules.noFile')),
    title: (x) => ruleFolder(x.path),
  },
  { id: 'result', label: t('rules.col.result'), width: 160, min: 70, format: (x) => x.message || t(`rules.run.${x.state}`) },
  { id: 'dest', label: t('rules.col.dest'), width: 150, min: 105, format: (x) => rulePlace(x.dest), title: (x) => ruleFolder(x.dest) },
  { id: 'at', label: t('rules.col.at'), width: 180, min: 145, format: (x) => moment(x.at) },
]);

async function decide(approve: boolean) {
  const r = rule.value;
  if (!r) return;
  const did = await attempt(async () => {
    await props.client.decide(r, approve, note.value.trim());
    return true;
  });
  // Changed or answered in the meantime: what is shown is what there is now.
  await load();
  if (did) note.value = '';
}

/* ── the form ────────────────────────────────────────────────────────── */
const MB = 1024 * 1024;
interface DraftAction {
  type: RuleActionType;
  tags: string;
  kind: TagKind;
  folder: string;
}
const blankAction = (type: RuleActionType): DraftAction => ({ type, tags: '', kind: 'personal', folder: '' });
const blank = () => ({
  name: '',
  type: 'arrive' as RuleTriggerType,
  folder: '',
  subfolders: false,
  every: 'day' as RuleEvery,
  at: '03:00',
  weekday: 1,
  zone: '',
  pattern: '',
  extensions: '',
  min: '' as number | string,
  max: '' as number | string,
  older: '' as number | string,
  actions: [blankAction('move')],
});
const f = reactive(blank());
const editing = ref<Rule | null>(null);

const zoneFallback = computed(() => {
  const z = resolvedTimeZone();
  return z.zone ? z : { ...z, zone: deviceTimeZone() };
});

function open(r: Rule | null, folder = '') {
  clearTimeout(timer);
  editing.value = r;
  Object.assign(f, blank(), { folder });
  if (r) {
    const c = r.conditions;
    Object.assign(f, {
      name: r.name,
      type: r.trigger.type,
      folder: r.trigger.folder,
      subfolders: !!r.trigger.subfolders,
      every: r.trigger.every || 'day',
      at: r.trigger.at || '03:00',
      weekday: r.trigger.weekday || 1,
      zone: r.trigger.time_zone ?? '',
      pattern: c.name ?? '',
      extensions: (c.extensions ?? []).join(', '),
      min: c.min_size ? c.min_size / MB : '',
      max: c.max_size ? c.max_size / MB : '',
      older: c.older_than_days || '',
      actions: r.actions.map((a) => ({
        type: a.type,
        tags: (a.tags ?? []).map((x) => x.name).join(', '),
        kind: a.tags?.[0]?.kind ?? 'personal',
        folder: a.folder ?? '',
      })),
    });
  }
  error.value = '';
  step.value = 'form';
}

const bytes = (v: number | string) => {
  const n = Math.round(Number(v) * MB);
  return Number.isFinite(n) && n > 0 ? n : undefined;
};

/** Tags of both kinds in one action are kept as they were: the form has one
 *  answer to "who sees them", and it is asked only of names typed here. */
function tagsOf(a: DraftAction, i: number) {
  const before = editing.value?.actions[i]?.tags ?? [];
  const mixed = new Set(before.map((x) => x.kind)).size > 1;
  return listOf(a.tags).map((name) => ({ name, kind: (mixed && before.find((x) => x.name === name)?.kind) || a.kind }));
}

function draft(): RuleInput {
  const schedule = f.type === 'schedule';
  const days = Math.floor(Number(f.older));
  return {
    name: f.name.trim(),
    enabled: editing.value ? editing.value.enabled : true,
    ...(editing.value ? { revision: editing.value.revision } : {}),
    trigger: {
      type: f.type,
      folder: f.folder,
      subfolders: f.subfolders,
      ...(schedule
        ? {
            every: f.every,
            at: f.at,
            ...(f.every === 'week' ? { weekday: f.weekday } : {}),
            time_zone: f.zone || zoneFallback.value.zone || 'UTC',
          }
        : {}),
    },
    conditions: {
      ...(f.pattern.trim() ? { name: f.pattern.trim() } : {}),
      ...(f.extensions.trim() ? { extensions: [...new Set(listOf(f.extensions, /[,;\s]+/).map((x) => x.replace(/^\*?\./, '')))] } : {}),
      ...(bytes(f.min) ? { min_size: bytes(f.min) } : {}),
      ...(bytes(f.max) ? { max_size: bytes(f.max) } : {}),
      ...(schedule && days > 0 ? { older_than_days: days } : {}),
    },
    actions: f.actions.map((a, i) => ({
      type: a.type,
      ...(a.type === 'tag' ? { tags: tagsOf(a, i) } : {}),
      ...(a.type === 'copy' || a.type === 'move' ? { folder: a.folder } : {}),
    })),
  };
}

const complete = computed(
  () =>
    !!f.name.trim() &&
    !!f.folder &&
    f.actions.length > 0 &&
    f.actions.every((a) => (a.type === 'tag' ? listOf(a.tags).length > 0 : a.type === 'copy' || a.type === 'move' ? !!a.folder : true)),
);

const triggers = computed<ChoiceOption[]>(() => [
  { value: 'arrive', label: t('rules.form.arrive') },
  { value: 'schedule', label: t('rules.form.schedule') },
]);
const everies = computed<ChoiceOption[]>(() =>
  (['hour', 'day', 'week'] as const).map((value) => ({ value, label: t(`rules.form.every.${value}`) })),
);
const weekdays = computed<SelectOption[]>(() => [1, 2, 3, 4, 5, 6, 7].map((value) => ({ value, label: weekdayName(value, tag.value) })));
const kinds = computed<ChoiceOption[]>(() => [
  { value: 'personal', label: t('rules.form.tagPersonal') },
  { value: 'team', label: t('rules.form.tagTeam') },
]);
const actionTypes = computed<SelectOption[]>(() =>
  (['move', 'copy', 'tag', 'notify', 'trash'] as const).map((value) => ({ value, label: t(`rules.form.do.${value}`) })),
);
const deletes = computed(() => f.actions.some((a) => a.type === 'trash'));

/* ── folders, through the product's one folder picker ────────────────── */
const lister = computed(() => props.lister ?? { index: (p: string) => props.client.index(p) });
const storages = ref<string[]>([]);
/** What is being chosen: the rule's folder, or an action's by its place. */
const picking = ref<'folder' | number | null>(null);
const pickAt = computed(() => (picking.value === null ? '' : picking.value === 'folder' ? f.folder : (f.actions[picking.value]?.folder || f.folder)));

async function pick(what: 'folder' | number) {
  if (!storages.value.length) {
    const top = await attempt(() => lister.value.index(''), 'rules.loadFailed');
    if (!top) return;
    storages.value = top.storages ?? [];
  }
  picking.value = what;
}

function picked(path: string) {
  if (picking.value === 'folder') f.folder = path;
  else if (picking.value !== null && f.actions[picking.value]) f.actions[picking.value].folder = path;
  picking.value = null;
}

/* ── the preview, and the save behind it ─────────────────────────────── */
const seen = ref<RulePreview | null>(null);
/** What the preview was of: exactly that is saved. */
let shown: RuleInput | null = null;

async function preview() {
  const what = draft();
  const got = await attempt(() => props.client.preview(what), 'rules.previewFailed');
  if (!got) return;
  shown = what;
  seen.value = got;
  step.value = 'preview';
}

async function save() {
  if (!shown) return;
  const what = shown;
  const saved = await attempt(() => props.client.save(what, editing.value?.id), 'rules.saveFailed');
  if (!saved) return;
  editing.value = null;
  home();
}
</script>

<template>
  <div ref="root" class="fx-rl" data-testid="rules-panel">
    <p v-if="error" class="fx-rl__error" role="alert" data-testid="rules-error">{{ error }}</p>

    <template v-if="step === 'home'">
      <p v-if="!admin" class="fx-rl__lead">{{ t('rules.lead') }}</p>
      <p v-if="state && !state.allowed" class="fx-rl__note" data-testid="rules-off">{{ t(admin ? 'rules.offAdmin' : 'rules.off') }}</p>
      <div v-if="state" class="fx-rl__bar fx-rl__bar--start">
        <ChoiceButtons
          v-if="admin"
          :model-value="filter"
          :options="filters"
          segmented
          :aria-label="t('rules.filter')"
          testid-prefix="rules-filter"
          @update:model-value="(v: string | string[]) => (filter = String(v) as 'all' | 'waiting')"
        />
        <button
          v-else
          type="button"
          class="fx-us__btn fx-us__btn--primary"
          :disabled="!state.allowed || state.rules.length >= state.limits.rules"
          data-testid="rules-new"
          @click="open(null, startAt)"
        >
          {{ t('rules.new') }}
        </button>
      </div>
      <DataTable
        v-if="state"
        :table-id="admin ? 'admin.rules' : 'account.rules'"
        :columns="columns"
        :rows="rows"
        row-key="id"
        :locale="locale"
        :empty="t(filter === 'waiting' ? 'rules.emptyWaiting' : admin ? 'rules.emptyAdmin' : 'rules.empty')"
        :row-class="(r: Rule) => (r.status === 'off' ? 'is-muted' : undefined)"
        :row-actions="verbs"
        :row-actions-test-id="(r: Rule) => `rules-actions-${r.id}`"
        @row-dblclick="(r: Rule) => details(r)"
        @row-action="(key: string, r: Rule) => act(key, r)"
      >
        <template #cell-name="{ row }">
          <button type="button" class="fx-rl__open" :data-testid="`rules-open-${row.id}`" @click="details(row)">{{ row.name }}</button>
        </template>
        <template #cell-status="{ row }">
          <span class="fx-rl__status" :class="`is-${row.status}`" :title="standing(row) || undefined" :data-testid="`rules-status-${row.id}`">{{ statusOf(row) }}</span>
        </template>
      </DataTable>
    </template>

    <template v-else-if="step === 'details' && rule">
      <h3 class="fx-rl__head">
        {{ rule.name }}
        <span class="fx-rl__status" :class="`is-${rule.status}`" data-testid="rules-detail-status">{{ statusOf(rule) }}</span>
      </h3>
      <p v-if="standing(rule)" class="fx-rl__note" data-testid="rules-standing">{{ standing(rule) }}</p>
      <dl class="fx-rl__facts" data-testid="rules-facts">
        <template v-for="x in facts" :key="x.key">
          <dt>{{ x.label }}</dt>
          <dd>{{ x.text }}</dd>
        </template>
      </dl>

      <div v-if="admin && awaits(rule)" class="fx-rl__form" data-testid="rules-decide">
        <RuleMatches
          v-if="affected"
          :seen="affected"
          :folder="rule.trigger.folder"
          :hint="t(rule.trigger.type === 'arrive' ? 'rules.affectedArrive' : 'rules.previewSchedule')"
          :locale="locale"
        />
        <p v-else-if="affectedError" class="fx-rl__error" role="alert" data-testid="rules-affected-error">{{ affectedError }}</p>
        <p v-else class="fx-rl__hint">{{ t('rules.looking') }}</p>
        <label class="fx-us__field">
          <span class="fx-us__label">{{ t('rules.note') }}</span>
          <input v-model="note" class="fx-us__input" maxlength="500" data-testid="rules-note" />
          <span class="fx-us__hint">{{ t('rules.noteHint') }}</span>
        </label>
        <div class="fx-rl__bar fx-rl__bar--start">
          <button type="button" class="fx-us__btn fx-us__btn--primary" :disabled="busy || !looked" data-testid="rules-approve" @click="decide(true)">
            {{ t('rules.approve') }}
          </button>
          <button type="button" class="fx-us__btn" :disabled="busy || !note.trim()" data-testid="rules-reject" @click="decide(false)">
            {{ t('rules.reject') }}
          </button>
        </div>
      </div>
      <p v-else-if="admin && rule.status === 'awaiting_approval'" class="fx-rl__hint">{{ t('rules.notDecidable') }}</p>

      <h4 class="fx-rl__sub">{{ t('rules.history') }}</h4>
      <p class="fx-rl__hint">{{ t('rules.historyLead') }}</p>
      <DataTable
        table-id="rules.runs"
        :columns="runColumns"
        :rows="runs"
        row-key="id"
        :locale="locale"
        :empty="t('rules.historyEmpty')"
        :row-class="(x: RuleRun) => (x.state === 'failed' ? 'fx-rl__bad' : undefined)"
      />
      <div class="fx-rl__bar">
        <button v-if="next" type="button" class="fx-us__btn fx-us__btn--quiet" :disabled="busy" data-testid="rules-more" @click="loadRuns(true)">
          {{ t('rules.more') }}
        </button>
        <button type="button" class="fx-us__btn" data-testid="rules-back" @click="home">{{ t('rules.back') }}</button>
      </div>
    </template>

    <form v-else-if="step === 'form'" class="fx-rl__form" data-testid="rules-form" @submit.prevent="preview">
      <h3 class="fx-rl__head">{{ editing ? t('rules.form.editing', { name: editing.name }) : t('rules.new') }}</h3>
      <label class="fx-us__field">
        <span class="fx-us__label">{{ t('rules.form.name') }}</span>
        <input v-model="f.name" class="fx-us__input" maxlength="100" :placeholder="t('rules.form.namePlaceholder')" data-testid="rules-name" />
      </label>

      <div class="fx-us__field">
        <span class="fx-us__label">{{ t('rules.col.folder') }}</span>
        <div class="fx-rl__pick">
          <span class="fx-rl__path" data-testid="rules-folder">{{ ruleFolder(f.folder) || t('rules.form.noFolder') }}</span>
          <button type="button" class="fx-us__btn" :disabled="busy" data-testid="rules-folder-pick" @click="pick('folder')">{{ t('rules.form.choose') }}</button>
        </div>
        <label class="fe-checkbox">
          <input v-model="f.subfolders" type="checkbox" data-testid="rules-subfolders" />
          <span class="fx-us__label">{{ t('rules.form.subfolders') }}</span>
        </label>
      </div>

      <div class="fx-us__field">
        <span class="fx-us__label">{{ t('rules.col.when') }}</span>
        <ChoiceButtons
          :model-value="f.type"
          :options="triggers"
          segmented
          :aria-label="t('rules.col.when')"
          testid-prefix="rules-trigger"
          @update:model-value="(v: string | string[]) => (f.type = String(v) as RuleTriggerType)"
        />
        <span v-if="f.type === 'arrive'" class="fx-us__hint">{{ t('rules.form.arriveHint') }}</span>
      </div>

      <div v-if="f.type === 'schedule'" class="fx-us__grid">
        <div class="fx-us__field">
          <span class="fx-us__label">{{ t('rules.form.every') }}</span>
          <ChoiceButtons
            :model-value="f.every"
            :options="everies"
            segmented
            :aria-label="t('rules.form.every')"
            testid-prefix="rules-every"
            @update:model-value="(v: string | string[]) => (f.every = String(v) as RuleEvery)"
          />
        </div>
        <div v-if="f.every === 'week'" class="fx-us__field">
          <span class="fx-us__label">{{ t('rules.form.weekday') }}</span>
          <ChoiceSelect
            :model-value="f.weekday"
            :options="weekdays"
            :aria-label="t('rules.form.weekday')"
            testid="rules-weekday"
            @update:model-value="(v) => (f.weekday = Number(v))"
          />
        </div>
        <label class="fx-us__field">
          <span class="fx-us__label">{{ t('rules.form.at') }}</span>
          <input v-model="f.at" type="time" class="fx-us__input" required data-testid="rules-at" />
          <span v-if="f.every === 'hour'" class="fx-us__hint">{{ t('rules.form.atHour') }}</span>
        </label>
        <div class="fx-us__field">
          <span class="fx-us__label">{{ t('rules.form.zone') }}</span>
          <TimeZonePicker :locale="locale" :model-value="f.zone" :fallback="zoneFallback" :label="t('rules.form.zone')" testid="rules-zone" @update:model-value="(v: string) => (f.zone = v)" />
        </div>
      </div>

      <fieldset class="fx-rl__set">
        <legend class="fx-us__label">{{ t('rules.form.conditions') }}</legend>
        <p class="fx-rl__hint">{{ t('rules.form.conditionsHint') }}</p>
        <div class="fx-us__grid">
          <label class="fx-us__field">
            <span class="fx-us__label">{{ t('rules.form.pattern') }}</span>
            <input v-model="f.pattern" class="fx-us__input" maxlength="200" :placeholder="t('rules.form.patternPlaceholder')" data-testid="rules-pattern" />
          </label>
          <label class="fx-us__field">
            <span class="fx-us__label">{{ t('rules.form.extensions') }}</span>
            <input v-model="f.extensions" class="fx-us__input" placeholder="pdf, docx" data-testid="rules-extensions" />
          </label>
          <label class="fx-us__field">
            <span class="fx-us__label">{{ t('rules.form.min') }}</span>
            <input v-model="f.min" type="number" min="0" step="any" class="fx-us__input" data-testid="rules-min" />
          </label>
          <label class="fx-us__field">
            <span class="fx-us__label">{{ t('rules.form.max') }}</span>
            <input v-model="f.max" type="number" min="0" step="any" class="fx-us__input" data-testid="rules-max" />
          </label>
          <label v-if="f.type === 'schedule'" class="fx-us__field">
            <span class="fx-us__label">{{ t('rules.form.older') }}</span>
            <input v-model="f.older" type="number" min="1" step="1" class="fx-us__input" data-testid="rules-older" />
          </label>
        </div>
      </fieldset>

      <fieldset class="fx-rl__set">
        <legend class="fx-us__label">{{ t('rules.col.does') }}</legend>
        <div v-for="(a, i) in f.actions" :key="i" class="fx-rl__action" :data-testid="`rules-action-${i}`">
          <div class="fx-rl__pick">
            <div class="fx-rl__type">
              <ChoiceSelect
                :model-value="a.type"
                :options="actionTypes"
                :aria-label="t('rules.form.action', { n: i + 1 })"
                :testid="`rules-action-type-${i}`"
                @update:model-value="(v) => (a.type = String(v) as RuleActionType)"
              />
            </div>
            <button
              v-if="f.actions.length > 1"
              type="button"
              class="fx-us__btn fx-us__btn--quiet"
              :data-testid="`rules-action-remove-${i}`"
              @click="f.actions.splice(i, 1)"
            >
              {{ t('rules.form.removeAction') }}
            </button>
          </div>
          <div v-if="a.type === 'copy' || a.type === 'move'" class="fx-rl__pick">
            <span class="fx-rl__path" :data-testid="`rules-dest-${i}`">{{ ruleFolder(a.folder) || t('rules.form.noFolder') }}</span>
            <button type="button" class="fx-us__btn" :disabled="busy" :data-testid="`rules-dest-pick-${i}`" @click="pick(i)">{{ t('rules.form.choose') }}</button>
          </div>
          <template v-else-if="a.type === 'tag'">
            <input v-model="a.tags" class="fx-us__input" :aria-label="t('rules.form.tags')" :placeholder="t('rules.form.tags')" :data-testid="`rules-tags-${i}`" />
            <ChoiceButtons
              :model-value="a.kind"
              :options="kinds"
              segmented
              :aria-label="t('rules.form.tagKind')"
              :testid-prefix="`rules-tag-kind-${i}`"
              @update:model-value="(v: string | string[]) => (a.kind = String(v) as TagKind)"
            />
          </template>
        </div>
        <button
          v-if="f.actions.length < (state?.limits.actions ?? 3)"
          type="button"
          class="fx-us__btn fx-rl__add"
          data-testid="rules-action-add"
          @click="f.actions.push(blankAction('notify'))"
        >
          {{ t('rules.form.addAction') }}
        </button>
        <p v-if="deletes" class="fx-rl__note" data-testid="rules-trash-note">{{ t('rules.form.trashNote') }}</p>
      </fieldset>

      <div class="fx-rl__bar">
        <button type="button" class="fx-us__btn" data-testid="rules-cancel" @click="home">{{ t('rules.cancel') }}</button>
        <button type="submit" class="fx-us__btn fx-us__btn--primary" :disabled="busy || !complete" data-testid="rules-preview">
          {{ busy ? t('rules.looking') : t('rules.preview') }}
        </button>
      </div>
    </form>

    <template v-else-if="step === 'preview' && seen">
      <h3 class="fx-rl__head">{{ f.name }}</h3>
      <RuleMatches :seen="seen" :folder="f.folder" :hint="t(f.type === 'arrive' ? 'rules.previewArrive' : 'rules.previewSchedule')" :locale="locale">
        <p v-if="deletes" class="fx-rl__note" data-testid="rules-trash-note">{{ t('rules.form.trashNote') }}</p>
      </RuleMatches>
      <div class="fx-rl__bar">
        <button type="button" class="fx-us__btn" :disabled="busy" data-testid="rules-change" @click="step = 'form'">{{ t('rules.back') }}</button>
        <button type="button" class="fx-us__btn fx-us__btn--primary" :disabled="busy" data-testid="rules-save" @click="save">
          {{ t(deletes ? 'rules.saveAsk' : 'rules.save') }}
        </button>
      </div>
    </template>

    <DestinationPickerModal
      :open="picking !== null"
      :api="lister"
      :locale="locale"
      :theme="theme"
      :storages="storages"
      :start-at="pickAt"
      mode="choose"
      @pick="picked"
      @close="picking = null"
    />
  </div>
</template>

<style>
/* ⚠ Only tokens packages/core/src/styles/variables.css declares
   (web/tests/api/themeTokens.test.ts). */
.fx-rl,
.fx-rl__form {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-width: 0;
  font-size: 13px;
}
.fx-rl__lead,
.fx-rl__note,
.fx-rl__hint,
.fx-rl__total,
.fx-rl__error {
  margin: 0;
  overflow-wrap: anywhere;
}
.fx-rl__hint {
  font-size: 12px;
  color: var(--fe-text-muted);
}
.fx-rl__error {
  color: var(--fe-danger);
}
.fx-rl__note {
  padding: 10px 12px;
  border: 1px solid var(--fe-border);
  border-radius: 8px;
  background: var(--fe-bg-elev);
}
.fx-rl__total {
  font-weight: 600;
}
.fx-rl__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  overflow-wrap: anywhere;
}
.fx-rl__sub {
  margin: 6px 0 0;
  font-size: 13px;
  font-weight: 600;
}
.fx-rl__open {
  max-width: 100%;
  padding: 0;
  overflow: hidden;
  border: 0;
  background: none;
  color: inherit;
  font: inherit;
  font-weight: 500;
  text-align: start;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
}
.fx-rl__open:hover {
  text-decoration: underline;
}
.fx-rl__status {
  font-size: 12px;
  font-weight: 500;
  color: var(--fe-text-muted);
}
.fx-rl__status.is-on {
  color: var(--fe-text);
}
.fx-rl__status.is-paused,
.fx-rl__status.is-rejected {
  color: var(--fe-danger);
}
.fx-rl__status.is-awaiting_approval {
  color: var(--fe-warning);
}
.fx-rl__facts {
  display: grid;
  grid-template-columns: minmax(90px, max-content) minmax(0, 1fr);
  gap: 6px 16px;
  margin: 0;
}
.fx-rl__facts dt {
  color: var(--fe-text-muted);
}
.fx-rl__facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}
.fx-rl__bar {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
}
.fx-rl__bar--start {
  justify-content: flex-start;
}
.fx-rl__set {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
  margin: 0;
  padding: 12px;
  border: 1px solid var(--fe-border);
  border-radius: 8px;
}
.fx-rl__action {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--fe-border);
}
.fx-rl__pick {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.fx-rl__type {
  flex: 1;
  min-width: 180px;
}
.fx-rl__path {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
.fx-rl__add {
  align-self: flex-start;
}
.fx-rl__bad {
  color: var(--fe-danger);
}
</style>
