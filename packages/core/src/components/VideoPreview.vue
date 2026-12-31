<script setup lang="ts">
/**
 * VideoPreview - a video, played by the browser, with an honest answer when
 * the browser cannot play it (GitHub #145).
 *
 * The browser's own player is shown first. When playing it shows the browser
 * cannot (lib/videoPlayability: a media error, a picture that never arrives, a
 * play that brings no frame), the player gives way to "This browser cannot
 * play this video", why in one line - the codec, which is the reason; never
 * the size - and what can be done: the download, and "Open with <app>" for
 * each app the host says opens the file (lib/appViewer, the same handlers the
 * file menu's Open with lists). No app, no such button.
 *
 * Not every failure is the codec (task #384):
 *   - a file that only holds sound (no video track: an `.mp4` of music) is
 *     played as sound, the way the audio viewer plays it;
 *   - where it cannot be told whether the file has a picture at all, the
 *     sound plays and the viewer says only the sound does, with the same
 *     download and Open with;
 *   - a file that could not be loaded (a 404, a server error, no connection)
 *     says "could not be loaded" and offers Try again - not a codec story.
 *
 * One component for every surface that shows a video: the explorer's viewer
 * (PreviewModal, also the standalone viewer tab and Quick Look) and an app
 * surface's preview node (SurfacePreview).
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import type { LocaleCode } from '../types/ExplorerConfig';
import { useLocale } from '../composables/useLocale';
import {
  errorVerdict,
  hasNoPicture,
  pictureVerdict,
  readMediaError,
  videoTrackCount,
  watchFrames,
  type LoadFailure,
  type UnplayableReason,
} from '../lib/videoPlayability';
import { hasVideoTrack, probeSource } from '../lib/mediaTracks';
import { requestFailure } from '../lib/errorWords';

export interface VideoOpener {
  /** The handler id (lib/appViewer `OpenHandler.id`). */
  id: string;
  /** "Open with <app>", in the reader's words. */
  label: string;
}

const props = defineProps<{
  src: string;
  locale: LocaleCode;
  /** Where the Download button points. Absent: no Download. */
  downloadUrl?: string | null;
  /** The file name a Download of a `blob:` address is saved under. */
  downloadName?: string;
  /** The apps that open the file. Empty or absent: no Open with. */
  openers?: VideoOpener[] | null;
  /** The `<video>` element's class (the surface's own size rules). */
  videoClass?: string;
  /** How the address is asked about itself (PreviewModal `authCredentials`). */
  credentials?: RequestCredentials;
}>();

const emit = defineEmits<{
  /** "Open with <app>": the host opens the file with this handler. */
  (e: 'open-with', id: string): void;
}>();

const { t } = useLocale(() => props.locale);

const videoEl = ref<HTMLVideoElement | null>(null);
/** The codec verdict: the player gives way to it. */
const unplayable = ref<UnplayableReason | null>(null);
/** The load failed: the player gives way to "could not be loaded". */
const loadFailed = ref<LoadFailure | null>(null);
/** How the player is drawn: a video, sound alone, or sound with the note
 *  that only the sound plays. */
const mode = ref<'video' | 'audio' | 'sound-only'>('video');
/** Bumped by Try again: a new `<video>`, a new load. */
const attempt = ref(0);
let stopWatching: (() => void) | null = null;
/** Answers that arrive after the file changed (or a retry) are dropped. */
let round = 0;
/** The metadata had no picture and the file is being asked whether it has a
 *  video track: no frame is waited for meanwhile (an audio file has none). */
let askingPicture = false;

function quiet() {
  stopWatching?.();
  stopWatching = null;
}

function give(reason: UnplayableReason) {
  quiet();
  unplayable.value = reason;
}

function reset() {
  quiet();
  round++;
  askingPicture = false;
  unplayable.value = null;
  loadFailed.value = null;
  mode.value = 'video';
}

async function onError() {
  const reading = readMediaError(videoEl.value?.error?.code);
  if (!reading) return;
  quiet();
  if ('verdict' in reading) {
    give(reading.verdict);
    return;
  }
  if ('load' in reading) {
    loadFailed.value = reading.load;
    return;
  }
  // A failed load and an unknown format are the same media error: ask the
  // address before blaming the format.
  const mine = round;
  const answer = errorVerdict(await probeSource(props.src, { credentials: props.credentials }));
  if (mine !== round) return;
  if ('load' in answer) loadFailed.value = answer.load;
  else give(answer.verdict);
}

async function onMetadata() {
  const v = videoEl.value;
  if (!v || !hasNoPicture(v)) return;
  quiet();
  askingPicture = true;
  const tracks = videoTrackCount(v);
  const mine = round;
  const container = tracks === null ? await hasVideoTrack(props.src, { credentials: props.credentials }) : null;
  if (mine !== round) return;
  askingPicture = false;
  const verdict = pictureVerdict(tracks, container);
  if (verdict === 'no-picture') give('no-picture');
  else mode.value = verdict;
}

function onPlaying() {
  const v = videoEl.value;
  // Sound alone has no frame to wait for, and neither has a file still being
  // asked whether it holds a picture at all.
  if (!v || unplayable.value || askingPicture || mode.value !== 'video') return;
  quiet();
  stopWatching = watchFrames(v, () => give('no-frames'));
}

function retry() {
  reset();
  attempt.value++;
}

watch(() => props.src, reset);

onBeforeUnmount(() => {
  quiet();
  round++;
});

const REASON_KEYS: Record<UnplayableReason, string> = {
  codec: 'viewer.video.reason.codec',
  format: 'viewer.video.reason.format',
  'no-picture': 'viewer.video.reason.no_picture',
  'no-frames': 'viewer.video.reason.no_frames',
};

/** The one line under "could not be loaded". */
const loadWhy = computed(() => {
  const f = loadFailed.value;
  if (!f) return '';
  if (f.reason === 'server') {
    // The server's own sentence, when it sent one (lib/errorWords).
    const failure = requestFailure(f.status, f.body ?? '', props.locale);
    if (failure.server) return failure.message;
  }
  return f.reason === 'server' ? t('viewer.video.reason.server', { status: f.status }) : t('viewer.video.reason.network');
});
</script>

<template>
  <div
    v-if="loadFailed"
    class="fe-preview__fallback fe-vpreview"
    role="status"
    data-testid="video-load-failed"
    :data-reason="loadFailed.reason"
  >
    <p class="fe-vpreview__title">{{ t('viewer.video.load_failed') }}</p>
    <p class="fe-vpreview__why" data-testid="video-load-failed-reason">{{ loadWhy }}</p>
    <div class="fe-vpreview__acts">
      <button type="button" class="fe-btn fe-btn--primary" data-testid="video-retry" @click="retry">{{ t('error.retry') }}</button>
      <a
        v-if="downloadUrl"
        :href="downloadUrl"
        :download="downloadName || ''"
        class="fe-btn"
        data-testid="video-download"
      >{{ t('viewer.download') }}</a>
    </div>
  </div>
  <div v-else-if="unplayable" class="fe-preview__fallback fe-vpreview" role="status" data-testid="video-unplayable" :data-reason="unplayable">
    <p class="fe-vpreview__title">{{ t('viewer.video.unplayable') }}</p>
    <p class="fe-vpreview__why" data-testid="video-unplayable-reason">{{ t(REASON_KEYS[unplayable]) }}</p>
    <div class="fe-vpreview__acts">
      <a
        v-if="downloadUrl"
        :href="downloadUrl"
        :download="downloadName || ''"
        class="fe-btn fe-btn--primary"
        data-testid="video-download"
      >{{ t('viewer.download') }}</a>
      <button
        v-for="o in openers ?? []"
        :key="o.id"
        type="button"
        class="fe-btn"
        :data-testid="`video-open-with-${o.id}`"
        @click="emit('open-with', o.id)"
      >{{ o.label }}</button>
    </div>
  </div>
  <template v-else>
    <video
      :key="attempt"
      ref="videoEl"
      :src="src"
      controls
      preload="metadata"
      :class="[videoClass, { 'fe-vpreview__sound': mode !== 'video' }]"
      :data-mode="mode"
      @error="onError"
      @loadedmetadata="onMetadata"
      @playing="onPlaying"
      @pause="quiet"
      @waiting="quiet"
      @ended="quiet"
      @emptied="quiet"
    />
    <div v-if="mode === 'sound-only'" class="fe-vpreview fe-vpreview--note" role="note" data-testid="video-sound-only">
      <p class="fe-vpreview__why">{{ t('viewer.video.sound_only') }}</p>
      <div class="fe-vpreview__acts">
        <a
          v-if="downloadUrl"
          :href="downloadUrl"
          :download="downloadName || ''"
          class="fe-btn"
          data-testid="video-download"
        >{{ t('viewer.download') }}</a>
        <button
          v-for="o in openers ?? []"
          :key="o.id"
          type="button"
          class="fe-btn"
          :data-testid="`video-open-with-${o.id}`"
          @click="emit('open-with', o.id)"
        >{{ o.label }}</button>
      </div>
    </div>
  </template>
</template>
