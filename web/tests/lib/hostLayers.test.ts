// Task #491: `closeTopLayer()`, what a host's Back closes first.
//
// Red before: the explorer had no such door. The filex phone app's Back
// queried the whole page for `[aria-modal], [role=dialog], [role=menu]`, left
// out its own shell by id, and pressed Escape on the last one it found
// (filex-mobile src/main.ts). Which layers are the explorer's is the
// explorer's knowledge, so the rule moved into the package (lib/hostLayers).
//
// Measured on the real dialog (modals/Modal): the front one closes and only
// it, a busy one keeps its own rule, and a dialog of the host page is never
// touched.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, type VueWrapper } from '@vue/test-utils';

import Modal from '@brftech/filex-core/src/modals/Modal.vue';
import { explorerOwns, pressEscape, topLayerElement } from '@brftech/filex-core/src/lib/hostLayers';

const shown = { visible: () => true };
const mounted: VueWrapper[] = [];
const added: Element[] = [];

function dialog(title: string, props: Record<string, unknown> = {}) {
  const w = mount(Modal, {
    props: { open: true, title, ...props },
    slots: { default: '<p>body</p>' },
    attachTo: document.body,
  });
  mounted.push(w);
  return w;
}

function hostNode(html: string, parent: Element = document.body): HTMLElement {
  const holder = document.createElement('div');
  holder.innerHTML = html;
  const el = holder.firstElementChild as HTMLElement;
  parent.appendChild(el);
  added.push(el);
  return el;
}

describe('closeTopLayer: the layer in front', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => {
    while (mounted.length) mounted.pop()!.unmount();
    while (added.length) added.pop()!.remove();
    vi.useRealTimers();
  });

  it('finds nothing when nothing of the explorer is open', () => {
    expect(topLayerElement(null, shown)).toBeNull();
  });

  it('closes the dialog in front, and only that one', () => {
    const under = dialog('Rename');
    const front = dialog('Confirm');
    const top = topLayerElement(null, shown);
    expect(top?.getAttribute('role')).toBe('dialog');
    expect(top?.textContent).toContain('Confirm');

    pressEscape(top!);
    expect(front.emitted('close')).toHaveLength(1);
    expect(under.emitted('close')).toBeUndefined();
  });

  it('leaves a busy dialog to its own rule', () => {
    const w = dialog('Uploading', { busy: true });
    pressEscape(topLayerElement(null, shown)!);
    expect(w.emitted('close')).toBeUndefined();
  });

  it('never takes a dialog of the host page for its own', () => {
    hostNode('<div class="sheet" role="dialog" aria-modal="true">Accounts</div>');
    expect(topLayerElement(null, shown)).toBeNull();
    // ...even when it was opened after the explorer's.
    dialog('Rename');
    hostNode('<div class="sheet" role="dialog" aria-modal="true">Accounts</div>');
    expect(topLayerElement(null, shown)?.textContent).toContain('Rename');
  });

  it('owns a layer inside the explorer root, or teleported with its classes', () => {
    const root = hostNode('<div class="host-wrap"><div class="plain" role="menu"></div></div>');
    const inner = root.querySelector('[role=menu]')!;
    expect(explorerOwns(inner, root)).toBe(true);
    const teleported = hostNode('<div class="fe-ctx-backdrop"><div class="fe-ctx" role="menu"></div></div>');
    expect(explorerOwns(teleported.querySelector('[role=menu]')!, root)).toBe(true);
    const panel = hostNode('<div class="fx-psearch__layer" role="dialog"></div>');
    expect(explorerOwns(panel, root)).toBe(true);
    const foreign = hostNode('<div class="menu" role="menu"></div>');
    expect(explorerOwns(foreign, root)).toBe(false);
  });

  it('skips a layer on its way out and one that is not on screen', () => {
    hostNode('<div class="fe-ctx fe-ctx-leave-active" role="menu"></div>');
    expect(topLayerElement(null, shown)).toBeNull();
    // A dialog's transition sits on its backdrop, around the card.
    hostNode('<div class="fe-modal__backdrop fe-modal-leave-active"><div class="fe-modal__card" role="dialog"></div></div>');
    expect(topLayerElement(null, shown)).toBeNull();
    const hidden = hostNode('<div class="fe-ctx" role="menu"></div>');
    expect(topLayerElement(null, { visible: (el) => el !== hidden })).toBeNull();
  });

  it('does not close a dialog the explorer itself sits in', () => {
    const picker = hostNode('<div class="fe-modal__card" role="dialog" aria-modal="true"><div class="fe-root"></div></div>');
    const root = picker.querySelector('.fe-root')!;
    expect(topLayerElement(root, shown)).toBeNull();
  });

  it('presses an Escape that bubbles, as a key on the focused layer would', () => {
    const menu = hostNode('<div class="fe-ctx" role="menu"></div>');
    const onMenu = vi.fn();
    const onDoc = vi.fn();
    menu.addEventListener('keydown', (e) => onMenu((e as KeyboardEvent).key));
    document.addEventListener('keydown', onDoc);
    try {
      pressEscape(menu);
    } finally {
      document.removeEventListener('keydown', onDoc);
    }
    expect(onMenu).toHaveBeenCalledWith('Escape');
    expect(onDoc).toHaveBeenCalledTimes(1);
  });
});
