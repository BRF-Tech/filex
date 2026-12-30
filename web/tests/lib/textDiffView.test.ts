// #630 - lib/textDiff (the change between two texts) and lib/textView (a file
// with CR LF line ends in an editor that knows line feeds only): random texts,
// every answer checked by making it.
import { describe, expect, it } from 'vitest';
import { changeSize, diffTexts } from '../../../packages/core/src/lib/textDiff';
import { applyEdits, changeOfEdits, editBetween, editsOfChange, lineEndOf, textAt, viewOf } from '../../../packages/core/src/lib/textView';
import { applyOp, codePoints, textChange } from '../../../packages/core/src/lib/textOt';
import { inverseOf, splitChange } from '../../../packages/core/src/lib/textSession';

let seed = 7;
const rnd = (n: number) => {
  seed = (seed * 1103515245 + 12345) & 0x7fffffff;
  return seed % n;
};
const PIECES = ['a', 'b', 'ab', '\n', '\r\n', '\r', String.fromCodePoint(0x1f600), String.fromCodePoint(0x1f601), 'çığ', ' '];
const text = (n: number, from = PIECES) => Array.from({ length: rnd(n) }, () => from[rnd(from.length)]).join('');
function randomChange(s: string) {
  const n = codePoints(s);
  const at = rnd(n + 1);
  return textChange(n, at, rnd(Math.min(4, n - at) + 1), text(4));
}

describe('diffTexts', () => {
  it('makes b of a, whatever they are', () => {
    for (let i = 0; i < 3000; i++) {
      const a = text(30);
      const b = i % 3 ? applyOp(randomChange(a), a) : text(30);
      expect(applyOp(diffTexts(a, b), a)).toBe(b);
    }
  });

  it('leaves the lines nobody changed alone', () => {
    const a = 'one\ntwo\nthree\nfour\nfive\n';
    const b = 'one\nTWO\nthree\nfour\nfive!\n';
    expect(changeSize(diffTexts(a, b))).toBeLessThanOrEqual(7);
  });

  it('two large texts that have nothing in common are one replacement', () => {
    const a = Array.from({ length: 3000 }, (_, i) => `a${i}\n`).join('');
    const b = Array.from({ length: 3000 }, (_, i) => `b${i}\n`).join('');
    expect(applyOp(diffTexts(a, b), a)).toBe(b);
  });
});

describe('the editor’s view of a text', () => {
  it('shows one line end, and knows which one the file has', () => {
    expect(viewOf('a\r\nb\rc\nd')).toBe('a\nb\nc\nd');
    expect(lineEndOf('a\r\nb\r\nc\n')).toBe('\r\n');
    expect(lineEndOf('a\nb\n')).toBe('\n');
    expect(textAt('a\r\nb', 2)).toBe(3);
  });

  it('what is typed goes into the file with its own line end, and no other line changes', () => {
    const file = 'one\r\ntwo\r\nthree\r\n';
    const op = changeOfEdits(file, [{ at: 7, del: 0, ins: '!\nnew' }]);
    expect(applyOp(op, file)).toBe('one\r\ntwo!\r\nnew\r\nthree\r\n');
  });

  it('an edit in the view and the change of the file say the same', () => {
    for (let i = 0; i < 3000; i++) {
      const file = text(20);
      const view = viewOf(file);
      const [e] = editBetween(view, applyOp(randomChange(view), view).replace(/\r\n?/g, '\n'));
      if (!e) continue;
      const next = applyOp(changeOfEdits(file, [e]), file);
      // A lone CR kept beside a new line feed is one line end from then on.
      if (/\r(?!\n)/.test(file)) continue;
      expect(viewOf(next)).toBe(applyEdits(view, [e]));
    }
  });

  it('several edits at once (a replace-all, two cursors)', () => {
    const file = 'x\r\nx\r\nx';
    const op = changeOfEdits(file, [{ at: 4, del: 1, ins: 'yy' }, { at: 0, del: 1, ins: 'yy' }]);
    expect(applyOp(op, file)).toBe('yy\r\nx\r\nyy');
  });

  it('a change made elsewhere is the same edit in the view, a CR LF never cut in two', () => {
    for (let i = 0; i < 6000; i++) {
      const file = text(20);
      const { edits, next } = editsOfChange(file, randomChange(file));
      expect(applyEdits(viewOf(file), edits)).toBe(viewOf(next));
    }
  });
});

describe('a change taken back, and one too large to send at once', () => {
  it('inverseOf', () => {
    for (let i = 0; i < 2000; i++) {
      const a = text(20);
      const op = randomChange(a);
      expect(applyOp(inverseOf(op, a), applyOp(op, a))).toBe(a);
    }
  });

  it('splitChange', () => {
    for (let i = 0; i < 2000; i++) {
      const a = text(20);
      const b = text(20);
      const op = diffTexts(a, b);
      let [now, later] = splitChange(op, 3);
      let t = applyOp(now, a);
      for (let turns = 0; later && turns < 100; turns++) {
        [now, later] = splitChange(later, 3);
        t = applyOp(now, t);
      }
      expect(t).toBe(b);
    }
  });
});
