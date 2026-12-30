/**
 * textView - a file's text and the text an editor shows of it (#630). An
 * editor (Monaco, a textarea) knows one line end; a file may have CR LF, or
 * both. The editor is given line feeds only, and what is typed in it goes into
 * the file at the same place with the file's own line end: an edit never
 * rewrites a line nobody touched.
 */
import { applyOp, codePoints, parseTextOp, utf16At, type TextOp } from './textOt';
import { diffTexts } from './textDiff';

/** `del` characters taken out at `at` and `ins` put there (UTF-16, as editors count). */
export interface ViewEdit {
  at: number;
  del: number;
  ins: string;
}

/** Somebody else's cursor, in the view (`colour`: 0 to 5). */
export interface OtherCursor {
  name: string;
  colour: number;
  anchor: number;
  head: number;
}

const ENDS = /\r\n?/g;

/** The text as the editor shows it. */
export function viewOf(text: string): string {
  return text.includes('\r') ? text.replace(ENDS, '\n') : text;
}

/** The line end most of the text's lines have (LF for a text of one line). */
export function lineEndOf(text: string): '\n' | '\r\n' {
  if (!text.includes('\r\n')) return '\n';
  const crlf = text.split('\r\n').length - 1;
  return crlf * 2 > text.split('\n').length - 1 ? '\r\n' : '\n';
}

/** Where a place in the view is in the text. */
export function textAt(text: string, place: number): number {
  if (!text.includes('\r')) return Math.min(place, text.length);
  let i = 0;
  for (let n = 0; n < place && i < text.length; n++) i += text[i] === '\r' && text[i + 1] === '\n' ? 2 : 1;
  return i;
}

/** Edits made in the view of `text`, one after the other from its start, as a change of the text. */
export function changeOfEdits(text: string, edits: readonly ViewEdit[]): TextOp {
  const end = lineEndOf(text);
  const op: (number | string)[] = [];
  let i = 0;
  for (const e of [...edits].sort((x, y) => x.at - y.at)) {
    const from = textAt(text, e.at);
    const to = textAt(text, e.at + e.del);
    if (from < i) throw new RangeError('edits overlap');
    op.push(codePoints(text.slice(i, from)), end === '\n' ? e.ins : e.ins.replace(/\r\n?|\n/g, end), -codePoints(text.slice(from, to)));
    i = to;
  }
  op.push(codePoints(text.slice(i)));
  return parseTextOp(op.filter((p) => p !== 0 && p !== ''));
}

/** A change of `text` as edits of its view, and the text it makes. */
export function editsOfChange(text: string, op: TextOp): { edits: ViewEdit[]; next: string } {
  const next = applyOp(op, text);
  const plain = !text.includes('\r') && !next.includes('\r');
  let edits: ViewEdit[] = [];
  let i = 0;
  let seen = 0; // how far into the text the view has been counted
  let place = 0;
  const viewAt = (to: number) => {
    place += plain ? to - seen : viewOf(text.slice(seen, to)).length;
    seen = to;
    return place;
  };
  let open: { from: number; to: number; ins: string } | null = null;
  const close = () => {
    if (!open) return;
    let { from, to, ins } = open;
    if (!plain) {
      // A CR LF is one line end in the view: never cut in two.
      if (text[from - 1] === '\r' && (text[from] === '\n' || (ins ? ins[0] : text[to]) === '\n')) {
        from--;
        ins = `\r${ins}`;
      }
      if (text[to] === '\n' && (text[to - 1] === '\r' || ins.endsWith('\r'))) {
        to++;
        ins += '\n';
      }
    }
    const at = viewAt(from);
    edits.push({ at, del: viewAt(to) - at, ins: viewOf(ins) });
    open = null;
  };
  for (const p of op) {
    if (typeof p === 'number' && p > 0) {
      close();
      i = utf16At(text, p, i);
      continue;
    }
    const o: { from: number; to: number; ins: string } = open ?? { from: i, to: i, ins: '' };
    if (typeof p === 'string') o.ins += p;
    else o.to = i = utf16At(text, -p, i);
    open = o;
  }
  close();
  if (!plain && applyEdits(viewOf(text), edits) !== viewOf(next)) edits = editsOfChange(viewOf(text), diffTexts(viewOf(text), viewOf(next))).edits;
  return { edits, next };
}

/** Makes edits (all of the same text, in order) in it. */
export function applyEdits(text: string, edits: readonly ViewEdit[]): string {
  const out: string[] = [];
  let i = 0;
  for (const e of edits) {
    out.push(text.slice(i, e.at), e.ins);
    i = e.at + e.del;
  }
  out.push(text.slice(i));
  return out.join('');
}

/** The one edit that makes a into b: what an editor that only says its whole text did. */
export function editBetween(a: string, b: string): ViewEdit[] {
  if (a === b) return [];
  const most = Math.min(a.length, b.length);
  let start = 0;
  while (start < most && a[start] === b[start]) start++;
  let end = 0;
  while (end < most - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  // Half an emoji is not a character: the whole of it is replaced.
  if (/[\ud800-\udbff]/.test(a[start - 1] ?? '')) start--;
  if (/[\udc00-\udfff]/.test(a[a.length - end] ?? '')) end--;
  return [{ at: start, del: a.length - end - start, ins: b.slice(start, b.length - end) }];
}
