<script setup lang="ts">
/**
 * DestinationPickerModal — "choose a folder", as one component.
 *
 * # Why it exists
 *
 * `Move to…` and `Copy to…` were missing from the selection bar, and the
 * missing part was never the verb: `transferItems` already moves and copies,
 * across storages, and cut+paste has always done it. What did not exist
 * anywhere in the client was a way to SAY WHERE. `dirsOnly` — the backend's
 * folders-only listing — had zero consumers; `api.subfolders()` had been
 * written and never called.
 *
 * # Why a component and not two buttons' private dialog
 *
 * `NewDocumentModal` already grew a private one-level browser for its own
 * "where should this go?" question. A second private copy for Move/Copy is how
 * the two start disagreeing — about what a writable folder is, about whether an
 * unwritable one is hidden or greyed, about what sits above a storage root. So
 * this takes its inputs as props and answers with one event, and the rules live
 * in `lib/destinationTree.ts` where they can be tested without a DOM. Anything
 * that needs a folder — Move, Copy, the new-document flow, an app plugin's
 * `file-chooser` and an app's save-as (AppFrame, `mode="save"`) — mounts
 * this.
 *
 * # Contract
 *
 *   <DestinationPickerModal
 *     :open="show" :api="api" :locale="locale"
 *     :storages="['main','s3']"        // drive names; >1 adds a drives level
 *     :start-at="'main://belgeler'"     // where to open (the current folder)
 *     :moving="['main://belgeler/eski']" // folders that may not be the target
 *     mode="move"                        // move | copy | choose | save: the title and the button
 *     @pick="(wirePath) => …"
 *     @close="show = false"
 *   />
 *
 * `pick` emits an adapter-qualified wire path — exactly what `api.copy` and
 * `api.moveAsync` take.
 */
import { computed, inject, ref, watch } from 'vue';
import { E2E_NAME_VIEW } from '../composables/useE2eNames';
import Modal from './Modal.vue';
import { useLocale } from '../composables/useLocale';
import type { FileApi, ManagerResponse } from '../composables/useFileApi';
import type { LocaleCode, SearchAccount } from '../types/ExplorerConfig';
import { encryptedFolderTile, fileIconTile } from '../lib/fileIcons';
import { useLookVars, type LookedNode } from '../lib/folderLook';
import {
  DRIVES,
  type DestinationRow,
  blockedReason,
  crumbsOfWire,
  destinationRows,
  driveRows,
  initialLocation,
  labelOfWire,
  parentOfWire,
  permAllowsWrite,
  vaultBlocked,
  vaultDeadEnd,
  vaultOfWire,
} from '../lib/destinationTree';

const props = defineProps<{
  open: boolean;
  api: Pick<FileApi, 'index'>;
  locale: LocaleCode;
  /** Storage names. More than one adds a drives level above the roots. */
  storages?: string[];
  /** Wire path to open at — normally the folder the user is looking at. */
  startAt?: string;
  /**
   * Folders that must not be offered: what is being moved. A destination equal
   * to one of these, or inside one, is shown greyed with a reason rather than
   * hidden, because a folder that silently vanishes reads as data loss.
   */
  moving?: string[];
  /**
   * Titles the dialog and names its confirm button. `save` is an app's
   * save-as (`file.saveAs`, AppFrame): "Save here". `send` is a host's files
   * (the desktop app's "Send to filex"): "Send here".
   */
  mode?: 'move' | 'copy' | 'choose' | 'save' | 'send';
  /**
   * The dialog's title, when the caller has a better one than the mode's —
   * an app's save-as names the app and the file (security review UI-14:
   * what filex draws for an app says who is asking).
   */
  title?: string;
  /** The explorer's theme, for a dialog drawn outside its root. */
  theme?: 'light' | 'dark' | 'auto';
  /**
   * What the answer is. `dir` (the default) is the folder you are standing in;
   * `file` lists the files too and the answer is the one you tick — an app
   * plugin's `file-chooser` asks for this. A file pick has no write check:
   * the chooser reads, it never writes.
   */
  pick?: 'dir' | 'file';
  /** The parent is running the operation: the dialog stays up but inert. */
  busy?: boolean;
  /**
   * wiring:e2 vault — the vault folders the explorer knows (opened here, or
   * remembered). The listings add the ones the server names
   * (`e2e_vault`, `e2e_vault_root`); `api` lists an open vault from its index.
   */
  vaultRoots?: string[];
  /** wiring:e2 vault — the vault the items are in; null or absent: outside
   *  every vault. Inside a vault only that vault is a destination; outside,
   *  no vault is (docs/E2E-VAULT-FORMAT.md: that is an upload or a download). */
  vaultFrom?: string | null;
  /** The accounts the answer may be in, `account` being the one these folders
   *  are of. More than one draws them above the folders; choosing another is
   *  the caller's to carry out (`account` event). */
  accounts?: SearchAccount[];
  account?: string;
  /** The folder that was chosen last and could not take it, and why: said
   *  while it is the one shown. It can be chosen again. */
  refused?: { path: string; text: string } | null;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'pick', path: string): void;
  (e: 'account', id: string): void;
}>();

const { t } = useLocale(() => props.locale);

const at = ref<string>(DRIVES);
const rows = ref<DestinationRow[]>([]);
const loading = ref(false);
/** The listing of `at` itself — what says whether the CURRENT folder is writable. */
const here = ref<ManagerResponse | undefined>(undefined);
const failed = ref(false);

const multiDrive = computed(() => (props.storages?.length ?? 0) > 1);
const drivesLabel = computed(() => t('destpicker.drives'));
const pickingFile = computed(() => props.pick === 'file');
/** The file ticked in this folder — file pick only. */
const picked = ref<string | null>(null);

/**
 * One listing cache for the life of the dialog.
 *
 * Walking up and back down is the normal way people use a picker, and without
 * this every Up button press costs another round trip to a storage that may be
 * an S3 bucket on another continent.
 */
let cache = new Map<string, ManagerResponse>();

/* wiring:e2 vault — vault folders the listings of this dialog named. */
const learnedVaults = ref<string[]>([]);
function learnVault(root: string): void {
  const r = String(root ?? '').replace(/\/+$/, '');
  if (r && !learnedVaults.value.includes(r)) learnedVaults.value = [...learnedVaults.value, r];
}
function vaultOf(p: string): string | null {
  return vaultOfWire(p, [...(props.vaultRoots ?? []), ...learnedVaults.value]);
}

watch(
  () => props.open,
  (isOpen) => {
    if (!isOpen) return;
    cache = new Map();
    learnedVaults.value = [];
    void goTo(initialLocation(props.startAt, props.storages));
  },
  { immediate: true },
);

/* wiring:e2 names — folders inside an encrypted folder are offered under
 * their plaintext names (the explorer's one name view), and the key file and
 * long-name sidecars are never offered at all. */
const e2eNameView = inject(E2E_NAME_VIEW, null);

async function load(path: string): Promise<ManagerResponse | undefined> {
  const hit = cache.get(path);
  if (hit) return hit;
  try {
    let resp = await props.api.index(path);
    /* wiring:e2 vault */
    if (typeof resp.e2e_vault_root === 'string' && resp.e2e_vault_root) learnVault(resp.e2e_vault_root);
    for (const f of resp.files ?? []) if (f.type === 'dir' && f.e2e_vault) learnVault(f.path);
    if (e2eNameView) {
      const root = typeof resp.e2e_root === 'string' && resp.e2e_root ? resp.e2e_root : null;
      resp = { ...resp, files: await e2eNameView.decorate(resp.files ?? [], { root }) };
    }
    cache.set(path, resp);
    return resp;
  } catch {
    // A folder that cannot be listed is a folder that cannot be offered. The
    // dialog says so in its own body; a listing failure inside a picker is not
    // an error the host should be made to toast.
    return undefined;
  }
}

async function goTo(path: string): Promise<void> {
  at.value = path;
  failed.value = false;
  picked.value = null;
  if (path === DRIVES) {
    here.value = undefined;
    rows.value = driveRows(props.storages, props.moving);
    return;
  }
  loading.value = true;
  const resp = await load(path);
  // A second navigation may have started while this listing was in flight;
  // only the newest one gets to write the rows.
  if (at.value !== path) return;
  loading.value = false;
  here.value = resp;
  failed.value = !resp;
  /* wiring:e2 vault — inside a vault the items do not come from, a server
     listing is the vault's layout on the storage (`v/`, packs): no rows. */
  const inVault = vaultOf(path);
  const shown = inVault && inVault !== (props.vaultFrom ?? null) ? [] : resp?.files;
  rows.value = destinationRows(shown, props.moving, { files: pickingFile.value }).map((row): DestinationRow => {
    /* wiring:e2 vault — a vault reads as one, and the rule closes what it must. */
    if (row.kind !== 'dir') return row;
    const isVault = vaultOf(row.path) === row.path.replace(/\/+$/, '');
    const dead = !row.blocked && vaultDeadEnd(row.path, props.vaultFrom ?? null, vaultOf);
    return { ...row, vault: isVault, blocked: dead ? 'vault' : row.blocked };
  });
}

const parent = computed(() => parentOfWire(at.value, multiDrive.value));
const crumbs = computed(() =>
  crumbsOfWire(at.value).map((c) => ({ ...c, label: e2eNameView?.segmentLabel(c.path) ?? c.label })),
);

/** Why the CURRENT folder cannot be chosen, or null when it can. */
const hereBlocked = computed(() => blockedReason(at.value, props.moving));
/** wiring:e2 vault — why the vault rule refuses the CURRENT folder. A file
 *  pick reads (an app's chooser): it asks the server for the file by its path,
 *  which a vault never answers, so it is refused the same way. */
const hereVault = computed(() => {
  void learnedVaults.value;
  return vaultBlocked(at.value, props.vaultFrom ?? null, vaultOf);
});

const hereWritable = computed(() => {
  if (at.value === DRIVES) return false;
  if (!here.value) return false;
  if (here.value.read_only) return false;
  return permAllowsWrite(here.value.perm as string | undefined);
});

const canChoose = computed(() => {
  if (props.busy || at.value === DRIVES) return false;
  if (hereVault.value) return false; /* wiring:e2 vault */
  if (pickingFile.value) return picked.value !== null;
  return hereWritable.value && hereBlocked.value === null;
});

/**
 * Is the line under the list a REFUSAL or a prompt?
 *
 * "Open a storage to choose a folder inside it" is not a mistake anybody made —
 * it is the drives level telling you what to do next. Painting it in the danger
 * colour, which is what happened the first time this was drawn, makes the very
 * first screen of the dialog look like something has gone wrong.
 */
const reasonIsRefusal = computed(() => at.value !== DRIVES && !(pickingFile.value && !failed.value));

/** The one line under the list that says why Choose is off, if it is. */
const reason = computed<string>(() => {
  if (at.value === DRIVES) return t('destpicker.pick_a_drive');
  if (pickingFile.value) {
    if (failed.value) return t('destpicker.unreadable');
    if (hereVault.value) return t('destpicker.blocked.vault_in'); /* wiring:e2 vault */
    return picked.value === null ? t('destpicker.pick_a_file') : '';
  }
  if (hereBlocked.value === 'self') return t('destpicker.blocked.self');
  if (hereBlocked.value === 'descendant') return t('destpicker.blocked.descendant');
  if (hereVault.value === 'into') return t('destpicker.blocked.vault_in'); /* wiring:e2 vault */
  if (hereVault.value === 'out') return t('destpicker.blocked.vault_out');
  if (failed.value) return t('destpicker.unreadable');
  if (here.value && !hereWritable.value) return t('destpicker.readonly_here');
  return '';
});

const dialogTitle = computed(() => {
  if (props.title) return props.title;
  if (props.mode === 'move') return t('destpicker.title.move');
  if (props.mode === 'copy') return t('destpicker.title.copy');
  if (props.mode === 'save') return t('destpicker.title.save');
  return pickingFile.value ? t('destpicker.title.choose_file') : t('destpicker.title.choose');
});

const confirmLabel = computed(() => {
  if (props.mode === 'move') return t('destpicker.confirm.move');
  if (props.mode === 'copy') return t('destpicker.confirm.copy');
  if (props.mode === 'save') return t('destpicker.confirm.save');
  if (props.mode === 'send') return t('destpicker.confirm.send');
  return pickingFile.value ? t('destpicker.confirm.choose_file') : t('destpicker.confirm.choose');
});

/** What the line under the list names: the ticked file, else the folder. */
const targetName = computed(() =>
  pickingFile.value && picked.value !== null
    ? labelOfWire(picked.value, drivesLabel.value)
    : labelOfWire(at.value, drivesLabel.value),
);

/*
 * A folder row is drawn by the same two calls as a folder in the listing
 * behind the dialog (lib/fileIcons, lib/folderLook): its padlock when it is
 * encrypted, its color and its emblem when it has an appearance (GitHub #157,
 * task #426). Before 0.67 the rows drew a glyph of their own, the default
 * folder for every one, so a team that sorts its folders by color lost the
 * colors exactly where it chooses where things go.
 */
const lookOf = useLookVars();

/** The row as a listing node, for the tile and its look. */
function rowNode(row: DestinationRow): LookedNode & { type: string; basename: string; e2e?: boolean } {
  return row.kind === 'file'
    ? { type: 'file', basename: row.label }
    : { type: 'dir', basename: row.label, e2e: row.e2e === true, look: row.look ?? null };
}

function rowIcon(row: DestinationRow): string {
  const node = rowNode(row);
  return node.e2e ? encryptedFolderTile(node) : fileIconTile(node);
}

function rowLook(row: DestinationRow): Record<string, string> | undefined {
  return row.kind === 'dir' ? lookOf(rowNode(row)) : undefined;
}

function rowTitle(row: DestinationRow): string {
  if (row.kind === 'file') return row.label;
  if (row.blocked === 'self') return t('destpicker.blocked.self');
  if (row.blocked === 'descendant') return t('destpicker.blocked.descendant');
  if (row.blocked === 'vault') return t(props.vaultFrom ? 'destpicker.blocked.vault_out' : 'destpicker.blocked.vault_in'); /* wiring:e2 vault */
  if (!row.writable) return t('destpicker.readonly');
  return row.label;
}

function openRow(row: DestinationRow): void {
  // A file is the answer, not a place to go.
  if (row.kind === 'file') {
    picked.value = row.path;
    return;
  }
  // A blocked row is a dead end — everything under it is blocked too — so
  // walking into it would be navigation that cannot end anywhere.
  if (row.blocked) return;
  void goTo(row.path);
}

function choose(): void {
  if (!canChoose.value) return;
  emit('pick', pickingFile.value && picked.value !== null ? picked.value : at.value);
}
</script>

<template>
  <Modal
    :open="open"
    :title="dialogTitle"
    size="md"
    :locale="locale"
    :theme="theme"
    :busy="busy"
    @close="emit('close')"
  >
    <div class="fe-destpick" data-testid="destpicker">
      <div
        v-if="(accounts?.length ?? 0) > 1"
        class="fe-destpick__accounts"
        role="group"
        :aria-label="t('destpicker.accounts')"
      >
        <button
          v-for="a in accounts"
          :key="a.id"
          type="button"
          class="fe-destpick__account"
          :class="{ 'is-current': a.id === account }"
          :aria-pressed="a.id === account"
          :disabled="busy"
          :data-testid="'destpicker-account-' + a.id"
          @click="emit('account', a.id)"
        >
          <span class="fe-destpick__accountdot" aria-hidden="true" :style="{ background: a.color }"></span>
          <span class="fe-destpick__accounttext">
            <bdi>{{ a.label }}</bdi>
            <small v-if="a.detail"><bdi>{{ a.detail }}</bdi></small>
          </span>
        </button>
      </div>
      <div class="fe-destpick__bar">
        <button
          type="button"
          class="fe-destpick__up"
          :disabled="!parent"
          :title="t('destpicker.up')"
          :aria-label="t('destpicker.up')"
          data-testid="destpicker-up"
          @click="goTo(parent as string)"
        >
          <svg
            class="fe-ficon"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
            focusable="false"
          >
            <path d="M12 19V5M5 12l7-7 7 7" />
          </svg>
        </button>
        <nav class="fe-destpick__crumbs" :aria-label="t('destpicker.crumbs')">
          <button
            v-if="multiDrive"
            type="button"
            class="fe-destpick__crumb"
            :class="{ 'is-current': at === DRIVES }"
            @click="goTo(DRIVES)"
          >
            {{ drivesLabel }}
          </button>
          <template v-for="c in crumbs" :key="c.path">
            <span class="fe-destpick__sep" aria-hidden="true">/</span>
            <button
              type="button"
              class="fe-destpick__crumb"
              :class="{ 'is-current': c.path === at }"
              @click="goTo(c.path)"
            >
              {{ c.label }}
            </button>
          </template>
          <span v-if="!multiDrive && !crumbs.length" class="fe-destpick__crumb is-current">
            {{ labelOfWire(at, drivesLabel) }}
          </span>
        </nav>
      </div>

      <ul class="fe-destpick__rows" data-testid="destpicker-rows">
        <li v-if="loading" class="fe-destpick__note">{{ t('destpicker.loading') }}</li>
        <li v-else-if="failed" class="fe-destpick__note">{{ t('destpicker.unreadable') }}</li>
        <li v-else-if="!rows.length" class="fe-destpick__note">
          {{ pickingFile ? t('destpicker.empty_files') : t('destpicker.empty') }}
        </li>
        <li v-for="row in rows" :key="row.path">
          <button
            type="button"
            class="fe-destpick__row"
            :class="{
              'is-locked': !row.writable,
              'is-blocked': !!row.blocked,
              'is-file': row.kind === 'file',
              'is-picked': row.kind === 'file' && picked === row.path,
            }"
            :disabled="!!row.blocked"
            :title="rowTitle(row)"
            :aria-pressed="row.kind === 'file' ? picked === row.path : undefined"
            :data-testid="'destpicker-row-' + row.label"
            @click="openRow(row)"
          >
            <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/fileIcons -->
            <span class="fe-destpick__rowicon" aria-hidden="true" :style="rowLook(row)" v-html="rowIcon(row)"></span>
            <span class="fe-destpick__rowname"><bdi>{{ row.label }}</bdi></span>
            <!-- wiring:e2 vault — a vault is said to be one, open or not. -->
            <span v-if="row.vault" class="fe-destpick__rowtag" data-testid="destpicker-vault-tag">{{ t('destpicker.tag.vault') }}</span>
            <span v-if="row.blocked" class="fe-destpick__rowtag">{{ t('destpicker.tag.blocked') }}</span>
            <span v-else-if="!row.writable" class="fe-destpick__rowtag">{{ t('destpicker.readonly') }}</span>
            <svg
              v-if="row.kind === 'dir'"
              class="fe-destpick__rowinto"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
              focusable="false"
            >
              <path d="M9 5l7 7-7 7" />
            </svg>
          </button>
        </li>
      </ul>

      <p v-if="refused && refused.path === at" class="fe-destpick__reason" role="alert" data-testid="destpicker-refused">
        {{ refused.text }}
      </p>
      <p
        v-else-if="reason"
        class="fe-destpick__reason"
        :class="{ 'is-hint': !reasonIsRefusal }"
        data-testid="destpicker-reason"
      >
        {{ reason }}
      </p>
      <p v-else class="fe-destpick__target" data-testid="destpicker-target">
        {{ t('destpicker.target', { name: targetName }) }}
      </p>
    </div>

    <template #actions>
      <button type="button" class="fe-btn" @click="emit('close')">
        {{ t('destpicker.cancel') }}
      </button>
      <button
        type="button"
        class="fe-btn fe-btn--primary"
        :disabled="!canChoose"
        data-testid="destpicker-confirm"
        @click="choose"
      >
        {{ confirmLabel }}
      </button>
    </template>
  </Modal>
</template>
