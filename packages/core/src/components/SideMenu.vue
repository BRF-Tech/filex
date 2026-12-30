<script setup lang="ts">
/**
 * SideMenu - a navigation panel down the side of a page: a few groups, one
 * open at a time, each holding its pages (GitHub #215, 0.76.1).
 *
 * Drawn by the admin panel (web/src/components/AdminNav.vue), on a wide
 * screen beside the page and on a phone inside a drawer: the same component,
 * the same markup. It draws the model `MegaMenu` draws (`lib/megaMenu`), so a
 * host that has the entries can use either. Like it, this file names no
 * route, no permission and no page: the host passes the entries, already
 * filtered to what the reader may open, and gets `navigate` back.
 *
 * What is open: the group holding the page being looked at, until the reader
 * opens another. Opening a group closes the one before it, so the panel
 * stays short enough to read; pressing the open group closes it.
 *
 * ⚠ Links and buttons, NOT `role="menu"` or `role="tree"` (MegaMenu's
 * reasoning): a page is a real link, so it opens in a new tab and a screen
 * reader says "link". Each group button carries `aria-expanded` and
 * `aria-controls`, the page being looked at `aria-current="page"`.
 *   ↑ / ↓        the previous / next control on screen
 *   Home / End   the first / last one
 *   → / ←        open / close the group (mirrored right to left); ← on a page
 *                goes back to its group
 * Tab moves through everything in document order.
 *
 * ⚠⚠ Its rules are in styles/base.css (`.fx-side`), not in a <style> block
 * here - MegaMenu's lesson (web/tests/deploy/packageLook.test.ts).
 */
import { computed, ref, watch } from 'vue';

import { actionIconSvg } from '../lib/actionIcons';
import { dirOfElement, inlineKeyStep } from '../lib/direction';
import {
  entryIsCurrent,
  isLinkEntry,
  isPlainClick,
  pruneMegaMenu,
  stepFocus,
  type MegaMenuEntry,
  type MegaMenuSection,
} from '../lib/megaMenu';

const props = defineProps<{
  /** The entries, already limited to what the reader may open. */
  entries: MegaMenuEntry[];
  /** The navigation's accessible name. */
  label: string;
}>();

const emit = defineEmits<{
  /** A plain click on a page: the host navigates (a modified click is the browser's). */
  (e: 'navigate', target: { id: string; href: string }): void;
}>();

/* Random, not a counter: two menus on one page must not share ids (MegaMenu). */
const uid = `fx-side-${Math.random().toString(36).slice(2, 10)}`;
const root = ref<HTMLElement | null>(null);

const shown = computed(() => pruneMegaMenu(props.entries));

const panelId = (entry: MegaMenuEntry) => `${uid}-${entry.id}`;
const headingId = (entry: MegaMenuEntry, section: MegaMenuSection) => `${uid}-${entry.id}-${section.id}`;

/** A section named like its group needs no second heading. */
const hasHeading = (entry: MegaMenuEntry, section: MegaMenuSection) => section.label !== entry.label;

/* ── What is open ───────────────────────────────────────────────────────── */

const currentGroup = computed(() => shown.value.find((e) => !isLinkEntry(e) && entryIsCurrent(e))?.id ?? null);
const openId = ref<string | null>(currentGroup.value);
// Arriving on a page opens its group, however the reader got there.
watch(currentGroup, (id) => {
  openId.value = id;
});

function toggle(id: string): void {
  openId.value = openId.value === id ? null : id;
}

/* ── Pointer and keyboard ───────────────────────────────────────────────── */

function onItemClick(ev: MouseEvent, target: { id: string; href?: string }): void {
  if (!target.href || !isPlainClick(ev)) return;
  ev.preventDefault();
  emit('navigate', { id: target.id, href: target.href });
}

/** Every control that is on screen: the pages of a closed group are not. */
function controls(): HTMLElement[] {
  const all = Array.from(root.value?.querySelectorAll<HTMLElement>('[data-side-control]') ?? []);
  return all.filter((el) => {
    const group = el.dataset.sideIn;
    return !group || group === openId.value;
  });
}

function onKey(ev: KeyboardEvent): void {
  if (ev.altKey || ev.ctrlKey || ev.metaKey || ev.shiftKey) return;
  const list = controls();
  const at = list.indexOf(ev.target as HTMLElement);
  if (at < 0) return;
  const step = inlineKeyStep(ev.key, dirOfElement(root.value));
  if (step !== 0) {
    const el = list[at];
    const group = el.dataset.sideGroup;
    if (group) {
      ev.preventDefault();
      if ((step > 0) !== (openId.value === group)) toggle(group);
    } else if (step < 0 && el.dataset.sideIn) {
      ev.preventDefault();
      list.find((x) => x.dataset.sideGroup === el.dataset.sideIn)?.focus();
    }
    return;
  }
  const next = stepFocus(ev.key, at, list.length);
  if (next === null) return;
  ev.preventDefault();
  list[next]?.focus();
}
</script>

<template>
  <nav ref="root" class="fx-side" :aria-label="label" data-testid="side-menu" @keydown="onKey">
    <ul class="fx-side__list">
      <li v-for="entry in shown" :key="entry.id">
        <a
          v-if="isLinkEntry(entry)"
          :href="entry.href"
          :class="['fx-side__row', entry.active && 'is-current']"
          :aria-current="entry.active ? 'page' : undefined"
          data-side-control
          :data-testid="`nav-${entry.id}`"
          @click="onItemClick($event, entry)"
        >
          <span class="fx-side__icon" aria-hidden="true">
            <component :is="entry.icon" v-if="entry.icon" class="fx-side__glyph" />
          </span>
          <span class="fx-side__label">{{ entry.label }}</span>
        </a>
        <template v-else>
          <button
            type="button"
            :class="['fx-side__row', 'fx-side__row--group', entryIsCurrent(entry) && 'is-within']"
            :aria-expanded="openId === entry.id ? 'true' : 'false'"
            :aria-controls="panelId(entry)"
            data-side-control
            :data-side-group="entry.id"
            :data-testid="`nav-top-${entry.id}`"
            @click="toggle(entry.id)"
          >
            <span class="fx-side__icon" aria-hidden="true">
              <component :is="entry.icon" v-if="entry.icon" class="fx-side__glyph" />
            </span>
            <span class="fx-side__label">{{ entry.label }}</span>
            <svg
              class="fx-side__chev"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            ><path d="m6 9 6 6 6-6" /></svg>
          </button>
          <div
            v-show="openId === entry.id"
            :id="panelId(entry)"
            class="fx-side__panel"
            :data-testid="`nav-panel-${entry.id}`"
          >
            <div v-for="section in entry.sections" :key="section.id" :data-testid="`nav-group-${section.id}`">
              <p v-if="hasHeading(entry, section)" :id="headingId(entry, section)" class="fx-side__heading">{{ section.label }}</p>
              <ul
                class="fx-side__list"
                :aria-label="hasHeading(entry, section) ? undefined : section.label"
                :aria-labelledby="hasHeading(entry, section) ? headingId(entry, section) : undefined"
              >
                <li v-for="item in section.items" :key="item.id">
                  <a
                    :href="item.href"
                    :class="['fx-side__row', item.active && 'is-current']"
                    :aria-current="item.active ? 'page' : undefined"
                    :title="item.hint"
                    data-side-control
                    :data-side-in="entry.id"
                    :data-testid="`nav-${item.id}`"
                    @click="onItemClick($event, item)"
                  >
                    <span class="fx-side__icon" aria-hidden="true">
                      <!-- eslint-disable-next-line vue/no-v-html -- static SVG from lib/actionIcons, chosen by name -->
                      <span v-if="item.iconName" class="fx-side__glyph" v-html="actionIconSvg(item.iconName)"></span>
                      <component :is="item.icon" v-else-if="item.icon" class="fx-side__glyph" />
                    </span>
                    <span class="fx-side__label">{{ item.label }}</span>
                  </a>
                </li>
              </ul>
            </div>
          </div>
        </template>
      </li>
    </ul>
  </nav>
</template>
