// Core's SideMenu (GitHub #215, 0.76.1) - the admin panel's navigation.
//
// What is pinned here:
//   1. the wiring a screen reader reads: link vs button, aria-expanded and
//      aria-controls that point at the panel, aria-current on the page;
//   2. one group open at a time; the group of the page being looked at opens
//      by itself, and again when the page changes;
//   3. the keyboard, mirrored right to left;
//   4. a plain click is the host's navigation, a modified one the browser's;
//   5. an emptied section and an emptied group are not drawn, and a section
//      named like its group has no second heading.
import { afterEach, describe, expect, it } from 'vitest';
import { mount, type VueWrapper } from '@vue/test-utils';
import { nextTick } from 'vue';

import SideMenu from '@brftech/filex-core/src/components/SideMenu.vue';
import { unmountAll } from '../helpers/teardown';
import type { MegaMenuEntry } from '@brftech/filex-core/src/lib/megaMenu';

function entries(active = 'users'): MegaMenuEntry[] {
  const page = (id: string, label: string) => ({ id, label, href: `/admin/${id}`, active: id === active });
  return [
    { id: 'dashboard', label: 'Dashboard', href: '/admin/dashboard', active: active === 'dashboard' },
    { id: 'files', label: 'Files', sections: [{ id: 'files', label: 'Files', items: [page('shares', 'Shares'), page('trash', 'Trash')] }] },
    { id: 'empty', label: 'Nothing here', sections: [{ id: 'empty', label: 'Nothing here', items: [] }] },
    { id: 'people', label: 'People', sections: [{ id: 'people', label: 'People', items: [page('users', 'Users')] }] },
    {
      id: 'connections',
      label: 'Apps and connections',
      sections: [
        { id: 'connections', label: 'Apps and connections', items: [page('plugins', 'Apps and plugins')] },
        { id: 'apps', label: 'Apps', items: [{ id: 'app-sign', label: 'Signatures', href: '/admin/apps/sign', iconName: 'plugin' }] },
      ],
    },
  ];
}

let w: VueWrapper;
function menu(active?: string, dir: 'ltr' | 'rtl' = 'ltr') {
  const host = document.createElement('div');
  host.dir = dir;
  document.body.appendChild(host);
  w = mount(SideMenu, { props: { entries: entries(active), label: 'Admin menu' }, attachTo: host });
  return w;
}
afterEach(() => {
  unmountAll();
});

const top = (id: string) => w.get(`[data-testid="nav-top-${id}"]`);
const open = () => w.findAll('[aria-expanded="true"]').map((b) => b.attributes('data-testid'));
const focused = () => document.activeElement?.getAttribute('data-testid');
const press = async (key: string) => {
  document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  await nextTick();
};

describe('SideMenu', () => {
  it('says what it is: links, buttons that name their panel, the page being looked at', () => {
    menu();
    expect(w.get('nav').attributes('aria-label')).toBe('Admin menu');
    expect(w.get('[data-testid="nav-dashboard"]').element.tagName).toBe('A');
    const people = top('people');
    expect(people.element.tagName).toBe('BUTTON');
    expect(document.getElementById(people.attributes('aria-controls')!)).toBe(w.get('[data-testid="nav-panel-people"]').element);
    expect(w.findAll('[aria-current="page"]').map((a) => a.text())).toEqual(['Users']);
  });

  it('opens the group of the page being looked at, and one group at a time', async () => {
    menu();
    expect(open()).toEqual(['nav-top-people']);
    await top('files').trigger('click');
    expect(open()).toEqual(['nav-top-files']);
    await top('files').trigger('click');
    expect(open()).toEqual([]);
    expect(top('people').classes()).toContain('is-within');
    await w.setProps({ entries: entries('plugins') });
    expect(open()).toEqual(['nav-top-connections']);
    // The dashboard is in no group: nothing is left open behind it.
    await w.setProps({ entries: entries('dashboard') });
    expect(open()).toEqual([]);
  });

  it('draws no empty group, and a second heading only where a section has a name of its own', () => {
    menu();
    expect(w.find('[data-testid="nav-top-empty"]').exists()).toBe(false);
    expect(w.findAll('.fx-side__heading').map((p) => p.text())).toEqual(['Apps']);
    expect(w.get('[data-testid="nav-app-sign"] .fx-side__glyph svg').exists()).toBe(true);
  });

  it.each([
    ['ltr', 'ArrowRight', 'ArrowLeft'],
    ['rtl', 'ArrowLeft', 'ArrowRight'],
  ] as const)('the keyboard, %s', async (dir, inwards, outwards) => {
    menu('dashboard', dir);
    (top('files').element as HTMLElement).focus();
    await press(inwards);
    expect(open()).toEqual(['nav-top-files']);
    await press('ArrowDown');
    await press('ArrowDown');
    expect(focused()).toBe('nav-trash');
    // The pages of a closed group are stepped over.
    await press('ArrowDown');
    await press('ArrowDown');
    expect(focused()).toBe('nav-top-connections');
    await press('ArrowDown');
    expect(focused()).toBe('nav-top-connections');
    await press('Home');
    expect(focused()).toBe('nav-dashboard');
    (w.get('[data-testid="nav-trash"]').element as HTMLElement).focus();
    await press(outwards);
    expect(focused()).toBe('nav-top-files');
    await press(outwards);
    expect(open()).toEqual([]);
  });

  it('a plain click is the host’s, a modified one the browser’s', async () => {
    menu();
    const users = w.get('[data-testid="nav-users"]');
    expect(users.attributes('href')).toBe('/admin/users');
    await users.trigger('click', { ctrlKey: true });
    expect(w.emitted('navigate')).toBeUndefined();
    await users.trigger('click');
    expect(w.emitted('navigate')).toEqual([[{ id: 'users', href: '/admin/users' }]]);
  });
});
