// The probe app of the suites that open documents (openwith-e2e, drive-e2e).
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

import { REPO } from './harness.mjs';
import { packInterfaceApp } from '../../../e2e/shots/board-app/pack.mjs';
// ⚠ TypeScript, imported: run with --experimental-strip-types, so the office
// list is the app's own, not a copy.
import { OFFICE_EXTENSIONS } from '../../src/openwith.ts';

// ── the probe app: what the server's apps open (src/app-kinds.ts) ──
export const PROBE = 'openwith-probe';
export const PROBE_KINDS = [...OFFICE_EXTENSIONS, 'fxprobe'];

/**
 * Installs an interface-only app named openwith-probe whose viewer opens the
 * office documents and `.fxprobe` - the example office app's own interface
 * (e2e/shots/office-app), with a manifest of this suite's: a server without
 * a Document Server then opens every document this suite double-clicks, and
 * `.fxprobe` is a kind only an app opens. The install is the wizard's: a dry
 * run, then the review's permissions granted.
 */
export async function installProbeApp(api) {
  await removeProbeApp(api);
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-ow-probe-'));
  const { zip, manifest } = packInterfaceApp(path.join(REPO, 'e2e', 'shots', 'office-app'), work);
  const reasons = {
    'files:read': { en: 'To open the document you choose.', tr: 'Seçtiğiniz belgeyi açmak için.' },
    'files:write': { en: 'To save the document.', tr: 'Belgeyi kaydetmek için.' },
    ui: { en: 'The document is drawn by the app\'s own page.', tr: 'Belgeyi uygulamanın kendi sayfası çizer.' },
  };
  for (const k of PROBE_KINDS) reasons[`ui-viewer:.${k}`] = { en: `So that .${k} files open in it.`, tr: `.${k} dosyaları onda açılsın diye.` };
  const probe = {
    ...manifest,
    name: PROBE,
    label: { en: 'Open-with probe', tr: 'Birlikte aç sınaması' },
    description: { en: 'The desktop "Open with filex" suite\'s app.', tr: 'Masaüstü "filex ile aç" sınamasının uygulaması.' },
    permissions: ['files:read', 'files:write'],
    permission_reasons: reasons,
    views: [{ ...manifest.views[0], id: 'editor', applies: { ext: PROBE_KINDS } }],
  };
  delete probe.encrypted_folders;
  delete probe.co_edit;
  delete probe.new_documents;
  const form = (grant) => {
    const fd = new FormData();
    fd.append('grant', JSON.stringify({ permissions: grant }));
    fd.append('manifest', new Blob([Buffer.from(JSON.stringify(probe))]), 'filex-app.json');
    fd.append('ui', new Blob([zip]), 'ui.zip');
    return fd;
  };
  const dry = await api('/api/admin/app-plugins?dry_run=1', { method: 'POST', body: form([]) });
  if (!dry.ok) throw new Error(`the probe app's review: ${dry.status} ${(await dry.text()).slice(0, 400)}`);
  const rows = ((await dry.json()).permissions ?? []).map((r) => r.id);
  const res = await api('/api/admin/app-plugins', { method: 'POST', body: form(rows) });
  if (!res.ok) throw new Error(`install the probe app: ${res.status} ${(await res.text()).slice(0, 400)}`);
  return rows;
}

export async function removeProbeApp(api) {
  const list = await api('/api/admin/app-plugins');
  if (!list.ok) return;
  for (const p of (await list.json()).plugins ?? []) {
    if (p.name === PROBE) await api(`/api/admin/app-plugins/${p.id}`, { method: 'DELETE' });
  }
}
