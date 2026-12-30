/**
 * textDiff - the change that makes one text into another (#630), found from
 * the two texts alone: what a file became while an editor was away from it.
 * By lines, then inside the lines that changed; two texts too far apart to
 * compare are one replacement of the middle that differs.
 */
import { codePoints, parseTextOp, type TextOp } from './textOt';

/** How many lines may differ before the middle is taken as one change. */
const MAX_LINES_APART = 1000;

type Piece = readonly [kind: '=' | '-' | '+', text: string];

/** Whether position i of s falls inside a surrogate pair. */
function splitsPair(s: string, i: number): boolean {
  if (i <= 0 || i >= s.length) return false;
  const a = s.charCodeAt(i - 1);
  const b = s.charCodeAt(i);
  return a >= 0xd800 && a <= 0xdbff && b >= 0xdc00 && b <= 0xdfff;
}

/** One replacement: what both have at the start and at the end stays. */
function middle(a: string, b: string): Piece[] {
  const most = Math.min(a.length, b.length);
  let start = 0;
  while (start < most && a.charCodeAt(start) === b.charCodeAt(start)) start++;
  while (splitsPair(a, start) || splitsPair(b, start)) start--;
  let end = 0;
  while (end < most - start && a.charCodeAt(a.length - 1 - end) === b.charCodeAt(b.length - 1 - end)) end++;
  while (splitsPair(a, a.length - end) || splitsPair(b, b.length - end)) end--;
  return [
    ['=', a.slice(0, start)],
    ['+', b.slice(start, b.length - end)],
    ['-', a.slice(start, a.length - end)],
    ['=', a.slice(a.length - end)],
  ];
}

/** Lines with their line ends. */
function lines(s: string): string[] {
  return s.match(/[^\n]*\n|[^\n]+$/g) ?? [];
}

/** Myers' shortest edit of two lists of lines; null past MAX_LINES_APART. */
function byLines(a: string[], b: string[]): Piece[] | null {
  const n = a.length;
  const m = b.length;
  const max = Math.min(n + m, MAX_LINES_APART);
  const v = new Map<number, number>([[1, 0]]);
  const trace: Map<number, number>[] = [];
  for (let d = 0; d <= max; d++) {
    trace.push(new Map(v));
    for (let k = -d; k <= d; k += 2) {
      const down = k === -d || (k !== d && (v.get(k - 1) ?? -1) < (v.get(k + 1) ?? -1));
      let x = down ? (v.get(k + 1) ?? 0) : (v.get(k - 1) ?? 0) + 1;
      let y = x - k;
      while (x < n && y < m && a[x] === b[y]) {
        x++;
        y++;
      }
      v.set(k, x);
      if (x >= n && y >= m) return walkBack(a, b, trace, d);
    }
  }
  return null;
}

function walkBack(a: string[], b: string[], trace: Map<number, number>[], last: number): Piece[] {
  const out: Piece[] = [];
  let x = a.length;
  let y = b.length;
  for (let d = last; d > 0; d--) {
    const v = trace[d];
    const k = x - y;
    const down = k === -d || (k !== d && (v.get(k - 1) ?? -1) < (v.get(k + 1) ?? -1));
    const from = down ? k + 1 : k - 1;
    const px = v.get(from) ?? 0;
    const py = px - from;
    for (; x > px && y > py; y--) out.push(['=', a[--x]]);
    if (down) out.push(['+', b[--y]]);
    else out.push(['-', a[--x]]);
  }
  for (; x > 0 && y > 0; y--) out.push(['=', a[--x]]);
  return out.reverse();
}

/** The change that makes a into b. */
export function diffTexts(a: string, b: string): TextOp {
  const op: (number | string)[] = [];
  const put = (kind: Piece[0], s: string) => {
    if (s === '') return;
    if (kind === '+') op.push(s);
    else op.push(kind === '=' ? codePoints(s) : -codePoints(s));
  };
  const [head, plus, minus, tail] = middle(a, b);
  put(...head);
  const pieces = plus[1] && minus[1] ? byLines(lines(minus[1]), lines(plus[1])) : [plus, minus];
  // Lines taken out and put in side by side: what is the same in them stays.
  let gone = '';
  let come = '';
  const flush = () => {
    if (gone && come) for (const p of middle(gone, come)) put(...p);
    else {
      put('+', come);
      put('-', gone);
    }
    gone = '';
    come = '';
  };
  for (const [kind, s] of pieces ?? [plus, minus]) {
    if (kind === '-') gone += s;
    else if (kind === '+') come += s;
    else {
      flush();
      put('=', s);
    }
  }
  flush();
  put(...tail);
  return parseTextOp(op);
}

/** How many characters a change puts in and takes out. */
export function changeSize(op: TextOp): number {
  let n = 0;
  for (const p of op) n += typeof p === 'string' ? codePoints(p) : Math.max(-p, 0);
  return n;
}
