<script setup lang="ts">
/**
 * DevicesPanel - the filex apps signed in to the person's account, and
 * "Connect a phone": the phone's camera reads a code here and the phone signs
 * in without an address or a password typed on it. A tab of the user settings
 * dialog.
 *
 * The code is a one-time ticket, not a key (backend handlers/device_pair.go).
 * ⚠⚠ Scanning is not enough: the phone that scanned is named here, and it gets
 * in only when the person picks the number it shows out of three. Somebody who
 * photographed the screen is named here too, and the person has no number for
 * them. The server never says which one is right; a wrong pick ends the code.
 *
 * Making a key takes the person's own session, so a host that holds a key (the
 * desktop app) gets the list and the way to the browser, not the button
 * (`api.startDevice` absent).
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import DataTable, { type DataColumn } from './DataTable.vue';
import type { ContextAction } from './ContextMenu.vue';
import { useLocale } from '../composables/useLocale';
import type { UserSettingsHost } from '../lib/userSettingsHost';
import type { LocaleCode } from '../types/ExplorerConfig';
import type { ApiToken } from '../types/Tokens';
import type { DevicePairing, DevicePairingStart } from '../types/Devices';

const props = defineProps<{ host: UserSettingsHost }>();

const { t, formatDate } = useLocale(() => props.host.locale);
const locale = computed(() => props.host.locale as LocaleCode);

const POLL_MS = 1500;

const devices = ref<ApiToken[] | null>(null);
const loadError = ref<string | null>(null);
const busy = ref(false);
/** The row whose Disconnect was pressed once. */
const armed = ref<number | null>(null);

const shown = ref<DevicePairingStart | null>(null);
const pairing = ref<DevicePairing | null>(null);
const startError = ref<string | null>(null);
let timer: ReturnType<typeof setTimeout> | undefined;
let gone = false;

/** Absent while the server's answer is not in: only a server that answered
 *  without it is an old one. */
const oldServer = computed(() => !!props.host.capabilities && props.host.capabilities.device_qr !== true);
const running = computed(() => {
  const s = pairing.value?.state;
  return s === 'waiting' || s === 'claimed' || s === 'allowed';
});
const phone = computed(() => pairing.value?.name || '');

/** The step under the keyboard's focus is replaced by the next one: the focus
 *  goes to the card, not to the top of the page. */
const card = ref<HTMLElement | null>(null);
watch(
  () => pairing.value?.state,
  () => {
    if (card.value?.contains(document.activeElement)) void nextTick(() => card.value?.focus());
  },
);

async function load() {
  const api = props.host.api;
  if (!api.devices) return;
  loadError.value = null;
  try {
    devices.value = await api.devices();
  } catch (err) {
    loadError.value = props.host.errorText(err, t('devices.loadFailed'));
  }
}
onMounted(load);

/* ── connect a phone ─────────────────────────────────────────────────── */
async function start() {
  const api = props.host.api;
  if (!api.startDevice) return;
  busy.value = true;
  startError.value = null;
  try {
    const made = await api.startDevice();
    if (gone) {
      void api.cancelDevice?.(made.id).catch(() => undefined);
      return;
    }
    shown.value = made;
    pairing.value = { id: made.id, state: 'waiting', expires_in: made.expires_in };
    again();
  } catch (err) {
    shown.value = null;
    pairing.value = null;
    startError.value = props.host.errorText(err, t('devices.failed'));
  } finally {
    busy.value = false;
  }
}

function again() {
  clearTimeout(timer);
  if (!gone && running.value) timer = setTimeout(poll, POLL_MS);
}

function settle(next: DevicePairing) {
  // An answer about a code that is no longer the one on the screen.
  if (pairing.value?.id !== next.id) return;
  pairing.value = next;
  if (next.state === 'connected') void load();
}

async function poll() {
  const id = pairing.value?.id;
  if (!id || !props.host.api.deviceState) return;
  try {
    settle(await props.host.api.deviceState(id));
  } catch (err) {
    // A dropped request is asked again; a server that no longer knows the code
    // (it was restarted) has ended it.
    if (statusOf(err) === 410 && pairing.value?.id === id) pairing.value = { ...pairing.value, state: 'expired' };
  }
  again();
}

function statusOf(err: unknown): number | undefined {
  const e = err as { status?: number; response?: { status?: number } } | null;
  return e?.response?.status ?? e?.status;
}

async function pick(check: string) {
  const p = pairing.value;
  if (!p || !props.host.api.allowDevice) return;
  busy.value = true;
  try {
    settle(await props.host.api.allowDevice(p.id, check));
    again();
  } catch (err) {
    props.host.toast('error', props.host.errorText(err, t('devices.failed')));
  } finally {
    busy.value = false;
  }
}

/** Cancel, and what closing the dialog does: the code stops working. */
function cancel() {
  const id = running.value ? pairing.value?.id : undefined;
  clearTimeout(timer);
  shown.value = null;
  pairing.value = null;
  if (id) void props.host.api.cancelDevice?.(id).catch(() => undefined);
}
onBeforeUnmount(() => {
  gone = true;
  cancel();
});

/* ── the list ────────────────────────────────────────────────────────── */
async function disconnect(d: ApiToken) {
  const api = props.host.api;
  if (!api.disconnectDevice) return;
  if (armed.value !== d.id) {
    armed.value = d.id;
    return;
  }
  armed.value = null;
  busy.value = true;
  try {
    await api.disconnectDevice(d.id);
    props.host.toast('success', t('devices.disconnected'));
    if (pairing.value?.token_id === d.id) cancel();
    await load();
  } catch (err) {
    props.host.toast('error', props.host.errorText(err, t('devices.failed')));
  } finally {
    busy.value = false;
  }
}

function when(v?: string | null): number | null {
  const ms = new Date(v ?? '').getTime();
  return Number.isNaN(ms) ? null : ms;
}

const columns = computed<DataColumn<ApiToken>[]>(() => [
  { id: 'name', label: t('devices.col.name'), sortable: true, width: 260, format: (d) => d.label },
  {
    id: 'connected',
    label: t('devices.col.connected'),
    sortable: true,
    sortDir: 'desc',
    width: 130,
    format: (d) => (when(d.created_at) ? formatDate(when(d.created_at) as number) : ''),
    sortValue: (d) => when(d.created_at),
  },
  {
    id: 'lastUsed',
    label: t('devices.col.lastUsed'),
    sortable: true,
    sortDir: 'desc',
    width: 130,
    format: (d) => (when(d.last_used_at) ? formatDate(when(d.last_used_at) as number) : t('devices.neverUsed')),
    sortValue: (d) => when(d.last_used_at),
  },
]);

function rowActions(d: ApiToken): ContextAction[] {
  return [
    {
      key: 'disconnect',
      label: armed.value === d.id ? t('devices.disconnectConfirm') : t('devices.disconnect'),
      icon: 'delete',
      danger: true,
      disabled: busy.value,
    },
  ];
}
</script>

<template>
  <div class="fx-dev" data-testid="devices-panel">
    <!-- ── connect a phone ──────────────────────────────────────────── -->
    <p v-if="!host.api.startDevice" class="fx-us__hint" data-testid="devices-in-browser">{{ t('devices.inBrowser') }}</p>
    <p v-else-if="oldServer" class="fx-us__hint" data-testid="devices-old-server">{{ t('devices.oldServer') }}</p>
    <div v-else-if="!pairing" class="fx-dev__start">
      <button
        type="button"
        class="fx-us__btn fx-us__btn--primary"
        :disabled="busy || host.demoReadOnly"
        data-testid="devices-connect"
        @click="start"
      >
        {{ t('devices.connect') }}
      </button>
      <span class="fx-us__hint">{{ t('devices.connectHint') }}</span>
    </div>
    <p v-if="startError" class="fx-dev__warn" role="alert" data-testid="devices-start-error">{{ startError }}</p>

    <div
      v-if="pairing"
      ref="card"
      class="fx-dev__card"
      tabindex="-1"
      aria-live="polite"
      :data-state="pairing.state"
      data-testid="devices-pairing"
    >
      <template v-if="pairing.state === 'waiting' && shown">
        <p class="fx-dev__text">{{ t('devices.scan') }}</p>
        <!-- eslint-disable-next-line vue/no-v-html -- the server's own drawing: rects of a QR, no text of anybody's -->
        <div class="fx-dev__qr" role="img" :aria-label="t('devices.qrLabel')" data-testid="devices-qr" v-html="shown.qr_svg" />
        <p v-if="shown.loopback" class="fx-dev__warn" data-testid="devices-loopback">
          {{ t('devices.loopback', { address: shown.address }) }}
        </p>
        <p v-else class="fx-us__hint" data-testid="devices-address">{{ t('devices.address', { address: shown.address }) }}</p>
        <p class="fx-us__hint" aria-live="off">{{ t('devices.validFor', { n: pairing.expires_in ?? 0 }) }}</p>
        <div class="fx-us__actions">
          <button type="button" class="fx-us__btn fx-us__btn--quiet" data-testid="devices-cancel" @click="cancel">
            {{ t('devices.cancel') }}
          </button>
        </div>
      </template>

      <template v-else-if="pairing.state === 'claimed'">
        <p class="fx-dev__title" data-testid="devices-asks">{{ t('devices.asks', { name: phone }) }}</p>
        <p :id="`fx-dev-pick-${pairing.id}`" class="fx-dev__text">{{ t('devices.pick') }}</p>
        <div class="fx-dev__choices" role="group" :aria-labelledby="`fx-dev-pick-${pairing.id}`" data-testid="devices-choices">
          <button
            v-for="n in pairing.choices"
            :key="n"
            type="button"
            class="fx-us__btn fx-dev__choice"
            :disabled="busy"
            :data-testid="`devices-choice-${n}`"
            @click="pick(n)"
          >
            {{ n }}
          </button>
        </div>
        <p class="fx-us__hint">{{ t('devices.pickMeans') }}</p>
        <div class="fx-us__actions">
          <button type="button" class="fx-us__btn fx-us__btn--quiet" data-testid="devices-cancel" @click="cancel">
            {{ t('devices.cancel') }}
          </button>
        </div>
      </template>

      <template v-else-if="pairing.state === 'allowed'">
        <p class="fx-dev__text">{{ t('devices.finishing', { name: phone }) }}</p>
      </template>

      <template v-else>
        <p class="fx-dev__title" data-testid="devices-ended">
          {{
            pairing.state === 'connected'
              ? t('devices.connected', { name: phone })
              : pairing.state === 'refused'
                ? t('devices.refused')
                : t('devices.expired')
          }}
        </p>
        <p v-if="pairing.reason === 'wrong_number'" class="fx-dev__text" data-testid="devices-wrong">
          {{ t('devices.wrongNumber') }}
        </p>
        <div v-if="pairing.state !== 'connected'" class="fx-us__actions">
          <button type="button" class="fx-us__btn fx-us__btn--primary" :disabled="busy" data-testid="devices-again" @click="start">
            {{ t('devices.again') }}
          </button>
        </div>
      </template>
    </div>

    <!-- ── the apps signed in ───────────────────────────────────────── -->
    <p v-if="loadError" class="fx-dev__warn" role="alert">{{ loadError }}</p>
    <DataTable
      v-if="devices"
      table-id="account.devices"
      :columns="columns"
      :rows="devices"
      row-key="id"
      :locale="locale"
      :empty="t('devices.empty')"
      :row-actions="rowActions"
      :row-actions-test-id="(d: ApiToken) => `devices-actions-${d.id}`"
      @row-action="(_key: string, d: ApiToken) => disconnect(d)"
    />
  </div>
</template>

<style>
/* The buttons and hints are the settings dialog's own classes (fx-us__*). */
.fx-dev {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-width: 0;
}
.fx-dev__start {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
}
.fx-dev__card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 14px;
  border: 1px solid var(--fe-border);
  border-radius: 10px;
  background: var(--fe-bg-elev);
}
.fx-dev__text,
.fx-dev__title,
.fx-dev__warn {
  margin: 0;
  font-size: 13px;
  overflow-wrap: anywhere;
}
.fx-dev__title {
  font-weight: 600;
}
.fx-dev__warn {
  color: var(--fe-danger);
}
/* White in the dark theme too: a camera reads dark on light. */
.fx-dev__qr {
  align-self: center;
  padding: 14px;
  border-radius: 8px;
  background: #fff;
  line-height: 0;
}
.fx-dev__qr svg {
  width: min(240px, 60vw);
  height: auto;
}
.fx-dev__card:focus {
  outline: none;
}
.fx-dev__choices {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 12px;
}
.fx-us__btn.fx-dev__choice {
  min-width: 84px;
  min-height: 60px;
  justify-content: center;
  font-size: 28px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  letter-spacing: 0.06em;
}
</style>
