// People's own folders are read by a name, never by their uid (task #400,
// GitHub discussion #148): the New accounts setting names each after the
// account's uid on the storage, which never changes; the explorer shows the
// caller's own as "My folder" and another person's, to a caller the server
// says can see it (capabilities `home_folders`), by that person's name. One
// rule (lib/homeFolder) for a row (useLocale nodeName), the Location column
// and every view's parent line (useLocale parentDirName), the inspector's
// path (nodePathName), a path segment (the name view's segmentLabel:
// breadcrumb, tab, details panel) and the palette's search hits. Display
// only: the row keeps its stored name for every request.
//
// RED PROOF (before this): the row and the crumb read the uid; round 4: the
// Location column, the search hit's parent line and every other person's
// folder read the uid.
import { describe, expect, it } from 'vitest';
import { mount } from '@vue/test-utils';
import { computed, defineComponent, h, ref } from 'vue';

import CommandPalette from '@brftech/filex-core/src/components/CommandPalette.vue';
import ListView from '@brftech/filex-core/src/components/ListView.vue';
import { createE2eNameView } from '@brftech/filex-core/src/composables/useE2eNames';
import type { GlobalSearchHit } from '@brftech/filex-core/src/composables/useFileApi';
import { useLocale } from '@brftech/filex-core/src/composables/useLocale';
import { createKeyRing } from '@brftech/filex-core/src/lib/e2ecrypto';
import {
  EXPLORER_HOME_FOLDER,
  homeFolderLabel,
  homeFoldersOf,
  isHomeFolder,
  labelHomeSegments,
  type HomeFolders,
} from '@brftech/filex-core/src/lib/homeFolder';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const UID = '3f93c879-463d-493e-8e43-3245d87e4769';
const HOME = `team://People/${UID}`;
const ADA_UID = '0b8e8a51-0b44-4a4f-9a35-6a1b1a9f5e10';
const ADA = `team://People/${ADA_UID}`;

function dir(path: string): FileNode {
  return {
    id: 4,
    type: 'dir',
    path,
    basename: path.slice(path.lastIndexOf('/') + 1),
    extension: '',
    storage: 'team',
    last_modified: Date.parse('2026-12-03T10:00:00Z'),
  } as unknown as FileNode;
}

function file(path: string): FileNode {
  return {
    ...dir(path),
    id: 5,
    type: 'file',
    extension: path.slice(path.lastIndexOf('.') + 1),
    storage: path.slice(0, path.indexOf('://')),
  } as unknown as FileNode;
}

/** What the server said: the caller's own folder, and Ada's (she shared it). */
const homesOf = (own: string | null, others: Record<string, string> = {}): HomeFolders =>
  homeFoldersOf({ home_folder: own ?? undefined, home_folders: others });

/** ListView inside an explorer that knows people's own folders. */
function listWithHome(
  files: FileNode[],
  home: string | null,
  locale: 'en' | 'tr' = 'en',
  others: Record<string, string> = {},
  showParentPath = false,
) {
  const homeRef = ref<string | null>(home);
  const Host = defineComponent({
    provide: { [EXPLORER_HOME_FOLDER as symbol]: computed(() => homesOf(homeRef.value, others)) },
    render: () => h(ListView, { selected: new Set<string>(), locale, files, apiBase: '', showParentPath }),
  });
  return { w: mount(Host), homeRef };
}

const names = (w: ReturnType<typeof mount>) => w.findAll('.fe-list__row .fe-list__name').map((n) => n.text());

describe("the person's own folder", () => {
  it('is matched by its wire path, nothing else', () => {
    expect(isHomeFolder(HOME, HOME)).toBe(true);
    expect(isHomeFolder(`${HOME}/`, HOME)).toBe(true);
    expect(isHomeFolder(`${HOME}/Reports`, HOME), 'a folder inside it keeps its name').toBe(false);
    expect(isHomeFolder(`other://People/${UID}`, HOME), 'another storage').toBe(false);
    expect(isHomeFolder('team://', 'team://'), 'never a storage root').toBe(false);
    expect(isHomeFolder(HOME, null)).toBe(false);
  });

  it('the server\'s answer: the caller\'s own, and the others\' it can see', () => {
    const homes = homeFoldersOf({ home_folder: `${HOME}/`, home_folders: { [`${ADA}/`]: ' Ada Lovelace ', [HOME]: 'me', 'team://': 'root', x: 'y', [`team://Bad/${UID}`]: 7 } });
    expect(homes.own).toBe(HOME);
    expect(homes.others).toEqual({ [ADA]: 'Ada Lovelace' });
    const mine = () => 'My folder';
    expect(homeFolderLabel(ADA, homes, mine)).toBe('Ada Lovelace');
    expect(homeFolderLabel(HOME, homes, mine)).toBe('My folder');
    expect(homeFolderLabel(`${ADA}/Reports`, homes, mine), 'inside it: its own name').toBeNull();
    expect(homeFolderLabel(`other://People/${ADA_UID}`, homes, mine), 'another storage').toBeNull();
    expect(homeFolderLabel(ADA, homeFoldersOf(null), mine), 'an older server').toBeNull();
  });

  it('a parent line names every folder on the way that is someone\'s, encrypted plaintext included', () => {
    const homes = homesOf(HOME, { [ADA]: 'Ada Lovelace' });
    const label = (w: string) => homeFolderLabel(w, homes, () => 'My folder');
    expect(labelHomeSegments(`${HOME}/Reports/a.txt`, `People/${UID}/Reports`, label)).toBe('People/My folder/Reports');
    expect(labelHomeSegments(`${ADA}/b.txt`, `People/${ADA_UID}`, label)).toBe('People/Ada Lovelace');
    expect(
      labelHomeSegments(`${ADA}/Vault/x1y2/c.txt`, `People/${ADA_UID}/Vault/Plans`, label),
      'an encrypted folder below: its plaintext kept, segment for segment',
    ).toBe('People/Ada Lovelace/Vault/Plans');
    expect(labelHomeSegments(`other://People/${ADA_UID}/c.txt`, `People/${ADA_UID}`, label)).toBe(`People/${ADA_UID}`);
  });

  it('a row reads "My folder", in the reader\'s language, and keeps its stored name', () => {
    const own = dir(HOME);
    const other = dir(`team://People/0b8e8a51-0b44-4a4f-9a35-6a1b1a9f5e10`);
    const { w } = listWithHome([own, other], HOME);
    expect(names(w)).toContain(en['node.home_folder']);
    expect(names(w), "someone else's folder is not called mine").toContain(other.basename);
    expect(own.basename, 'every request keeps the uid').toBe(UID);

    const { w: wt } = listWithHome([own], HOME, 'tr');
    expect(names(wt)).toEqual([tr['node.home_folder']]);
    expect(tr['node.home_folder']).toBe('Klasörüm');
  });

  it('another person\'s folder reads its owner\'s name, to a caller the server said can see it', () => {
    const ada = dir(ADA);
    const { w } = listWithHome([ada], null, 'en', { [ADA]: 'Ada Lovelace' });
    expect(names(w)).toEqual(['Ada Lovelace']);
    expect(ada.basename, 'every request keeps the uid').toBe(ADA_UID);
    const { w: nobody } = listWithHome([ada], null);
    expect(names(nobody), 'not told: the stored name').toEqual([ADA_UID]);
  });

  it('the Location column reads the folders on the way by their names (search results, Recent, Starred)', () => {
    const rows = [file(`${HOME}/Reports/a.txt`), file(`${ADA}/b.txt`), file(`other://People/${ADA_UID}/c.txt`)];
    const where = (w: ReturnType<typeof mount>) =>
      w.findAll('.fe-list__row .fe-list__col--location').map((n) => n.text());
    const { w } = listWithHome(rows, HOME, 'en', { [ADA]: 'Ada Lovelace' }, true);
    expect(where(w)).toEqual(['team/People/My folder/Reports', 'team/People/Ada Lovelace', `other/People/${ADA_UID}`]);
    const { w: wt } = listWithHome(rows, HOME, 'tr', { [ADA]: 'Ada Lovelace' }, true);
    expect(where(wt)[0]).toBe('team/People/Klasörüm/Reports');
  });

  it('the details panel\'s path reads them too, and keeps the wire path when nothing differs', () => {
    const Probe = defineComponent({
      props: { node: { type: Object, required: true } },
      setup(props) {
        const { nodePathName } = useLocale(() => 'en');
        return () => h('p', nodePathName(props.node as FileNode));
      },
    });
    const at = (node: FileNode) =>
      mount(
        defineComponent({
          provide: { [EXPLORER_HOME_FOLDER as symbol]: computed(() => homesOf(HOME, { [ADA]: 'Ada Lovelace' })) },
          render: () => h(Probe, { node }),
        }),
      ).text();
    expect(at(file(`${HOME}/Reports/a.txt`))).toBe('team://People/My folder/Reports/a.txt');
    expect(at(dir(ADA))).toBe('team://People/Ada Lovelace');
    expect(at(file('team://Shared/a.txt'))).toBe('team://Shared/a.txt');
  });

  it('a search hit reads them in its name and its parent line (the palette)', async () => {
    const hits: GlobalSearchHit[] = [
      { id: 1, name: UID, path: `/People/${UID}`, type: 'dir', storage: 'team' },
      { id: 2, name: 'b.txt', path: `/People/${ADA_UID}/b.txt`, type: 'file', storage: 'team' },
    ];
    const Host = defineComponent({
      provide: { [EXPLORER_HOME_FOLDER as symbol]: computed(() => homesOf(HOME, { [ADA]: 'Ada Lovelace' })) },
      render: () =>
        h(CommandPalette, {
          open: true,
          locale: 'en',
          files: [] as FileNode[],
          viewMode: 'list',
          globalSearch: async () => hits,
        }),
    });
    const w = mount(Host, { attachTo: document.body });
    await w.vm.$nextTick();
    await w.find('.fe-cmdp__input').setValue('rapor');
    await new Promise((r) => setTimeout(r, 400));
    await w.vm.$nextTick();
    const rows = w.findAll('.fe-cmdp__crumb').map((n) => n.element.closest('[role="option"], li, button')?.textContent ?? '');
    expect(w.text()).toContain('My folder');
    expect(rows.some((r) => r.includes('b.txt') && r.includes('team/People/Ada Lovelace'))).toBe(true);
    expect(w.text()).not.toContain(UID);
    expect(w.text()).not.toContain(ADA_UID);
    w.unmount();
  });

  it('follows the answer of the server: none yet, then known', async () => {
    const { w, homeRef } = listWithHome([dir(HOME)], null);
    expect(names(w)).toEqual([UID]);
    homeRef.value = HOME;
    await w.vm.$nextTick();
    expect(names(w)).toEqual([en['node.home_folder']]);
  });

  it('a path segment that is it reads "My folder" (breadcrumb, tab, details panel)', () => {
    const api = {
      fetchBlob: async () => {
        throw Object.assign(new Error('404'), { status: 404 });
      },
      fetchArrayBuffer: async () => new ArrayBuffer(0),
    };
    const view = createE2eNameView({
      api,
      ring: createKeyRing(),
      lockedLabel: () => 'locked',
      unreadableLabel: () => 'unreadable',
      homeName: (w) => homeFolderLabel(w, homesOf(HOME, { [ADA]: 'Ada Lovelace' }), () => en['node.home_folder']),
    });
    expect(view.segmentLabel(HOME)).toBe(en['node.home_folder']);
    expect(view.segmentLabel(ADA), "another person's: their name").toBe('Ada Lovelace');
    expect(view.segmentLabel(`${HOME}/Reports`), 'below it: the raw segment').toBeNull();
    expect(view.segmentLabel('team://People'), 'above it: the raw segment').toBeNull();
    expect(view.displayPath(`${ADA}/Reports`)).toBe('People/Ada Lovelace/Reports');
  });
});
