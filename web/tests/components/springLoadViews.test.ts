// Folders that open while a drag rests on them (task #230): what the list, the
// grid, the gallery and the breadcrumb report to their pane.
//
// The pane (FilePane) owns the countdown and decides which drags may open
// which folders; it hands the views a handle through SPRING_LOAD. What is
// pinned here is the views' half:
//   1. A drag over a FOLDER is reported (`overFolder`), whatever the drag:
//      a row of filex, and files from the operating system too. A file row
//      is never reported.
//   2. Only filex's own drag makes the folder a drop target (preventDefault,
//      `.is-droptarget`): files from the operating system are not dropped ON
//      a row, they go into the folder on screen (useFolderDropTarget says
//      why), so the row leaves their drop to the explorer.
//   3. Leaving reports the leave; the folder counting down is drawn
//      `.is-springing`.
//   4. A crumb reports itself and whether it is the folder on screen (which
//      never opens).
//   5. With no pane around them the views behave as before: no handle, no
//      countdown, the internal drop still handed on.
import { describe, expect, it, vi } from 'vitest';
import { mount, flushPromises } from '@vue/test-utils';
import { nextTick, shallowRef } from 'vue';

import ListView from '@brftech/filex-core/src/components/ListView.vue';
import GridView from '@brftech/filex-core/src/components/GridView.vue';
import GalleryView from '@brftech/filex-core/src/components/GalleryView.vue';
import Breadcrumb from '@brftech/filex-core/src/components/Breadcrumb.vue';
import { SPRING_LOAD, crumbKey, type SpringLoadHandle } from '@brftech/filex-core/src/composables/useSpringLoad';
import { FE_DND_MIME } from '@brftech/filex-core/src/lib/dragOut';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const dir = (name: string): FileNode => ({ id: name.length, path: `foto://${name}`, basename: name, type: 'dir' });
const file = (name: string): FileNode => ({ id: name.length + 100, path: `foto://${name}`, basename: name, type: 'file', extension: 'txt', size: 3 });

function handle() {
  const armed = shallowRef<string | null>(null);
  const h: SpringLoadHandle & { overFolder: ReturnType<typeof vi.fn>; overCrumb: ReturnType<typeof vi.fn>; leave: ReturnType<typeof vi.fn> } = {
    armed,
    overFolder: vi.fn(),
    overCrumb: vi.fn(),
    leave: vi.fn(),
  };
  return { h, armed };
}

/** A drag event the way a browser hands it over: a filex row, or files from the OS. */
function drag(type: string, kind: 'internal' | 'os'): DragEvent {
  const types = kind === 'internal' ? [FE_DND_MIME, 'text/plain'] : ['Files'];
  const items = kind === 'internal' ? [{ kind: 'string', type: FE_DND_MIME }] : [{ kind: 'file', type: 'text/plain' }];
  const dt = {
    types,
    items: Object.assign(items, { length: items.length }),
    files: [],
    dropEffect: 'none',
    effectAllowed: 'all',
    getData: (t: string) => (kind === 'internal' && t === FE_DND_MIME ? JSON.stringify([{ path: 'foto://a.txt', basename: 'a.txt', type: 'file' }]) : ''),
    setData: () => {},
  };
  const ev = new Event(type, { bubbles: true, cancelable: true }) as DragEvent;
  Object.defineProperty(ev, 'dataTransfer', { value: dt });
  return ev;
}

const VIEWS = [
  { name: 'list', comp: ListView, row: '.fe-list__row' },
  { name: 'grid', comp: GridView, row: '.fe-grid__card' },
  { name: 'gallery', comp: GalleryView, row: '.fe-gal__card' },
] as const;

async function mountView(v: (typeof VIEWS)[number], provide?: SpringLoadHandle) {
  const w = mount(v.comp as never, {
    props: { files: [dir('Outer'), file('a.txt')], selected: new Set<string>(), locale: 'en' },
    global: provide ? { provide: { [SPRING_LOAD as symbol]: provide } } : {},
    attachTo: document.body,
  });
  await flushPromises();
  await nextTick();
  const rows = w.findAll(v.row);
  const folder = rows.find((r) => r.text().includes('Outer'))!;
  const plain = rows.find((r) => r.text().includes('a.txt'))!;
  return { w, folder, plain };
}

describe.each(VIEWS)('the $name view', (v) => {
  it('reports a drag over a folder, from filex or from the operating system, and only filex\'s own may drop on it', async () => {
    const { h } = handle();
    const { w, folder } = await mountView(v, h);

    const inside = drag('dragover', 'internal');
    folder.element.dispatchEvent(inside);
    expect(h.overFolder).toHaveBeenCalledTimes(1);
    expect(h.overFolder.mock.calls[0][0].path).toBe('foto://Outer');
    expect(inside.defaultPrevented, 'a row of filex is dropped into the folder').toBe(true);
    await nextTick();
    expect(folder.classes()).toContain('is-droptarget');

    folder.element.dispatchEvent(drag('dragleave', 'internal'));
    expect(h.leave).toHaveBeenCalledWith('foto://Outer');
    await nextTick();
    expect(folder.classes()).not.toContain('is-droptarget');

    const fromOs = drag('dragover', 'os');
    folder.element.dispatchEvent(fromOs);
    expect(h.overFolder).toHaveBeenCalledTimes(2);
    expect(fromOs.defaultPrevented, 'files from the OS go into the folder on screen, not onto the row').toBe(false);
    await nextTick();
    expect(folder.classes()).not.toContain('is-droptarget');
    w.unmount();
  });

  it('does not report a drag over a file', async () => {
    const { h } = handle();
    const { w, plain } = await mountView(v, h);
    plain.element.dispatchEvent(drag('dragover', 'internal'));
    plain.element.dispatchEvent(drag('dragover', 'os'));
    expect(h.overFolder).not.toHaveBeenCalled();
    w.unmount();
  });

  it('draws the folder counting down as about to open', async () => {
    const { h, armed } = handle();
    const { w, folder, plain } = await mountView(v, h);
    expect(folder.classes()).not.toContain('is-springing');
    armed.value = 'foto://Outer';
    await nextTick();
    expect(folder.classes()).toContain('is-springing');
    expect(plain.classes()).not.toContain('is-springing');
    armed.value = null;
    await nextTick();
    expect(folder.classes()).not.toContain('is-springing');
    w.unmount();
  });

  it('without a pane: nothing counts down, and an internal drop is still handed on', async () => {
    const { w, folder } = await mountView(v);
    folder.element.dispatchEvent(drag('dragover', 'os'));
    folder.element.dispatchEvent(drag('dragover', 'internal'));
    folder.element.dispatchEvent(drag('drop', 'internal'));
    const got = w.emitted('item-drop-into') ?? [];
    expect(got).toHaveLength(1);
    expect((got[0] as [FileNode])[0].path).toBe('foto://Outer');
    w.unmount();
  });
});

describe('the breadcrumb', () => {
  async function crumbs(provide?: SpringLoadHandle) {
    const w = mount(Breadcrumb, {
      props: { dirname: 'foto://Outer/Inner', adapter: 'foto', rootLabel: 'foto', locale: 'en' },
      global: provide ? { provide: { [SPRING_LOAD as symbol]: provide } } : {},
      attachTo: document.body,
    });
    await flushPromises();
    const all = w.findAll('.fe-breadcrumb__crumb');
    const by = (label: string) => all.find((c) => c.text().replace('›', '').trim() === label)!;
    return { w, by };
  }

  it('reports a drag over a crumb, saying which one is the folder on screen', async () => {
    const { h, armed } = handle();
    const { w, by } = await crumbs(h);
    by('Outer').element.dispatchEvent(drag('dragover', 'os'));
    by('Inner').element.dispatchEvent(drag('dragover', 'internal'));
    expect(h.overCrumb.mock.calls.map((c) => [c[0], c[1]])).toEqual([
      ['foto://Outer', false],
      ['foto://Outer/Inner', true],
    ]);
    by('Outer').element.dispatchEvent(drag('dragleave', 'os'));
    expect(h.leave).toHaveBeenCalledWith(crumbKey('foto://Outer'));

    armed.value = crumbKey('foto://Outer');
    await nextTick();
    expect(by('Outer').classes()).toContain('is-springing');
    expect(by('Inner').classes()).not.toContain('is-springing');
    w.unmount();
  });

  it('without a pane a crumb still takes a row of filex', async () => {
    const { w, by } = await crumbs();
    by('Outer').element.dispatchEvent(drag('dragover', 'internal'));
    by('Outer').element.dispatchEvent(drag('drop', 'internal'));
    const got = w.emitted('crumb-drop') ?? [];
    expect(got.map((g) => g[0])).toEqual(['foto://Outer']);
    w.unmount();
  });
});
