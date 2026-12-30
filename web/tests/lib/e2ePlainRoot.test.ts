// filex #630 - which encrypted folder lets a file go to an app in the clear
// (FileExplorer e2ePlainRootOf), and above all what happens when the folder
// gets a new key while an app has one of its files open: that app stays, for
// that file only, until the new password is typed. FileExplorer is not mounted
// in unit tests, so the function itself is taken out of its source and run.
import { beforeEach, describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import ts from 'typescript';

const src = readFileSync(resolve(__dirname, '../../../packages/core/src/FileExplorer.vue'), 'utf8');
const from = src.indexOf('function e2ePlainRootOf');
const code = ts.transpileModule(src.slice(from, src.indexOf('\n}\n', from) + 3), {
  compilerOptions: { target: ts.ScriptTarget.ES2022 },
}).outputText;

type Row = { type: string; path: string; encrypted?: string; e2e_root?: string; vault?: boolean; fxe?: boolean };

const ROOT = 'docs://Kasa';
const doc: Row = { type: 'file', path: `${ROOT}/rapor.docx`, encrypted: 'folder', e2e_root: ROOT };

const ring = new Map<string, string>();
const old = new Map<string, string>();
const showPreview = { value: false };
const previewTarget = { value: null as Row | null };
const capabilities = { value: { apps_e2e_plaintext: true } };

const rootOf = new Function(
  'e2eRingVer', 'isFxeRow', 'capabilitiesData', 'vault', 'vaultAppRootOf', 'e2eActive', 'e2eRoot',
  'e2eNames', 'showPreview', 'previewTarget', 'e2eOldKeys', 'e2eRing',
  `${code}\nreturn e2ePlainRootOf;`,
)(
  { value: 0 },
  (n: Row) => n.fxe === true,
  capabilities,
  { isVaultRow: (n: Row) => n.vault === true },
  () => 'the vault',
  { value: false },
  { value: null },
  { rootOf: (path: string, hint: string | null) => (hint && path.startsWith(`${hint}/`) ? hint : null) },
  showPreview,
  previewTarget,
  old,
  ring,
) as (n: Row | null) => string | null;

function openInApp(n: Row | null) {
  showPreview.value = n !== null;
  previewTarget.value = n;
}

/** What FileExplorer does when the folder's key changed elsewhere. */
function newKey() {
  old.set(ROOT, ring.get(ROOT)!);
  ring.delete(ROOT);
}

beforeEach(() => {
  ring.clear();
  old.clear();
  ring.set(ROOT, 'key');
  openInApp(null);
  capabilities.value = { apps_e2e_plaintext: true };
});

describe('e2ePlainRootOf', () => {
  it('is the folder, while it is unlocked here', () => {
    expect(rootOf(doc)).toBe(ROOT);
    ring.clear();
    expect(rootOf(doc)).toBeNull();
  });

  it('stays the folder for the file an app has open when the folder gets a new key', () => {
    openInApp(doc);
    newKey();
    expect(rootOf(doc)).toBe(ROOT);
    expect(rootOf({ ...doc }), 'the same file from a fresh listing').toBe(ROOT);
  });

  it('is nothing for every other file of that folder', () => {
    openInApp(doc);
    newKey();
    expect(rootOf({ ...doc, path: `${ROOT}/butce.xlsx` })).toBeNull();
  });

  it('ends when the file is closed, the old key kept or not', () => {
    openInApp(doc);
    newKey();
    showPreview.value = false; // previewTarget still names it
    expect(rootOf(doc)).toBeNull();
  });

  it('ends when the old key is dropped: the folder was locked', () => {
    openInApp(doc);
    newKey();
    old.delete(ROOT);
    expect(rootOf(doc)).toBeNull();
  });

  it("is not opened by another folder's old key", () => {
    openInApp(doc);
    ring.clear();
    old.set('docs://Baska', 'key');
    expect(rootOf(doc)).toBeNull();
  });

  it('an old key does not go around the other rules', () => {
    openInApp(doc);
    newKey();
    capabilities.value = { apps_e2e_plaintext: false };
    expect(rootOf(doc)).toBeNull();
    capabilities.value = { apps_e2e_plaintext: true };
    expect(rootOf({ ...doc, fxe: true })).toBeNull();
    expect(rootOf({ ...doc, type: 'dir' })).toBeNull();
    expect(rootOf(null)).toBeNull();
  });
});
