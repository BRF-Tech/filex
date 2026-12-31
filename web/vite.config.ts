import { createHash } from 'node:crypto';
import { defineConfig, type Plugin } from 'vite';
import vue from '@vitejs/plugin-vue';
import { VitePWA } from 'vite-plugin-pwa';
import path from 'node:path';
// Shared with scripts/i18n-export.mjs (types: i18n-catalogue.d.mts).
import { catalogueFiles } from '../scripts/lib/i18n-catalogue.mjs';
// The licences of the third-party files the viewers fetch.
import { viewerLicences } from '../scripts/vite-viewer-files.mjs';
// The manifest and the worker's options (task #190: a test reads them).
import { PWA_INCLUDE_ASSETS, PWA_MANIFEST, PWA_WORKBOX } from './pwa.config';

/**
 * The interface's string catalogue, written next to the SPA it describes
 * (`dist/i18n/filex-catalogue-{en,context}.json`).
 *
 * ⚠⚠ Three readers, one file: the Go binary embeds it and measures every
 * language pack's coverage against it (wasmplugin SetCatalogue — "Español —
 * 97% translated" in the Apps screens is THIS file's key count); the running
 * server serves it at /admin/i18n/ so a translator can take the exact
 * catalogue of the version they run; and the release attaches it
 * (.goreleaser.yml extra_files). Built from the sources at build time, so it
 * can never describe a different interface from the one beside it.
 */
function i18nCatalogue() {
  return {
    name: 'filex-i18n-catalogue',
    apply: 'build' as const,
    generateBundle(this: { emitFile: (f: { type: 'asset'; fileName: string; source: string }) => void }) {
      const files = catalogueFiles(path.resolve(__dirname, '..'));
      for (const [name, source] of Object.entries(files)) {
        this.emitFile({ type: 'asset', fileName: `i18n/${name}`, source });
      }
    },
  };
}

/**
 * The build's stamp in its own page: `<meta name="filex-build" content="…">`,
 * a hash of every file the build made (their names carry their content's hash)
 * and of the page itself. The server names the stamp it carries on its answers
 * (backend/internal/api/web_build.go), and a page with another one knows that
 * filex was updated under it (core lib/serverBuild). The same sources give the
 * same stamp, so a release that changes no page asks nobody to reload.
 */
function webBuildStamp(): Plugin {
  return {
    name: 'filex-web-build-stamp',
    apply: 'build',
    transformIndexHtml: {
      order: 'post',
      handler(html, ctx) {
        const files = Object.keys(ctx.bundle ?? {}).sort().join('\n');
        const stamp = createHash('sha256').update(`${files}\n${html}`).digest('hex').slice(0, 16);
        return html.replace('</head>', `  <meta name="filex-build" content="${stamp}" />\n  </head>`);
      },
    },
  };
}

// Vite config for the filex admin UI.
// The bundle is emitted to dist/ and consumed by the Go binary via go:embed.
// `base` MUST stay '/admin/' — the backend mounts the SPA there, and the SAME
// index.html is served at /admin/, /drive/, /s/<token>, /d/<token> and
// /files/edit, at any depth, so a relative asset URL in it would resolve
// against whichever deep link served it.
//
// ⚠⚠ Built once, run anywhere: filex can be served under a sub-path
// (FILEX_BASE_PATH, https://example.com/filex/). Nothing here knows the prefix.
// The JavaScript and CSS find their neighbours RELATIVE TO THEIR OWN URL
// (`renderBuiltUrl` below), and the only two documents that spell out an
// address — index.html and manifest.webmanifest — are rewritten by the server
// as it serves them under a base (backend/internal/api/spa_shell.go), which is
// also where the app learns its base (`<meta name="filex-base">`, read by the
// core's lib/appBase). At the root the server serves both exactly as built.
//
// ⚠ PWA scope boundary (Dilim 1, trap #2): the manifest + service worker live
// ONLY in this standalone SPA build. `@brftech/filex-core` (the embeddable
// <filex-explorer> hosted inside work.example.com "Dosyalar" and fishapp) has no PWA
// plumbing, so those hosts never show a filex install prompt or register a
// competing service worker. The SW `scope` below is pinned to '/admin/' as a
// second guard so it can't claim clients outside this app.

/**
 * Where `vite dev` sends /api, /embed.js and /z.
 *
 * ⚠ 5212 is `go run ./cmd/filex serve`'s own port and stays the default, so
 * nothing about the ordinary dev loop changes. `FILEX_DEV_API` is for the case
 * the port cannot answer for: a backend that will not compile (a colleague's
 * refactor in flight) or a binary already serving on another port. Without it
 * the only way to see a UI change in a browser is a full Go rebuild, and a
 * frontend change becomes unverifiable for reasons that have nothing to do
 * with the frontend — measured 2026-09-20.
 */
const devApi = process.env.FILEX_DEV_API || 'http://localhost:5212';

export default defineConfig({
  plugins: [
    i18nCatalogue(),
    webBuildStamp(),
    viewerLicences(),
    vue({
      template: {
        compilerOptions: {
          // <filex-explorer> is loaded at runtime from /embed.js;
          // let Vue treat any filex-* tag as a custom element so the
          // template compiler doesn't try to resolve a component.
          isCustomElement: (tag) => tag.startsWith('filex-'),
        },
      },
    }),
    VitePWA({
      // The worker neither decides nor says which version is on screen
      // (public/nav-sw.js, src/lib/serviceWorker.ts), and nothing reloads a
      // page by itself: no `autoUpdate`.
      registerType: 'prompt',
      // src/lib/serviceWorker.ts registers it; a second registration script
      // would register it twice.
      injectRegister: false,
      // Service-worker registration scope. Deliberately narrower than the
      // manifest scope (pwa.config.ts): the SW owns the offline shell for the panel and
      // must not claim clients outside it. /drive/ (the end-user mount, see
      // routes.go) therefore has no offline shell — it loads from the network
      // like any other page, which is correct and not an oversight.
      scope: '/admin/',
      includeAssets: PWA_INCLUDE_ASSETS,
      manifest: PWA_MANIFEST,
      workbox: PWA_WORKBOX,
      devOptions: {
        // ⚠⚠ OFF by default in `vite dev`, and the default is the decision.
        //
        // The service worker precaches a manifest of BUILT, hashed asset names.
        // The dev server serves unhashed module URLs instead (`/admin/src/…`,
        // `/admin/node_modules/.vite/deps/…`, `?t=<mtime>` query strings), so
        // every single request missed the precache and the worker logged two
        // lines about it — roughly a hundred lines of "Precaching did not find
        // a match" / "No route found for" before the app had even painted,
        // which buries any real error in the console. It also asked for
        // `/admin/admin/favicon.svg`: the manifest path is relative to the
        // build's outDir and the worker resolves it against its own `/admin/`
        // scope, doubling the base.
        //
        // Set FILEX_DEV_SW=1 to turn it on when you are actually working on
        // the install/update flow. Production is untouched — the block above
        // is what ships.
        enabled: process.env.FILEX_DEV_SW === '1',
        type: 'module',
        navigateFallback: '/admin/index.html',
      },
    }),
  ],
  base: '/admin/',
  experimental: {
    // ⚠ Every URL a SCRIPT or a STYLESHEET holds — a lazy chunk's preload list,
    // an imported image, a font in the CSS — is written relative to the file
    // holding it (`new URL('./x.js', import.meta.url)`, `url(./font.woff2)`),
    // not as '/admin/assets/…'. That is what makes the one build work under
    // any base path: the files move together, so their distances do not change.
    // index.html keeps the absolute form (the default) and the server rewrites
    // it; see the header of this file.
    renderBuiltUrl(_filename: string, { hostType }: { hostType: 'js' | 'css' | 'html' }) {
      if (hostType === 'js' || hostType === 'css') return { relative: true };
      return undefined;
    },
  },
  resolve: {
    alias: {
      '@': path.resolve(__dirname, 'src'),
    },
  },
  build: {
    outDir: 'dist',
    assetsDir: 'assets',
    sourcemap: true,
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks: {
          'vue-vendor': ['vue', 'vue-router', 'pinia'],
          i18n: ['vue-i18n'],
          icons: ['lucide-vue-next'],
          // Keep the shared HTTP client in the offline shell without pushing
          // the explorer entry past Workbox's per-file limit.
          http: ['axios'],
          // The panel's own strings, for the same reason: they are read at
          // start and precached as before, in a file of their own.
          strings: ['en', 'tr'].map((l) => path.resolve(__dirname, `src/locales/${l}.json`)),
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/api': devApi,
      '/embed.js': devApi,
      // ⚠ Not under /api, and it has to be here or the feature cannot be
      // exercised in dev at all. `/z/<ticket>` is where a multi-selection
      // download streams from: the browser NAVIGATES to it (a fetch would
      // buffer the whole archive in the tab), so it carries no Authorization
      // header and cannot live behind the /api prefix. Unproxied it 404s
      // against the dev server itself, which looks like a broken feature
      // rather than a missing line — measured 2026-09-13.
      '/z': devApi,
    },
  },
  preview: {
    port: 5174,
  },
});
