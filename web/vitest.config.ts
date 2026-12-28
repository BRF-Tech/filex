// Vitest config for the filex admin UI.
//
// Inherits everything from vite.config.ts (aliases, plugins) so component
// tests resolve "@/foo" exactly the same way as runtime code does.
import { defineConfig, mergeConfig } from 'vitest/config';
import viteConfig from './vite.config';

// ⚠⚠ A test's localStorage and sessionStorage are the DOM environment's
// (happy-dom, or jsdom where a file asks for it), never Node's. Node 25 and
// later put a localStorage and a sessionStorage of their own on globalThis,
// undefined without --localstorage-file, and vitest 2 leaves a global that
// Node already has alone: Node's shadowed the environment's. On CircleCI's
// Node 26 (cimg/go:1.26-node, 0.64.0) 295 tests in 26 files failed on
// "Cannot read properties of undefined (reading 'getItem')", while GitHub's
// Node 20 and 22 were green. So the forks run with Node's Web Storage off:
// `--no-webstorage` where Node knows `--webstorage` (26),
// `--no-experimental-webstorage` where it knows only that (22, off already),
// and nothing on Node 20, which has no such storage and refuses either flag
// ("bad option"). tests/setup.ts stops a run where it did not take.
const nodeFlags = process.allowedNodeEnvironmentFlags;
const webStorageOff = nodeFlags.has('--webstorage')
  ? ['--no-webstorage']
  : nodeFlags.has('--experimental-webstorage')
    ? ['--no-experimental-webstorage']
    : [];

export default mergeConfig(
  viteConfig,
  defineConfig({
    test: {
      // The pool the flag is given to (vitest's default, named here).
      pool: 'forks',
      poolOptions: { forks: { execArgv: webStorageOff } },
      environment: 'happy-dom',
      // Not the 5 s default: a password's key derivation is slow on purpose, and
      // on a loaded host a test with a few of them went past it, another one
      // each time. A test that hangs is still red.
      testTimeout: 30_000,
      environmentOptions: {
        happyDOM: {
          settings: {
            // ⚠ An <iframe src> a component renders stays a BLANK frame at
            // that URL: its contentWindow is there for a test to talk to and
            // its load event fires, but happy-dom does not fetch the page.
            // Left on, every app/draw.io/download frame was a real request
            // to localhost:3000 (or the internet) that came back ECONNREFUSED
            // whenever it liked (task #127). tests/helpers/noNetwork refuses
            // whatever else still tries.
            navigation: { disableChildFrameNavigation: true },
          },
        },
      },
      globals: true,
      setupFiles: ['./tests/setup.ts'],
      include: ['tests/**/*.test.ts', 'src/**/*.test.ts'],
      coverage: {
        provider: 'v8',
        reporter: ['text', 'html', 'lcov'],
        exclude: [
          'node_modules/**',
          'dist/**',
          'tests/**',
          '**/*.config.*',
          '**/*.d.ts',
        ],
      },
    },
  }),
);
