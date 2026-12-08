/**
 * Folder appearance (GitHub #157; docs/thumbnails.md → "Folder appearance").
 *
 * A folder may carry a `look` in the listing: a colour and an icon an app set
 * (folder_look_set), kept by filex and never written to the folder. Every
 * view draws it through here, so the list, the grid, the gallery, the folder
 * peek and the inspector cannot disagree about what a folder looks like.
 *
 * ⚠⚠ The icon is NEVER inlined. It is a picture served by filex itself
 * (`/api/folder-looks/...`, behind the same sign-in as every call), fetched
 * through the API's auth (composables/useLookIcons), and painted as a CSS
 * MASK filled with one colour: whatever the SVG holds, all that reaches the
 * page is its silhouette. A person's own SVG passed a strict allowlist on the
 * server first (pkg/pluginkit/folderlook.ValidateSVG); this is the second
 * wall, not the only one.
 *
 * ⚠ The values are set through Vue's `:style` (CSSOM) on the tile's host, as
 * custom properties, and the tile markup itself carries classes only: a
 * strict `style-src` on a page that embeds filex refuses a style attribute in
 * markup, not a property set from script.
 */
import { inject, type InjectionKey } from 'vue';

export interface FolderLook {
  /** `#rrggbb`, lower case; absent for the folder's own colour. */
  color?: string;
  /** An emblem name or `svg:<sha256>`; what an app reads back. */
  icon?: string;
  /** Where the icon's picture is served (always filex's own path). */
  icon_url?: string;
  /** The person's own appearance rather than the team's. */
  mine?: boolean;
}

/** What a node must carry for the helpers below. */
export interface LookedNode {
  type?: string;
  look?: FolderLook | null;
}

const HEX = /^#[0-9a-f]{6}$/;

/** The only places an icon may come from: filex's own picture endpoints. */
const ICON_PATHS = ['/api/folder-looks/emblems/', '/api/folder-looks/icons/'];

/** The look's colour when it is a real `#rrggbb`, else ''. A listing is data,
 *  and a value that is not a colour never reaches a style. */
export function lookColor(l?: FolderLook | null): string {
  const c = typeof l?.color === 'string' ? l.color.trim().toLowerCase() : '';
  return HEX.test(c) ? c : '';
}

/** The look's picture path when it is one of filex's own, else ''. */
export function lookIconUrl(l?: FolderLook | null): string {
  const u = typeof l?.icon_url === 'string' ? l.icon_url : '';
  if (!ICON_PATHS.some((p) => u.startsWith(p))) return '';
  return /[\s"'()\\<>]/.test(u) || u.includes('..') ? '' : u;
}

/** A folder drawn differently from the default. */
export function hasLook(n: LookedNode | null | undefined): boolean {
  return !!n && n.type === 'dir' && (lookColor(n.look) !== '' || lookIconUrl(n.look) !== '');
}

function channels(hex: string): [number, number, number] {
  return [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16)) as [number, number, number];
}

/** WCAG relative luminance of a `#rrggbb`, 0 (black) to 1 (white). */
export function luminance(hex: string): number {
  const lin = channels(hex).map((v) => {
    const c = v / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * lin[0] + 0.7152 * lin[1] + 0.0722 * lin[2];
}

/**
 * The colour an emblem is drawn in on a folder of `hex`: white on a dark or
 * saturated folder, a dark ink on a light one. '' (the folder's own colour,
 * the theme's yellow) takes the dark ink, which reads on both themes' yellow.
 */
export function inkOn(hex: string): string {
  if (!HEX.test(hex)) return 'rgba(0, 0, 0, 0.6)';
  return luminance(hex) < 0.4 ? '#ffffff' : 'rgba(0, 0, 0, 0.62)';
}

/** `hex` mixed toward black: the folder's back, behind its front. */
export function deeper(hex: string, by = 0.28): string {
  if (!HEX.test(hex)) return '';
  return (
    '#' +
    channels(hex)
      .map((v) => Math.round(v * (1 - by)).toString(16).padStart(2, '0'))
      .join('')
  );
}

/** The resolver a view draws icons with: the picture's object URL, or null
 *  (not yet, or it failed); composables/useLookIcons. */
export type LookMaskOf = (url: string) => string | null;

/** Provided by the explorer (FileExplorer.vue); absent, folders still take
 *  their colour and draw no icon. */
export const FOLDER_LOOK_ICONS: InjectionKey<LookMaskOf> = Symbol('filex.folderLookIcons');

const BLOB = /^blob:[^\s"'()\\<>]+$/;

/**
 * The custom properties a folder tile's host takes (bound with `:style`):
 * `--flook` and `--flook-back` for the colour, and `--flook-emblem` +
 * `--flook-ink` once the picture is loaded. undefined: the folder is drawn
 * as it always was.
 */
export function lookVars(n: LookedNode | null | undefined, maskOf?: LookMaskOf | null): Record<string, string> | undefined {
  if (!hasLook(n)) return undefined;
  const color = lookColor(n!.look);
  const out: Record<string, string> = {};
  if (color) {
    out['--flook'] = color;
    out['--flook-back'] = deeper(color);
  }
  const url = lookIconUrl(n!.look);
  const mask = url && maskOf ? maskOf(url) : null;
  if (mask && BLOB.test(mask)) {
    out['--flook-emblem'] = `url("${mask}")`;
    out['--flook-ink'] = inkOn(color);
  }
  return out;
}

/** For a view's setup: `const lookOf = useLookVars()`, then
 *  `:style="lookOf(node)"` on every host of a folder tile. */
export function useLookVars(): (n: LookedNode | null | undefined) => Record<string, string> | undefined {
  const maskOf = inject(FOLDER_LOOK_ICONS, null);
  return (n) => lookVars(n, maskOf);
}

/** An emblem's picture path, for a picker that draws the offered emblems
 *  (components/EmblemPicker). The server answers it without a version with a
 *  short cache; a folder's own `icon_url` carries the version. */
export function emblemUrl(name: string): string {
  return /^[a-z][a-z0-9-]{0,31}$/.test(name) ? `/api/folder-looks/emblems/${name}.svg` : '';
}

/** The colours a colour field offers when the app named none. */
export const LOOK_PALETTE: readonly string[] = [
  '#ef4444',
  '#f97316',
  '#f59e0b',
  '#eab308',
  '#84cc16',
  '#22c55e',
  '#14b8a6',
  '#06b6d4',
  '#3b82f6',
  '#6366f1',
  '#8b5cf6',
  '#ec4899',
  '#78716c',
  '#64748b',
];
