// The page of one document (/files/edit, views/Editor.vue) on a file of an
// end-to-end encrypted folder: what it learns before it reads a byte, the
// password, and what is left when the page goes.
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { defineComponent, h, ref, type Ref } from 'vue';
import { mount, type VueWrapper } from '@vue/test-utils';

import { useE2eDocument, type E2eDocument } from '../../../packages/core/src/composables/useE2eDocument';
import { createEncryptedFolder, encryptFile, type E2eMarker } from '../../../packages/core/src/lib/e2ecrypto';
import { encryptName } from '../../../packages/core/src/lib/e2enames';
import { documentPageUrl } from '../../../packages/core/src/lib/documentPage';

const PW = 'correct horse battery';
const TEXT = 'gizli rapor';
const bytes = (s: string) => new TextEncoder().encode(s);

interface Folder {
  marker: E2eMarker;
  /** What the server calls the file. */
  stored: string;
  file: ArrayBuffer;
}
let level1: Folder;
let level2: Folder;

async function folder(names: boolean): Promise<Folder> {
  const made = await createEncryptedFolder(PW, { encryptNames: names });
  let stored = 'rapor.docx';
  if (names) {
    const nk = made.names!;
    stored = (await encryptName(nk, 'rapor.docx', nk.rootId)).stored;
  }
  return { marker: made.marker, stored, file: await encryptFile(made.fmk, bytes(TEXT).buffer as ArrayBuffer) };
}

beforeAll(async () => {
  level1 = await folder(false);
  level2 = await folder(true);
}, 60_000);

const mounted: VueWrapper[] = [];
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
  vi.restoreAllMocks();
});

const asked: string[] = [];
function apiOf(f: Folder, answer?: Record<string, unknown>) {
  asked.length = 0;
  return {
    fileRow: async (path: string) => {
      asked.push(path);
      return {
        adapter: 'docs',
        storages: ['docs'],
        dirname: 'docs://Kasa',
        read_only: false,
        e2e_root: 'docs://Kasa',
        files: [{ path, basename: f.stored, type: 'file', extension: 'docx', size: 9, last_modified: 1, encrypted: 'folder' }],
        ...answer,
      } as never;
    },
    fetchBlob: async (path: string) => {
      asked.push(path);
      return { blob: new Blob([JSON.stringify(f.marker)]), url: 'blob:marker' };
    },
    fetchArrayBuffer: async (path: string) => {
      asked.push(path);
      return f.file.slice(0);
    },
  };
}

function page(api: ReturnType<typeof apiOf>, path: string): { doc: E2eDocument; path: Ref<string>; w: VueWrapper } {
  let doc!: E2eDocument;
  const at = ref(path);
  const w = mount(
    defineComponent({
      setup() {
        doc = useE2eDocument({ api, path: () => at.value, t: (k, v) => (v ? `${k} ${JSON.stringify(v)}` : k) });
        return () => h('i');
      },
    }),
  );
  mounted.push(w);
  return { doc, path: at, w };
}
const until = (f: () => boolean) => vi.waitFor(() => expect(f()).toBe(true), { timeout: 20_000, interval: 5 });
const read = async (doc: E2eDocument, f: Folder, path: string) =>
  doc.door.open(path, new Blob([f.file]).stream() as ReadableStream<Uint8Array>);

describe('useE2eDocument', () => {
  it('a plain file, one that is not there and an answer that failed change nothing', async () => {
    for (const api of [
      apiOf(level1, { e2e_root: undefined }),
      apiOf(level1, { files: [] }),
      { ...apiOf(level1), fileRow: () => Promise.reject(new Error('403')) },
    ]) {
      const { doc } = page(api as never, 'docs://a.docx');
      expect(doc.state.value).toBe('asking');
      await until(() => doc.state.value === 'plain');
      expect(doc.node.value).toBeNull();
    }
  });

  it('asks for the password, refuses a wrong one, and hands the app the file with the right one', async () => {
    const path = 'docs://Kasa/rapor.docx';
    const { doc } = page(apiOf(level1), path);
    await until(() => doc.state.value === 'locked');
    expect(await read(doc, level1, path), 'locked: nothing is decrypted').toBeNull();
    expect(asked, 'the file itself was not read').toEqual([path]);

    await doc.unlock('not the password');
    expect(doc.state.value).toBe('locked');
    expect(doc.error.value).toBe('e2e.unlock.wrong');

    await doc.unlock(PW);
    expect(doc.state.value).toBe('open');
    expect(doc.error.value).toBe('');
    expect(doc.nameHidden.value).toBe(false);
    expect(new TextDecoder().decode((await read(doc, level1, path))!)).toBe(TEXT);
    expect(doc.door.folderKeys!(path), 'an editing session is sealed with the folder key').not.toBeNull();
    expect(doc.door.folderKeys!('docs://Other/a.docx'), 'no other folder').toBeNull();
  });

  it('level 2: the address has the stored name, the page the real one', async () => {
    const path = `docs://Kasa/${level2.stored}`;
    const { doc } = page(apiOf(level2), path);
    await until(() => doc.state.value === 'locked');
    await doc.unlock(PW);
    expect(doc.node.value).toMatchObject({ basename: 'rapor.docx', extension: 'docx', e2e_stored: level2.stored });
    expect(doc.nameHidden.value).toBe(true);
    expect(asked.join(' '), 'no request named it').not.toContain('rapor');

    const url = documentPageUrl('/drive/files/edit', doc.node.value!, { mode: 'edit', type: 'docx', app: 'office/editor' });
    expect(url).toBe(`/drive/files/edit?path=${encodeURIComponent(path)}&mode=edit`);
  });

  it('decrypts a copy for filex’s own viewer, and a lock takes it and the keys', async () => {
    const path = 'docs://Kasa/rapor.docx';
    const made = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:copy');
    const gone = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);
    const { doc, w } = page(apiOf(level1), path);
    await until(() => doc.state.value === 'locked');
    await doc.unlock(PW);
    expect(doc.viewUrl(path, 'raw')).toBe('raw');
    await doc.openCopy();
    expect(doc.copyReady.value).toBe(true);
    expect(doc.viewUrl(path, 'raw')).toBe('blob:copy');
    expect(await (made.mock.calls[0]![0] as Blob).text()).toBe(TEXT);

    const aside = new Event('pagehide') as Event & { persisted: boolean };
    Object.defineProperty(aside, 'persisted', { value: true });
    window.dispatchEvent(aside);
    expect(doc.state.value, 'put aside for Back: locked').toBe('locked');
    expect(gone).toHaveBeenCalledWith('blob:copy');
    expect(doc.door.folderKeys!(path)).toBeNull();

    await doc.unlock(PW);
    expect(doc.door.folderKeys!(path)).not.toBeNull();
    w.unmount();
    mounted.pop();
    expect(doc.door.folderKeys!(path), 'closed: the key is gone').toBeNull();
  });

  it('another document in the same page starts locked', async () => {
    const { doc, path } = page(apiOf(level1), 'docs://Kasa/rapor.docx');
    await until(() => doc.state.value === 'locked');
    await doc.unlock(PW);
    path.value = 'docs://Kasa/ikinci.docx';
    await until(() => doc.state.value === 'locked');
    expect(doc.node.value?.path).toBe('docs://Kasa/ikinci.docx');
    expect(doc.door.folderKeys!('docs://Kasa/rapor.docx'), 'the first one’s key is gone').toBeNull();
  });

  it('a vault’s file and a `.fxe` are opened in their folder', async () => {
    const vault = page(apiOf(level1, { files: [], e2e_root: 'docs://Kasa', e2e_vault_root: 'docs://Kasa' }), 'docs://Kasa/alt/a.docx').doc;
    await until(() => vault.state.value === 'elsewhere');
    expect(vault.root.value).toBe('docs://Kasa');
    const fxe = page(
      apiOf(level1, { e2e_root: undefined, files: [{ path: 'docs://x/a.pdf.fxe', basename: 'a.pdf.fxe', type: 'file', encrypted: 'file' }] }),
      'docs://x/a.pdf.fxe',
    ).doc;
    await until(() => fxe.state.value === 'elsewhere');
    expect(fxe.root.value).toBe('docs://x');
  });
});
