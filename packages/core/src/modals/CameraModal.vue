<script setup lang="ts">
/**
 * The camera, for an app that asked for pictures (`ui.camera`, 0.75).
 *
 * filex's own dialog, over the app's frame: the person sees what the camera
 * sees, takes pictures, lets go of the ones they do not want, and hands the
 * rest to the app with Done. The app gets those and nothing else; closed, it
 * gets none. The camera is off as soon as the dialog is.
 *
 * `close` says why there are no pictures: `unavailable` when no camera could
 * be used (the app offers a file instead), `cancelled` when the person left.
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue';
import type { LocaleCode } from '../types/ExplorerConfig';
import { useLocale } from '../composables/useLocale';
import {
  cameraIds,
  cameraTrouble,
  startCamera,
  stopCamera,
  takePhoto,
  type CameraTrouble,
  type TakenPhoto,
} from '../lib/camera';
import Modal from './Modal.vue';

const props = defineProps<{
  locale: LocaleCode;
  theme?: 'light' | 'dark' | 'auto';
  /** Who asked, as the dialog names it. */
  app: string;
  max: number;
}>();

const emit = defineEmits<{
  (e: 'done', photos: TakenPhoto[]): void;
  (e: 'close', why: 'cancelled' | 'unavailable'): void;
}>();

const { t } = useLocale(() => props.locale);

/**
 * The shutter answers only once the picture has been on screen a moment: the
 * app decides when the dialog opens, so it could open right under a click it
 * invited (as AppFrame's Allow, CONSENT_ARM_MS).
 */
const ARM_MS = 600;

interface Kept extends TakenPhoto {
  id: number;
  url: string;
}

const video = ref<HTMLVideoElement | null>(null);
const shutter = ref<HTMLButtonElement | null>(null);
const state = ref<'starting' | 'live' | CameraTrouble>('starting');
const armed = ref(false);
const taking = ref(false);
const asking = ref(false);
const kept = ref<Kept[]>([]);
const cameras = ref<string[]>([]);
const full = computed(() => kept.value.length >= props.max);

let stream: MediaStream | null = null;
let current = '';
let armTimer: ReturnType<typeof setTimeout> | undefined;
let gone = false;
let seq = 0;
/** Each start's number: a camera that answers after the next one was asked for is let go. */
let turn = 0;

function trouble(): string {
  if (state.value === 'refused') return t('camera.refused');
  return state.value === 'missing' ? t('camera.missing') : t('camera.failed');
}

function letGo() {
  if (armTimer) clearTimeout(armTimer);
  armTimer = undefined;
  armed.value = false;
  stopCamera(stream);
  stream = null;
  if (video.value) video.value.srcObject = null;
}

async function start(deviceId?: string) {
  const mine = ++turn;
  letGo();
  state.value = 'starting';
  try {
    const next = await startCamera(deviceId);
    if (gone || mine !== turn) {
      stopCamera(next);
      return;
    }
    stream = next;
    const track = next.getVideoTracks()[0];
    current = track?.getSettings?.().deviceId ?? deviceId ?? '';
    // Pulled out, or taken away by the system while the page was behind another.
    track?.addEventListener('ended', () => {
      if (gone || mine !== turn) return;
      letGo();
      state.value = 'failed';
    });
    if (video.value) {
      video.value.srcObject = next;
      await video.value.play();
    }
    if (gone || mine !== turn) return;
    state.value = 'live';
    armTimer = setTimeout(() => {
      armed.value = true;
      void nextTick(() => shutter.value?.focus());
    }, ARM_MS);
    const ids = await cameraIds();
    if (!gone && mine === turn) cameras.value = ids;
  } catch (e) {
    if (gone || mine !== turn) return;
    letGo();
    state.value = cameraTrouble(e);
  }
}

function switchCamera() {
  const at = cameras.value.indexOf(current);
  void start(cameras.value[(at + 1) % cameras.value.length]);
}

async function take() {
  if (!armed.value || taking.value || full.value || state.value !== 'live' || !video.value) return;
  taking.value = true;
  try {
    const photo = await takePhoto(video.value);
    if (gone) return;
    kept.value.push({ ...photo, id: ++seq, url: URL.createObjectURL(photo.blob) });
  } catch {
    if (gone) return;
    letGo();
    state.value = 'failed';
  } finally {
    taking.value = false;
  }
}

function remove(id: number) {
  const at = kept.value.findIndex((p) => p.id === id);
  if (at < 0) return;
  URL.revokeObjectURL(kept.value[at].url);
  kept.value.splice(at, 1);
  if (!kept.value.length) asking.value = false;
}

function done() {
  if (!kept.value.length || taking.value) return;
  letGo();
  emit('done', kept.value.map(({ blob, width, height }) => ({ blob, width, height })));
}

/** Pictures were taken: they are not lost to a slip of the finger. */
function leave() {
  if (kept.value.length && !asking.value) {
    asking.value = true;
    return;
  }
  drop();
}

function drop() {
  const none = !kept.value.length && state.value !== 'live' && state.value !== 'starting';
  letGo();
  emit('close', none ? 'unavailable' : 'cancelled');
}

onMounted(() => void start());
onBeforeUnmount(() => {
  gone = true;
  letGo();
  for (const p of kept.value) URL.revokeObjectURL(p.url);
});
</script>

<template>
  <Modal :open="true" :title="t('camera.title', { app })" size="lg" :locale="locale" :theme="theme" @close="leave">
    <div class="fe-camera" data-testid="camera">
      <div class="fe-camera__stage">
        <video
          v-show="state === 'live'"
          ref="video"
          class="fe-camera__video"
          playsinline
          muted
          :aria-label="t('camera.preview')"
        ></video>
        <p v-if="state === 'starting'" class="fe-camera__note" role="status">{{ t('camera.starting') }}</p>
        <div v-else-if="state !== 'live'" class="fe-camera__note" data-testid="camera-trouble">
          <p role="alert">{{ trouble() }}</p>
          <button type="button" class="fe-btn" data-testid="camera-retry" @click="start()">{{ t('camera.retry') }}</button>
        </div>
      </div>
      <div class="fe-camera__bar">
        <button
          ref="shutter"
          type="button"
          class="fe-btn fe-btn--primary"
          data-testid="camera-take"
          :disabled="!armed || full"
          :aria-busy="taking ? 'true' : undefined"
          @click="take"
        >
          {{ t('camera.take') }}
        </button>
        <button
          v-if="cameras.length > 1"
          type="button"
          class="fe-btn"
          data-testid="camera-switch"
          :disabled="state === 'starting'"
          @click="switchCamera"
        >
          {{ t('camera.switch') }}
        </button>
        <span class="fe-camera__count" role="status">
          <template v-if="kept.length">{{ t('camera.taken', { n: kept.length }) }}</template>
          <template v-if="full">{{ ' ' + t('camera.full') }}</template>
        </span>
      </div>
      <ul v-if="kept.length" class="fe-camera__kept">
        <li v-for="(p, i) in kept" :key="p.id">
          <img :src="p.url" :alt="t('camera.photo', { n: i + 1 })" />
          <button
            type="button"
            class="fe-camera__remove"
            data-testid="camera-remove"
            :aria-label="t('camera.remove', { n: i + 1 })"
            :title="t('camera.remove', { n: i + 1 })"
            @click="remove(p.id)"
          >
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" aria-hidden="true">
              <path d="M5.5 5.5l13 13M18.5 5.5l-13 13" />
            </svg>
          </button>
        </li>
      </ul>
      <p v-if="asking" class="fe-camera__ask" role="alert" data-testid="camera-ask">{{ t('camera.discard_ask') }}</p>
    </div>
    <template #actions>
      <template v-if="asking">
        <button type="button" class="fe-btn fe-btn--danger" data-testid="camera-discard" @click="drop">
          {{ t('camera.discard') }}
        </button>
        <button type="button" class="fe-btn fe-btn--primary" data-testid="camera-keep" @click="asking = false">
          {{ t('camera.keep') }}
        </button>
      </template>
      <template v-else>
        <button type="button" class="fe-btn" data-testid="camera-cancel" @click="leave">{{ t('modal.delete.cancel') }}</button>
        <button type="button" class="fe-btn fe-btn--primary" data-testid="camera-done" :disabled="!kept.length" @click="done">
          {{ t('camera.done') }}
        </button>
      </template>
    </template>
  </Modal>
</template>

<style>
.fe-camera {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap);
}
.fe-camera__stage {
  display: flex;
  align-items: center;
  justify-content: center;
  height: min(56vh, 520px);
  background: #000;
  color: #fff;
  border-radius: var(--fe-radius);
  overflow: hidden;
}
.fe-camera__video {
  width: 100%;
  height: 100%;
  object-fit: contain;
}
.fe-camera__note {
  max-width: 44ch;
  margin: 0;
  padding: var(--fe-gap-lg);
  text-align: center;
}
.fe-camera__bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--fe-gap-sm);
}
.fe-camera__count {
  color: var(--fe-text-muted);
  font-size: var(--fe-text-md);
}
.fe-camera__kept {
  display: flex;
  gap: var(--fe-gap-sm);
  margin: 0;
  padding: 0 0 var(--fe-gap-xs);
  list-style: none;
  overflow-x: auto;
}
.fe-camera__kept li {
  position: relative;
  flex: none;
}
.fe-camera__kept img {
  display: block;
  height: 84px;
  border-radius: var(--fe-radius-sm);
  border: 1px solid var(--fe-border);
}
.fe-camera__remove {
  position: absolute;
  inset-block-start: 4px;
  inset-inline-end: 4px;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: rgba(0, 0, 0, 0.65);
  color: #fff;
  cursor: pointer;
}
.fe-camera__ask {
  margin: 0;
}
</style>
