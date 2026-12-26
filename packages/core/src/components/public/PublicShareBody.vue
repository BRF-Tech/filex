<script setup lang="ts">
/**
 * PublicShareBody — what a share actually contains.
 *
 * Three bodies, one shell (`PublicShell`): a document to download, a folder,
 * or an app plugin's screen when the link carries one (v3 §1.1 — "an app's
 * public page IS a share"). The chrome around all three — branding, the PIN
 * gate, expiry, the language picker — is the shell's and is not repeated
 * here.
 *
 * ⚠ The surface is drawn by the SAME `SurfaceConversation` the explorer's
 * dialog and an app's page use. A visitor and a signed-in user must see one
 * surface rendered one way, or every plugin has to be tested twice.
 *
 * ⚠⚠ The bytes are NOT fetched through `/api/`. `/s/<token>` has always been
 * the address that serves the file and still is: the SPA is what a
 * JavaScript browser gets when it NAVIGATES there, and `?download=1` /
 * `?zip=1` are the escapes that mean "the thing, not the page"
 * (`handlers/public_shell.go`). A second download route under `/api/` would
 * be a second thing to keep working.
 *
 * filex 0.63: where the administrator lets an app's viewer run on share links
 * (a video player, say), a file it opens is shown in it right here - the
 * same AppFrame the explorer opens, in its share-link mode (`link`), over the
 * link's own doors (lib/shareAppApi). Which viewer is the explorer's rule
 * (lib/appViewer pickAppViewer, the administrator's Default apps order);
 * with none, the page is what it always was. The Download button stays: the
 * viewer is a way to look, not a second way in.
 */
import { computed, defineAsyncComponent, ref, watch } from 'vue';
import type { LocaleCode, ThemeMode } from '../../types/ExplorerConfig';
import type { PublicEntry, PublicShareInfo } from '../../types/Public';
import type { PluginViewRow } from '../../types/Plugins';
import type { PublicLinkStore } from '../../composables/usePublicLink';
import type { FileApi } from '../../composables/useFileApi';
import type { ShareAppApi, ShareViewers } from '../../lib/shareAppApi';
import { useLocale } from '../../composables/useLocale';
import { usePublicText } from '../../composables/usePublicText';
import { visibleName } from '../../lib/nameRule';
import { pickAppViewer } from '../../lib/appViewer';
import { labelOf } from '../../lib/pluginLabel';
import { dragOutDownload } from '../../lib/dragOut';
import SurfaceConversation from '../plugin/SurfaceConversation.vue';
import SurfaceFooterButtons from '../plugin/SurfaceFooterButtons.vue';
import type { AppFrameFile } from '../plugin/AppFrame.vue';

/* The frame is big and most links never need it: loaded when one opens. */
const AppFrame = defineAsyncComponent(() => import('../plugin/AppFrame.vue'));

const props = defineProps<{
  link: PublicLinkStore<PublicShareInfo> & {
    downloadUrl: (o?: { zip?: boolean; path?: string; inline?: boolean }) => string;
    /** #240 - the address a file is dragged out to the desktop with
     *  (usePublicLink `shareDragUrl`); absent: no drag out (the
     *  administrator's preview of the page). */
    dragUrl?: (o?: { zip?: boolean; path?: string }) => string;
    noJsUrl: () => string;
    /** An app's viewer on the link (lib/shareAppApi); absent: none (the
     *  administrator's preview of the page). */
    viewerApi?: ShareAppApi;
  };
  locale: LocaleCode | string;
  theme?: ThemeMode;
}>();

const emit = defineEmits<{
  (e: 'navigate', path: string): void;
}>();

const { t, formatSize, formatDate } = useLocale(() => props.locale);
/* The link page's own sentences are the server's (server.public.*), the same
   ones its no-JavaScript page says (composables/usePublicText). */
const { pt } = usePublicText(() => String(props.locale));

const info = computed(() => props.link.info.value);
const kind = computed(() => info.value?.kind ?? 'file');
const node = computed(() => info.value?.node ?? null);
const app = computed(() => info.value?.app ?? null);
const entries = computed<PublicEntry[]>(() => info.value?.entries ?? []);
/** #104: the storage could not answer for the item - nothing to download. */
const unavailable = computed(() => info.value?.unavailable === true);

/**
 * A picture is shown, everything else is offered.
 *
 * ⚠ Deliberately narrow. A public page renders bytes a stranger was sent by
 * a stranger; an <img> is a decode the browser does every day, while an
 * inline frame of arbitrary content on our origin is not something a share
 * link should be able to ask for.
 */
const isImage = computed(() => (node.value?.mime ?? '').startsWith('image/'));

/** The path back up, or null at the share's root. */
const parent = computed(() => {
  const p = (info.value?.path ?? '').replace(/\/+$/, '');
  if (!p) return null;
  const i = p.lastIndexOf('/');
  return i <= 0 ? '' : p.slice(0, i);
});

/* ── #240: a file dragged out to the desktop ───────────────────────────
 * A file of the link, the folder's archive or the one document, dragged out
 * of the page lands on the desktop as the file (Chromium: DownloadURL,
 * lib/dragOut `dragOutDownload`); elsewhere the drop carries the link, as
 * before. The body is drawn only once the link is open, so the drop rides
 * the link's unlock cookie - the PIN is never in the address - and it goes
 * through the same door a click does: every drop takes one off the link's
 * download limit, and a spent link fails the drop instead of saving a page. */
function onDragOut(ev: DragEvent, name: string, o: { zip?: boolean; path?: string }, mime?: string) {
  const url = props.link.dragUrl?.(o);
  if (!url || info.value?.unlocked === false) return;
  dragOutDownload(ev, name, url, mime);
}
/** The archive's name, as the server sends it (handlers/share.go serveZipFile). */
const zipName = computed(() => `${node.value?.name || info.value?.subject || 'download'}.zip`);

/* ── an app's viewer on the link (filex 0.63) ─────────────────────────── */

const viewers = ref<ShareViewers>({ views: [] });
let viewersAsked = false;
// Asked once the link is open (after its PIN), for a file or a folder.
watch(
  () => [info.value?.unlocked === true, kind.value, unavailable.value] as const,
  ([open, k, gone]) => {
    const api = props.link.viewerApi;
    if (viewersAsked || !api || !open || gone || (k !== 'file' && k !== 'folder')) return;
    viewersAsked = true;
    void api.viewers().then((v) => {
      viewers.value = v;
    });
  },
  { immediate: true },
);

/** The viewer that opens a file of this name, as the explorer picks it. */
function viewerFor(name: string, mime?: string): PluginViewRow | null {
  if (!viewers.value.views.length) return null;
  const v = pickAppViewer(viewers.value.views, { type: 'file', basename: name, mime_type: mime ?? '' }, null, viewers.value.open_rules ?? null);
  return v?.ui ? v : null;
}

const viewerApi = computed(() => props.link.viewerApi as unknown as FileApi);

/** The one file's viewer, for a file link. */
const fileViewer = computed(() => (kind.value === 'file' && node.value ? viewerFor(node.value.name, node.value.mime) : null));
const fileFrame = computed<AppFrameFile[]>(() =>
  node.value ? [{ path: '', name: node.value.name, size: node.value.size, mime: node.value.mime, readOnly: true }] : [],
);

/** The folder's file open in its viewer; null shows the list. */
const opened = ref<PublicEntry | null>(null);
const openedViewer = computed(() => (opened.value ? viewerFor(opened.value.name, opened.value.mime) : null));
const openedFrame = computed<AppFrameFile[]>(() =>
  opened.value ? [{ path: opened.value.path, name: opened.value.name, size: opened.value.size, mime: opened.value.mime, readOnly: true }] : [],
);
watch(
  () => info.value?.path,
  () => {
    opened.value = null;
  },
);
</script>

<template>
  <!-- ── an app plugin's screen ─────────────────────────────────────── -->
  <template v-if="kind === 'app'">
    <!-- ⚠⚠ A document in an app's screen (a signing link's "see and
         approve" step) is fitted to the WINDOW, as the in-app page fits it —
         never drawn at the card's full width inside a fixed-height pane.
         Measured on a signing link, 2026-09-21: the page was 676px wide in a
         615px-tall pane, the signer saw the top 60% of it and none of their
         own boxes, which sat at the bottom — the owner's "arayüz berbat". -->
    <SurfaceConversation
      :conv="link.conv"
      :locale="locale as LocaleCode"
      :theme="theme"
      :file-url="link.resolveFile"
      :toast="link.toast.value"
      layout="page"
      page-height="min(80vh, 1000px)"
    />
    <div v-if="link.conv.footer.value.length" class="fe-ppage__actions">
      <SurfaceFooterButtons :conv="link.conv" :locale="locale as LocaleCode" testid-prefix="public-page" />
    </div>
    <!-- ⚠ The files an app exposes are drawn the way a SHARED FILE is —
         its name and size, and a Download button — because to the person
         holding the link that is what they are: a signer's copy of the
         document is a file somebody shared with them. It used to be a
         "Documents" heading over a bare link, a second way of saying the
         same thing on what should be the same page. -->
    <section v-if="app?.files?.length" class="fe-ppage__appfiles" data-testid="public-page-files">
      <div v-for="f in app?.files ?? []" :key="f.ref" class="fe-ppage__file-one fe-ppage__appfile">
        <p class="fe-surface__text">
          <strong>{{ visibleName(f.name) }}</strong>
          <span v-if="f.size" class="fe-ppage__filesize"> · {{ formatSize(f.size) }}</span>
        </p>
        <a
          class="fe-btn"
          :href="link.fileDownloadUrl(f.ref)"
          download
          :title="t('plugin.page.open_file', { name: visibleName(f.name) })"
          :data-testid="`public-page-file-${f.ref}`"
        >
          {{ t('ctx.download') }}
        </a>
      </div>
    </section>
  </template>

  <!-- ── #104: the storage could not answer for it ─────────────────────── -->
  <template v-else-if="unavailable">
    <div class="fe-ppage__file-one" data-testid="public-share-unavailable">
      <p v-if="!node?.name" class="fe-surface__text">
        <strong>{{ visibleName(info?.subject ?? '') }}</strong>
      </p>
      <p class="fe-surface__text fe-surface__text--muted" role="status">{{ pt('err_unavailable_body') }}</p>
    </div>
  </template>

  <!-- ── a folder ───────────────────────────────────────────────────── -->
  <template v-else-if="kind === 'folder'">
    <div class="fe-ppage__file-one" data-testid="public-share-folder">
      <!-- Same rule as a document: the heading is the folder's name already. -->
      <p v-if="!node?.name" class="fe-surface__text">
        <strong>{{ visibleName(info?.subject ?? '') }}</strong>
      </p>
      <nav v-if="info?.path" class="fe-ppage__crumbs" data-testid="public-share-crumbs">
        <button type="button" class="fe-btn fe-btn--sm" @click="emit('navigate', parent ?? '')">
          {{ pt('folder_up') }}
        </button>
        <span class="fe-ppage__crumb">{{ visibleName(info?.path ?? '') }}</span>
      </nav>

      <!-- ⚠ The server does not send a listing for a folder share yet: it
           answers the folder's NAME and leaves the walking to the no-JS page.
           The listing is drawn the moment one arrives; until then the two
           things a visitor actually came for are here, and the third is one
           link away. Writing a SECOND browse implementation against a
           different endpoint is what v3 exists to stop. -->
      <div v-if="opened && openedViewer" class="fe-ppage__viewer" data-testid="public-share-viewer">
        <div class="fe-ppage__viewer-bar">
          <button type="button" class="fe-btn fe-btn--sm" data-testid="public-share-viewer-close" @click="opened = null">
            {{ pt('view_close') }}
          </button>
          <span class="fe-ppage__crumb"><bdi>{{ visibleName(opened.name) }}</bdi></span>
        </div>
        <AppFrame
          :key="opened.path"
          :api="viewerApi"
          :app="openedViewer.plugin"
          :view="openedViewer.id"
          placement="viewer"
          :ui="openedViewer.ui!"
          :files="openedFrame"
          read-only
          link
          :locale="locale as LocaleCode"
          :theme="theme"
          :title="labelOf(openedViewer.label, String(locale))"
        />
      </div>

      <ul v-if="entries.length" class="fe-ppage__files" data-testid="public-share-entries">
        <li v-for="e in entries" :key="e.path" class="fe-ppage__file" :data-dir="e.is_dir ? '1' : undefined">
          <button
            v-if="e.is_dir"
            type="button"
            class="fe-ppage__entry"
            :data-testid="`public-entry-${e.name}`"
            @click="emit('navigate', e.path)"
          >
            <bdi>{{ visibleName(e.name) }}</bdi>
          </button>
          <a
            v-else
            :href="e.url || link.downloadUrl({ path: e.path })"
            class="fe-ppage__entry"
            :data-testid="`public-entry-${e.name}`"
            download
            @dragstart="onDragOut($event, e.name, { path: e.path }, e.mime)"
          ><bdi>{{ visibleName(e.name) }}</bdi></a>
          <span v-if="!e.is_dir && e.size !== undefined" class="fe-ppage__filesize">{{ formatSize(e.size) }}</span>
          <span v-if="e.modified" class="fe-ppage__filesize">{{ formatDate(e.modified) }}</span>
          <button
            v-if="!e.is_dir && viewerFor(e.name, e.mime)"
            type="button"
            class="fe-btn fe-btn--sm"
            :data-testid="`public-entry-open-${e.name}`"
            @click="opened = e"
          >
            {{ pt('view_open') }}
          </button>
        </li>
      </ul>

      <div class="fe-ppage__actions">
        <a
          class="fe-btn fe-btn--primary"
          :href="link.downloadUrl({ zip: true })"
          data-testid="public-share-zip"
          @dragstart="onDragOut($event, zipName, { zip: true }, 'application/zip')"
        >
          {{ pt('folder_zip') }}
        </a>
        <a v-if="!entries.length" class="fe-btn" :href="link.noJsUrl()" data-testid="public-share-browse">
          {{ pt('browse') }}
        </a>
      </div>
    </div>
  </template>

  <!-- ── one document ───────────────────────────────────────────────── -->
  <template v-else>
    <div class="fe-ppage__file-one" data-testid="public-share-file">
      <div v-if="fileViewer" class="fe-ppage__viewer" data-testid="public-share-viewer">
        <AppFrame
          :api="viewerApi"
          :app="fileViewer.plugin"
          :view="fileViewer.id"
          placement="viewer"
          :ui="fileViewer.ui!"
          :files="fileFrame"
          read-only
          link
          :locale="locale as LocaleCode"
          :theme="theme"
          :title="labelOf(fileViewer.label, String(locale))"
        />
      </div>
      <img v-else-if="isImage" class="fe-ppage__shot" :src="link.downloadUrl({ inline: true })" :alt="visibleName(node?.name ?? '')" />
      <!-- ⚠ The name is NOT repeated here. The shell's heading is already the
           file's own name (`PublicLinkPage.title`), and printing it again
           under itself — "brand-guidelines.pdf" over "brand-guidelines.pdf ·
           791 B" — is the stutter the levelled-down page shipped with. Only
           the size, and the name as a fallback for a link that has none. -->
      <p class="fe-surface__text fe-surface__text--muted" data-testid="public-share-fileline">
        <strong v-if="!node?.name">{{ visibleName(info?.subject ?? '') }}</strong>
        <span v-if="node?.size !== undefined" class="fe-ppage__filesize">{{ formatSize(node?.size) }}</span>
      </p>
      <a
        class="fe-btn fe-btn--primary"
        :href="link.downloadUrl()"
        data-testid="public-share-download"
        @dragstart="onDragOut($event, node?.name || info?.subject || '', {}, node?.mime)"
      >
        {{ t('ctx.download') }}
      </a>
    </div>
  </template>
</template>
