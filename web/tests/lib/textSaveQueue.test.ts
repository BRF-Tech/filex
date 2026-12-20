// GitHub #190: the one line the text editors' saves go through.
import { describe, expect, it } from 'vitest';
import { createSaveQueue } from '@brftech/filex-core/src/lib/textSaveQueue';

interface Job {
  doc: string;
  text: string;
}

/** A send that waits until the test lets it answer. */
function held() {
  const sent: Job[] = [];
  const answers: Array<() => void> = [];
  const send = (j: Job) =>
    new Promise<void>((resolve) => {
      sent.push(j);
      answers.push(resolve);
    });
  const answer = async () => {
    answers.shift()?.();
    for (let i = 0; i < 4; i++) await Promise.resolve();
  };
  return { sent, send, answer };
}

describe('createSaveQueue', () => {
  it('sends one at a time, and a burst for one document as its newest text, once', async () => {
    const h = held();
    const q = createSaveQueue<Job>((j) => j.doc, h.send);
    const done = [
      q.push({ doc: 'a', text: '1' }),
      q.push({ doc: 'a', text: '2' }),
      q.push({ doc: 'a', text: '3' }),
    ];
    expect(h.sent.map((j) => j.text)).toEqual(['1']);
    expect(q.busy()).toBe(true);
    await h.answer();
    expect(h.sent.map((j) => j.text)).toEqual(['1', '3']);
    await h.answer();
    await Promise.all(done);
    expect(q.busy()).toBe(false);
    expect(h.sent.map((j) => j.text)).toEqual(['1', '3']);
  });

  it("another document's save keeps its place and is never merged away", async () => {
    const h = held();
    const q = createSaveQueue<Job>((j) => j.doc, h.send);
    void q.push({ doc: 'a', text: 'a1' });
    void q.push({ doc: 'b', text: 'b1' });
    void q.push({ doc: 'a', text: 'a2' });
    void q.push({ doc: 'b', text: 'b2' });
    for (let i = 0; i < 3; i++) await h.answer();
    expect(h.sent.map((j) => j.text)).toEqual(['a1', 'b2', 'a2']);
  });

  it('merges as told, and a failed send does not stop the line', async () => {
    const sent: Job[] = [];
    const q = createSaveQueue<Job & { force?: boolean }>(
      (j) => j.doc,
      async (j) => {
        sent.push(j);
        if (j.text === 'boom') throw new Error('refused');
      },
      (w, n) => ({ ...n, force: w.force || n.force }),
    );
    void q.push({ doc: 'a', text: 'boom' });
    void q.push({ doc: 'a', text: 'x', force: true });
    void q.push({ doc: 'a', text: 'y' });
    await q.idle();
    expect(sent).toEqual([{ doc: 'a', text: 'boom' }, { doc: 'a', text: 'y', force: true }]);
    expect(q.busy()).toBe(false);
  });

  it('idle() answers at once when nothing is on its way', async () => {
    const q = createSaveQueue<Job>((j) => j.doc, async () => undefined);
    await expect(q.idle()).resolves.toBeUndefined();
  });
});
