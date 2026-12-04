<script setup lang="ts">
/**
 * Admin → Settings → General → Public address (task #408): the address every
 * link filex hands out is built on - share and file-request links, short
 * links, every link in an email, the sign-in callback.
 *
 * FILEX_PUBLIC_URL and `public_url` in config.yaml win over this page: while
 * one of them names the address the card shows it read-only and says which.
 * While nobody named one the card offers the address the administrator opened
 * this page at - one click saves it, nothing saves it by itself (a request's
 * Host header is its sender's word, and the address goes into emails).
 *
 * After a save the capabilities are fetched again, so the "public address not
 * set" banner goes at once.
 */
import { computed, onMounted, ref } from 'vue';
import { useI18n } from 'vue-i18n';
import { Globe, Save } from 'lucide-vue-next';

import { PublicAddressApi, type PublicAddress } from '@/api/publicAddress';
import { extractError } from '@/api/client';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { useToastStore } from '@/stores/toast';

import Badge from '@/components/ui/Badge.vue';
import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';

const { t } = useI18n();
const toast = useToastStore();
const caps = useCapabilitiesStore();

const addr = ref<PublicAddress | null>(null);
const draft = ref('');
const loadError = ref('');
const fieldError = ref('');
const saving = ref(false);

function apply(next: PublicAddress) {
  addr.value = next;
  draft.value = next.pinned ? next.url : next.stored;
  fieldError.value = '';
}

async function load() {
  loadError.value = '';
  try {
    apply(await PublicAddressApi.get());
  } catch (e: unknown) {
    loadError.value = extractError(e, t('errors.loadFailed'));
  }
}
onMounted(load);

const sourceText = computed(() => {
  const a = addr.value;
  if (!a) return '';
  if (a.source === 'env') return t('settings.publicAddress.sourceEnv', { name: a.env_var });
  if (a.source === 'config') return t('settings.publicAddress.sourceConfig', { name: a.config_key });
  return '';
});

const changed = computed(() => !!addr.value && !addr.value.pinned && draft.value.trim() !== addr.value.stored);

/** The server's sentence for a refused value, or null for another failure. */
function refusal(e: unknown): string | null {
  const data = (e as { response?: { data?: { field?: unknown; message?: unknown } } })?.response?.data;
  return data && data.field === 'url' && typeof data.message === 'string' ? data.message : null;
}

async function save(url: string) {
  saving.value = true;
  fieldError.value = '';
  try {
    apply(await PublicAddressApi.save(url));
    toast.success(url.trim() ? t('settings.publicAddress.saved') : t('settings.publicAddress.cleared'));
    // The banner reads the capabilities answer.
    void caps.fetch();
  } catch (e: unknown) {
    const r = refusal(e);
    if (r) fieldError.value = r;
    else toast.error(extractError(e, t('errors.generic')));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <section id="public-address" class="card card-body space-y-3" data-testid="public-address">
    <div class="flex items-center justify-between gap-2">
      <h2 class="flex items-center gap-2 text-base font-semibold">
        <Globe class="h-4 w-4" /> {{ t('settings.publicAddress.title') }}
      </h2>
      <Badge v-if="addr" :tone="addr.set ? 'emerald' : 'amber'" data-testid="public-address-state">
        {{ addr.set ? t('settings.publicAddress.stateSet') : t('settings.publicAddress.stateUnset') }}
      </Badge>
    </div>
    <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('settings.publicAddress.help') }}</p>

    <p v-if="loadError" class="text-sm text-rose-600 dark:text-rose-400">{{ loadError }}</p>

    <template v-else-if="addr">
      <!-- Pinned by the deployment: read-only, and which of the two pins it. -->
      <template v-if="addr.pinned">
        <Input
          :model-value="addr.url"
          :label="t('settings.publicAddress.label')"
          readonly
          monospace
          class="max-w-xl"
          data-testid="public-address-input"
        />
        <p class="text-xs text-zinc-500 dark:text-zinc-400" data-testid="public-address-pinned">
          {{ t('settings.publicAddress.pinned', { source: sourceText }) }}
        </p>
        <p v-if="addr.stored && addr.stored !== addr.url" class="text-xs text-zinc-500 dark:text-zinc-400">
          {{ t('settings.publicAddress.storedOverridden', { url: addr.stored }) }}
        </p>
      </template>

      <form v-else class="space-y-3" novalidate @submit.prevent="save(draft)">
        <Input
          :model-value="draft"
          type="url"
          :label="t('settings.publicAddress.label')"
          :placeholder="addr.suggestion || 'https://files.example.com'"
          :hint="addr.base_path ? t('settings.publicAddress.hintBase', { path: addr.base_path }) : t('settings.publicAddress.hint')"
          :error="fieldError || null"
          monospace
          class="max-w-xl"
          data-testid="public-address-input"
          @update:model-value="(v) => { draft = String(v ?? ''); fieldError = ''; }"
        />
        <p v-if="!addr.set" class="text-xs text-amber-700 dark:text-amber-300" data-testid="public-address-unset">
          {{ t('settings.publicAddress.unset', { guess: addr.guess }) }}
        </p>
        <!-- The address this page was opened at: offered, never saved by itself. -->
        <div
          v-if="addr.suggestion"
          class="flex flex-wrap items-center gap-2 rounded-md border border-zinc-200 px-3 py-2 text-sm dark:border-zinc-700"
          data-testid="public-address-suggestion"
        >
          <span class="text-zinc-600 dark:text-zinc-300">
            {{ t('settings.publicAddress.suggestion') }}
            <code class="font-mono">{{ addr.suggestion }}</code>
          </span>
          <Button
            type="button"
            size="sm"
            variant="outline"
            class="ms-auto"
            :loading="saving"
            data-testid="public-address-use-suggestion"
            @click="save(addr.suggestion)"
          >
            {{ t('settings.publicAddress.useSuggestion') }}
          </Button>
        </div>
        <div class="flex justify-end gap-2">
          <Button
            v-if="addr.stored"
            type="button"
            variant="ghost"
            :disabled="saving"
            data-testid="public-address-clear"
            @click="save('')"
          >
            {{ t('settings.publicAddress.clear') }}
          </Button>
          <Button type="submit" :loading="saving" :disabled="!changed" data-testid="public-address-save">
            <Save class="h-4 w-4" />
            {{ t('common.save') }}
          </Button>
        </div>
      </form>
    </template>
  </section>
</template>
