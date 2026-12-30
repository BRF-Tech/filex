// Encrypted folders a filex DRIVE saved into (backend/internal/e2eview), opened
// by the BROWSER code. The other direction, folders the browser wrote read by
// the drive, is view_test.go's TestReadsTheFoldersTheBrowserWrote.
//
// backend/internal/e2eview/testdata/folders-view/ was written through a real
// server by TestViewFixtures_Write (FILEX_WRITE_E2E_FIXTURES=1):
//
//   view-new          a folder Go made, every file of the drive's
//   v2-0.47.0         a folder the browser made, saved into since
//   v3-rekey-pending  the same, with a password change under way: what the
//                     drive saves is under the new folder key
//   view-names        a folder Go made whose names are encrypted
//   v3-names          one the browser made; both with items the drive renamed
//                     and moved, and long names
//
// FILEX_E2E_VIEW_OUT names a freshly written set to try instead.

import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

import { describe, expect, it } from 'vitest';

import {
  E2E_MARKER_NAME,
  decryptFileAny,
  hasMagic,
  markerHasNames,
  parseMarker,
  unlockNameKey,
  unlockPrevious,
  unlockWithPassword,
  unlockWithRecoveryKey,
} from '../../../packages/core/src/lib/e2ecrypto';
import { decryptStoredName, effectiveDirId } from '../../../packages/core/src/lib/e2enames';

const ROOT = process.env.FILEX_E2E_VIEW_OUT || path.resolve(__dirname, '../../../backend/internal/e2eview/testdata/folders-view');

interface Case {
  password: string;
  recovery_key: string;
  tree: Record<string, string>;
}

const sha = (b: Uint8Array) => createHash('sha256').update(b).digest('hex');

describe('encrypted folders a drive saved into, read by the browser', () => {
  const { cases } = JSON.parse(fs.readFileSync(path.join(ROOT, 'secrets.json'), 'utf8')) as { cases: Record<string, Case> };

  it('holds every case', () => {
    expect(Object.keys(cases).sort()).toEqual(['v2-0.47.0', 'v3-names', 'v3-rekey-pending', 'view-names', 'view-new']);
  });

  it.each(Object.entries(cases))(
    '%s opens by password and by recovery key',
    async (name, c) => {
      const dir = path.join(ROOT, 'folders', name);
      const marker = parseMarker(fs.readFileSync(path.join(dir, E2E_MARKER_NAME), 'utf8'))!;
      expect(marker).not.toBeNull();
      for (const fmk of [await unlockWithPassword(marker, c.password), await unlockWithRecoveryKey(marker, c.recovery_key)]) {
        expect(fmk).not.toBeNull();
        const previous = await unlockPrevious(marker, fmk!);
        const nk = markerHasNames(marker) ? await unlockNameKey(marker, fmk!) : null;
        expect(nk !== null).toBe(name.endsWith('-names'));
        const tree: Record<string, string> = {};
        const walk = async (abs: string, rel: string, id: Uint8Array | null) => {
          for (const ent of fs.readdirSync(abs, { withFileTypes: true })) {
            if (ent.name === E2E_MARKER_NAME) continue;
            const at = path.join(abs, ent.name);
            let shown = ent.name;
            if (nk && id) {
              const got = await decryptStoredName(nk, ent.name, id, async (side) => {
                const p = path.join(abs, side);
                return fs.existsSync(p) ? fs.readFileSync(p, 'utf8') : null;
              });
              if (got.state === 'sidecar') continue;
              expect(got.state, rel + ent.name).toBe('enc');
              shown = got.name!;
            }
            if (ent.isDirectory()) {
              tree[`${rel}${shown}/`] = 'dir';
              await walk(at, `${rel}${shown}/`, nk && id ? await effectiveDirId(nk, id, ent.name) : null);
              continue;
            }
            const data = new Uint8Array(fs.readFileSync(at));
            expect(hasMagic(data), rel + ent.name).toBe(true);
            tree[rel + shown] = sha(new Uint8Array(await decryptFileAny(fmk!, previous, data.buffer as ArrayBuffer)));
          }
        };
        await walk(dir, '', nk?.rootId ?? null);
        expect(tree).toEqual(c.tree);
      }
    },
    120_000,
  );
});
