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
const fn = fe.slice(
  fe.indexOf('async function uploadFilesFromHost('),
  fe.indexOf('/** Each running upload batch'),
);

describe('the exposed upload', () => {
  it('is on the explorer and on the web component element', () => {
    expect(fe).toMatch(/defineExpose\(\{[\s\S]*uploadFiles: uploadFilesFromHost,[\s\S]*\}\);/);
    const wc = read('packages/webcomponent/src/index.ts');
    const exposed = wc.slice(wc.indexOf('    expose({'), wc.indexOf('    });', wc.indexOf('    expose({')));
    expect(exposed).toMatch(/uploadFiles: async \(files[^)]*, path\?: string\) =>\s*\(await ready\(\)\)\.uploadFiles\?\.\(files, path\) \?\? false/);
  });

  it('waits for the first folder, and opens the folder it was given before anything else', () => {
    expect(fn.indexOf('await firstLoad;')).toBeGreaterThan(-1);
    expect(fn.indexOf('await firstLoad;')).toBeLessThan(fn.indexOf('await load('));
    // A path that could not be opened sends nothing.
    expect(fn).toMatch(/await load\([\s\S]*?\);\s*if \(notFoundPath\.value \|\| loadError\.value\) return false;/);
  });

  it('asks the rules of the folder on screen, the one the files go into', () => {
    const gate = fn.indexOf('if (!emptyCanUpload.value)');
    const send = fn.indexOf('await uploadFiles(list, target, { into });');
    expect(gate).toBeGreaterThan(fn.indexOf('await load('));
    expect(send).toBeGreaterThan(gate);
    // The target is read once, from the folder on screen after the load.
    expect(fn).toMatch(/const target = qualify\(currentPath\.value\);/);
    // A locked encrypted folder or vault refuses before a byte is sent.
    expect(fn.indexOf("flashToast(t('e2e.upload.locked'))")).toBeLessThan(send);
    expect(fn).toMatch(/vault\.isOpen\(vaultRoot\)/);
    expect(fn).toMatch(/into = await uploadDestinationOf\(target\);/);
    expect(fn).toMatch(/!e2eRing\.has\(into\.root\)/);
  });

  it('goes through the explorer’s own upload, not a drop', () => {
    expect(fn).not.toMatch(/takeDrop|uploadDrop|DataTransfer/);
    expect(fn).toContain('await uploadFiles(list, target, { into });');
  });

  it('says why it sent nothing, in both catalogues', () => {
    expect(fn).toMatch(/t\(atVirtualRoot\.value \? 'upload\.no_folder' : 'toast\.read_only_here'\)/);
    expect(en['upload.no_folder']).toBe('Open a folder to upload into.');
    expect(tr['upload.no_folder']).toMatch(/[ıİşŞğĞüÜöÖçÇ]/);
  });
});
