<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { RouterLink, RouterView, useRoute } from 'vue-router';
import { useI18n } from 'vue-i18n';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { useAuthStore } from '@/stores/auth';
import AdminNav from './AdminNav.vue';
import NavDrawer from './NavDrawer.vue';
import TopNav from './TopNav.vue';
import Breadcrumbs from './Breadcrumbs.vue';
import PendingOpsTray from './PendingOpsTray.vue';
import AppLicenseAlert from './AppLicenseAlert.vue';

/* The menu (GitHub #215, 0.76.1): from `lg` (1024px) up it is a panel beside
   the page, under the top bar; below it, a DRAWER over the page with a
   backdrop (NavDrawer). Both hold the same AdminNav, and only one of the two
   is mounted, so a page link exists once in the document and a screen reader
   is not offered the same menu twice.
   ⚠ This layout stays mounted while the panel's pages change (App.vue keys it
   by `meta.shell`): the menu keeps its scroll and its open group. The pages
   themselves are keyed by path below, so each still mounts fresh.
   ⚠ The drawer starts CLOSED: an open one on top of every admin page a phone
   visited had its backdrop swallow the first tap (2026-09-19, caught by
   cypress/e2e/41-users-crud at 700px). */
const WIDE = '(min-width: 1024px)';
const wideMq = typeof window !== 'undefined' && typeof window.matchMedia === 'function' ? window.matchMedia(WIDE) : null;
const wide = ref(wideMq ? wideMq.matches : true);
const drawerOpen = ref(false);
const route = useRoute();
// Choosing a page from the drawer closes it — the page is what was asked for.
watch(() => route.fullPath, () => {
  drawerOpen.value = false;
});
// Crossing the breakpoint swaps the menus; a drawer left open must not
// reappear open the next time the window is narrowed.
function onWideChange(ev: MediaQueryListEvent) {
  wide.value = ev.matches;
  drawerOpen.value = false;
}
onMounted(() => wideMq?.addEventListener('change', onWideChange));
onBeforeUnmount(() => wideMq?.removeEventListener('change', onWideChange));
// ⚠ Said once, at the layout, rather than on each page: a visitor who is
// refused a save should already know why before they try it. The refusal
// itself is the server's (api/demo_guard.go) — this is the sign on the door.
const caps = useCapabilitiesStore();
// The public-URL sign is for the person who can fix it. A viewer cannot set
// an environment variable, and a warning they cannot act on is noise.
const auth = useAuthStore();
const { t } = useI18n();

function toggleDrawer() {
  drawerOpen.value = !drawerOpen.value;
}
</script>

<template>
  <!-- The ground and the ink are the THEME's (`--fe-bg-elev` under the
       `--fe-bg` cards, as in the explorer), not Tailwind's zinc pair: an
       operator theme paints the admin pages' ground too (#74). -->
  <div class="flex min-h-screen flex-col bg-[var(--fe-bg-elev)] text-[var(--fe-text)]">
    <template v-if="!wide">
      <!-- The drawer's backdrop: a tap on the page closes the menu. -->
      <div
        v-if="drawerOpen"
        class="fixed inset-0 z-30 bg-zinc-950/40 backdrop-blur-sm"
        data-testid="nav-drawer-backdrop"
        @click="drawerOpen = false"
      />
      <NavDrawer
        :open="drawerOpen"
        @close="drawerOpen = false"
      />
    </template>

    <TopNav
      :wide="wide"
      :drawer-open="drawerOpen"
      @toggle-drawer="toggleDrawer"
    />

    <div class="flex min-w-0 flex-1">
      <!-- As tall as the window under the bar, and scrolling by itself. -->
      <aside
        v-if="wide"
        class="sticky top-14 flex h-[calc(100dvh-3.5rem)] w-64 shrink-0 flex-col self-start border-e border-[var(--fe-border)] bg-[var(--fe-bg)]"
        data-testid="admin-side"
      >
        <AdminNav search />
      </aside>

      <div class="flex min-w-0 flex-1 flex-col">
        <main class="flex-1 px-4 py-4 sm:px-6 lg:px-8">
          <div class="mx-auto max-w-7xl">
            <p
              v-if="caps.demoReadOnly"
              class="mb-3 rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900 dark:border-amber-700/60 dark:bg-amber-950/40 dark:text-amber-200"
            >
              {{ t('demo.readOnly') }}
            </p>
            <p
              v-if="auth.isAdmin && caps.publicUrlUnset"
              class="mb-3 rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900 dark:border-amber-700/60 dark:bg-amber-950/40 dark:text-amber-200"
              data-testid="public-url-unset"
            >
              {{ t('instance.publicUrlUnset') }}
              <!-- The setting itself (task #408), then what it is about. -->
              <RouterLink
                :to="{ name: 'settings', hash: '#public-address' }"
                class="font-medium underline"
                data-testid="public-url-unset-set"
              >{{ t('instance.publicUrlSetIt') }}</RouterLink>
              ·
              <a
                href="https://docs.filex.sh/CONFIGURATION#public-url"
                target="_blank"
                rel="noopener"
                class="underline"
              >{{ t('instance.publicUrlDocs') }}</a>
            </p>
            <!-- A paid app whose license does not hold (0.52.0): said on every
                 admin page, to the administrator who can act on it. -->
            <AppLicenseAlert v-if="auth.isAdmin && !caps.demoReadOnly && caps.data.app_plugins?.enabled && caps.data.caller_admin" />
            <Breadcrumbs class="mb-3" />
            <!-- ⚠ No transition: `mode="out-in"` can deadlock and leave the page
                 empty (App.vue has the measurement), and two pages in the flow
                 at once would jump. -->
            <RouterView v-slot="{ Component, route: page }">
              <component :is="Component" :key="page.path" />
            </RouterView>
          </div>
        </main>

        <footer class="px-4 sm:px-6 lg:px-8 py-3 border-t border-zinc-200 dark:border-zinc-800 text-xs text-zinc-500 dark:text-zinc-400">
          <div class="mx-auto max-w-7xl flex flex-wrap items-center justify-between gap-2">
            <span>{{ t('app.footer') }}</span>
            <a
              href="https://github.com/BRF-Tech/filex"
              class="hover:text-brand-600 dark:hover:text-brand-400"
              target="_blank"
              rel="noopener"
            >github.com/BRF-Tech/filex</a>
          </div>
        </footer>
      </div>
    </div>

    <!-- Bottom-right consolidated progress for async copy/move/delete ops.
      Mounted at the layout level so it's visible from every admin page,
      not just /admin/explore. See `PendingOpsTray.vue` + `pendingOps`
      store for polling details. -->
    <PendingOpsTray />
  </div>
</template>
