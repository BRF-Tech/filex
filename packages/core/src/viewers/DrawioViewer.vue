<script setup lang="ts">
/**
 * DrawioViewer — embed diagrams.net via iframe + postMessage handshake.
 *
 * The diagrams.net embed mode (`?embed=1&proto=json`) handshakes via
 * window.postMessage:
 *
 *   1. iframe sends {event:'init'}                   ← bootstrap
 *   2. parent sends {action:'load', xml}             ← our payload
 *   3. iframe sends {event:'save', xml} on save      ← we POST back
 *
 * No external library required — diagrams.net hosts the entire editor
 * inside the iframe. We just fetch the source XML on mount and route
 * `save` events back to the configured `pdfSaveUrl`-style endpoint
 * (drawio uses the same shape: POST `{path, content}` body).
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { fileIconTile } from '../lib/fileIcons'; /* ikon:emoji */
import { fetchViewerText } from '../composables/useViewerFetch';

const props = defineProps<{
  url: string;
  filePath: string;
  ext: string;
  drawioUrl?: string;
  /** Optional save endpoint. When unset the iframe stays read-only. */
  saveUrl?: string;
  readOnly?: boolean;
  t?: (key: string) => string;
  authHeaders?: () => Record<string, string> | Promise<Record<string, string>>;
  authCredentials?: RequestCredentials;
  /** Could this person set up draw.io (`capabilities.caller_admin`)? Picks
   *  which sentence the "not configured" pane says — see `bootIfReady`. */
  canConfigure?: boolean;
}>();

/** The diagram changed (a draft's viewer asks, issue #71: it is how the
 *  page knows there are edits before the browser's leave-page question). */
const emit = defineEmits<{ (e: 'change'): void }>();

const iframeRef = ref<HTMLIFrameElement | null>(null);
const error = ref<string | null>(null);
const status = ref<'loading' | 'ready' | 'saving' | 'saved' | 'error'>('loading');
const readOnly = ref(!!props.readOnly || !props.saveUrl);

// drawioUrl=null is the operator's "off" signal — FileExplorer wipes it
// when the capabilities probe reports drawio offline. Don't silently fall
// back to the public embed.diagrams.net iframe, that defeats the point of
// gating: render a "not configured" pane instead so the user understands
// why the editor isn't loading.
//
// `drawioBase` MUST be a computed (not a const), otherwise a stale null
// at mount time (capabilities probe still inflight) gets cached for the
// component's lifetime — leading to the spurious
// "viewer.drawio.disabled" fallback after the capability flips to "ok".
const drawioBase = computed<string | null>(() =>
  props.drawioUrl ? props.drawioUrl.replace(/\/$/, '') : null,
);
const iframeSrc = computed<string>(() => {
  if (!drawioBase.value) return '';
  const params = new URLSearchParams({
    embed: '1',
    proto: 'json',
    spin: '1',
    saveAndExit: '0',
    noSaveBtn: readOnly.value ? '1' : '0',
    noExitBtn: '1',
    ui: 'kennedy',
    modified: 'unsavedChanges',
  });
  return `${drawioBase.value}/?${params.toString()}`;
});

let pendingXml: string = '';

async function loadXml(): Promise<void> {
  status.value = 'loading';
  error.value = null;
  try {
    pendingXml = await fetchViewerText({
      url: props.url,
      headers: (await props.authHeaders?.()) ?? {},
      credentials: props.authCredentials,
    });
  } catch (err) {
    /* ⚠ A sentence, never `${status} ${statusText} — <body>` (which is what
       fetchViewerText's error carries). The detail goes to the console. */
    console.warn('[filex] diagram could not be read', err);
    error.value = tt('viewer.drawio.load_failed', 'This diagram could not be read. Download it to open it elsewhere.');
    disabledPane = false;
    status.value = 'error';
  }
}

/**
 * The origin draw.io is served from: where our messages go, and the only one
 * whose messages are taken. A relative base (a draw.io behind this site's own
 * path) is this site's origin.
 */
const drawioOrigin = computed<string | null>(() => {
  if (!drawioBase.value) return null;
  try {
    return new URL(drawioBase.value, window.location.href).origin;
  } catch {
    return null;
  }
});

/** Only to draw.io's origin: if the frame has been navigated anywhere else,
 *  the diagram is not handed to it. */
function send(msg: unknown): void {
  const origin = drawioOrigin.value;
  if (!origin) return;
  iframeRef.value?.contentWindow?.postMessage(JSON.stringify(msg), origin);
}

/** Did this message come from OUR draw.io frame, at draw.io's origin? What
 *  the payload says about itself decides nothing: any window that can reach
 *  this one can post `{"event":"save"}`. */
function fromDrawio(ev: MessageEvent): boolean {
  const frame = iframeRef.value?.contentWindow;
  return !!frame && ev.source === frame && !!drawioOrigin.value && ev.origin === drawioOrigin.value;
}

async function persist(xml: string): Promise<void> {
  if (!props.saveUrl) return;
  status.value = 'saving';
  try {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      ...((await props.authHeaders?.()) ?? {}),
    };
    const res = await fetch(props.saveUrl, {
      method: 'POST',
      headers,
      credentials: props.authCredentials || 'same-origin',
      body: JSON.stringify({ path: props.filePath, content: xml }),
    });
    if (!res.ok) {
      /* ⚠ Never the HTTP layer on screen ("503 Service Unavailable" is what
         this used to say when a save could not take its version snapshot). */
      console.warn('[filex] diagram save failed', res.status, res.statusText);
      throw new Error('save');
    }
    status.value = 'saved';
    setTimeout(() => {
      if (status.value === 'saved') status.value = 'ready';
    }, 2500);
  } catch (err) {
    console.warn('[filex] diagram save failed', err);
    error.value = tt('viewer.drawio.save_failed', 'The diagram could not be saved. Your changes are still in the editor - try again.');
    disabledPane = false;
    status.value = 'error';
  }
}

function onMessage(ev: MessageEvent): void {
  if (!fromDrawio(ev)) return;
  if (typeof ev.data !== 'string' || ev.data.length === 0) return;
  // Drawio messages always start with '{' or '<'. Ignore anything else
  // (devtools / unrelated postMessage senders inside the same window).
  const first = ev.data[0];
  if (first !== '{' && first !== '<') return;
  let payload: any;
  try {
    payload = JSON.parse(ev.data);
  } catch {
    return;
  }
  if (!payload || typeof payload !== 'object') return;
  switch (payload.event) {
    case 'init':
      send({
        action: 'load',
        xml: pendingXml,
        autosave: 0,
      });
      status.value = 'ready';
      break;
    case 'save':
      if (typeof payload.xml === 'string') {
        emit('change');
        persist(payload.xml);
      }
      break;
    case 'export':
      // Could persist a PNG/SVG render; out of V1 scope.
      break;
    case 'autosave':
      if (typeof payload.xml === 'string' && !readOnly.value) {
        emit('change');
        persist(payload.xml);
      }
      break;
    default:
      break;
  }
}

/** Is the pane on screen the "not configured" one (so a later answer that
 *  draw.io IS there can clear it)? A flag, not a comparison with the text:
 *  the text now depends on who is looking. */
let disabledPane = false;

function bootIfReady(): void {
  if (!drawioBase.value) {
    /* The owner's rule for a missing service (2026-09-21): whoever can fix
       it is told where; everybody else is told what they can do instead.
       ⚠ The old sentence named an ENVIRONMENT VARIABLE to every reader —
       "operator must wire FILEX_DRAWIO_URL" — which is a riddle to a person
       who only wanted to look at a diagram. */
    error.value = props.canConfigure
      ? tt('viewer.drawio.disabled_admin', 'draw.io is not set up on this server. Set it up in the admin panel under Office and previews.')
      : tt('viewer.drawio.disabled', 'Diagrams cannot be opened here: this server has no draw.io. Download the file to open it elsewhere.');
    disabledPane = true;
    status.value = 'error';
    return;
  }
  // Clear a previous "disabled" pane in case the prop just became available
  // (capability probe finished after mount).
  if (disabledPane) {
    disabledPane = false;
    error.value = null;
    status.value = 'loading';
  }
  loadXml();
}

onMounted(() => {
  window.addEventListener('message', onMessage);
  bootIfReady();
});

watch(() => props.drawioUrl, bootIfReady);

onBeforeUnmount(() => {
  window.removeEventListener('message', onMessage);
});

function tt(key: string, fallback: string): string {
  return props.t ? props.t(key) : fallback;
}

/* === ikon:emoji — the fallback screen's mark ==========================
 * Every viewer opened its "cannot show this" / "still loading" screen with a
 * 48px colour emoji, one per format, each from whatever emoji font the OS
 * shipped. The format mark is `lib/fileIcons`'s tile — the SAME tile the row
 * the person just clicked is wearing, so the fallback is recognisably about
 * that file — and "loading" is the stroked ring, spun by CSS, because no
 * still picture can say "still going". */
const typeTile = computed(() => fileIconTile({ type: 'file', extension: props.ext }));
</script>

<template>
  <div class="filex-viewer-drawio">
    <div v-if="error" class="filex-viewer-fallback">
      <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/fileIcons + lib/actionIcons -->
      <span class="filex-viewer-fallback__icon" aria-hidden="true" v-html="typeTile"></span>
      <p>{{ error }}</p>
    </div>
    <iframe
      v-else
      ref="iframeRef"
      :src="iframeSrc"
      class="filex-viewer-drawio__frame"
      title="draw.io"
    />
  </div>
</template>

<style>
/* ⚠ NOT `scoped`, deliberately. Vue's scoped styles compile to
   `.cls[data-v-HASH]`, and in the web-component build the hash baked into
   this CSS does not match the one Vue stamps onto the DOM — so every rule
   here silently stopped applying. Measured in the desktop app: the share
   dialog had `position: static`, no background and no radius, i.e. raw
   unstyled HTML, in EVERY embedded surface.
   Safe to drop: every selector below is prefixed (fx-/fe-/filex-), so
   there is nothing here that can leak into a host page. */
.filex-viewer-drawio {
  display: flex;
  flex-direction: column;
  width: 100%;
  height: 100%;
  min-height: 70vh;
  background: var(--fe-bg, #fff);
}
.filex-viewer-drawio__bar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 6px 12px;
  background: var(--fe-bg-elev, #f7f8fa);
  border-bottom: 1px solid var(--fe-border, #e2e6ed);
  font-size: 12px;
  color: var(--fe-text-muted, #5a6475);
}
.filex-viewer-drawio__status[data-state="error"] { color: var(--fe-danger, #dc2626); }
.filex-viewer-drawio__status[data-state="saved"] { color: #059669; }
.filex-viewer-drawio__readonly {
  font-style: italic;
  margin-inline-start: auto;
}
.filex-viewer-drawio__frame {
  flex: 1;
  width: 100%;
  border: 0;
  background: #fafafa;
  min-height: 0;
}
.filex-viewer-fallback {
  text-align: center;
  padding: 32px;
  color: var(--fe-text-muted, #5a6475);
}
.filex-viewer-fallback__icon {
  font-size: 48px;
  display: block;
  margin-bottom: 12px;
}
</style>
