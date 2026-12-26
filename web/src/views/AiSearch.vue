<script setup lang="ts">
/**
 * Admin → Settings → AI search (docs/AI-SEARCH.md): search by meaning and tag
 * suggestions - two switches over one provider - with the limits and the state
 * of the index.
 *
 * ⚠⚠ The page says, before anything is turned on, which text goes to which
 * address: `sentTo` is the address as it stands in the form, not the saved one.
 *
 * ⚠ The API key is written, never read (`has_key`). The words this page shares
 * with the AI assistant's are that page's (assistantAdmin.*).
 */
import { computed, onMounted, ref, watch } from 'vue';
import { AlertTriangle, CheckCircle2, KeyRound, RefreshCw, Save, Send, TestTube2, TextSearch, XCircle } from 'lucide-vue-next';
import { useI18n } from 'vue-i18n';
import { ChoiceButtons } from '@brftech/filex-core';
import { AiSearchAdminApi, type AiSearchSettings, type AiSearchState, type AiSearchTestResult } from '@/api/aiSearch';
import { extractError } from '@/api/client';
import { useAiProviders } from '@/composables/useAiProviders';
import { useToastStore } from '@/stores/toast';
import Button from '@/components/ui/Button.vue';
import Checkbox from '@/components/ui/Checkbox.vue';
import Input from '@/components/ui/Input.vue';
import Spinner from '@/components/ui/Spinner.vue';
import Toggle from '@/components/ui/Toggle.vue';

const { t } = useI18n();
const toast = useToastStore();
const loading = ref(true);
const saving = ref(false);
const testing = ref(false);
const rebuilding = ref(false);
const refreshing = ref(false);
const error = ref('');
const settings = ref<AiSearchSettings | null>(null);
/** A key typed on the page; empty = keep the one stored. */
const apiKey = ref('');
const clearKey = ref(false);
const result = ref<AiSearchTestResult | null>(null);
/** The provider and address the stored key belongs to. */
const keyFor = ref('');

const { providerOptions, current } = useAiProviders(settings, (kind) => t(`aiSearchAdmin.providerHelp.${kind}`));

/** Where the values on the page would send everything. */
const sentTo = computed(() => {
  const s = settings.value;
  if (!s) return '';
  return s.base_url.trim().replace(/\/+$/, '') || (current.value?.default_base_url ?? '');
});
const target = computed(() => `${settings.value?.provider ?? ''} ${sentTo.value}`);
/** The key is dropped when it would go somewhere else (the server's rule). */
const keyLost = computed(() => !!settings.value?.has_key && target.value !== keyFor.value && !apiKey.value.trim());

/** The server's warning about an unencrypted address, and the answer to it.
 *  Both are about one address: another one is asked about again. */
const plainWarning = ref('');
const confirmPlain = ref(false);
watch(target, () => {
  plainWarning.value = '';
  confirmPlain.value = false;
});

/** Whether a failure was that warning - shown where it can be answered. */
function askedAboutPlain(err: unknown): boolean {
  const code = (err as { response?: { data?: { error?: unknown } } })?.response?.data?.error;
  if (code !== 'aisearch_plain_http') return false;
  plainWarning.value = extractError(err, t('errors.generic'));
  return true;
}

function take(s: AiSearchSettings) {
  settings.value = s;
  keyFor.value = target.value;
}

async function load() {
  loading.value = true;
  error.value = '';
  try {
    take(await AiSearchAdminApi.get());
  } catch (err) {
    error.value = extractError(err, t('errors.generic'));
  } finally {
    loading.value = false;
  }
}

/** The index's numbers alone: what is being typed on the page stays. */
async function refresh() {
  if (!settings.value) return;
  refreshing.value = true;
  try {
    settings.value.index = (await AiSearchAdminApi.get()).index;
  } catch (err) {
    error.value = extractError(err, t('errors.generic'));
  } finally {
    refreshing.value = false;
  }
}

async function save() {
  const s = settings.value;
  if (!s) return;
  saving.value = true;
  error.value = '';
  try {
    take(
      await AiSearchAdminApi.update({
        search_enabled: s.search_enabled,
        tags_enabled: s.tags_enabled,
        provider: s.provider,
        base_url: s.base_url,
        allow_private: s.allow_private,
        embed_model: s.embed_model,
        tag_model: s.tag_model,
        max_file_chars: Number(s.max_file_chars),
        tag_chars: Number(s.tag_chars),
        max_files: Number(s.max_files),
        index_per_minute: Number(s.index_per_minute),
        requests_per_minute: Number(s.requests_per_minute),
        timeout_seconds: Number(s.timeout_seconds),
        ...(apiKey.value.trim() ? { api_key: apiKey.value.trim() } : {}),
        ...(clearKey.value ? { clear_api_key: true } : {}),
        ...(confirmPlain.value ? { confirm_plain_http: true } : {}),
      }),
    );
    apiKey.value = '';
    clearKey.value = false;
    plainWarning.value = '';
    confirmPlain.value = false;
    toast.success(t('aiSearchAdmin.saved'));
  } catch (err) {
    if (!askedAboutPlain(err)) error.value = extractError(err, t('errors.generic'));
  } finally {
    saving.value = false;
  }
}

async function test() {
  const s = settings.value;
  if (!s) return;
  testing.value = true;
  error.value = '';
  result.value = null;
  try {
    result.value = await AiSearchAdminApi.test({
      provider: s.provider,
      base_url: s.base_url,
      allow_private: s.allow_private,
      embed_model: s.embed_model,
      tag_model: s.tag_model,
      ...(apiKey.value.trim() ? { api_key: apiKey.value.trim() } : {}),
      ...(confirmPlain.value ? { confirm_plain_http: true } : {}),
    });
  } catch (err) {
    if (!askedAboutPlain(err)) error.value = extractError(err, t('errors.generic'));
  } finally {
    testing.value = false;
  }
}

async function rebuild() {
  if (!settings.value) return;
  rebuilding.value = true;
  error.value = '';
  try {
    settings.value.index = (await AiSearchAdminApi.rebuild()).index;
    toast.success(t('aiSearchAdmin.index.rebuilding'));
  } catch (err) {
    error.value = extractError(err, t('errors.generic'));
  } finally {
    rebuilding.value = false;
  }
}

function stateClass(state: AiSearchState): string {
  switch (state) {
    case 'on':
      return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300';
    case 'not_configured':
      return 'bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300';
  }
  return 'bg-zinc-100 text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300';
}

function bound(field: string, i: 0 | 1): number | undefined {
  return settings.value?.bounds?.[field]?.[i];
}

/** The two model fields, each with the names the test found. */
const models = computed(() => (result.value?.models ?? []).slice(0, 40));
const modelFields = ['embed_model', 'tag_model'] as const;

onMounted(load);
</script>

<template>
  <div class="max-w-3xl space-y-4" data-testid="ai-search-admin">
    <div class="flex items-center gap-2">
      <TextSearch class="h-6 w-6 text-brand-600 dark:text-brand-400" />
      <div>
        <h1 class="text-xl font-semibold">{{ t('aiSearchAdmin.title') }}</h1>
        <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('aiSearchAdmin.subtitle') }}</p>
      </div>
    </div>

    <div v-if="loading" class="flex justify-center py-16"><Spinner /></div>
    <div v-else-if="!settings" class="rounded-lg border border-rose-200 bg-rose-50 p-4 text-sm text-rose-700">{{ error }}</div>
    <template v-else>
      <div v-if="error" class="rounded-lg border border-rose-200 bg-rose-50 p-3 text-sm text-rose-700" data-testid="ai-search-error">{{ error }}</div>

      <!-- The two switches. -->
      <section class="card card-body space-y-4">
        <div class="flex items-start justify-between gap-4">
          <Toggle v-model="settings.search_enabled" :label="t('aiSearchAdmin.search')" :description="t('aiSearchAdmin.searchHint')" />
          <span class="shrink-0 rounded-full px-2.5 py-0.5 text-xs font-medium" :class="stateClass(settings.search_state)" data-testid="ai-search-state">
            {{ t(`assistantAdmin.state.${settings.search_state}`) }}
          </span>
        </div>
        <div class="flex items-start justify-between gap-4">
          <Toggle v-model="settings.tags_enabled" :label="t('aiSearchAdmin.tags')" :description="t('aiSearchAdmin.tagsHint')" />
          <span class="shrink-0 rounded-full px-2.5 py-0.5 text-xs font-medium" :class="stateClass(settings.tags_state)" data-testid="ai-search-tags-state">
            {{ t(`assistantAdmin.state.${settings.tags_state}`) }}
          </span>
        </div>
        <p v-if="!settings.can_index" class="flex items-start gap-1.5 text-sm text-amber-700 dark:text-amber-300" data-testid="ai-search-no-index">
          <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />{{ t('aiSearchAdmin.noIndex') }}
        </p>
        <p v-else-if="!settings.content_on" class="flex items-start gap-1.5 text-sm text-amber-700 dark:text-amber-300" data-testid="ai-search-no-content">
          <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
          <span>
            {{ t('aiSearchAdmin.noContent') }}
            <RouterLink :to="{ name: 'search' }" class="text-brand-600 hover:underline dark:text-brand-400">{{ t('nav.search') }}</RouterLink>
          </span>
        </p>
      </section>

      <!-- What goes where. Said before it is turned on, for the address in the form. -->
      <section
        class="rounded-lg border border-amber-200 bg-amber-50 p-4 text-sm text-amber-900 dark:border-amber-900 dark:bg-amber-950 dark:text-amber-200"
        data-testid="ai-search-sent"
      >
        <h2 class="flex items-center gap-1.5 font-semibold"><Send class="h-4 w-4" />{{ t('aiSearchAdmin.sent.title') }}</h2>
        <p class="mt-1">
          {{ t('aiSearchAdmin.sent.to') }}
          <code class="break-all rounded bg-white/70 px-1 font-mono text-xs dark:bg-black/30" data-testid="ai-search-address">{{ sentTo || t('aiSearchAdmin.sent.nowhere') }}</code>
        </p>
        <ul class="mt-2 list-disc space-y-1 ps-5">
          <li>{{ t('aiSearchAdmin.sent.search', { chars: settings.max_file_chars }) }}</li>
          <li>{{ t('aiSearchAdmin.sent.tags', { chars: settings.tag_chars }) }}</li>
          <li>{{ t('aiSearchAdmin.sent.never') }}</li>
        </ul>
      </section>

      <!-- The provider, its address, the key, the models - and the test. -->
      <section class="card card-body space-y-4">
        <h2 class="font-semibold text-zinc-900 dark:text-zinc-100">{{ t('assistantAdmin.provider') }}</h2>
        <ChoiceButtons
          :model-value="settings.provider"
          :options="providerOptions"
          :aria-label="t('assistantAdmin.provider')"
          testid-prefix="ai-search-provider"
          @update:model-value="(v: string | string[]) => settings && (settings.provider = v as AiSearchSettings['provider'])"
        />
        <Input
          v-model="settings.base_url"
          name="ai-search-base-url"
          :label="t('assistantAdmin.baseUrl')"
          :placeholder="current?.default_base_url ?? ''"
          :hint="t('assistantAdmin.baseUrlHint')"
          monospace
        />
        <div
          v-if="plainWarning"
          class="space-y-2 rounded-lg border border-rose-200 bg-rose-50 p-3 text-sm text-rose-700"
          role="alert"
          data-testid="ai-search-plain"
        >
          <p class="flex items-start gap-1.5"><AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />{{ plainWarning }}</p>
          <Checkbox v-model="confirmPlain" name="ai-search-confirm-plain" :label="t('aiSearchAdmin.confirmPlain')" />
        </div>
        <Checkbox
          v-model="settings.allow_private"
          name="ai-search-allow-private"
          :label="t('aiSearchAdmin.allowPrivate')"
          :description="t('aiSearchAdmin.allowPrivateHint')"
        />
        <div class="space-y-2">
          <Input
            v-model="apiKey"
            name="ai-search-key"
            type="password"
            autocomplete="off"
            :label="t('assistantAdmin.apiKey')"
            :placeholder="settings.has_key && !keyLost ? t('assistantAdmin.apiKeyStored') : ''"
            :hint="settings.needs_key ? t('assistantAdmin.apiKeyNeeded') : t('assistantAdmin.apiKeyOptional')"
            :disabled="!settings.secret_key_configured"
          />
          <p v-if="!settings.secret_key_configured" class="text-xs text-amber-600" data-testid="ai-search-no-secret">
            <KeyRound class="inline h-3.5 w-3.5" /> {{ t('assistantAdmin.noSecretKey') }}
          </p>
          <p v-if="keyLost" class="text-xs text-amber-600" data-testid="ai-search-key-lost">
            <KeyRound class="inline h-3.5 w-3.5" /> {{ t('aiSearchAdmin.keyLost') }}
          </p>
          <Checkbox v-else-if="settings.has_key" v-model="clearKey" name="ai-search-clear-key" :label="t('assistantAdmin.clearKey')" />
        </div>
        <div v-for="f in modelFields" :key="f" class="space-y-2">
          <Input v-model="settings[f]" :name="`ai-search-${f}`" :label="t(`aiSearchAdmin.${f}`)" :hint="t(`aiSearchAdmin.${f}_hint`)" monospace />
          <div v-if="models.length" class="flex flex-wrap gap-1.5" :data-testid="`ai-search-models-${f}`">
            <button
              v-for="m in models"
              :key="m"
              type="button"
              class="rounded-md border px-2 py-0.5 font-mono text-xs"
              :class="m === settings[f] ? 'border-brand-500 bg-brand-50 text-brand-700 dark:bg-brand-950 dark:text-brand-300' : 'border-zinc-200 text-zinc-600 hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800'"
              @click="settings && (settings[f] = m)"
            >
              {{ m }}
            </button>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-3">
          <Button variant="secondary" :loading="testing" :disabled="!settings.provider" data-testid="ai-search-test" @click="test">
            <TestTube2 class="h-4 w-4" />{{ t('assistantAdmin.test') }}
          </Button>
          <p v-if="result" class="flex items-center gap-1.5 text-sm" :class="result.ok ? 'text-emerald-600' : 'text-rose-600'" data-testid="ai-search-test-result">
            <CheckCircle2 v-if="result.ok" class="h-4 w-4 shrink-0" />
            <XCircle v-else class="h-4 w-4 shrink-0" />
            {{ result.message }}
          </p>
        </div>
        <p v-if="result && !result.ok && result.detail" class="break-words font-mono text-xs text-zinc-500">{{ result.detail }}</p>
      </section>

      <!-- The index. -->
      <section v-if="settings.search_state !== 'off'" class="card card-body space-y-3" data-testid="ai-search-index">
        <h2 class="font-semibold text-zinc-900 dark:text-zinc-100">{{ t('aiSearchAdmin.index.title') }}</h2>
        <p class="text-sm text-zinc-700 dark:text-zinc-200">
          <span data-testid="ai-search-indexed">{{ t('aiSearchAdmin.index.indexed', { count: settings.index.indexed }, settings.index.indexed) }}</span>
          <span v-if="settings.index.waiting"> · {{ t('aiSearchAdmin.index.waiting', { count: settings.index.waiting }) }}</span>
          <span v-if="settings.index.refused"> · {{ t('aiSearchAdmin.index.refused', { count: settings.index.refused }) }}</span>
        </p>
        <p v-if="settings.index.full" class="text-sm text-amber-700 dark:text-amber-300" data-testid="ai-search-full">{{ t('aiSearchAdmin.index.full') }}</p>
        <div v-if="settings.index.paused_seconds" class="text-sm text-amber-700 dark:text-amber-300" data-testid="ai-search-paused">
          <p>{{ t('aiSearchAdmin.index.paused', { minutes: Math.ceil(settings.index.paused_seconds / 60) }) }}</p>
          <p v-if="settings.index.last_error" class="mt-1 break-words font-mono text-xs">{{ settings.index.last_error }}</p>
        </div>
        <div class="flex flex-wrap gap-2">
          <Button variant="secondary" :loading="refreshing" data-testid="ai-search-refresh" @click="refresh"><RefreshCw class="h-4 w-4" />{{ t('common.refresh') }}</Button>
          <Button variant="secondary" :loading="rebuilding" :disabled="settings.search_state !== 'on'" data-testid="ai-search-rebuild" @click="rebuild">
            {{ t('aiSearchAdmin.index.rebuild') }}
          </Button>
        </div>
        <p class="text-xs text-zinc-500 dark:text-zinc-400">{{ t('aiSearchAdmin.index.rebuildHint') }}</p>
      </section>

      <section class="card card-body space-y-4">
        <h2 class="font-semibold text-zinc-900 dark:text-zinc-100">{{ t('aiSearchAdmin.limits') }}</h2>
        <div class="grid gap-4 sm:grid-cols-2">
          <Input v-model="settings.max_file_chars" type="number" name="ai-search-file-chars" :min="bound('max_file_chars', 0)" :max="bound('max_file_chars', 1)" :label="t('aiSearchAdmin.maxFileChars')" :hint="t('aiSearchAdmin.maxFileCharsHint')" />
          <Input v-model="settings.tag_chars" type="number" name="ai-search-tag-chars" :min="bound('tag_chars', 0)" :max="bound('tag_chars', 1)" :label="t('aiSearchAdmin.tagChars')" />
          <Input v-model="settings.max_files" type="number" name="ai-search-max-files" :min="bound('max_files', 0)" :max="bound('max_files', 1)" :label="t('aiSearchAdmin.maxFiles')" :hint="t('aiSearchAdmin.maxFilesHint')" />
          <Input v-model="settings.index_per_minute" type="number" name="ai-search-index-rpm" :min="bound('index_per_minute', 0)" :max="bound('index_per_minute', 1)" :label="t('aiSearchAdmin.indexPerMinute')" />
          <Input v-model="settings.requests_per_minute" type="number" name="ai-search-rpm" :min="bound('requests_per_minute', 0)" :max="bound('requests_per_minute', 1)" :label="t('assistantAdmin.perMinute')" />
          <Input v-model="settings.timeout_seconds" type="number" name="ai-search-timeout" :min="bound('timeout_seconds', 0)" :max="bound('timeout_seconds', 1)" :label="t('assistantAdmin.timeout')" />
        </div>
      </section>

      <div class="flex justify-end">
        <Button :loading="saving" data-testid="ai-search-save" @click="save"><Save class="h-4 w-4" />{{ t('common.save') }}</Button>
      </div>
    </template>
  </div>
</template>
