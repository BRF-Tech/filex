/**
 * Which files filex's own text editor edits, for a surface that has to know it
 * before the viewer is up: a file of an encrypted folder opened in the
 * explorer or in its own tab, where nothing else of filex edits.
 *
 * Whether a file is saved as text is the server's answer (lib/serverRules).
 * Which of those this client shows in a viewer of its own instead - a table, a
 * picture, a model, draw.io's - is this client's knowledge.
 */
import { extOfName, isTextEditable } from './serverRules';

const SHOWN = new Set(['drawio', 'dio', 'csv', 'tsv', 'ipynb', 'svg', 'obj', 'gltf']);

export function editsAsText(f: { basename?: string | null; extension?: string | null; mime_type?: string | null } | null | undefined): boolean {
  if (!f || !isTextEditable(f)) return false;
  return !SHOWN.has(String(f.extension || extOfName(String(f.basename ?? ''))).toLowerCase());
}
