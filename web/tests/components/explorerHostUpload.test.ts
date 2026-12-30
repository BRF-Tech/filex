// Task #555: every upload a person starts in the explorer asks the host first
// (`config.startUpload`).
//
// The explorer is not mounted here (14,000 lines and its own server); what is
// checked is the wiring on the source the build ships. What the hook is told
// and what its report draws is in tests/lib/hostUpload.test.ts, and the whole
// of it in a browser in e2e/tests/555-host-upload.spec.ts.
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';

const root = path.resolve(__dirname, '../../..');
const read = (p: string) => readFileSync(path.join(root, p), 'utf8');
const fe = read('packages/core/src/FileExplorer.vue');
const body = (from: string) => {
  const at = fe.indexOf(from);
  expect(at, from).toBeGreaterThan(-1);
  return fe.slice(at, fe.indexOf('\n}\n', at));
};

describe('one door for every upload', () => {
  it('Upload asks before the browser’s picker opens, in the same click', () => {
    const fn = body('function triggerUpload() {');
    expect(fn).toContain('hostTakesUpload({ path: qualify(currentPath.value), files: null, folders: [] })');
    expect(fn.indexOf('hostTakesUpload(')).toBeLessThan(fn.indexOf('fileInputEl.value?.click()'));
    expect(fn).not.toContain('await');
    // Nothing can be asked inside the click, so over search results it waits
    // for the files.
    expect(fn).toContain('folderKindKnown && hostTakesUpload(');
    expect(fe).toContain('folderKindKnown = !searchQuery.value && resp.e2e_unknown !== true;');
    // A folder that could not be opened leaves the one before it as the
    // target, and its kind is not known any more.
    const dead = fe.slice(fe.indexOf('notFoundPath.value = String(requested);'));
    expect(dead.slice(0, dead.indexOf('return;'))).toContain('folderKindKnown = false;');
    // The only way to the browser's picker.
    expect(fe.split('fileInputEl.value?.click()')).toHaveLength(2);
  });

  it('files picked in the browser’s picker ask again, with the files', () => {
    const fn = body('async function onFilePicked(ev: Event) {');
    // The folder itself is asked about first: search results do not say what
    // kind of folder is open.
    const place = fn.indexOf('const hostPlace = hostUploadPlace();');
    expect(place).toBeGreaterThan(-1);
    expect(place).toBeLessThan(fn.indexOf('await '));
    expect(fn.indexOf('!(await treeReachesEncrypted(target, [], api.index))')).toBeLessThan(fn.indexOf('hostTakesUpload('));
    expect(fn.indexOf('hostTakesUpload(')).toBeGreaterThan(-1);
    expect(fn.indexOf('hostTakesUpload(')).toBeLessThan(fn.indexOf('uploadFiles(list, target)'));
  });

  it('a drop asks with its folders, before anything is made or sent', () => {
    const fn = body('async function uploadDrop(sources: DropSource[], target: string, dropped: File[] = []) {');
    const asks = fn.indexOf('hostTakesUpload(upload, hostPlace)');
    expect(asks).toBeGreaterThan(-1);
    expect(asks).toBeLessThan(fn.indexOf('uploadTree('));
    expect(fn, 'nothing is made or sent but through uploadTree').not.toMatch(/uploadFiles\(|uploadDroppedTree\(|createFolderAt\(/);
    // Dropped into an encrypted folder the person has since left: still not
    // the host's.
    // Every folder of the tree, asked of the server: lib/uploadDestination.
    expect(fn).toMatch(/!onScreen\?\.root && hostPlace\.open/);
    expect(fn).toMatch(/!\(await treeReachesEncrypted\(target, tree\.dirs, api\.index\)\) && hostTakesUpload\(upload, hostPlace\)/);
    // What is true of the folder is read before anything is awaited: by the
    // time a large tree is read, the trash or the drives root may be open.
    const place = fn.indexOf('const hostPlace = hostUploadPlace();');
    expect(place).toBeGreaterThan(-1);
    expect(place).toBeLessThan(fn.indexOf('await '));
  });

  it('never a folder in an encrypted folder or a vault: the host would send plaintext', () => {
    const fn = body('function hostTakesUpload(upload: ExplorerUpload, place = hostUploadPlace()): boolean {');
    const refuses = fn.indexOf('if (!place.open) return false;');
    expect(refuses).toBeGreaterThan(-1);
    expect(refuses).toBeLessThan(fn.indexOf('hostUploads.offer(props.config.startUpload, upload, place.encrypted)'));
    const place = body('function hostUploadPlace() {');
    expect(place).toContain('open: emptyCanUpload.value && !e2eActive.value');
    // The vaults, the open encrypted folders and the ones the listing marks;
    // what is done with the answer is tests/lib/hostUpload.test.ts.
    for (const known of ['vault.rootOf(wire)', 'seenEncrypted.holds(wire)', 'e2eNames.rootOf(wire)', 'marked.some(']) expect(place).toContain(known);
  });

  it('files the host hands the explorer do not ask it again', () => {
    expect(body('async function uploadFilesFromHost(')).not.toContain('hostTakesUpload');
    expect(body('async function uploadFiles(')).not.toContain('hostTakesUpload');
    // `sendFiles`, and the upload it shares with a drop: measured on the
    // mounted explorer in explorerSendFiles.test.ts.
    expect(body('async function sendFilesFromHost(')).not.toContain('hostTakesUpload');
    expect(body('async function uploadTree(')).not.toContain('hostTakesUpload');
  });
});

describe('the element and React', () => {
  it('export the types a shell types it with', () => {
    for (const p of ['core', 'react', 'webcomponent']) {
      const src = read(`packages/${p}/src/index.ts`);
      for (const t of ['ExplorerUpload', 'ExplorerUploadFile', 'HostUploadFile', 'HostUploadReport', 'StartUploadHook']) {
        expect(src, `${p}: ${t}`).toMatch(new RegExp(`\\b${t}\\b`));
      }
    }
  });
});
