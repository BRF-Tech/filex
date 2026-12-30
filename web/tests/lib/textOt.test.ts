// #630 - one change of a text, and what two made at once become (lib/textOt;
// Go: backend/internal/textot). Both halves are held to one vector file, and to
// ten thousand random changes drawn alike on both sides.
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

import {
  applyOp,
  baseLength,
  codePoints,
  composeOps,
  isNoop,
  parseTextOp,
  targetLength,
  textChange,
  TextOpError,
  transformOps,
  utf16At,
  type TextOp,
} from '@brftech/filex-core/src/lib/textOt';

type Raw = (number | string)[];
interface Vectors {
  length: [string, number][];
  apply: { name: string; op: Raw; text: string; want: string }[];
  misfit: { op: Raw; text: string }[];
  parse: { json: string; want: Raw }[];
  refuse: string[];
  transform: { name: string; a: Raw; b: Raw; a2: Raw; b2: Raw }[];
  compose: { name: string; a: Raw; b: Raw; want: Raw }[];
  misfits: { a: Raw; b: Raw }[];
  change: { n: number; at: number; del: number; ins: string; want: Raw }[];
  random: { seed: number; rounds: number; every: number; sha256: string[] };
}
const V = JSON.parse(
  readFileSync(path.resolve(__dirname, '../../../backend/internal/textot/testdata/vectors.json'), 'utf8'),
) as Vectors;

const why = (f: () => unknown) => {
  try {
    f();
  } catch (e) {
    return e instanceof TextOpError ? e.why : e;
  }
  return 'taken';
};

describe('the shared vectors', () => {
  it('count characters', () => {
    for (const [s, n] of V.length) {
      expect(codePoints(s), s).toBe(n);
      expect(utf16At(s, n), s).toBe(s.length);
      expect(utf16At(s, n + 1), s).toBe(-1);
    }
  });
  it('apply', () => {
    for (const c of V.apply) {
      const op = parseTextOp(c.op);
      expect(applyOp(op, c.text), c.name).toBe(c.want);
      expect(baseLength(op), c.name).toBe(codePoints(c.text));
      expect(targetLength(op), c.name).toBe(codePoints(c.want));
    }
    for (const c of V.misfit) expect(why(() => applyOp(c.op, c.text)), JSON.stringify(c)).toBe('length');
  });
  it('parse', () => {
    for (const c of V.parse) expect(parseTextOp(JSON.parse(c.json)), c.json).toEqual(c.want);
    for (const c of V.refuse) expect(why(() => parseTextOp(JSON.parse(c))), c).toBe('form');
  });
  it('transform and compose', () => {
    for (const c of V.transform) expect(transformOps(c.a, c.b), c.name).toEqual([c.a2, c.b2]);
    for (const c of V.compose) expect(composeOps(c.a, c.b), c.name).toEqual(c.want);
    for (const c of V.misfits) {
      expect(why(() => composeOps(c.a, c.b))).toBe('length');
      expect(why(() => transformOps(c.a, c.b))).toBe('length');
    }
  });
  it('change', () => {
    for (const c of V.change) expect(textChange(c.n, c.at, c.del, c.ins)).toEqual(c.want);
    expect(why(() => textChange(3, 2, 2, ''))).toBe('length');
    expect(why(() => textChange(0, 0, 0, String.fromCharCode(0xd83d)))).toBe('form');
    expect(isNoop([3]) && isNoop([]) && !isNoop([-3]) && !isNoop(['a'])).toBe(true);
  });
});

/** The draw of the random changes, the same in backend/internal/textot. */
function drawing(seed: number) {
  let s = seed >>> 0;
  const n = (max: number): number => {
    s = (s + 0x6d2b79f5) >>> 0;
    let t = s;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) % max;
  };
  const u = String.fromCodePoint;
  const pieces = [
    'a', 'bc', ' ', '\r\n', '\n', u(0x15f, 0x130), u(0x65, 0x301), u(0x1f600), u(0x1f469, 0x200d, 0x1f467), u(0xfeff),
    '<&>"' + u(92),
  ];
  const piece = () => pieces[n(pieces.length)];
  return (length: number): TextOp => {
    const o: Raw = [];
    if (length < 30) o.push(piece() + piece());
    for (let left = length; left > 0; ) {
      const k = n(10);
      if (k < 6) {
        const c = 1 + n(Math.min(left, 30));
        o.push(c);
        left -= c;
      } else if (k < 8) {
        if (length < 400) o.push(piece());
      } else {
        const c = 1 + n(Math.min(left, 8));
        o.push(-c);
        left -= c;
      }
    }
    return parseTextOp(o);
  };
}

it('ten thousand random changes make what Go makes of them', () => {
  const change = drawing(V.random.seed);
  const hash = createHash('sha256');
  const digests: string[] = [];
  let now = '';
  for (let i = 1; i <= V.random.rounds; i++) {
    const a = change(codePoints(now));
    const b = change(codePoints(now));
    const [a2, b2] = transformOps(a, b);
    const both = composeOps(a, b2);
    const one = applyOp(b2, applyOp(a, now));
    if (applyOp(a2, applyOp(b, now)) !== one || applyOp(both, now) !== one) throw new Error(`round ${i}`);
    for (const o of [a, b, a2, b2, both]) hash.update(JSON.stringify(o) + '\n');
    hash.update(one + '\n');
    now = one;
    if (i % V.random.every === 0) digests.push(hash.copy().digest('hex'));
  }
  expect(digests).toEqual(V.random.sha256);
}, 60_000);
