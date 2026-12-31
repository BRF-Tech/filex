/**
 * videoPlayability - can this browser actually play the video it was given?
 * (GitHub #145, the core half.)
 *
 * A browser takes a `.mov` or `.mkv` whatever is inside it. When the codec is
 * one it cannot decode (HEVC in most desktop browsers, ProRes, an old DivX),
 * it shows its own player with no picture - or a black box over the sound, or
 * a player that never starts - and filex's preview looked like it was
 * broken. The answer is measured by PLAYING, never guessed from the size or
 * the name:
 *
 *   - the element's `error`: MEDIA_ERR_DECODE (the codec failed) or
 *     MEDIA_ERR_SRC_NOT_SUPPORTED (no decoder for the format or the codec);
 *   - the metadata arrived but there is no picture (`videoWidth` and
 *     `videoHeight` 0): the sound would play over nothing;
 *   - the person pressed play and no frame came: `requestVideoFrameCallback`
 *     never called back, or - where a browser has no such call - no frame was
 *     decoded (`getVideoPlaybackQuality`) while the time ran, or the time did
 *     not move at all though the browser had the data.
 *
 * Converting the video is not core's: the viewer says it cannot play it,
 * offers the download, and an app that opens videos when one is installed
 * (lib/appViewer, "Open with").
 *
 * Two answers that are NOT "this browser cannot play it" (task #384):
 *
 *   - a file with sound and no video track at all (an `.mp4` of music, a
 *     voice memo) is a working audio file: no picture is what it has. The
 *     container says so (lib/mediaTracks `hasVideoTrack`) and the viewer
 *     plays it as sound (`pictureVerdict`).
 *   - a file that could not be LOADED (a 404, a server error, no connection)
 *     raises the same MEDIA_ERR_SRC_NOT_SUPPORTED as an unknown format: the
 *     address is asked first (lib/mediaTracks `probeSource`), and a failed
 *     load says "could not be loaded" with a Try again (`errorVerdict`).
 */

export type UnplayableReason = 'codec' | 'format' | 'no-picture' | 'no-frames';

/** How long a playing video may go without a frame. */
export const FRAME_WAIT_MS = 4000;

const MEDIA_ERR_NETWORK = 2;
const MEDIA_ERR_DECODE = 3;
const MEDIA_ERR_SRC_NOT_SUPPORTED = 4;
/** HTMLMediaElement.HAVE_FUTURE_DATA: the browser holds data past "now". */
const HAVE_FUTURE_DATA = 3;

/** The metadata is in and it has no picture. */
export function hasNoPicture(v: Pick<HTMLVideoElement, 'videoWidth' | 'videoHeight'>): boolean {
  return v.videoWidth === 0 && v.videoHeight === 0;
}

/** Why a video did not load: the connection, or the server's answer. */
export type LoadFailure = { reason: 'network' } | { reason: 'server'; status: number; body?: string };

/** What a media error comes to: a codec verdict, a failed load, or - for
 *  MEDIA_ERR_SRC_NOT_SUPPORTED - a question for the address first. An
 *  aborted load (MEDIA_ERR_ABORTED: the file changed, the viewer closed)
 *  says nothing about the video. */
export type ErrorReading = { verdict: UnplayableReason } | { load: LoadFailure } | { probe: true } | null;

export function readMediaError(code: number | null | undefined): ErrorReading {
  if (code === MEDIA_ERR_NETWORK) return { load: { reason: 'network' } };
  if (code === MEDIA_ERR_DECODE) return { verdict: 'codec' };
  if (code === MEDIA_ERR_SRC_NOT_SUPPORTED) return { probe: true };
  return null;
}

/**
 * MEDIA_ERR_SRC_NOT_SUPPORTED, once the address has been asked: the server's
 * error or no connection is a failed load; an address that answers (or one
 * that could not be asked - a refused cross-origin read looks like a dropped
 * connection) leaves the format verdict.
 */
export function errorVerdict(probe: { kind: 'ok' } | { kind: 'server'; status: number; body?: string } | { kind: 'network' } | { kind: 'unknown' }): { verdict: UnplayableReason } | { load: LoadFailure } {
  if (probe.kind === 'server') return { load: { reason: 'server', status: probe.status, ...(probe.body ? { body: probe.body } : {}) } };
  if (probe.kind === 'network') return { load: { reason: 'network' } };
  return { verdict: 'format' };
}

/** How a video whose metadata has no picture is shown. */
export type PictureVerdict =
  /** It has no video track: sound alone, played as sound. */
  | 'audio'
  /** It has a video track this browser shows nothing of. */
  | 'no-picture'
  /** Not known (Chromium has no track list and the header could not be
   *  read): the sound plays, and the viewer says only the sound does. */
  | 'sound-only';

/**
 * `videoTracks` is the browser's own track list (Safari); `containerSays` is
 * lib/mediaTracks `hasVideoTrack`, asked only when there is no such list.
 */
export function pictureVerdict(videoTracks: number | null, containerSays: boolean | null): PictureVerdict {
  const hasVideo = videoTracks !== null ? videoTracks > 0 : containerSays;
  if (hasVideo === false) return 'audio';
  if (hasVideo === true) return 'no-picture';
  return 'sound-only';
}

/** The browser's own count of video tracks, where it keeps one (Safari). */
export function videoTrackCount(v: HTMLVideoElement): number | null {
  const tracks = (v as HTMLVideoElement & { videoTracks?: { length: number } }).videoTracks;
  return tracks && typeof tracks.length === 'number' ? tracks.length : null;
}

interface FrameClock {
  setTimeout(fn: () => void, ms: number): unknown;
  clearTimeout(handle: unknown): void;
}

const realClock: FrameClock = {
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  clearTimeout: (h) => globalThis.clearTimeout(h as ReturnType<typeof setTimeout>),
};

type FramedVideo = HTMLVideoElement & {
  requestVideoFrameCallback?: (cb: () => void) => number;
  cancelVideoFrameCallback?: (handle: number) => void;
};

/**
 * Watch a video that has just started playing for its first frame; call
 * `onNoFrames` when none comes within `waitMs`. Returns the stop. The caller
 * stops it when the video pauses, waits for data or ends, and starts it again
 * on the next `playing` - a pause or a slow connection is not a codec.
 *
 * ⚠ Not while the page is hidden: a browser draws no frame for a tab nobody
 * looks at, and that is not the video's fault. The wait starts over.
 */
export function watchFrames(v: HTMLVideoElement, onNoFrames: () => void, waitMs = FRAME_WAIT_MS, clock: FrameClock = realClock): () => void {
  const video = v as FramedVideo;
  let timer: unknown = null;
  let frameHandle: number | null = null;
  let done = false;
  const startTime = video.currentTime;

  const stop = () => {
    done = true;
    if (timer !== null) clock.clearTimeout(timer);
    timer = null;
    if (frameHandle !== null) video.cancelVideoFrameCallback?.(frameHandle);
    frameHandle = null;
  };

  const hidden = () => typeof document !== 'undefined' && document.visibilityState === 'hidden';

  const verdict = (): boolean => {
    if (typeof video.requestVideoFrameCallback === 'function') return true;
    const quality = typeof video.getVideoPlaybackQuality === 'function' ? video.getVideoPlaybackQuality() : null;
    if (quality) return quality.totalVideoFrames === 0 && video.currentTime > startTime;
    return video.currentTime <= startTime && video.readyState >= HAVE_FUTURE_DATA;
  };

  const arm = () => {
    timer = clock.setTimeout(() => {
      timer = null;
      if (done || video.paused) return;
      if (hidden()) {
        arm();
        return;
      }
      if (verdict()) {
        stop();
        onNoFrames();
      }
    }, waitMs);
  };

  if (typeof video.requestVideoFrameCallback === 'function') {
    frameHandle = video.requestVideoFrameCallback(() => {
      frameHandle = null;
      stop();
    });
  }
  arm();
  return stop;
}
