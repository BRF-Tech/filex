// A folder dragged out of the desktop app says how far its filling-in has got,
// and can be stopped.
//
// ⚠ After the drop the app downloads the folder into the place it was dropped.
// The explorer said "Downloading…" for 2.5 seconds, once per dragged item —
// one folder, one toast — and then nothing until it ended, however many
// minutes and files that was, with no way to stop it.
import { describe, expect, it } from 'vitest';

import { DRAG_ERRORS, dragErrorText, sayDragProgress } from '@brftech/filex-core/src/lib/dragOut';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';

const words: Record<string, string> = {
  'dragout.not_found': 'NOT_FOUND',
  'dragout.stopped': 'STOPPED',
  'dragout.done': 'DONE',
  'dragout.downloading': 'DOWNLOADING',
  'dragout.downloading_n': 'DOWNLOADING {n}',
  'dragout.preparing': 'PREPARING',
  'dragout.preparing_pct': 'PREPARING {pct}',
  'dragout.prepare_stopped': 'PREPARE_STOPPED',
  'dragout.ready': 'READY',
  'dragout.incomplete': 'INCOMPLETE',
  'dragout.locked': 'LOCKED',
  'dragout.offline': 'OFFLINE',
  'dragout.error.no_access': 'NO_ACCESS',
};
const t = (k: string, vars?: Record<string, string | number>) =>
  Object.entries(vars ?? {}).reduce((s, [a, b]) => s.replace(`{${a}}`, String(b)), words[k] ?? k);

const drop = { done: 0, total: 1, dropped: '/Users/ada/Desktop' };

describe('what the explorer says while a drop is filled in', () => {
  it('holds a line with the files so far, which can be stopped', () => {
    expect(sayDragProgress({ ...drop, files: 12 }, { quiet: false, stoppable: true, t })).toEqual({
      kind: 'hold',
      message: 'DOWNLOADING 12',
      stoppable: true,
    });
    expect(sayDragProgress(drop, { quiet: true, stoppable: false, t })).toEqual({
      kind: 'hold',
      message: 'DOWNLOADING',
      stoppable: false,
    });
  });

  it('says the end: done, stopped, or what went wrong', () => {
    expect(sayDragProgress({ ...drop, finished: true }, { quiet: false, stoppable: true, t })).toEqual({ kind: 'flash', message: 'DONE' });
    expect(sayDragProgress({ ...drop, finished: true, error: 'cancelled' }, { quiet: false, stoppable: true, t })).toEqual({
      kind: 'flash',
      message: 'STOPPED',
    });
    expect(sayDragProgress({ ...drop, finished: true, error: 'disk full' }, { quiet: true, stoppable: true, t })).toEqual({
      kind: 'flash',
      message: 'disk full',
    });
  });

  it('keeps the preparation before a drop quiet when asked', () => {
    expect(sayDragProgress({ done: 0, total: 2 }, { quiet: true, stoppable: true, t })).toBeNull();
    expect(sayDragProgress({ done: 0, total: 2 }, { quiet: false, stoppable: true, t })).toEqual({
      kind: 'hold',
      message: 'PREPARING',
      stoppable: true,
    });
    expect(sayDragProgress({ done: 0, total: 1, error: 'drop_not_found' }, { quiet: true, stoppable: true, t })).toEqual({
      kind: 'flash',
      message: 'NOT_FOUND',
    });
  });

  it('holds the preparation of a big file with how far it is, and lets go of the line when it ends', () => {
    const o = { quiet: false, stoppable: true, t };
    expect(sayDragProgress({ done: 0, total: 1, bytes: 300, size: 1000 }, o)).toEqual({ kind: 'hold', message: 'PREPARING 30', stoppable: true });
    expect(sayDragProgress({ done: 0, total: 1, bytes: 1200, size: 1000 }, o), 'a ZIP is not its content\'s size').toMatchObject({ message: 'PREPARING 99' });
    expect(sayDragProgress({ done: 0, total: 0, finished: true }, o)).toEqual({ kind: 'clear' });
    expect(sayDragProgress({ done: 0, total: 0, finished: true, ready: true }, o)).toEqual({ kind: 'flash', message: 'READY' });
    expect(sayDragProgress({ done: 0, total: 0, finished: true, error: 'cancelled' }, o)).toEqual({ kind: 'flash', message: 'PREPARE_STOPPED' });
    expect(sayDragProgress({ done: 0, total: 1, finished: true, error: 'too_large' }, o)).toEqual({ kind: 'clear' });
    // The line of a drag, ended by a preparation nobody asked for.
    expect(sayDragProgress({ done: 0, total: 1, finished: true }, { ...o, quiet: true })).toEqual({ kind: 'clear' });
    expect(sayDragProgress({ done: 0, total: 1, finished: true, error: 'no_access' }, { ...o, quiet: true })).toEqual({ kind: 'clear' });
  });

  it('never calls a ZIP finished when something is missing from it', () => {
    const o = { quiet: false, stoppable: true, t };
    expect(sayDragProgress({ ...drop, finished: true, incomplete: true }, o)).toEqual({ kind: 'flash', message: 'INCOMPLETE' });
    expect(sayDragProgress({ done: 1, total: 1, finished: true, incomplete: true, locked: true }, o)).toEqual({ kind: 'flash', message: 'INCOMPLETE LOCKED' });
    expect(sayDragProgress({ done: 1, total: 1, finished: true, ready: true, offline: true }, o)).toEqual({ kind: 'flash', message: 'READY OFFLINE' });
  });

  it('words a reason in the reader\'s language, and shows a host\'s own as it is', () => {
    expect(sayDragProgress({ ...drop, finished: true, error: 'no_access' }, { quiet: false, stoppable: true, t })).toEqual({ kind: 'flash', message: 'NO_ACCESS' });
    expect(dragErrorText('the disk said no', t)).toBe('the disk said no');
    expect(sayDragProgress({ done: 0, total: 1, finished: true, error: 'too_large_to_drag' }, { quiet: false, stoppable: true, t })).toEqual({ kind: 'flash', message: 'dragout.error.too_large' });
    for (const code of DRAG_ERRORS) {
      for (const words of [en, tr] as Record<string, string>[]) expect(words[`dragout.error.${code}`], code).toBeTruthy();
    }
  });
});
