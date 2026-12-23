// Ship what the viewers' libraries fetch by address as FILES of the package,
// next to its chunks: pdf.js's worker, and what <model-viewer> needs for a
// compressed 3D model (three.js's Draco and Basis Universal decoders, its
// Lottie loader). Left alone, those libraries take them from public CDNs.
//
// The code asks for an address by importing it (`packages/core/src/lib/
// pdfjsLoader.ts`, `modelDecoders.ts`). For pdf.js it writes Vite's own
// `...?url`, which an app build and vitest answer by themselves; Vite's
// LIBRARY mode would inline the 1.3 MB file as a data: URL, which is why this
// exists - the same reason as scripts/vite-fonts-as-files.mjs. three.js is
// <model-viewer>'s dependency, not ours, so its files have names of this
// plugin's (`filex-viewer-file:`).
//
// ⚠ Used by BOTH library builds. `@brftech/filex-core` writes
// `new URL("./pdfWorker-<version>.js", import.meta.url)`, which a bundler that
// takes the package follows. The web component's build compiles core's source and
// takes parts of core's build as well; in library mode it would inline what the
// latter names, so it carries the file on under the same name.
//
// ⚠ A name is `<word>-<version>.<js|wasm>` on purpose: the server hands out
// the web component's files from its root by that shape (backend/internal/api/
// routes.go, `/{chunk}`), and `.js` has a script's content type on every
// static host, which `.mjs` does not - a module worker refuses any other.

import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const core = createRequire(resolve(dirname(fileURLToPath(import.meta.url)), '../packages/core/package.json'));
const versionOf = (dir) => JSON.parse(readFileSync(resolve(dir, 'package.json'), 'utf8')).version.replace(/[^A-Za-z0-9]+/g, '_');
const pdfjsDir = () => dirname(core.resolve('pdfjs-dist/package.json'));
/** The three.js <model-viewer> itself runs on: a decoder and its loader are one version. */
const threeDir = () => resolve(dirname(createRequire(core.resolve('@google/model-viewer/package.json')).resolve('three')), '..');
const jsm = (file) => resolve(threeDir(), 'examples/jsm', file);

/** Lottie's loader and lottie-web as one script: <model-viewer> imports it by
 *  address, where a bare `three` means nothing. */
async function lottieLoader() {
  const { build } = createRequire(core.resolve('vite/package.json'))('esbuild');
  const out = await build({
    entryPoints: [jsm('loaders/LottieLoader.js')],
    bundle: true,
    format: 'esm',
    target: 'es2020',
    minify: true,
    legalComments: 'none',
    logLevel: 'error',
    write: false,
  });
  return out.outputFiles[0].contents;
}

/** What the code imports → the file it becomes. */
const FILES = {
  'pdfjs-dist/legacy/build/pdf.worker.min.mjs?url': {
    name: () => `pdfWorker-${versionOf(pdfjsDir())}.js`,
    source: () => readFileSync(resolve(pdfjsDir(), 'legacy/build/pdf.worker.min.mjs')),
  },
  'filex-viewer-file:draco_wasm_wrapper.js': {
    name: () => `dracoDecoder-${versionOf(threeDir())}.js`,
    source: () => readFileSync(jsm('libs/draco/gltf/draco_wasm_wrapper.js')),
  },
  'filex-viewer-file:draco_decoder.wasm': {
    name: () => `dracoDecoder-${versionOf(threeDir())}.wasm`,
    source: () => readFileSync(jsm('libs/draco/gltf/draco_decoder.wasm')),
  },
  'filex-viewer-file:basis_transcoder.js': {
    name: () => `basisTranscoder-${versionOf(threeDir())}.js`,
    source: () => readFileSync(jsm('libs/basis/basis_transcoder.js')),
  },
  'filex-viewer-file:basis_transcoder.wasm': {
    name: () => `basisTranscoder-${versionOf(threeDir())}.wasm`,
    source: () => readFileSync(jsm('libs/basis/basis_transcoder.wasm')),
  },
  'filex-viewer-file:lottie_loader.js': {
    name: () => `lottieLoader-${versionOf(threeDir())}.js`,
    source: lottieLoader,
  },
};
const VIRTUAL = '\0filex-viewer-file:';
const NAMED = /^(?:pdfWorker|dracoDecoder|basisTranscoder|lottieLoader)-\w+\.(?:js|wasm)$/;
const CARRIED = /new URL\(\s*(["'`])\.\/((?:pdfWorker|dracoDecoder|basisTranscoder|lottieLoader)-\w+\.(?:js|wasm))\1\s*,\s*import\.meta\.url\s*\)\.href/g;

/** The notices of what viewerFiles ships, with the licences' own texts. */
function licences() {
  const mit = readFileSync(resolve(threeDir(), 'LICENSE'), 'utf8').trim();
  const apache = readFileSync(resolve(pdfjsDir(), 'LICENSE'), 'utf8').trim();
  return `Third-party files shipped beside this package's own, unchanged unless noted.

pdfWorker-*.js        pdf.js (https://github.com/mozilla/pdf.js)
                      Copyright Mozilla Foundation. Apache License 2.0
dracoDecoder-*        Draco (https://github.com/google/draco)
                      Copyright The Draco Authors. Apache License 2.0
basisTranscoder-*     Basis Universal (https://github.com/BinomialLLC/basis_universal)
                      Copyright Binomial LLC. Apache License 2.0
lottieLoader-*.js     three.js (https://github.com/mrdoob/three.js), MIT License, and
                      lottie-web (https://github.com/airbnb/lottie-web), MIT License,
                      Copyright (c) 2015 Bodymovin. Bundled and minified.

The Draco and Basis Universal files are the ones three.js distributes.

=== MIT License (three.js; lottie-web under the same terms, with its own copyright line above) ===

${mit}

=== Apache License 2.0 ===

${apache}
`;
}

/** `viewer-licenses.txt` in the build. @returns {import('vite').Plugin} */
export function viewerLicences() {
  return {
    name: 'filex-viewer-licences',
    apply: 'build',
    generateBundle() {
      this.emitFile({ type: 'asset', fileName: 'viewer-licenses.txt', source: licences() });
    },
  };
}

/** @returns {import('vite').Plugin} */
export function viewerFiles() {
  return {
    name: 'filex-viewer-files',
    apply: 'build',
    enforce: 'pre',
    resolveId(id) {
      return Object.hasOwn(FILES, id) ? VIRTUAL + id : null;
    },
    async load(id) {
      const file = id.startsWith(VIRTUAL) ? FILES[id.slice(VIRTUAL.length)] : null;
      if (!file) return null;
      const ref = this.emitFile({ type: 'asset', fileName: file.name(), source: await file.source() });
      return `export default import.meta.ROLLUP_FILE_URL_${ref};`;
    },
    transform(code, id) {
      if (!code.includes('import.meta.url')) return null;
      const out = code.replace(CARRIED, (_whole, _quote, fileName) => {
        const ref = this.emitFile({
          type: 'asset',
          fileName,
          source: readFileSync(resolve(dirname(id.split('?')[0]), fileName)),
        });
        return `import.meta.ROLLUP_FILE_URL_${ref}`;
      });
      return out === code ? null : { code: out, map: null };
    },
    // `./` in front, which rollup leaves out: every bundler that follows the
    // address takes it as a file next to this one. (UMD keeps rollup's own.)
    resolveFileUrl({ fileName, format }) {
      return format === 'es' && NAMED.test(fileName) ? `new URL("./${fileName}", import.meta.url).href` : null;
    },
  };
}
