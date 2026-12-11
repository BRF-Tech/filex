<script setup lang="ts">
/**
 * Admin → External services.
 *
 * ⚠ Read the store's header before changing anything here. The short version:
 * three machines must reach three addresses, only one of them was ever
 * checked, and the green badge that check produced was read as an answer to
 * all three. This page now reports each leg separately and never merges them.
 */
import { computed, onMounted, reactive, ref } from 'vue';
import { useI18n } from 'vue-i18n';
import {
  ExternalLink,
  Save,
  Activity,
  Check,
  X,
  HelpCircle,
  AlertTriangle,
  Info,
} from 'lucide-vue-next';

import { useExternalServicesStore } from '@/stores/external';
import { useToastStore } from '@/stores/toast';
import { extractError } from '@/api/client';
import type { ExternalAdvisory, ExternalService } from '@/api/types';
import { formatRelative } from '@/lib/format';

import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';
import Select from '@/components/ui/Select.vue';
import Toggle from '@/components/ui/Toggle.vue';
import Badge from '@/components/ui/Badge.vue';
import Spinner from '@/components/ui/Spinner.vue';
import OnlyOfficeSecretAlert from '@/components/OnlyOfficeSecretAlert.vue';
import { isHttpUrl } from '@/lib/formCheck';

const { t, te, locale } = useI18n();
const ext = useExternalServicesStore();
const toast = useToastStore();

interface Draft {
  url: string;
  jwt_secret: string;
  enabled: boolean;
  /** Only OnlyOffice calls back, so only its card shows this. */
  callback_url: string;
  /** Where filex reaches the service, when it is not `url` (GitHub #143). */
  internal_url: string;
  /** ONLYOFFICE's editor language: 'auto' or a code from the row's list. */
  editor_lang: string;
}

const drafts = reactive<Record<string, Draft>>({});
const testingId = ref<string | null>(null);
const savingId = ref<string | null>(null);

function ensureDraft(s: ExternalService): Draft {
  if (!drafts[s.id]) {
    drafts[s.id] = {
      url: s.url ?? '',
      jwt_secret: '',
      enabled: s.enabled,
      callback_url: s.callback_url ?? '',
      internal_url: s.internal_url ?? '',
      editor_lang: s.editor_lang ?? 'auto',
    };
  }
  return drafts[s.id];
}

/**
 * The editor language list: automatic first, then the languages the SERVER
 * says the editor offers, each named in itself (the server's list - this page
 * keeps no copy of it). Only the ONLYOFFICE row carries one.
 */
function hasEditorLang(s: ExternalService): boolean {
  return Array.isArray(s.editor_languages) && s.editor_languages.length > 0;
}
function editorLangOptions(s: ExternalService): Array<{ value: string; label: string }> {
  return [
    { value: 'auto', label: t('external.fields.editorLangAuto') },
    ...(s.editor_languages ?? []).map((l) => ({ value: l.code, label: l.name })),
  ];
}

async function load() {
  await ext.fetch();
  for (const s of ext.items) ensureDraft(s);
  // ⚠ Unawaited on purpose. The operator must see the browser verdict without
  // pressing anything — that is what would have saved the reporter two rounds
  // — but a black-holed address takes up to 10 s, and the page must not wait
  // for it before painting.
  void ext.probeAllBrowser();
}

/**
 * An address the service can be reached at, or none: empty, or absolute
 * http(s). ⚠ "bu-bir-adres-degil" was saved and then "tested" (QA #38, forms
 * that accept what can never work); the server refuses the same thing
 * (handlers/external_admin.go), this says it under the box first.
 */
function urlError(v: string | null | undefined): string {
  return isHttpUrl(v) ? '' : t('forms.url');
}

/** Any box on the card that holds what is not an address. */
function formInvalid(s: ExternalService, d: Draft): boolean {
  return !!(urlError(d.url) || urlError(d.internal_url) || (callsBack(s) && urlError(d.callback_url)));
}

async function save(s: ExternalService) {
  const d = ensureDraft(s);
  if (formInvalid(s, d)) return;
  savingId.value = s.id;
  try {
    await ext.update(s.id, {
      url: d.url || null,
      enabled: d.enabled,
      jwt_secret: d.jwt_secret || undefined,
      internal_url: d.internal_url,
      ...(callsBack(s) ? { callback_url: d.callback_url } : {}),
      ...(hasEditorLang(s) ? { editor_lang: d.editor_lang } : {}),
    });
    d.jwt_secret = ''; // never echo back
    toast.success(t('external.savedOk'));
    // ⚠ Re-probe BOTH legs after a save. The PATCH only stores the row and
    // stamps its state "unknown", which the list renders as "not configured" —
    // a verdict about the address the operator just typed that nothing has
    // actually measured. Stale verdicts next to a changed address are the
    // exact class of bug this page is being fixed for.
    void ext.test(s.id);
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    savingId.value = null;
  }
}

async function test(s: ExternalService) {
  const d = ensureDraft(s);
  if (formInvalid(s, d)) return;
  testingId.value = s.id;
  try {
    // ⚠ What is in the boxes, not what was saved (issue #80): an operator who
    // typed a new address and pressed Test was told about the old one. The
    // values are tested WITHOUT saving them - saving is what switches every
    // open editor over, and an address nobody has checked yet must not reach
    // them because somebody pressed Test. The result says so (unsavedTests).
    const server = await ext.test(s.id, {
      url: d.url,
      enabled: d.enabled,
      jwt_secret: d.jwt_secret || undefined,
      internal_url: d.internal_url,
      ...(callsBack(s) ? { callback_url: d.callback_url } : {}),
    });
    const browser = ext.browserProbes[s.id];
    if (server.serverReachable && browser?.state === 'ok' && !hasWarning(s.id)) {
      toast.success(t('external.testOk'));
    } else if (
      server.serverReachable &&
      browser &&
      browser.state !== 'ok' &&
      sameAddress(ext.items.find((x) => x.id === s.id) ?? s)
    ) {
      // ⚠ The sentence that would have saved two rounds: the two probes
      // disagree, and the browser is the one that opens the editor.
      toast.warn(t('external.legs.disagree'));
    } else if (server.serverReachable) {
      // The health check passed; what is wrong is on the card (a warning,
      // the way back to filex). "Health check failed" said otherwise under a
      // card that said reachable (measured against ONLYOFFICE Docs 9.4 with
      // JWT off, e2e/realenv issue #80 S2).
      toast.warn(t('external.testWarn'));
    } else {
      toast.warn(server.error || server.serverDetail || t('external.testFail'));
    }
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    testingId.value = null;
  }
}

// ─── verdicts ────────────────────────────────────────────────────────────────

/**
 * Services that fetch from filex and post back to it. Only OnlyOffice does, so
 * only its card gets the callback address and the third leg — showing either
 * on drawio would invent a question that service never asks.
 */
function callsBack(s: ExternalService): boolean {
  return s.id === 'onlyoffice';
}

type LegTone = 'ok' | 'bad' | 'unknown';

/** The third leg, as the last Test measured it. */
function callbackLeg(s: ExternalService): { tone: LegTone; key: string } {
  const res = ext.callbackProbes[s.id];
  if (!res) return { tone: 'unknown', key: 'external.legs.callbackUnknown' };
  if (!res.checked) return { tone: 'unknown', key: 'external.legs.callbackUnchecked' };
  return res.ok
    ? { tone: 'ok', key: 'external.legs.callbackOk' }
    : { tone: 'bad', key: 'external.legs.callbackBad' };
}

/** issue #17 — what the server's probe saw, under a failed server leg. */
function serverDetail(s: ExternalService): string {
  return serverLeg(s).tone === 'bad' ? (ext.serverDetails[s.id] ?? '') : '';
}

function callbackDetail(s: ExternalService): string {
  return ext.callbackProbes[s.id]?.detail ?? '';
}

function advisories(id: string): ExternalAdvisory[] {
  return ext.items.find((s) => s.id === id)?.advisories ?? [];
}
function hasWarning(id: string): boolean {
  return advisories(id).some((a) => a.severity === 'warning');
}

/**
 * The single badge. ⚠ `complete` is reserved for a configuration where BOTH
 * probes answered and nothing is warned about. "The server reached it" gets
 * its own, visibly different label — telling those two apart at a glance is
 * the whole point of this change.
 */
type Overall =
  | 'disabled'
  | 'unconfigured'
  | 'serverUnreachable'
  | 'checking'
  | 'serverOnly'
  | 'needsAttention'
  | 'serverReachable'
  | 'complete';

function overall(s: ExternalService): Overall {
  if (!s.enabled) return 'disabled';
  if (s.last_state === 'disabled') return 'disabled';
  if (s.last_state === 'unconfigured') return 'unconfigured';
  if (s.last_state === 'configured-unreachable') return 'serverUnreachable';
  if (ext.browserProbing[s.id]) return 'checking';
  const p = ext.browserProbes[s.id];
  if (p && p.state !== 'ok' && p.state !== 'skipped') return 'serverOnly';
  if (hasWarning(s.id)) return 'needsAttention';
  if (p && p.state === 'ok') return 'complete';
  return 'serverReachable';
}

const overallTone: Record<Overall, 'emerald' | 'amber' | 'rose' | 'zinc' | 'sky'> = {
  disabled: 'zinc',
  unconfigured: 'zinc',
  serverUnreachable: 'rose',
  checking: 'zinc',
  serverOnly: 'amber',
  needsAttention: 'amber',
  serverReachable: 'sky',
  complete: 'emerald',
};

function serverLeg(s: ExternalService): { key: string; tone: string } {
  switch (s.last_state) {
    case 'healthy':
      return { key: 'external.legs.reachable', tone: 'ok' };
    case 'configured-unreachable':
      return { key: 'external.legs.unreachable', tone: 'bad' };
    case 'disabled':
      return { key: 'external.legs.disabledLeg', tone: 'mute' };
    default:
      return { key: 'external.legs.notConfigured', tone: 'mute' };
  }
}

function browserLeg(s: ExternalService): { key: string; tone: string } {
  if (ext.browserProbing[s.id]) return { key: 'external.browserStates.checking', tone: 'mute' };
  const p = ext.browserProbes[s.id];
  if (!p) return { key: 'external.browserStates.notChecked', tone: 'mute' };
  switch (p.state) {
    case 'ok':
      return { key: 'external.browserStates.ok', tone: 'ok' };
    case 'wrong-content':
      return { key: 'external.browserStates.wrongContent', tone: 'bad' };
    case 'unreachable':
      return { key: 'external.browserStates.unreachable', tone: 'bad' };
    case 'timeout':
      return { key: 'external.browserStates.timeout', tone: 'bad' };
    case 'blocked-mixed-content':
      return { key: 'external.browserStates.mixedContent', tone: 'bad' };
    default:
      return { key: 'external.browserStates.notChecked', tone: 'mute' };
  }
}

/**
 * The two legs measured the same address. Not when the server's goes to the
 * internal address (GitHub #143): then they are about two addresses, and "filex
 * reaches it, your browser does not" would compare one with the other.
 */
function sameAddress(s: ExternalService): boolean {
  const trim = (v: string | null | undefined) => (v ?? '').trim().replace(/\/+$/, '');
  return !s.server_url || trim(s.server_url) === trim(s.url);
}

function legDisagrees(s: ExternalService): boolean {
  const p = ext.browserProbes[s.id];
  return sameAddress(s) && s.last_state === 'healthy' && !!p && p.state !== 'ok' && p.state !== 'skipped';
}

function legClass(tone: string): string {
  if (tone === 'ok') return 'text-emerald-600 dark:text-emerald-400';
  if (tone === 'bad') return 'text-rose-600 dark:text-rose-400';
  return 'text-zinc-500 dark:text-zinc-400';
}

/** Translate an advisory by code; fall back to the server's English message. */
function advisoryText(a: ExternalAdvisory): string {
  const key = `external.advisories.${a.code}`;
  if (te(key)) {
    return t(key, { host: a.detail ?? '', value: a.detail ?? '', publicUrl: ext.publicUrl });
  }
  return a.message;
}

const publicUrlDisplay = computed(
  () => ext.publicUrl || t('external.threeAddresses.publicUrlUnknown'),
);

/** The two commands that tell an operator which half is wrong. */
const diagnosticBrowserCmd = computed(() => {
  const base = ext.items.find((s) => s.id === 'onlyoffice')?.url || '<document-server-url>';
  return `curl -I ${base.replace(/\/+$/, '')}/web-apps/apps/api/documents/api.js`;
});
const diagnosticCallbackCmd = 'podman exec -it onlyoffice curl -I "$FILEX_PUBLIC_URL/healthz"';

onMounted(load);

/**
 * A service's NAME, the one its own project uses — the same name every other
 * screen says (the menus, the viewers, the "not set up" sentences). The id
 * was printed capitalised ("Drawio", "Onlyoffice"), which made draw.io three
 * different words across the product (QA, 2026-09-21).
 */
function serviceName(id: string): string {
  if (id === 'onlyoffice') return 'ONLYOFFICE';
  if (id === 'drawio') return 'draw.io';
  return id;
}

/**
 * The environment variable that pins a service (the server's
 * externalEnvVar). The card names it: a change here, switching the service
 * off included, lasts only until filex restarts, and removing the variable is
 * how an operator switches it off for good (0.50).
 */
function envVarOf(id: string): string {
  if (id === 'onlyoffice') return 'FILEX_ONLYOFFICE_URL';
  if (id === 'drawio') return 'FILEX_DRAWIO_URL';
  return `FILEX_${id.toUpperCase()}_URL`;
}
</script>

<template>
  <div class="space-y-4 max-w-3xl">
    <div>
      <h1 class="text-xl font-semibold">{{ t('external.title') }}</h1>
      <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('external.subtitle') }}</p>
    </div>

    <!-- ⚠ Persistent until a secret is saved (owner, 2026-09-22). -->
    <OnlyOfficeSecretAlert no-link />

    <!-- ⚠ The three-address requirement lives HERE, where the field is filled
         in — not only in a prerequisites list further down a docs page. A
         green Test outranks a prerequisites list; that is how the reporter
         hit this twice. -->
    <div
      class="card card-body space-y-2 border-s-4 border-s-sky-400 dark:border-s-sky-500"
      data-testid="three-addresses"
    >
      <h2 class="text-sm font-semibold">{{ t('external.threeAddresses.title') }}</h2>
      <ul class="text-xs text-zinc-600 dark:text-zinc-300 space-y-1 list-disc ps-4">
        <li>{{ t('external.threeAddresses.browser') }}</li>
        <li>{{ t('external.threeAddresses.server') }}</li>
        <li>
          {{ t('external.threeAddresses.callback') }}
          <code class="font-mono text-[11px] px-1 rounded bg-zinc-100 dark:bg-zinc-800">{{
            publicUrlDisplay
          }}</code>
        </li>
      </ul>
      <p class="text-xs text-zinc-500 dark:text-zinc-400">
        {{ t('external.threeAddresses.diagnose') }}
      </p>
      <pre
        class="text-[11px] font-mono whitespace-pre-wrap rounded bg-zinc-100 dark:bg-zinc-800 p-2 overflow-x-auto"
      ># {{ t('external.threeAddresses.fromWorkstation') }}
{{ diagnosticBrowserCmd }}

# {{ t('external.threeAddresses.fromDocumentServer') }}
{{ diagnosticCallbackCmd }}</pre
      >
    </div>

    <div v-if="ext.loading" class="card card-body text-center text-zinc-500"><Spinner /></div>

    <div v-else class="space-y-3">
      <div v-for="s in ext.items" :key="s.id" class="card card-body space-y-3">
        <div class="flex items-start justify-between gap-3">
          <div>
            <!-- ⚠ `capitalize` belongs to the service id alone. On the <h2> it
                 also retitled the badge and every other word inside it
                 ("Server-Reachable Only"), and in Turkish it would recase
                 words the language does not recase that way. -->
            <h2 class="text-sm font-semibold flex items-center gap-2">
              <span>{{ serviceName(s.id) }}</span>
              <Badge :tone="overallTone[overall(s)]" dot :data-testid="`overall-${s.id}`">
                {{ t(`external.overall.${overall(s)}`) }}
              </Badge>
              <Badge v-if="s.env_managed" tone="zinc">
                {{ t('external.envManaged') }}
              </Badge>
            </h2>
            <p
              v-if="s.env_managed"
              class="text-xs text-amber-600 dark:text-amber-400 mt-0.5"
              :data-testid="`env-managed-hint-${s.id}`"
            >
              {{ t('external.envManagedHint', { env: envVarOf(s.id) }) }}
            </p>
            <p
              v-if="
                s.last_checked_at &&
                !s.last_checked_at.startsWith('0001-01-01') &&
                !s.last_checked_at.startsWith('0000')
              "
              class="text-xs text-zinc-500 mt-0.5"
            >
              {{ formatRelative(s.last_checked_at, locale) }}
            </p>
          </div>
          <a
            v-if="ensureDraft(s).url"
            :href="ensureDraft(s).url"
            target="_blank"
            rel="noopener"
            class="text-zinc-500 hover:text-brand-600 dark:hover:text-brand-400"
          >
            <ExternalLink class="h-4 w-4" />
          </a>
        </div>

        <!-- Three legs, three sentences, never merged. -->
        <div
          class="rounded-md bg-zinc-50 dark:bg-zinc-900/50 p-2.5 space-y-1.5 text-xs"
          :data-testid="`legs-${s.id}`"
        >
          <div class="flex items-start gap-2">
            <Check
              v-if="serverLeg(s).tone === 'ok'"
              class="h-3.5 w-3.5 shrink-0 mt-px text-emerald-500"
            />
            <X
              v-else-if="serverLeg(s).tone === 'bad'"
              class="h-3.5 w-3.5 shrink-0 mt-px text-rose-500"
            />
            <HelpCircle v-else class="h-3.5 w-3.5 shrink-0 mt-px text-zinc-400" />
            <span :data-testid="`leg-server-${s.id}`">
              <span class="text-zinc-600 dark:text-zinc-300">{{ t('external.legs.server') }}</span>
              <span :class="legClass(serverLeg(s).tone)"> {{ t(serverLeg(s).key) }}</span>
              <!-- The address this leg measured: the internal one when it is
                   set (GitHub #143), the server's answer. -->
              <span
                v-if="s.server_url"
                class="block font-mono text-[10px] text-zinc-400 break-all"
                :data-testid="`leg-server-url-${s.id}`"
                >{{ s.server_url }}</span
              >
              <span
                v-if="serverDetail(s)"
                class="block font-mono text-[10px] text-zinc-400 break-all"
                :data-testid="`leg-server-detail-${s.id}`"
                >{{ serverDetail(s) }}</span
              >
            </span>
          </div>

          <div class="flex items-start gap-2">
            <Spinner v-if="ext.browserProbing[s.id]" class="h-3.5 w-3.5 shrink-0 mt-px" />
            <Check
              v-else-if="browserLeg(s).tone === 'ok'"
              class="h-3.5 w-3.5 shrink-0 mt-px text-emerald-500"
            />
            <X
              v-else-if="browserLeg(s).tone === 'bad'"
              class="h-3.5 w-3.5 shrink-0 mt-px text-rose-500"
            />
            <HelpCircle v-else class="h-3.5 w-3.5 shrink-0 mt-px text-zinc-400" />
            <span>
              <span class="text-zinc-600 dark:text-zinc-300">{{ t('external.legs.browser') }}</span>
              <span :class="legClass(browserLeg(s).tone)"> {{ t(browserLeg(s).key) }}</span>
              <span
                v-if="ext.browserProbes[s.id]?.url"
                class="block font-mono text-[10px] text-zinc-400 break-all"
                >{{ ext.browserProbes[s.id]?.url }}</span
              >
            </span>
          </div>

          <div v-if="callsBack(s)" class="flex items-start gap-2">
            <Check
              v-if="callbackLeg(s).tone === 'ok'"
              class="h-3.5 w-3.5 shrink-0 mt-px text-emerald-500"
            />
            <X
              v-else-if="callbackLeg(s).tone === 'bad'"
              class="h-3.5 w-3.5 shrink-0 mt-px text-rose-500"
            />
            <HelpCircle v-else class="h-3.5 w-3.5 shrink-0 mt-px text-zinc-400" />
            <span :data-testid="`leg-callback-${s.id}`">
              <span class="text-zinc-600 dark:text-zinc-300">{{ t('external.legs.callback') }}</span>
              <span :class="legClass(callbackLeg(s).tone)"> {{ t(callbackLeg(s).key) }}</span>
              <span
                v-if="callbackDetail(s)"
                class="block font-mono text-[10px] text-zinc-400 break-all"
                >{{ callbackDetail(s) }}</span
              >
            </span>
          </div>

          <p
            v-if="legDisagrees(s)"
            class="text-amber-700 dark:text-amber-400 pt-1"
            :data-testid="`disagree-${s.id}`"
          >
            {{ t('external.legs.disagree') }}
          </p>
          <p
            v-if="ext.unsavedTests[s.id]"
            class="text-sky-700 dark:text-sky-400 pt-1"
            :data-testid="`tested-unsaved-${s.id}`"
          >
            {{ t('external.testedUnsaved') }}
          </p>
        </div>

        <p v-if="s.last_error" class="text-xs text-rose-600 dark:text-rose-400 font-mono">
          {{ s.last_error }}
        </p>

        <Input
          v-model="ensureDraft(s).url"
          :label="t('external.fields.url')"
          :error="urlError(ensureDraft(s).url) || undefined"
          monospace
          placeholder="https://example.com"
          :data-testid="`external-url-${s.id}`"
        />
        <!-- Advisories sit next to the field they are about. Never a refusal:
             a container-internal address is correct for somebody browsing from
             the same host. -->
        <div
          v-for="a in advisories(s.id)"
          :key="a.code"
          class="flex items-start gap-2 text-xs rounded-md p-2"
          :class="
            a.severity === 'warning'
              ? 'bg-amber-50 dark:bg-amber-950/30 text-amber-800 dark:text-amber-300'
              : 'bg-sky-50 dark:bg-sky-950/30 text-sky-800 dark:text-sky-300'
          "
          :data-testid="`advisory-${s.id}-${a.code}`"
        >
          <AlertTriangle v-if="a.severity === 'warning'" class="h-3.5 w-3.5 shrink-0 mt-px" />
          <Info v-else class="h-3.5 w-3.5 shrink-0 mt-px" />
          <span>{{ advisoryText(a) }}</span>
        </div>

        <!-- Where filex itself reaches the service, when the browser's
             address is not it (GitHub #143): behind a proxy that ends TLS. -->
        <Input
          v-model="ensureDraft(s).internal_url"
          :label="t('external.fields.internalUrl')"
          :error="urlError(ensureDraft(s).internal_url) || undefined"
          monospace
          :placeholder="ensureDraft(s).url || 'http://my-service:8080'"
          :hint="t('external.fields.internalUrlHint')"
          :data-testid="`external-internal-url-${s.id}`"
        />

        <!-- A secret the environment gives is read from there and never
             stored: shown as set, and not taken here (the server refuses
             it, 409 external_secret_env_managed). -->
        <Input
          v-model="ensureDraft(s).jwt_secret"
          type="password"
          :label="t('external.fields.jwtSecret')"
          autocomplete="off"
          monospace
          :disabled="s.secret_env_managed === true"
          :hint="
            s.secret_env_managed
              ? t('external.fields.jwtSecretEnvHint', { env: s.secret_env_var || 'FILEX_ONLYOFFICE_JWT' })
              : s.jwt_secret_set
                ? t('external.fields.jwtSecretHint')
                : undefined
          "
          :data-testid="`external-jwt-secret-${s.id}`"
        />
        <Input
          v-if="callsBack(s)"
          v-model="ensureDraft(s).callback_url"
          :label="t('external.fields.callbackUrl')"
          :error="urlError(ensureDraft(s).callback_url) || undefined"
          monospace
          :placeholder="publicUrlDisplay"
          :hint="t('external.fields.callbackUrlHint')"
        />
        <!-- The editor's language (GitHub Discussion #93): saved with the
             card; the server decides with it what every editor opens in. -->
        <Select
          v-if="hasEditorLang(s)"
          v-model="ensureDraft(s).editor_lang"
          :options="editorLangOptions(s)"
          :label="t('external.fields.editorLang')"
          :hint="
            s.editor_lang_env_managed
              ? t('external.fields.editorLangEnvHint', { env: 'FILEX_ONLYOFFICE_LANG' })
              : t('external.fields.editorLangHint')
          "
          :data-testid="`external-editor-lang-${s.id}`"
        />

        <Toggle v-model="ensureDraft(s).enabled" :label="t('common.enabled')" />

        <div class="flex items-center justify-between gap-2 pt-1">
          <Button
            type="button"
            variant="outline"
            size="sm"
            :loading="testingId === s.id"
            @click="test(s)"
          >
            <Activity class="h-4 w-4" />
            {{ t('common.testNow') }}
          </Button>
          <Button size="sm" :loading="savingId === s.id" @click="save(s)">
            <Save class="h-4 w-4" />
            {{ t('common.save') }}
          </Button>
        </div>
      </div>
    </div>
  </div>
</template>
