<script setup lang="ts">
/**
 * Admin → Rules: everybody's rules (a tenant's administrator: that tenant's)
 * and the ones waiting for approval. The list, the details and the history are
 * the ones a person sees of their own (core RulesPanel).
 */
import { useI18n } from 'vue-i18n';
import { Workflow } from 'lucide-vue-next';
import { RulesPanel, rulesClient } from '@brftech/filex-core';

import { api, extractError } from '@/api/client';
import { useAskedRecord } from '@/composables/useAskedRecord';

const { t, locale } = useI18n();
/** A rule a notification named (`?rule=`). */
const asked = useAskedRecord('rule');
const client = rulesClient(async (method, path, body) => (await api.request({ method, url: `/admin${path}`, data: body })).data, true);
</script>

<template>
  <section
    class="space-y-4"
    data-testid="rules-page"
  >
    <div class="flex items-center gap-2">
      <Workflow class="h-6 w-6 shrink-0 text-brand-600 dark:text-brand-400" />
      <div>
        <h1 class="text-xl font-semibold">
          {{ t('nav.rules') }}
        </h1>
        <p class="text-sm text-zinc-500 dark:text-zinc-400">
          {{ t('rulesAdmin.subtitle') }}
        </p>
      </div>
    </div>
    <RulesPanel
      :client="client"
      :show="asked"
      :locale="locale"
      :error-text="(err: unknown, fallback: string) => extractError(err, fallback)"
    />
  </section>
</template>
