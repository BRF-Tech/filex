// A dropped folder tree counts as one batch (task #384, the #144 follow-up).
//
// ⚠ The report: dropping a folder of 40 files in 4 folders read "File 3 of 10",
// then started over at "File 1 of 10" for the next folder, three times - the
// tree goes folder by folder (lib/dropUpload), each folder through its own
// uploadFiles call, and each call counted only its own files. The time left
// knew nothing of the folders still to come either. The tree is one batch
// (lib/uploadBatch), made once from every file in it.
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { backlogOf, createUploadBatch, takeFromBatch } from '@brftech/filex-core/src/lib/uploadBatch';
import { uploadDroppedTree, type DroppedTree } from '@brftech/filex-core/src/lib/dropUpload';

const REPO = resolve(__dirname, '../../..');

const file = (name: string, bytes = 10) => new File(['x'.repeat(bytes)], name);

/** "File n of m" as the operations center reads the backlog. */
function fileNofM(batches: Parameters<typeof backlogOf>[0]): string {
  const b = backlogOf(batches);
  return `${b.files - b.count} of ${b.files}`;
}

describe('lib/uploadBatch', () => {
  it('counts what has not started, and how many it was made of', () => {
    const [a, b, c] = [file('a', 100), file('b', 200), file('c', 300)];
    const batch = createUploadBatch([a, b, c]);
    expect(backlogOf([batch])).toEqual({ count: 3, bytes: 600, files: 3 });
    takeFromBatch(batch, a);
    expect(backlogOf([batch])).toEqual({ count: 2, bytes: 500, files: 3 });
    takeFromBatch(batch, a);
    takeFromBatch(batch, undefined);
    expect(backlogOf([batch]).count, 'taking one twice is harmless').toBe(2);
  });

  it('adds up every running batch', () => {
    const one = createUploadBatch([file('a'), file('b')]);
    const two = createUploadBatch([file('c')]);
    expect(backlogOf([one, two])).toEqual({ count: 3, bytes: 30, files: 3 });
  });
});

describe('a dropped tree', () => {
  function tree(): DroppedTree {
    const files = [
      { file: file('kapak.jpg'), dir: '' },
      { file: file('1.jpg'), dir: 'gün1' },
      { file: file('2.jpg'), dir: 'gün1' },
      { file: file('3.jpg'), dir: 'gün2' },
      { file: file('4.jpg'), dir: 'gün2' },
      { file: file('5.jpg'), dir: 'gün2/akşam' },
    ];
    return { files, dirs: ['gün1', 'gün2', 'gün2/akşam'], unreadable: [] } as unknown as DroppedTree;
  }

  it('counts on across its folders: one "of 6", never starting over', async () => {
    const t = tree();
    const batch = createUploadBatch(t.files.map((f) => f.file));
    const said: string[] = [];
    await uploadDroppedTree(t, 'main://', {
      mkdir: async (at, name) => `${at}${name}/`,
      // What uploadFiles does with a batch it is handed: each file leaves it
      // as it starts.
      upload: async (files) => {
        for (const f of files) {
          takeFromBatch(batch, f);
          said.push(fileNofM([batch]));
        }
      },
      failed: () => {},
    });
    expect(said).toEqual(['1 of 6', '2 of 6', '3 of 6', '4 of 6', '5 of 6', '6 of 6']);
  });

  it('stops counting the files under a folder that could not be made', async () => {
    const t = tree();
    const batch = createUploadBatch(t.files.map((f) => f.file));
    const skipped: string[] = [];
    await uploadDroppedTree(t, 'main://', {
      mkdir: async (at, name) => {
        if (name === 'gün2') throw new Error('refused');
        return `${at}${name}/`;
      },
      upload: async (files) => {
        for (const f of files) takeFromBatch(batch, f);
      },
      failed: () => {},
      skipped: (files) => {
        for (const f of files) {
          skipped.push(f.name);
          takeFromBatch(batch, f);
        }
      },
    });
    expect(skipped.sort()).toEqual(['3.jpg', '4.jpg', '5.jpg']);
    expect(backlogOf([batch]).count, 'nothing left counted as still to come').toBe(0);
  });

  it('is how the explorer uploads a tree', () => {
    const src = readFileSync(resolve(REPO, 'packages/core/src/FileExplorer.vue'), 'utf8');
    const drop = src.match(/async function uploadDrop\([\s\S]*?\n\}/)?.[0] ?? '';
    expect(drop).toMatch(/createUploadBatch\(tree\.files\.map/);
    expect(drop).toMatch(/uploadFiles\(files, at, \{ reload: false, batch, into: places\.get\(at\) \}\)/);
    expect(drop).toMatch(/skipped: settle/);
    const upload = src.match(/async function uploadFiles\([\s\S]*?\n\}/)?.[0] ?? '';
    expect(upload).toMatch(/opts\.batch \?\? createUploadBatch\(list\)/);
    expect(upload).toMatch(/takeFromBatch\(waiting, own \? f : handed\.shift\(\)\)/);
  });
});
