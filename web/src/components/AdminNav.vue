<script setup lang="ts">
/**
 * The admin panel's navigation - "Open files", the search and core's
 * SideMenu, bound to THIS app (GitHub #215).
 *
 * ⚠⚠ Not a second menu. The drawing, the keyboard and the screen-reader
 * wiring are `@brftech/filex-core`'s `SideMenu`; what the pages are and how
 * they are grouped is `lib/adminNav`. What neither can know about this app -
 * the router (addresses, the current page, the guard's question per page),
 * the reader's role and the instance's capabilities, the installed apps, and
 * vue-i18n - is bound once in `composables/useAdminNav`, which the panel's
 * search reads too (task #168); this file adds the trash's full bin and the
 * click.
 *
 * Drawn twice by the layout, never at once: beside the page from 1024px
 * (components/AdminLayout.vue), in the drawer below it
 * (components/NavDrawer.vue). The search box is at its head on the wide
 * screen only: a phone has the search in the top bar, open without the
 * drawer, and two of them on one screen would do one job.
 */
import { computed, nextTick, onMounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { useI18n } from 'vue-i18n';
import { SideMenu, isPlainClick } from '@brftech/filex-core';

import { trashApi } from '@/api/trash';
import { useAdminNav } from '@/composables/useAdminNav';
import { ADMIN_NAV_FILES } from '@/lib/adminNav';
import AdminSearch from './AdminSearch.vue';
import Button from './ui/Button.vue';

/* `shown`: a drawer that is closed keeps its menu mounted; the page being
   looked at is brought into view when it opens. */
const props = withDefaults(defineProps<{ search?: boolean; shown?: boolean }>(), { search: false, shown: true });
const emit = defineEmits<{ (e: 'navigated'): void }>();

const { t } = useI18n();
const route = useRoute();
const router = useRouter();

// The trash row wears a full bin when there is something in it. Refreshed on
// mount and on every navigation (after emptying or restoring); best-effort,
// the empty bin when the question fails.
const trashCount = ref(0);
async function refreshTrash(): Promise<void> {
  try {
    trashCount.value = (await trashApi.list({ limit: 1 })).total;
  } catch {
    /* keep the empty bin */
  }
}
onMounted(refreshTrash);
watch(() => route.name, refreshTrash);

/* The menu as this reader sees it - shared with the panel's search
   (composables/useAdminNav), so the two cannot disagree about a page. */
const { entries, routeFor } = useAdminNav({ trashFull: computed(() => trashCount.value > 0) });

const files = computed(() => entries.value.find((e) => e.id === ADMIN_NAV_FILES.route));
const menu = computed(() => entries.value.filter((e) => e.id !== ADMIN_NAV_FILES.route));

/* The page being looked at, in view: thirty-odd pages can be longer than the
   panel. ⚠ The panel's own scroll and nothing else: `scrollIntoView` would
   move the window, or slide a drawer that is still off screen. */
const scroller = ref<HTMLElement | null>(null);
async function reveal(): Promise<void> {
  if (!props.shown) return;
  await nextTick();
  const box = scroller.value;
  const here = box?.querySelector<HTMLElement>('[aria-current="page"]');
  if (!box || !here) return;
  const b = box.getBoundingClientRect();
  const h = here.getBoundingClientRect();
  if (h.top < b.top) box.scrollTop -= b.top - h.top + 8;
  else if (h.bottom > b.bottom) box.scrollTop += h.bottom - b.bottom + 8;
}
onMounted(reveal);
watch([() => route.fullPath, () => props.shown], reveal);

function onNavigate(target: { href: string }): void {
  const to = routeFor(target.href);
  if (!to) return;
  void router.push(to);
  emit('navigated');
}

function onFiles(ev: MouseEvent): void {
  if (!files.value?.href || !isPlainClick(ev)) return;
  ev.preventDefault();
  onNavigate({ href: files.value.href });
}
</script>

<template>
  <div class="flex min-h-0 flex-1 flex-col">
    <div class="grid shrink-0 gap-2 px-3 pb-2 pt-3">
      <Button
        v-if="files"
        as="a"
        block
        :href="files.href"
        class="h-10"
        data-testid="nav-explore"
        @click="onFiles"
      >
        <component :is="files.icon" class="h-4 w-4" aria-hidden="true" />
        {{ t('nav.openFiles') }}
      </Button>
      <AdminSearch v-if="search" fill />
    </div>
    <div ref="scroller" class="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pb-5 pt-1">
      <SideMenu :entries="menu" :label="t('nav.adminMenu')" @navigate="onNavigate" />
    </div>
  </div>
</template>
