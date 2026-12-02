<script setup lang="ts">
/**
 * "Open to every new account" (task #381): a storage with per-item access
 * control off is opened by every signed-in account with the access of its
 * role, and these sign-in providers open an account for anybody at a first
 * sign-in (auto_create on, no allowed groups). Together, everybody the
 * identity provider knows reads and writes the storage the first time they
 * sign in.
 *
 * The SERVER decides what is open (handlers/open_first_sign_in.go): the
 * storage list and page carry `open_first_sign_in`, the Identity providers
 * page `open_storages`. This only draws it, the same on the three pages, with
 * one click to each storage's Access section (`#storage-access`), where access
 * control is turned on after choosing who keeps access.
 *
 * ⚠ Persistent by design, like OnlyOfficeSecretAlert: no close button. It goes
 * when the storage's access control is on, or the provider stops opening
 * accounts to anybody.
 */
import { computed } from 'vue';
import { RouterLink } from 'vue-router';
import { useI18n } from 'vue-i18n';
import { ShieldAlert } from 'lucide-vue-next';

import type { OpenDoor, OpenStorage } from '@/api/types';

const props = defineProps<{
  /** The open storages, each with the providers that open it. */
  storages: OpenStorage[];
  /** On the storage's own page: "this storage", and the link stays on it. */
  here?: boolean;
}>();

const { t, te } = useI18n();

const shown = computed(() => props.storages.filter((s) => s.providers?.length));

/** A provider as the Identity providers page names it: its label, or its
 *  kind (and its slug, for a second instance of the kind). */
function doorName(d: OpenDoor): string {
  if (d.label) return d.label;
  const key = `authProviders.tabs.${d.driver}`;
  const kind = te(key) ? t(key) : d.driver;
  return d.name && d.name !== d.driver ? `${kind} (${d.name})` : kind;
}

/** Every provider named once, across the storages shown. */
const doors = computed(() => {
  const seen = new Map<string, OpenDoor>();
  for (const s of shown.value) for (const d of s.providers) if (!seen.has(d.name)) seen.set(d.name, d);
  return [...seen.values()];
});
const doorNames = computed(() => doors.value.map(doorName).join(', '));
</script>

<template>
  <div v-if="shown.length" class="ofs" role="alert" data-testid="open-first-sign-in">
    <ShieldAlert class="ofs__icon" aria-hidden="true" />
    <div class="ofs__text">
      <p class="ofs__title">{{ t('storages.openFirstSignIn.title') }}</p>
      <p v-if="here">{{ t('storages.openFirstSignIn.bodyHere', { providers: doorNames }) }}</p>
      <p v-else>{{ t('storages.openFirstSignIn.body', { providers: doorNames, count: shown.length }, shown.length) }}</p>
      <ul class="ofs__list">
        <li v-for="s in shown" :key="s.id">
          <RouterLink
            :to="{ name: 'storages.edit', params: { id: s.id }, hash: '#storage-access' }"
            class="ofs__link"
            :data-testid="`open-first-sign-in-link-${s.id}`"
          >
            {{ here ? t('storages.openFirstSignIn.actionHere') : t('storages.openFirstSignIn.action', { name: s.name }) }}
          </RouterLink>
        </li>
      </ul>
      <p class="ofs__fix">
        {{ t('storages.openFirstSignIn.fix') }}
        <RouterLink
          v-for="(d, i) in doors"
          :key="d.name"
          :to="{ name: 'auth-providers.edit', params: { name: d.name } }"
          class="ofs__provider"
          :data-testid="`open-first-sign-in-provider-${d.name}`"
        >{{ doorName(d) }}{{ i < doors.length - 1 ? ',' : '' }}</RouterLink>
      </p>
    </div>
  </div>
</template>

<style scoped>
/* The palette's warning colour, not a frozen Tailwind amber: it moves with the
   theme the operator picked, like OnlyOfficeSecretAlert's danger. */
.ofs {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 14px 16px;
  border: 1px solid var(--fe-warning);
  border-radius: var(--fe-radius-lg, 12px);
  background: color-mix(in srgb, var(--fe-warning) 10%, var(--fe-bg-elev, transparent));
  color: var(--fe-text);
  font-size: 14px;
  line-height: 1.5;
}
.ofs__icon {
  flex: none;
  width: 20px;
  height: 20px;
  margin-top: 2px;
  color: var(--fe-warning);
}
.ofs__text {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ofs__title {
  font-weight: 600;
}
.ofs__list {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
}
.ofs__link {
  font-weight: 600;
  text-decoration: underline;
}
.ofs__fix {
  color: var(--fe-text-muted, inherit);
}
.ofs__provider {
  margin-inline-start: 4px;
  text-decoration: underline;
}
</style>
