/**
 * The camera behind `ui.camera` (modals/CameraModal.vue): opened by filex's
 * own page, never by an app's frame. The frame has no origin of its own, and
 * its policy keeps the camera shut; the explorer's page may ask for it in a
 * browser, in the desktop app and in the phone apps alike.
 *
 * Pictures only: the stream has no sound, and nothing is recorded.
 */

/** A picture's longest side at most, in pixels. An A4 page is about 350 dpi at it. */
export const PHOTO_MAX_SIDE = 4096;
const PHOTO_QUALITY = 0.92;

export interface TakenPhoto {
  blob: Blob;
  width: number;
  height: number;
}

export type CameraTrouble = 'refused' | 'missing' | 'failed';

/** Whether this page can ask for a camera at all: https (or localhost) only. */
export function cameraOffered(): boolean {
  return typeof navigator !== 'undefined' && typeof navigator.mediaDevices?.getUserMedia === 'function';
}

/** What went wrong, from the browser's own name for it. */
export function cameraTrouble(e: unknown): CameraTrouble {
  const name = (e as { name?: unknown } | null)?.name;
  if (name === 'NotAllowedError' || name === 'SecurityError') return 'refused';
  if (name === 'NotFoundError' || name === 'OverconstrainedError') return 'missing';
  return 'failed';
}

/** `deviceId`: that camera; without one, the one on the phone's back. */
export function startCamera(deviceId?: string): Promise<MediaStream> {
  return navigator.mediaDevices.getUserMedia({
    audio: false,
    video: {
      ...(deviceId ? { deviceId: { exact: deviceId } } : { facingMode: { ideal: 'environment' } }),
      width: { ideal: 3840 },
      height: { ideal: 2160 },
    },
  });
}

export function stopCamera(stream: MediaStream | null): void {
  for (const track of stream?.getTracks() ?? []) track.stop();
}

/** The cameras of this device; their ids are known only once one was allowed. */
export async function cameraIds(): Promise<string[]> {
  try {
    const all = await navigator.mediaDevices.enumerateDevices();
    return all.filter((d) => d.kind === 'videoinput' && d.deviceId).map((d) => d.deviceId);
  } catch {
    return [];
  }
}

/** The size a picture is kept at: the camera's, no longer than PHOTO_MAX_SIDE. */
export function photoSize(width: number, height: number): { width: number; height: number } {
  const scale = Math.min(1, PHOTO_MAX_SIDE / Math.max(width, height, 1));
  return { width: Math.max(1, Math.round(width * scale)), height: Math.max(1, Math.round(height * scale)) };
}

/** The picture on screen now, as a JPEG. */
export async function takePhoto(video: HTMLVideoElement): Promise<TakenPhoto> {
  if (!video.videoWidth || !video.videoHeight) throw new Error('the camera shows nothing yet');
  const { width, height } = photoSize(video.videoWidth, video.videoHeight);
  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = height;
  const pen = canvas.getContext('2d');
  if (!pen) throw new Error('no canvas');
  pen.drawImage(video, 0, 0, width, height);
  const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/jpeg', PHOTO_QUALITY));
  // iOS keeps a canvas's memory until it is made small.
  canvas.width = 0;
  canvas.height = 0;
  if (!blob) throw new Error('no picture');
  return { blob, width, height };
}
