/**
 * textOt - one change of a text and what two changes made at the same time
 * become: the rule filex's text editors keep the same text by (#630). Go's half
 * is backend/internal/textot; both are held to its testdata/vectors.json, and
 * have to answer every case the same way.
 *
 * A change goes through the whole text from its start and says, piece by
 * piece, what is kept, put in and taken out:
 *
 *   [12, 'new', -3, 40]   keep 12 characters, put in "new", take out 3, keep 40
 *
 * ⚠ A character is a Unicode code point, not a UTF-16 unit: "😀" is 1 here and
 * 2 in `string.length` and in a CodeMirror position (`codePoints` counts). A
 * line end written as CR LF is 2. Nothing is normalised.
 *
 * A change covers its text exactly: one that ends early or goes past the end is
 * refused, because it was made against another text.
 *
 * When two changes put something in at the same place, the text of the one that
 * is first in the session's log stands first (`transformOps`' a).
 */

/** A positive number keeps, a negative one takes out, a string is put in. */
export type TextOp = readonly (number | string)[];

export class TextOpError extends Error {
  /** `form`: not a change of a text. `length`: made against a text of another length. */
  constructor(readonly why: 'form' | 'length') {
    super(why === 'form' ? 'not a change of a text' : 'the change does not fit the text');
    this.name = 'TextOpError';
  }
}

/** Where the code point at i ends, in UTF-16 units. */
function after(s: string, i: number): number {
  const u = s.charCodeAt(i);
  if (u >= 0xd800 && u <= 0xdbff && i + 1 < s.length) {
    const low = s.charCodeAt(i + 1);
    if (low >= 0xdc00 && low <= 0xdfff) return i + 2;
  }
  return i + 1;
}

/** Code points in s, up to the UTF-16 position `end`. */
export function codePoints(s: string, end = s.length): number {
  let n = 0;
  for (let i = 0; i < end; i = after(s, i)) n++;
  return n;
}

/** The UTF-16 position n code points after `from`; -1 past the end. */
export function utf16At(s: string, n: number, from = 0): number {
  let i = from;
  for (; n > 0; n--) {
    if (i >= s.length) return -1;
    i = after(s, i);
  }
  return i;
}

/** Whether s holds half a surrogate pair, which no file and no Go string can. */
function halfPair(s: string): boolean {
  for (let i = 0; i < s.length; ) {
    const u = s.charCodeAt(i);
    const next = after(s, i);
    if (u >= 0xd800 && u <= 0xdfff && next === i + 1) return true;
    i = next;
  }
  return false;
}

type Building = (number | string)[];

function keep(o: Building, n: number): void {
  if (n === 0) return;
  const last = o[o.length - 1];
  if (typeof last === 'number' && last > 0) o[o.length - 1] = last + n;
  else o.push(n);
}

function remove(o: Building, n: number): void {
  if (n === 0) return;
  const last = o[o.length - 1];
  if (typeof last === 'number' && last < 0) o[o.length - 1] = last - n;
  else o.push(-n);
}

function insert(o: Building, s: string): void {
  if (s === '') return;
  let at = o.length;
  const last = o[at - 1];
  if (typeof last === 'number' && last < 0) at--; // before the deletion it stands beside
  const before = o[at - 1];
  if (typeof before === 'string') o[at - 1] = before + s;
  else o.splice(at, 0, s);
}

/** The change that takes `del` characters out of a text of n at `at`, and puts `ins` there. */
export function textChange(n: number, at: number, del: number, ins: string): TextOp {
  if (at < 0 || del < 0 || at > n || del > n - at) throw new TextOpError('length');
  if (halfPair(ins)) throw new TextOpError('form');
  const o: Building = [];
  keep(o, at);
  insert(o, ins);
  remove(o, del);
  keep(o, n - at - del);
  return o;
}

/** Reads what `JSON.parse` gave; throws for anything that is not a change. */
export function parseTextOp(v: unknown): TextOp {
  if (!Array.isArray(v)) throw new TextOpError('form');
  const o: Building = [];
  let total = 0;
  for (const p of v as unknown[]) {
    if (typeof p === 'string') {
      if (p === '' || halfPair(p)) throw new TextOpError('form');
      insert(o, p);
      total += codePoints(p);
    } else if (typeof p === 'number' && Number.isSafeInteger(p) && p !== 0) {
      if (p > 0) keep(o, p);
      else remove(o, -p);
      total += Math.abs(p);
    } else {
      throw new TextOpError('form');
    }
    if (total > Number.MAX_SAFE_INTEGER) throw new TextOpError('form');
  }
  return o;
}

/** The length of the text the change was made against. */
export function baseLength(o: TextOp): number {
  let n = 0;
  for (const p of o) if (typeof p === 'number') n += Math.abs(p);
  return n;
}

/** The length of the text it makes. */
export function targetLength(o: TextOp): number {
  let n = 0;
  for (const p of o) n += typeof p === 'string' ? codePoints(p) : Math.max(p, 0);
  return n;
}

/** Whether the change leaves its text as it is. */
export function isNoop(o: TextOp): boolean {
  return o.length === 0 || (o.length === 1 && typeof o[0] === 'number' && o[0] > 0);
}

/** Makes the change in text. */
export function applyOp(o: TextOp, text: string): string {
  const out: string[] = [];
  let i = 0;
  for (const p of o) {
    if (typeof p === 'string') {
      out.push(p);
      continue;
    }
    const end = utf16At(text, Math.abs(p), i);
    if (end < 0) throw new TextOpError('length');
    if (p > 0) out.push(text.slice(i, end));
    i = end;
  }
  if (i !== text.length) throw new TextOpError('length');
  return out.join('');
}

/** Hands out a change's pieces, whole or in part; `left` is undefined at the end. */
class OpReader {
  left: number | string | undefined;
  private i = 0;

  constructor(private readonly op: TextOp) {
    this.next();
  }

  next(): void {
    this.left = this.op[this.i++];
  }

  /** Takes n characters off the piece in hand. */
  skip(n: number): void {
    const p = this.left;
    if (typeof p === 'string') this.left = p.slice(utf16At(p, n));
    else if (p !== undefined) this.left = p > 0 ? p - n : p + n;
    if (this.left === 0 || this.left === '') this.next();
  }
}

/** a and then b, as one change. */
export function composeOps(a: TextOp, b: TextOp): TextOp {
  const out: Building = [];
  const x = new OpReader(a);
  const y = new OpReader(b);
  while (x.left !== undefined || y.left !== undefined) {
    const p = x.left;
    const q = y.left;
    if (typeof p === 'number' && p < 0) {
      remove(out, -p);
      x.next();
      continue;
    }
    if (typeof q === 'string') {
      insert(out, q);
      y.next();
      continue;
    }
    if (p === undefined || q === undefined) throw new TextOpError('length');
    const n = Math.min(typeof p === 'string' ? codePoints(p) : p, Math.abs(q));
    if (typeof p === 'string') {
      if (q > 0) insert(out, p.slice(0, utf16At(p, n)));
    } else if (q > 0) {
      keep(out, n);
    } else {
      remove(out, n);
    }
    x.skip(n);
    y.skip(n);
  }
  return out;
}

/**
 * Two changes of the same text, a the one that is first in the log, each as it
 * is made after the other: a and then b2 give the text b and then a2 give.
 */
export function transformOps(a: TextOp, b: TextOp): [a2: TextOp, b2: TextOp] {
  const a2: Building = [];
  const b2: Building = [];
  const x = new OpReader(a);
  const y = new OpReader(b);
  while (x.left !== undefined || y.left !== undefined) {
    const p = x.left;
    const q = y.left;
    if (typeof p === 'string') {
      insert(a2, p);
      keep(b2, codePoints(p));
      x.next();
      continue;
    }
    if (typeof q === 'string') {
      keep(a2, codePoints(q));
      insert(b2, q);
      y.next();
      continue;
    }
    if (p === undefined || q === undefined) throw new TextOpError('length');
    const n = Math.min(Math.abs(p), Math.abs(q));
    if (p > 0 && q > 0) {
      keep(a2, n);
      keep(b2, n);
    } else if (p < 0 && q > 0) {
      remove(a2, n);
    } else if (q < 0 && p > 0) {
      remove(b2, n);
    }
    x.skip(n);
    y.skip(n);
  }
  return [a2, b2];
}
