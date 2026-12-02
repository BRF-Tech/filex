<script setup lang="ts">
/**
 * #370 - an application asks to connect to the signed-in account (the desktop
 * hand-off's redirect mode, lib/desktopHandoff): ONE question on the sign-in
 * hand-off's own screen, "Connect <name> to filex?".
 *
 * ⚠ Every name on it is the SERVER's answer (POST /api/auth/connect/check):
 * the application's name as the server cleaned it, the host it goes back to,
 * the account, and what the key will be able to do - never what the link
 * said. The body is picked by the key's verbs, so the page never promises
 * more or less than the key gets. Text interpolation only.
 *
 * "Allow" asks the server for a one-time code and sends the browser back with
 * it; "Cancel" sends it back with error=access_denied. The request is spent
 * (the stash cleared) before either navigation, and after a refusal, which is
 * said here with nothing left that could send anything.
 */
import { computed, onMounted, ref } from 'vue';
import { useI18n } from 'vue-i18n';
import { isAxiosError } from 'axios';

import { extractError } from '@/api/client';
import {
  allowConnect,
  checkConnect,
  clearHandoff,
  connectBodyKey,
  navigableUrl,
  type ConnectCheck,
  type PendingHandoff,
} from '@/lib/desktopHandoff';

const props = defineProps<{ request: Extract<PendingHandoff, { mode: 'connect' }> }>();
const emit = defineEmits<{ (e: 'dismiss'): void }>();

const { t } = useI18n();

const ask = ref<ConnectCheck | null>(null);
const error = ref<string | null>(null);
const busy = ref(false);
/** Spent: Allow, Cancel or a refusal ends the request; nothing sends twice. */
let spent = false;

const body = computed(() => (ask.value ? `desktop.connect.${connectBodyKey(ask.value.verbs)}` : ''));

function refused(e: unknown) {
  spent = true;
  clearHandoff();
  ask.value = null;
  busy.value = false;
  // The server's sentence when it gave one; never a developer's words.
  error.value = isAxiosError(e) ? extractError(e, t('desktop.connect.error')) : t('desktop.connect.error');
}

onMounted(async () => {
  try {
    ask.value = await checkConnect(props.request);
  } catch (e: unknown) {
    refused(e);
  }
});

async function allow() {
  if (spent || busy.value || !ask.value) return;
  busy.value = true;
  try {
    const { redirect } = await allowConnect(props.request);
    const target = navigableUrl(redirect);
    if (!target) throw new Error('no address to return to');
    spent = true;
    clearHandoff();
    window.location.assign(target);
  } catch (e: unknown) {
    refused(e);
  }
}

function cancel() {
  if (spent || busy.value) return;
  spent = true;
  clearHandoff();
  const target = ask.value ? navigableUrl(ask.value.deny_url) : null;
  if (target) {
    busy.value = true;
    window.location.assign(target);
    return;
  }
  emit('dismiss');
}
</script>

<template>
  <div class="w-full max-w-md px-6 text-start" data-testid="connect-consent">
    <template v-if="error">
      <p class="text-sm text-red-600 dark:text-red-400" role="alert" data-testid="connect-error">{{ error }}</p>
      <div class="mt-6 flex justify-end">
        <button
          type="button"
          class="rounded-lg border border-zinc-300 px-4 py-2 text-sm text-zinc-700 hover:bg-zinc-100 dark:border-zinc-700 dark:text-zinc-200 dark:hover:bg-zinc-800"
          data-testid="connect-dismiss"
          @click="emit('dismiss')"
        >
          {{ t('common.close') }}
        </button>
      </div>
    </template>
    <template v-else-if="ask">
      <h2 class="text-lg font-semibold text-zinc-900 dark:text-zinc-100" data-testid="connect-title">
        {{ t('desktop.connect.title', { name: ask.name }) }}
      </h2>
      <p class="mt-3 text-sm text-zinc-700 dark:text-zinc-300" data-testid="connect-body">
        {{ t(body, { name: ask.name, email: ask.email, host: ask.host }) }}
      </p>
      <p
        class="mt-3 rounded-lg border border-amber-200 bg-amber-50 p-3 text-sm text-amber-900 dark:border-amber-900/50 dark:bg-amber-950/30 dark:text-amber-200"
        data-testid="connect-warning"
      >
        {{ t('desktop.connect.warning', { name: ask.name }) }}
      </p>
      <div class="mt-6 flex justify-end gap-2">
        <button
          type="button"
          class="rounded-lg border border-zinc-300 px-4 py-2 text-sm text-zinc-700 hover:bg-zinc-100 disabled:opacity-50 dark:border-zinc-700 dark:text-zinc-200 dark:hover:bg-zinc-800"
          :disabled="busy"
          data-testid="connect-cancel"
          @click="cancel"
        >
          {{ t('desktop.connect.cancel') }}
        </button>
        <button
          type="button"
          class="rounded-lg bg-brand-600 px-4 py-2 text-sm font-medium text-white hover:bg-brand-700 disabled:opacity-50"
          :disabled="busy"
          :aria-busy="busy || undefined"
          data-testid="connect-allow"
          @click="allow"
        >
          {{ t('desktop.connect.allow') }}
        </button>
      </div>
    </template>
    <p v-else class="text-sm text-zinc-600 dark:text-zinc-300" data-testid="connect-checking">
      {{ t('desktop.connect.checking') }}
    </p>
  </div>
</template>
