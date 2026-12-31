/**
 * Is this page older than the server it talks to?
 *
 * filex's own page carries the stamp of the build it was loaded as
 * (`<meta name="filex-build">`, written by the web build), and every API
 * answer names the build the server carries (backend api/web_build.go). When
 * they differ, filex was updated while the page was open: the page says so and
 * offers to reload (web components/UpdateNotice). It never reloads by itself.
 *
 * ⚠ Only a page filex SERVED has the stamp, and that is the whole rule about
 * where this speaks. An explorer embedded in another application's page, and
 * the desktop app's window, run the copy of the explorer their host shipped: a
 * reload would bring the same copy back, so there is nothing to offer, whatever
 * version the server is. They have no stamp, and nothing here ever fires. (An
 * answer from another origin does not show the header either.)
 *
 * ⚠ Once behind, behind until the reload. During a rolling update two servers
 * answer in turn, and a notice that came and went with them would be worse
 * than one reload too many.
 */
import { readonly, ref, type Ref } from 'vue';

export const WEB_BUILD_HEADER = 'X-Filex-Web-Build';

const moved = ref(false);
const partMissing = ref(false);

/** The server carries another build than the one this page was loaded as. */
export const serverMoved: Readonly<Ref<boolean>> = readonly(moved);

/** A part of this page could not be loaded: with `serverMoved`, because the
 *  server no longer has it. */
export const pagePartMissing: Readonly<Ref<boolean>> = readonly(partMissing);

/** The build this page was loaded as, or '' for a page filex did not serve. */
export function pageBuild(): string {
  if (typeof document === 'undefined') return '';
  return document.querySelector('meta[name="filex-build"]')?.getAttribute('content') ?? '';
}

/**
 * An API answer came: what does it say about the server's build?
 *
 * ⚠ Only an answer nobody kept. A thumbnail or the branding out of the
 * browser's cache still names the build of the day it was made, and would
 * call a page that was just reloaded out of date.
 *
 * @param header reads one of the answer's headers
 */
export function noteServerBuild(header: (name: string) => string | null | undefined): void {
  if (moved.value) return;
  const build = header(WEB_BUILD_HEADER);
  if (!build || !String(header('Cache-Control') ?? '').includes('no-store')) return;
  const mine = pageBuild();
  if (mine && build !== mine) moved.value = true;
}

/**
 * Follow the parts of the page that are loaded when first used. One that
 * cannot be loaded is either a dropped connection (the page already says that)
 * or a file the server no longer has, since it was updated: `ask` makes one
 * request, whose answer names the server's build. Returns a function that
 * stops following.
 */
export function followMissingParts(ask: () => Promise<unknown>): () => void {
  const onError = () => {
    partMissing.value = true;
    if (!moved.value) ask().catch(() => undefined);
  };
  window.addEventListener('vite:preloadError', onError);
  return () => window.removeEventListener('vite:preloadError', onError);
}

/** Tests only. */
export function __resetServerBuild(): void {
  moved.value = false;
  partMissing.value = false;
}
