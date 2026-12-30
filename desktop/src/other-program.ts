// "Only what is in filex opens in filex": with filex the default for a kind of
// document, a double-click on any of them comes here. A document on a filex
// drive or in a synced folder opens in filex; every other one can be handed to
// the program the person used before (Word, LibreOffice).
//
// The systems choose a program by the kind of file and never by its folder, so
// there is no other way to have both.
//
// ⚠ No `electron` import, so node:test can drive it.

import path from 'node:path';

/** A program documents are handed to: its path (an .app on a Mac), or on Linux
 *  the name of its desktop entry. */
export interface OtherProgram {
  program: string;
  on: boolean;
}

export function programName(program: string, platform: NodeJS.Platform): string {
  const base = (platform === 'win32' ? path.win32 : path.posix).basename(program);
  return base.replace(/\.(exe|app|desktop)$/i, '');
}

/**
 * How `program` opens `doc`. null for what may not be handed to: nothing
 * chosen, or filex itself, which would hand the document back here for ever.
 */
export function openWithProgram(
  program: string,
  doc: string,
  me: { platform: NodeJS.Platform; exe: string; desktopEntry: string },
): { file: string; args: string[] } | null {
  if (!program) return null;
  if (me.platform === 'darwin') {
    const own = me.exe.slice(0, me.exe.indexOf('.app/') + 4);
    if (program.replace(/\/+$/, '') === own) return null;
    return { file: '/usr/bin/open', args: ['-a', program, doc] };
  }
  if (me.platform === 'win32') {
    if (path.win32.normalize(program).toLowerCase() === path.win32.normalize(me.exe).toLowerCase()) return null;
    return { file: program, args: [doc] };
  }
  if (program.endsWith('.desktop')) {
    if (program === me.desktopEntry) return null;
    return { file: 'gtk-launch', args: [program, doc] };
  }
  return program === me.exe ? null : { file: program, args: [doc] };
}
