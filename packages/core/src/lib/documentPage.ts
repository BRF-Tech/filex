/**
 * The address of the page that opens ONE document (`/files/edit`, the web
 * app's views/Editor.vue): every surface that opens a file in its own tab or
 * window builds it here.
 *
 * It carries the file's wire path, how to open it (`mode`), the type and the
 * app it was opened with. Never a password or a key. A file whose name the
 * server cannot read (an encrypted folder with encrypted names) has only its
 * stored name in it: the type and the app would tell what the name hides.
 */
import { nameHiddenFromServer } from './appViewer';

export function documentPageUrl(
  base: string,
  file: { path: string; e2e_stored?: unknown },
  opts: { mode: 'view' | 'edit'; type?: string; app?: string | null },
): string {
  const hidden = nameHiddenFromServer(file as Parameters<typeof nameHiddenFromServer>[0]);
  const url =
    `${base}${base.includes('?') ? '&' : '?'}path=${encodeURIComponent(file.path)}` +
    (hidden || opts.type === undefined ? '' : `&type=${encodeURIComponent(opts.type)}`) +
    `&mode=${encodeURIComponent(opts.mode)}`;
  return hidden || !opts.app ? url : `${url}&app=${encodeURIComponent(opts.app)}`;
}
