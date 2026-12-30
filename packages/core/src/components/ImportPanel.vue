<script setup lang="ts">
/**
 * ImportPanel - "Import from another cloud": a person brings the files of
 * their own Nextcloud here, without an administrator.
 *
 * One file for every surface: the dialog the "New" menu opens
 * (modals/ImportModal) and the user settings' Import tab draw this panel. It
 * opens on what there is (imports and their results, connected accounts) and
 * walks through one import: the address, signing in at the person's own
 * server, the folder there, the folder here.
 *
 * ⚠ The person never types a password here unless they choose to: the server
 * begins the sign-in, the person allows filex at their own Nextcloud, and the
 * server collects an app password made for it.
 *
 * ⚠ The transfer is an operation of the queue: its progress is in the
 * operations center like any other's, and this panel can be closed.
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import DataTable, { type DataColumn } from './DataTable.vue';
import ChoiceButtons, { type ChoiceOption } from './ChoiceButtons.vue';
import DestinationPickerModal from '../modals/DestinationPickerModal.vue';
import type { ContextAction } from './ContextMenu.vue';
import { useLocale } from '../composables/useLocale';
import type { FileApi } from '../composables/useFileApi';
import type { LocaleCode } from '../types/ExplorerConfig';
import { fileIconTile } from '../lib/fileIcons';
import { trimName, nameRefusal } from '../lib/nameRule';
import {
  importFolderName,
  importHost,
  joinDestination,
  type ImportConflict,
  type ImportFolders,
  type ImportJob,
  type ImportProblem,
  type ImportsClient,
  type ImportSource,
  type ImportsState,
} from '../lib/imports';

const props = defineProps<{
  client: ImportsClient;
  locale: LocaleCode;
  theme?: 'light' | 'dark' | 'auto';
  /** A failed request, said for a person. */
  errorText: (err: unknown, fallback: string) => string;
  /** The folder the person is looking at: where the files are offered to go. */
  startAt?: string;
  /** The explorer's own lister, which knows open vaults. Default: the
   *  client's. */
  lister?: Pick<FileApi, 'index'>;
}>();
const emit = defineEmits<{ (e: 'started', op: Record<string, unknown>): void }>();

const { t, formatDate, formatSize } = useLocale(() => props.locale);

/** The guides for the services filex does not connect to by itself. */
const guidesUrl = 'https://docs.filex.sh/MIGRATE';

type Step = 'home' | 'address' | 'allow' | 'password' | 'folder' | 'target' | 'problems';
const step = ref<Step>('home');
const state = ref<ImportsState | null>(null);
const busy = ref(false);
const error = ref('');

let alive = true;
let timer: ReturnType<typeof setTimeout> | undefined;
onBeforeUnmount(() => {
  alive = false;
  clearTimeout(timer);
});

function later(fn: () => void, ms: number) {
  clearTimeout(timer);
  timer = setTimeout(() => {
    if (alive) fn();
  }, ms);
}

async function attempt<T>(work: () => Promise<T>, fallback: string): Promise<T | undefined> {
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
    state.value = await props.client.state();
  } catch (err) {
    if (alive && !state.value) error.value = props.errorText(err, t('imports.loadFailed'));
  }
  if (step.value === 'home' && state.value?.imports.some((j) => j.running)) later(load, 2000);
}
onMounted(load);

function home() {
  clearTimeout(timer);
  step.value = 'home';
  error.value = '';
  password.value = '';
  void load();
}

const sourceOf = (id: number) => state.value?.sources.find((s) => s.id === id);
const connected = computed(() => state.value?.sources.filter((s) => s.connected) ?? []);
const blocked = computed(() => {
  if (!state.value) return '';
  if (!state.value.enabled) return t('imports.disabled');
  return state.value.can_store ? '' : t('imports.noKey');
});

function fromOf(j: ImportJob): string {
  const src = sourceOf(j.source_id);
  const host = src ? importHost(src.url) : 'Nextcloud';
  return j.source_path ? `${host}/${j.source_path}` : host;
}
const toOf = (j: ImportJob) => j.dest.replace('://', '/').replace(/\/$/, '') || t('imports.destGone');

/** How the last run stands: every figure is the server's. */
function resultOf(j: ImportJob): string {
  const c = j.counts;
  const here = c.copied + c.unchanged;
  if (j.status === 'pending') return t('imports.state.queued');
  if (j.running) return c.found ? t('imports.state.running', { done: here + c.skipped + c.failed, total: c.found }) : t('imports.state.counting');
  const parts = [t('imports.state.here', { n: here, size: formatSize(c.here_bytes) })];
  if (c.skipped) parts.push(t('imports.state.skipped', { n: c.skipped }));
  if (c.failed) parts.push(t('imports.state.failed', { n: c.failed }));
  const head = j.status === 'failed' ? j.message || t('imports.state.stopped') : j.status === 'cancelled' ? t('imports.state.cancelled') : '';
  return head ? `${head} ${parts.join(', ')}` : parts.join(', ');
}

function dateOf(j: ImportJob): string {
  const ms = new Date(j.finished_at ?? j.created_at).getTime();
  return Number.isNaN(ms) ? '' : formatDate(ms);
}

const importColumns = computed<DataColumn<ImportJob>[]>(() => [
  { id: 'from', label: t('imports.col.from'), sortable: true, width: 190, format: fromOf },
  { id: 'result', label: t('imports.col.result'), width: 250, format: resultOf },
  { id: 'to', label: t('imports.col.to'), sortable: true, width: 170, format: toOf },
  {
    id: 'when',
    label: t('imports.col.when'),
    sortable: true,
    sortDir: 'desc',
    width: 120,
    format: dateOf,
    sortValue: (j) => new Date(j.finished_at ?? j.created_at).getTime(),
  },
]);

const confirming = ref('');
function importActions(j: ImportJob): ContextAction[] {
  if (j.running) return [{ key: 'cancel', label: t('imports.action.cancel'), icon: 'close', disabled: busy.value }];
  const usable = !blocked.value && sourceOf(j.source_id)?.connected === true && j.dest !== '';
  return [
    usable
      ? { key: 'again', label: t('imports.action.again'), icon: 'refresh', disabled: busy.value }
      : { key: 'signin', label: t('imports.action.signIn'), icon: 'refresh', disabled: busy.value || !!blocked.value || !sourceOf(j.source_id) },
    { key: 'failed', label: t('imports.action.failed'), icon: 'details', hidden: !j.counts.failed },
    { key: 'skipped', label: t('imports.action.skipped'), icon: 'details', hidden: !j.counts.skipped },
    {
      key: 'remove',
      label: confirming.value === `job-${j.id}` ? t('imports.action.removeConfirm') : t('imports.action.remove'),
      icon: 'delete',
      danger: true,
      disabled: busy.value,
    },
  ];
}

async function onImportAction(key: string, j: ImportJob) {
  if (key === 'cancel') await attempt(() => props.client.cancel(j.op_id), 'imports.failed');
  else if (key === 'again') {
    const run = await attempt(() => props.client.again(j.id), 'imports.failed');
    if (run) emit('started', run.op);
  } else if (key === 'signin') {
    address.value = sourceOf(j.source_id)?.url ?? '';
    openAddress();
    return;
  } else if (key === 'failed' || key === 'skipped') {
    await openProblems(j, key);
    return;
  } else if (key === 'remove') {
    if (confirming.value !== `job-${j.id}`) {
      confirming.value = `job-${j.id}`;
      return;
    }
    confirming.value = '';
    await attempt(() => props.client.remove(j.id), 'imports.failed');
  }
  await load();
}

const sourceColumns = computed<DataColumn<ImportSource>[]>(() => [
  { id: 'host', label: t('imports.col.server'), sortable: true, width: 220, format: (s) => importHost(s.url) },
  { id: 'login', label: t('imports.col.account'), sortable: true, width: 200, format: (s) => s.login },
]);
function sourceActions(s: ImportSource): ContextAction[] {
  return [
    {
      key: 'disconnect',
      label: confirming.value === `src-${s.id}` ? t('imports.action.disconnectConfirm') : t('imports.action.disconnect'),
      icon: 'delete',
      danger: true,
      disabled: busy.value,
    },
  ];
}
async function onSourceAction(s: ImportSource) {
  if (confirming.value !== `src-${s.id}`) {
    confirming.value = `src-${s.id}`;
    return;
  }
  confirming.value = '';
  await attempt(() => props.client.disconnect(s.id), 'imports.failed');
  await load();
}

/* ── what could not be brought ───────────────────────────────────────── */
const problems = ref<ImportProblem[]>([]);
const problemsOf = ref<{ job: ImportJob; state: 'failed' | 'skipped' } | null>(null);
const problemsNext = ref(0);
const problemColumns = computed<DataColumn<ImportProblem>[]>(() => [
  { id: 'path', label: t('imports.col.file'), sortable: true, width: 320, format: (p) => (p.is_folder ? `${p.path}/` : p.path) },
  { id: 'why', label: t('imports.col.why'), sortable: true, width: 280, format: (p) => p.message },
]);
async function openProblems(job: ImportJob, which: 'failed' | 'skipped') {
  problems.value = [];
  problemsNext.value = 0;
  problemsOf.value = { job, state: which };
  clearTimeout(timer);
  step.value = 'problems';
  await moreProblems();
}
async function moreProblems() {
  const of = problemsOf.value;
  if (!of) return;
  const page = await attempt(() => props.client.problems(of.job.id, of.state, problemsNext.value), 'imports.failed');
  if (!page) return;
  problems.value = [...problems.value, ...page.problems];
  problemsNext.value = page.next;
}

/* ── one: whose files ────────────────────────────────────────────────── */
const address = ref('');
const login = ref('');
const password = ref('');
const source = ref<ImportSource | null>(null);
const loginUrl = ref('');
const signInKey = ref('');
/** How long the sign-in at the other server stands (the server's own limit). */
const SIGN_IN_LIFE = 20 * 60_000;
let signInEnds = 0;

function openAddress() {
  clearTimeout(timer);
  error.value = '';
  step.value = 'address';
}

async function begin() {
  if (!address.value.trim()) return;
  const flow = await attempt(() => props.client.connect(address.value), 'imports.failed');
  if (!flow) return;
  address.value = flow.url;
  loginUrl.value = flow.login_url;
  signInKey.value = flow.sign_in;
  signInEnds = Date.now() + SIGN_IN_LIFE;
  step.value = 'allow';
  later(poll, 3000);
}

/** The question got no answer that says anything about the sign-in: no
 *  connection, a server that is restarting or busy, or the other server not
 *  answering just now. It stands, and is asked about again. */
function unanswered(err: unknown): boolean {
  const { status, code } = (err ?? {}) as { status?: number; code?: string };
  return !status || status >= 500 || status === 408 || status === 429 || code === 'import_source_unreachable';
}

/** One question at a time, a pause between them: the password is handed out
 *  once, so two questions under way could lose it. */
async function poll() {
  const key = signInKey.value;
  if (step.value !== 'allow') return;
  try {
    const got = await props.client.poll(key);
    if (!alive || step.value !== 'allow' || key !== signInKey.value) return;
    error.value = '';
    if (got.source) {
      await use(got.source);
      return;
    }
  } catch (err) {
    if (!alive || step.value !== 'allow' || key !== signInKey.value) return;
    error.value = props.errorText(err, t('imports.failed'));
    if (!unanswered(err) || Date.now() >= signInEnds) {
      step.value = 'address';
      return;
    }
  }
  later(poll, 3000);
}

async function withPassword() {
  const got = await attempt(() => props.client.connectPassword(address.value, login.value, password.value), 'imports.failed');
  if (!got) return;
  password.value = '';
  await use(got);
}

/* ── two: which folder there ─────────────────────────────────────────── */
const there = ref<ImportFolders | null>(null);
const tile = fileIconTile({ type: 'dir', basename: '' });

async function use(s: ImportSource) {
  source.value = s;
  there.value = null;
  step.value = 'folder';
  await goTo('');
}

async function goTo(folder: string) {
  const got = await attempt(() => props.client.folders(source.value!.id, folder), 'imports.failed');
  if (got) there.value = got;
}

const crumbs = computed(() => {
  const parts = (there.value?.in ?? '').split('/').filter(Boolean);
  return parts.map((name, i) => ({ name, path: parts.slice(0, i + 1).join('/') }));
});

/* ── three: where to, and what about a file that is there ────────────── */
const dest = ref('');
const into = ref('');
const conflict = ref<ImportConflict>('skip');
const keep = ref(false);
const picking = ref(false);
const storages = ref<string[]>([]);

const conflictChoices = computed<ChoiceOption[]>(() =>
  (['skip', 'overwrite', 'keep_both'] as const).map((v) => ({
    value: v,
    label: t(`imports.conflict.${v}`),
    help: t(`imports.conflict.${v}Help`),
  })),
);

async function openTarget() {
  into.value = importFolderName(there.value?.in ?? '');
  const root = await attempt(() => props.client.index(''), 'imports.failed');
  if (!root) return;
  storages.value = root.storages ?? [];
  if (!dest.value) {
    const at = props.startAt ?? '';
    dest.value = at.includes('://') ? at : storages.value.length ? `${storages.value[0]}://` : '';
  }
  step.value = 'target';
}

const target = computed(() => joinDestination(dest.value, trimName(into.value)));
const intoWrong = computed(() => {
  const name = trimName(into.value);
  return name !== '' && !!nameRefusal(name);
});
const shownTarget = computed(() => target.value.replace('://', '/').replace(/\/$/, ''));

async function start() {
  if (!source.value || !there.value || !dest.value || intoWrong.value) return;
  const req = {
    source_id: source.value.id,
    source_folder: there.value.in,
    dest: target.value,
    conflict: conflict.value,
    keep: keep.value,
  };
  const run = await attempt(() => props.client.start(req), 'imports.failed');
  if (!run) return;
  emit('started', run.op);
  home();
}

const lister = computed(() => props.lister ?? { index: props.client.index });
const stepNo = computed(() => ({ address: 1, allow: 1, password: 1, folder: 2, target: 3 })[step.value as string] ?? 0);
</script>

<template>
  <div class="fx-im" data-testid="import-panel" :data-step="step">
    <p v-if="stepNo" class="fx-im__step">{{ t('imports.step', { n: stepNo, total: 3 }) }}</p>
    <p v-if="error" class="fx-im__error" role="alert" data-testid="import-error">{{ error }}</p>

    <template v-if="step === 'home'">
      <p class="fx-im__lead">{{ t('imports.lead') }}</p>
      <p class="fx-im__hint">
        {{ t('imports.elsewhere') }}
        <a :href="guidesUrl" target="_blank" rel="noopener noreferrer" data-testid="import-guides">{{
          t('imports.elsewhereLink')
        }}</a>
      </p>
      <p v-if="blocked" class="fx-im__note" data-testid="import-blocked">{{ blocked }}</p>
      <div class="fx-im__bar">
        <button
          type="button"
          class="fe-btn fe-btn--primary"
          data-fe-autofocus
          data-testid="import-new"
          :disabled="!state || !!blocked"
          @click="openAddress"
        >
          {{ t('imports.new') }}
        </button>
      </div>
      <DataTable
        v-if="state?.imports.length"
        table-id="account.imports"
        :columns="importColumns"
        :rows="state.imports"
        row-key="id"
        :locale="locale"
        :theme="theme"
        :aria-label="t('imports.title')"
        :row-actions="importActions"
        :row-actions-test-id="(j: ImportJob) => `import-actions-${j.id}`"
        @row-action="(key: string, j: ImportJob) => void onImportAction(key, j)"
      />
      <template v-if="connected.length">
        <h3 class="fx-im__head">{{ t('imports.sources') }}</h3>
        <DataTable
          table-id="account.import-sources"
          :columns="sourceColumns"
          :rows="connected"
          row-key="id"
          :locale="locale"
          :theme="theme"
          :aria-label="t('imports.sources')"
          :row-actions="sourceActions"
          :row-actions-test-id="(s: ImportSource) => `import-source-actions-${s.id}`"
          @row-action="(_key: string, s: ImportSource) => void onSourceAction(s)"
        />
      </template>
    </template>

    <template v-else-if="step === 'problems'">
      <p class="fx-im__lead">{{ t(problemsOf?.state === 'skipped' ? 'imports.skippedLead' : 'imports.failedLead') }}</p>
      <DataTable
        table-id="account.import-problems"
        :columns="problemColumns"
        :rows="problems"
        row-key="path"
        :locale="locale"
        :theme="theme"
        :loading="busy && !problems.length"
        :aria-label="t('imports.failedLead')"
      />
      <div class="fx-im__bar">
        <button type="button" class="fe-btn" @click="home">{{ t('imports.back') }}</button>
        <button v-if="problemsNext" type="button" class="fe-btn" :disabled="busy" data-testid="import-problems-more" @click="moreProblems">
          {{ t('imports.more') }}
        </button>
      </div>
    </template>

    <form v-else-if="step === 'address'" class="fx-im__form" @submit.prevent="begin">
      <div v-if="connected.length" class="fx-im__known">
        <span class="fe-field__label">{{ t('imports.connected') }}</span>
        <button
          v-for="s in connected"
          :key="s.id"
          type="button"
          class="fe-btn fx-im__account"
          :disabled="busy"
          :data-testid="`import-use-${s.id}`"
          @click="use(s)"
        >
          {{ t('imports.useAccount', { login: s.login, host: importHost(s.url) }) }}
        </button>
      </div>
      <label class="fe-field">
        <span class="fe-field__label">{{ t('imports.address') }}</span>
        <input
          v-model="address"
          class="fe-input"
          type="text"
          inputmode="url"
          autocapitalize="off"
          autocomplete="url"
          spellcheck="false"
          dir="ltr"
          placeholder="cloud.example.com"
          data-testid="import-address"
        />
        <span class="fx-im__hint">{{ t('imports.addressHint') }}</span>
      </label>
      <div class="fx-im__bar">
        <button type="button" class="fe-btn" :disabled="busy" @click="home">{{ t('imports.back') }}</button>
        <button type="submit" class="fe-btn fe-btn--primary" :disabled="busy || !address.trim()" data-testid="import-connect">
          {{ busy ? t('imports.asking') : t('imports.next') }}
        </button>
      </div>
    </form>

    <div v-else-if="step === 'allow'" class="fx-im__form">
      <p class="fx-im__lead">{{ t('imports.allowLead', { host: importHost(address) }) }}</p>
      <!-- A link the person clicks, not a window this page opens: a browser
           stops those once a request has come between. -->
      <a class="fe-btn fe-btn--primary fx-im__open" :href="loginUrl" target="_blank" rel="noopener noreferrer" data-testid="import-open-login">
        {{ t('imports.allowOpen', { host: importHost(address) }) }}
      </a>
      <p class="fx-im__hint" role="status" data-testid="import-waiting">{{ t('imports.allowWaiting') }}</p>
      <div class="fx-im__bar">
        <button type="button" class="fe-btn" @click="openAddress">{{ t('imports.back') }}</button>
        <button type="button" class="fe-btn" data-testid="import-by-password" @click="step = 'password'">
          {{ t('imports.byPassword') }}
        </button>
      </div>
    </div>

    <form v-else-if="step === 'password'" class="fx-im__form" @submit.prevent="withPassword">
      <p class="fx-im__hint">{{ t('imports.passwordHint') }}</p>
      <label class="fe-field">
        <span class="fe-field__label">{{ t('imports.login') }}</span>
        <input v-model="login" class="fe-input" type="text" autocapitalize="off" autocomplete="off" spellcheck="false" data-testid="import-login" />
      </label>
      <label class="fe-field">
        <span class="fe-field__label">{{ t('imports.password') }}</span>
        <input v-model="password" class="fe-input" type="password" autocomplete="off" data-testid="import-password" />
      </label>
      <div class="fx-im__bar">
        <button type="button" class="fe-btn" :disabled="busy" @click="openAddress">{{ t('imports.back') }}</button>
        <button type="submit" class="fe-btn fe-btn--primary" :disabled="busy || !login.trim() || !password" data-testid="import-password-submit">
          {{ busy ? t('imports.asking') : t('imports.next') }}
        </button>
      </div>
    </form>

    <div v-else-if="step === 'folder'" class="fx-im__form">
      <p class="fx-im__lead">{{ t('imports.folderLead') }}</p>
      <nav class="fx-im__crumbs" :aria-label="t('imports.folderLead')">
        <button type="button" class="fx-im__crumb" :disabled="busy" @click="goTo('')">{{ source ? importHost(source.url) : '' }}</button>
        <template v-for="c in crumbs" :key="c.path">
          <span aria-hidden="true">/</span>
          <button type="button" class="fx-im__crumb" :disabled="busy" @click="goTo(c.path)">{{ c.name }}</button>
        </template>
      </nav>
      <ul class="fx-im__list" data-testid="import-folders" :aria-busy="busy ? 'true' : undefined">
        <li v-for="f in there?.folders ?? []" :key="f.path">
          <button type="button" class="fx-im__row" :disabled="busy" @click="goTo(f.path)">
            <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/fileIcons -->
            <span class="fx-im__icon" aria-hidden="true" v-html="tile"></span>
            <span class="fx-im__name">{{ f.name }}</span>
          </button>
        </li>
        <li v-if="there && !there.folders.length" class="fx-im__none">{{ t('imports.noFolders') }}</li>
      </ul>
      <p v-if="there" class="fx-im__hint">{{ t('imports.filesHere', { n: there.files, size: formatSize(there.bytes) }) }}</p>
      <div class="fx-im__bar">
        <button type="button" class="fe-btn" :disabled="busy" @click="openAddress">{{ t('imports.back') }}</button>
        <button type="button" class="fe-btn fe-btn--primary" :disabled="busy || !there" data-testid="import-choose-folder" @click="openTarget">
          {{ there?.in ? t('imports.chooseFolder', { name: importFolderName(there.in) }) : t('imports.chooseAll') }}
        </button>
      </div>
    </div>

    <form v-else class="fx-im__form" @submit.prevent="start">
      <div class="fe-field">
        <span class="fe-field__label">{{ t('imports.dest') }}</span>
        <div class="fx-im__dest">
          <span class="fx-im__path" data-testid="import-dest">{{ dest.replace('://', '/') || t('imports.destNone') }}</span>
          <button type="button" class="fe-btn" :disabled="busy" data-testid="import-pick-dest" @click="picking = true">
            {{ t('imports.destChange') }}
          </button>
        </div>
      </div>
      <label class="fe-field">
        <span class="fe-field__label">{{ t('imports.into') }}</span>
        <input v-model="into" class="fe-input" type="text" autocomplete="off" data-testid="import-into" />
        <span v-if="intoWrong" class="fx-im__error" role="alert">{{ t('modal.newfolder.invalid') }}</span>
        <span v-else class="fx-im__hint" data-testid="import-target">{{ t('imports.target', { path: shownTarget }) }}</span>
      </label>
      <div class="fe-field">
        <span class="fe-field__label">{{ t('imports.conflict') }}</span>
        <ChoiceButtons
          :model-value="conflict"
          :options="conflictChoices"
          :aria-label="t('imports.conflict')"
          testid-prefix="import-conflict"
          @update:model-value="(v: string | string[]) => (conflict = String(v) as ImportConflict)"
        />
      </div>
      <label class="fe-checkbox">
        <input v-model="keep" type="checkbox" data-testid="import-keep" />
        <span>{{ t('imports.keep') }}</span>
      </label>
      <p class="fx-im__hint">{{ t(keep ? 'imports.keepOn' : 'imports.keepOff') }}</p>
      <div class="fx-im__bar">
        <button type="button" class="fe-btn" :disabled="busy" @click="step = 'folder'">{{ t('imports.back') }}</button>
        <button type="submit" class="fe-btn fe-btn--primary" :disabled="busy || !dest || intoWrong" data-testid="import-start">
          {{ busy ? t('imports.starting') : t('imports.start') }}
        </button>
      </div>
    </form>

    <DestinationPickerModal
      :open="picking"
      :api="lister"
      :locale="locale"
      :theme="theme"
      :storages="storages"
      :start-at="dest"
      mode="choose"
      @pick="(p: string) => { dest = p; picking = false; }"
      @close="picking = false"
    />
  </div>
</template>

<style>
/* ⚠ Only tokens packages/core/src/styles/variables.css declares
   (web/tests/api/themeTokens.test.ts). */
.fx-im {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-width: 0;
}
.fx-im__form {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-width: 0;
}
.fx-im__lead,
.fx-im__note,
.fx-im__step,
.fx-im__hint,
.fx-im__error {
  margin: 0;
  overflow-wrap: anywhere;
}
.fx-im__step,
.fx-im__hint {
  font-size: 12px;
  color: var(--fe-text-muted);
}
.fx-im__error {
  color: var(--fe-danger);
}
.fx-im__note {
  padding: 10px 12px;
  border: 1px solid var(--fe-border);
  border-radius: 8px;
  background: var(--fe-bg-elev);
}
.fx-im__head {
  margin: 6px 0 0;
  font-size: 13px;
  font-weight: 600;
}
.fx-im__bar {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
}
.fx-im__known {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 6px;
}
.fx-im__account {
  max-width: 100%;
  overflow-wrap: anywhere;
  white-space: normal;
  text-align: start;
}
.fx-im__open {
  align-self: flex-start;
  max-width: 100%;
  text-decoration: none;
  white-space: normal;
}
.fx-im__crumbs {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  color: var(--fe-text-muted);
}
.fx-im__crumb {
  padding: 2px 4px;
  border: 0;
  border-radius: 4px;
  background: none;
  color: var(--fe-text);
  font: inherit;
  cursor: pointer;
  overflow-wrap: anywhere;
}
.fx-im__list {
  max-height: 260px;
  margin: 0;
  padding: 4px;
  overflow: auto;
  list-style: none;
  border: 1px solid var(--fe-border);
  border-radius: 8px;
}
.fx-im__row {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 6px 8px;
  border: 0;
  border-radius: 6px;
  background: none;
  color: var(--fe-text);
  font: inherit;
  text-align: start;
  cursor: pointer;
}
.fx-im__crumb:hover:not(:disabled),
.fx-im__row:hover:not(:disabled) {
  background: var(--fe-bg-hover);
}
.fx-im__icon {
  display: inline-flex;
  flex: none;
  width: 20px;
  height: 20px;
}
.fx-im__icon svg {
  width: 100%;
  height: 100%;
}
.fx-im__name {
  min-width: 0;
  overflow-wrap: anywhere;
}
.fx-im__none {
  padding: 10px;
  color: var(--fe-text-muted);
}
.fx-im__dest {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.fx-im__path {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
</style>
