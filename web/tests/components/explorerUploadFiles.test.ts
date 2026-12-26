// Task #455: `uploadFiles(files, path?)` on the explorer's exposed API.
//
// Red before: there was no such door. The phone app's proof of concept handed
// shared files to `<filex-explorer>` as a synthetic drop on its root (core
// lib/dropUpload takeDrop), and the desktop app's planned "Send to filex"
// (task #241) would have needed the same trick.
//
// The explorer is not mounted here (14,000 lines and its own server); what is
// checked is the wiring that decides where the files go and through which
// upload, on the source the build ships.
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';

import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';

const root = path.resolve(__dirname, '../../..');
const read = (p: string) => readFileSync(path.join(root, p), 'utf8');
const fe = read('packages/core/src/FileExplorer.vue');
const body = (name: string) => fe.match(new RegExp(`async function ${name}\\([\\s\\S]*?\\n\\}`))?.[0] ?? '';
/** The door, and the question about the folder (shared with `sendFiles`). */
const door = body('uploadFilesFromHost');
const fn = body('placeForUpload');

describe('the exposed upload', () => {
  it('is on the explorer and on the web component element', () => {
    expect(fe).toMatch(/defineExpose\(\{[\s\S]*uploadFiles: uploadFilesFromHost,[\s\S]*\}\);/);
    const wc = read('packages/webcomponent/src/index.ts');
    const exposed = wc.slice(wc.indexOf('    expose({'), wc.indexOf('    });', wc.indexOf('    expose({')));
    expect(exposed).toMatch(/uploadFiles: async \(files[^)]*, path\?: string\) =>\s*\(await ready\(\)\)\.uploadFiles\?\.\(files, path\) \?\? false/);
  });

  it('waits for the first folder, then asks the folder the files go into', () => {
    // What it answers is measured on the mounted explorer (explorerSendFiles).
    expect(door.indexOf('await firstLoad;')).toBeGreaterThan(-1);
    expect(door.indexOf('await firstLoad;')).toBeLessThan(door.indexOf('await placeForUpload('));
    expect(fn, 'nothing is read from the folder on screen').not.toMatch(/currentPath|emptyCanUpload|e2eLocked|e2eRoot\.value|dirPerm/);
    // A locked vault refuses before a byte is sent.
    expect(fn).toMatch(/if \(!vault\.isOpen\(vaultRoot\)\) return locked;/);
  });

  it('goes through the explorer’s own upload, not a drop', () => {
    expect(door).not.toMatch(/takeDrop|uploadDrop|DataTransfer/);
    expect(door).toContain('await uploadFiles(list, place.path, { into: place.into });');
  });

  it('says why it sent nothing, in both catalogues', () => {
    expect(fn).toContain("t('upload.no_folder')");
    expect(fn).toContain("t('toast.read_only_here')");
    expect(en['upload.no_folder']).toBe('Open a folder to upload into.');
    expect(tr['upload.no_folder']).toMatch(/[ıİşŞğĞüÜöÖçÇ]/);
  });
});
