<script setup lang="ts">
/**
 * Whose a row is, in a list the platform operator reads across tenants
 * (Users, Groups): the tenant's name, leading to its page. A row of no tenant
 * says `none` (Groups: the whole installation's) or a dash.
 */
import { RouterLink } from 'vue-router';
import type { Tenant } from '@/api/tenants';

defineProps<{
  tenant: Tenant | null;
  /** The tenant's name as the pickers say it (useOperatorTenants `label`). */
  label: (p: Tenant) => string;
  none?: string | null;
  noneHint?: string;
}>();
</script>

<template>
  <RouterLink v-if="tenant" :to="{ name: 'tenants.edit', params: { id: tenant.id } }" class="hover:underline"><bdi>{{ label(tenant) }}</bdi></RouterLink>
  <span v-else :title="none ? noneHint : undefined" class="text-xs text-zinc-500 dark:text-zinc-400">{{ none || '-' }}</span>
</template>
