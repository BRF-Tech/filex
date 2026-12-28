import type { DragProgressLike } from '../lib/dragOut';
import type { ExplorerConfig } from '../types/ExplorerConfig';
import type { OperationsStore, OperationActions, OperationInput } from './useOperations';

type SyncState = Awaited<ReturnType<NonNullable<NonNullable<ExplorerConfig['desktopSync']>['status']>>>;
type Controls = Pick<OperationActions, 'cancel' | 'retry'>;

// One publisher per mounted account. The shell supplies capabilities, never a
// second panel. A completed run and the next run must not share a linger timer.
//
// #236 — what is published is an ATTEMPT's outcome, once:
//   - the error the desktop engine already had when this explorer first
//     looked is not news (it was the sticky, unnamed row on every page open);
//   - a Retry is a new attempt: what it ends in is a row of its own, the very
//     same failure too (the second one used to be swallowed as a repeat).
export function createTransferPublisher(center: OperationsStore) {
  let sequence = 0;
  function channel(kind: 'drag-out' | 'sync') {
    let current: OperationInput | undefined;
    let failed: OperationInput[] = [];
    return {
      publish(name: string, done: number, total: number, status: OperationInput['status'], error: string | null, controls: Controls) {
        if (status !== 'running' && current?.status === status && current.error === error && current.name === name) return;
        const id = current?.status === 'running' ? current.id : ++sequence;
        current = {
          id, name, kind, status, error,
          doneCount: done, totalCount: total,
          percent: total > 0 ? Math.max(0, Math.min(100, Math.round(100 * done / total))) : null,
          cancellable: !!controls.cancel,
          retryable: !!controls.retry && (status === 'error' || status === 'aborted'),
        };
        if (status === 'error') failed.push(current);
        center.sync(kind, [{ input: current, actions: controls }]);
      },
      /** What failed works again: its rows still on screen are done, and go
       *  to the history as a finished one does. */
      recovered() {
        const rows = failed.filter((f) => center.active.value.some((o) => o.key === `${kind}:${f.id}`));
        failed = [];
        if (current?.status === 'error') current = undefined; // the same one later is a new row
        if (!rows.length) return;
        center.sync(kind, rows.map((f) => ({ input: { ...f, status: 'done', error: null, retryable: false } })));
      },
      running: () => current?.status === 'running',
      /** A new attempt starts: forget the last outcome, so the next one is a
       *  row of its own. Returns the name the last row carried. */
      restart(): string {
        const name = current?.name ?? '';
        current = undefined;
        return name;
      },
    };
  }
  /** The host's Retry, marking the channel's next outcome as a new attempt's. */
  function retrying(ch: ReturnType<typeof channel>, controls: Controls, onRetry?: (name: string) => void): Controls {
    const retry = controls.retry;
    if (!retry) return controls;
    return {
      ...controls,
      retry: () => {
        // ⚠ Restart first, on its own line: `onRetry?.(ch.restart())` skips
        // its argument with the call when there is no `onRetry` (the
        // drag-out channel has none), so a drag-out Retry never started a
        // new attempt and its same failure again was swallowed as a repeat.
        const name = ch.restart();
        onRetry?.(name);
        retry();
      },
    };
  }
  const drag = channel('drag-out');
  const sync = channel('sync');
  /** The folder of the run being watched ('' between runs). */
  let remote = '';
  /** The error already accounted for; undefined until the first look. */
  let known: string | null | undefined;
  /** Retry was pressed and its outcome has not been read yet: the next error
   *  read is that attempt's, whatever its words. (The explorer reads the
   *  status when the shell pokes it, on the engine's own output: after a
   *  Retry, that is the retried run speaking.) */
  let retried = false;
  /** The folder the retried row named. */
  let retriedName = '';
  return {
    /** A drag-out row is running in the panel. */
    dragging: () => drag.running(),
    drag(p: DragProgressLike, controls: Controls = {}) {
      const cancelled = p.error === 'cancelled';
      drag.publish(p.dropped || p.name || '', p.done, p.total,
        cancelled ? 'aborted' : p.error ? 'error' : p.finished ? 'done' : 'running',
        cancelled ? null : p.error || null, retrying(drag, controls));
    },
    sync(state: SyncState, controls: Controls = {}) {
      const ctl = retrying(sync, controls, (name) => {
        retried = true;
        retriedName = name;
      });
      const a = state.active;
      const err = state.lastError || null;
      // The first look: an error the engine already carried belongs to a run
      // this page never saw.
      if (known === undefined) known = a ? null : err;
      if (a) {
        retried = false;
        known = null;
        if (remote && remote !== a.remote) sync.publish(remote, 0, 0, 'done', null, {});
        remote = a.remote;
        sync.publish(remote, a.done, a.total, 'running', null, ctl);
        return;
      }
      // A run ended that was watched, a retried one did, or the engine has a
      // different error to say: anything else is the same picture as before.
      const fresh = err !== null && (retried || err !== known);
      // #211: a pass without a failure is what ends an earlier error. The row
      // stayed red for as long as the window was open.
      if (err === null && state.running) {
        sync.recovered();
        known = null; // the same failure after this is a new one
      }
      if (!remote && !fresh) return;
      sync.publish(remote || (retried ? retriedName : ''), 0, 0,
        err ? 'error' : state.running ? 'done' : 'aborted', err, ctl);
      known = err;
      retried = false;
      remote = '';
    },
  };
}
