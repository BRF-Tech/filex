/**
 * useOfflineWork - what a person changes in the folders kept on this computer
 * while the server is away, and what waits to be sent (`desktopSync`,
 * docs/DESKTOP.md). Without `offlineDo` there is none of it, and the explorer
 * is what it was: a browser tab and an embed have no such host.
 */
import { computed, onBeforeUnmount, ref, watch, type Ref } from 'vue';
import type { ExplorerConfig } from '../types/ExplorerConfig';
import type { OfflineOp, OfflinePending } from '../lib/offlineListing';

type DesktopSync = NonNullable<ExplorerConfig['desktopSync']>;

/** Asking reads the kept folders on the disk: not for every line of a sync. */
const ASK_EVERY_MS = 2000;
/** Paused, or without the server, nothing tells of a change in the folders. Only
 *  then, or while something waits, is it asked again, and only on screen. */
const ASK_ANYWAY_MS = 15_000;

const NOTHING: OfflinePending = { items: [], total: 0, paused: false };

export function useOfflineWork(host: () => DesktopSync | null, away: Ref<boolean>) {
  const pending = ref<OfflinePending>(NOTHING);
  const possible = computed(() => !!host()?.offlineDo);

  let alive = true;
  let asking = false;
  let last = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;

  async function ask(): Promise<void> {
    const get = host()?.offlinePending;
    if (!get || !alive) return;
    if (asking) return refresh();
    asking = true;
    try {
      // With the server there, only what is written down can matter: what
      // came of the changes made without it.
      const said = await get(away.value);
      if (alive) pending.value = said;
    } catch {
      // The host went away; what is on screen stands until it answers.
    } finally {
      asking = false;
      last = Date.now();
    }
  }

  const anyway = setInterval(() => {
    if (!document.hidden && (away.value || pending.value.paused || pending.value.total > 0)) refresh();
  }, ASK_ANYWAY_MS);

  /** Asks again soon, once for many calls. */
  function refresh(): void {
    if (timer || !alive || !host()?.offlinePending) return;
    timer = setTimeout(() => {
      timer = undefined;
      void ask();
    }, Math.max(0, last + ASK_EVERY_MS - Date.now()));
  }

  watch(away, () => {
    last = 0;
    if (timer) clearTimeout(timer);
    timer = undefined;
    refresh();
  });
  onBeforeUnmount(() => {
    alive = false;
    clearTimeout(timer);
    clearInterval(anyway);
  });

  /** '' when it was done, else why not (lib/offlineListing refusalKey). */
  async function run(op: OfflineOp, file?: File): Promise<string> {
    const act = host()?.offlineDo;
    if (!act) return 'needs_server';
    const said = await act(op, file).catch(() => ({ ok: false as const, code: 'failed' }));
    last = 0;
    refresh();
    return said.ok ? '' : said.code || 'failed';
  }

  const problems = computed(() => pending.value.items.filter((i) => i.problem));
  const waiting = computed(() => pending.value.total - pending.value.items.filter((i) => i.kind === '').length);

  /** Is the row, or something in it, still to be sent? */
  function waits(path: string): boolean {
    const inside = path.endsWith('://') ? path : `${path}/`;
    return pending.value.items.some((i) => i.kind !== '' && (i.path === path || i.path.startsWith(inside)));
  }

  return { possible, pending, problems, waiting, waits, refresh, run };
}
