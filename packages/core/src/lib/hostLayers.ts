/**
 * hostLayers — what a host's Back closes first (task #491).
 *
 * A phone's Back button (or any host control that means "dismiss") closes
 * what is open over the listing before it leaves the folder. The explorer
 * knows its own layers; a host had to guess them from the outside. The filex
 * phone app queried the page for `[aria-modal], [role=dialog], [role=menu]`,
 * left out its own shell, and pressed Escape on the last one. That is the
 * explorer's knowledge, so it lives here, and the explorer offers it as
 * `closeTopLayer()`.
 *
 * ⚠ Its dialogs, menus and tour are teleported to `<body>` (or into an open
 * `<dialog>`, lib/popupLayer), so "inside the explorer's root" is not enough
 * to find them. A layer is the explorer's when it is inside the root or when
 * it, or an ancestor below `<body>`, carries one of the explorer's class
 * prefixes (`fe-`, `fx-`). A dialog the HOST page opened has neither and is
 * left alone.
 *
 * ⚠ The layer is closed by the same Escape a keyboard would press on it, not
 * by reaching into each component: every dialog, menu and the tour already
 * answer Escape themselves (modals/Modal through the dialog stack, so only the
 * front one does), and the busy rules stay theirs. A second way to close each
 * of them would drift from the first.
 */

/** What can sit over the listing and answers Escape. */
export const LAYER_SELECTOR = '[aria-modal="true"], [role="dialog"], [role="menu"]';

const OWN_PREFIXES = ['fe-', 'fx-'];

/** True when `el` belongs to this explorer (see the note above). */
export function explorerOwns(el: Element, root: Element | null): boolean {
  if (root && root.contains(el)) return true;
  const top = el.ownerDocument;
  let node: Element | null = el;
  for (let guard = 0; node && guard < 200; guard++) {
    if (node === top.body || node === top.documentElement) break;
    for (const c of Array.from(node.classList)) {
      if (OWN_PREFIXES.some((p) => c.startsWith(p))) return true;
    }
    node = node.parentElement;
  }
  return false;
}

/** A layer on its way out (a Vue leave transition) is already closed. The
 *  transition's classes sit on the element the `<transition>` wraps, which is
 *  often the backdrop around the dialog, so the ancestors count too. */
function leaving(el: Element): boolean {
  const body = el.ownerDocument.body;
  for (let node: Element | null = el, guard = 0; node && node !== body && guard < 200; guard++) {
    if (Array.from(node.classList).some((c) => c.endsWith('-leave-active') || c.endsWith('-leave-to'))) return true;
    node = node.parentElement;
  }
  return false;
}

function laidOut(el: Element): boolean {
  return el.getClientRects().length > 0;
}

export interface TopLayerOptions {
  /** The document to search (default: the root's, else `document`). */
  doc?: Document;
  /** Whether the element is on screen (default: it has client rects). */
  visible?: (el: Element) => boolean;
}

/**
 * The explorer's layer in front, or null when nothing of its own is open.
 * The last match in document order is the front one: teleports are appended
 * as they open, and a menu inside a dialog comes after the dialog.
 */
export function topLayerElement(root: Element | null, opts: TopLayerOptions = {}): HTMLElement | null {
  const doc = opts.doc ?? root?.ownerDocument ?? (typeof document === 'undefined' ? null : document);
  if (!doc) return null;
  const visible = opts.visible ?? laidOut;
  const found = Array.from(doc.querySelectorAll<HTMLElement>(LAYER_SELECTOR)).filter(
    // ⚠ A dialog the explorer sits IN (a picker that mounts an explorer in a
    // dialog) is not over it: closing it would close the explorer itself.
    (el) => !(root && el.contains(root)) && explorerOwns(el, root) && !leaving(el) && visible(el),
  );
  return found.length ? found[found.length - 1] : null;
}

/** Press Escape on `el`, as the keyboard would: it bubbles to the document,
 *  where the dialog stack and the menus listen. */
export function pressEscape(el: Element): void {
  const view = el.ownerDocument.defaultView;
  const Ctor = view?.KeyboardEvent ?? KeyboardEvent;
  el.dispatchEvent(new Ctor('keydown', { key: 'Escape', code: 'Escape', bubbles: true, cancelable: true, composed: true }));
}
