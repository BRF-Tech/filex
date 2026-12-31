// The explorer's open gesture for a host that leaves it unset (the desktop app
// with nothing chosen): the server's default, in the list and in User settings.
import { describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';

import FileExplorer from '@brftech/filex-core/src/FileExplorer.vue';
import FilePane from '@brftech/filex-core/src/components/FilePane.vue';
// The explorer loads the dialog lazily: loaded here, a busy machine cannot time it out.
import '@brftech/filex-core/src/components/UserSettingsDialog.vue';

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

function serve(capabilities: Record<string, unknown>) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      const url = new URL(String(input instanceof Request ? input.url : input), 'http://x');
      if (url.pathname.endsWith('/capabilities')) return json(capabilities);
      if (url.searchParams.get('action') === 'index') {
        return json({ adapter: 'docs', storages: ['docs'], dirname: 'docs://', read_only: false, perm: 'editor', files: [] });
      }
      return json({}, 404);
    }),
  );
}

/** Mounts the explorer with a host row answering `chosen`, and opens User settings. */
async function settings(chosen: 'single' | 'double' | undefined): Promise<VueWrapper> {
  const config = {
    endpoint: '/manager',
    capabilities: '/api/files/capabilities',
    adapter: 'docs',
    locale: 'en',
    openTrigger: chosen,
    account: { settings: { openTrigger: { get: () => chosen, set: vi.fn() } } },
  };
  const w = mount(FileExplorer, { attachTo: document.body, props: { config } as never });
  await flushPromises();
  (w.vm.$ as unknown as { setupState: { openSettings(pane: string): void } }).setupState.openSettings('preferences');
  await vi.waitFor(() => expect(row('double')).toBeTruthy(), { timeout: 10_000 });
  return w;
}

const row = (value: string) => document.body.querySelector(`[data-testid="user-settings-opentrigger-${value}"]`);
const active = () => ['single', 'double'].filter((v) => row(v)?.getAttribute('aria-pressed') === 'true');

describe('the explorer open gesture with a server default', () => {
  // Fails if the dialog falls back to 'double' when the host's get() answers
  // undefined, or the list ignores the capability.
  it('shows and applies the server default when nothing was chosen', async () => {
    serve({ default_open_trigger: 'single' });
    const w = await settings(undefined);
    expect(active()).toEqual(['single']);
    expect(w.findComponent(FilePane).props('openTrigger')).toBe('single');
  });

  // Fails if the server default wins over what the person chose.
  it("keeps the person's choice over the server default", async () => {
    serve({ default_open_trigger: 'single' });
    const w = await settings('double');
    expect(active()).toEqual(['double']);
    expect(w.findComponent(FilePane).props('openTrigger')).toBe('double');
  });

  // Fails if the built-in default stops being 'double'.
  it('stays on double click when the server says nothing', async () => {
    serve({});
    const w = await settings(undefined);
    expect(active()).toEqual(['double']);
    expect(w.findComponent(FilePane).props('openTrigger')).toBe('double');
  });
});
