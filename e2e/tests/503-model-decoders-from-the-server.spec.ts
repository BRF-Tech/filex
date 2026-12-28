/**
 * A compressed 3D model's decoders come from the filex server, never from a
 * CDN: a browser that reaches the server and nothing else opens it.
 *
 * Red before: <model-viewer> took Draco's and Basis Universal's decoders from
 * www.gstatic.com and three.js's Lottie loader from cdn.jsdelivr.net, so with
 * the internet cut the model did not open, and with it Google learned who
 * opened one. The fixtures are made by e2e/fixtures/models/make.mjs.
 */
import { test, expect, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { loginAs } from '../helpers/auth';
import { seedLocalStorage, dropStorageByName } from '../helpers/seed';

const MODELS = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../fixtures/models');
const STORAGE = `e2e-models-${Date.now()}`;

interface Model extends HTMLElement {
  loaded: boolean;
  getDimensions(): { x: number; y: number; z: number };
  model?: { materials: { pbrMetallicRoughness: { baseColorTexture: { texture: unknown } | null } }[] };
  createLottieTexture(url: string): Promise<{ source?: unknown } | null>;
}

test.beforeAll(async ({ request }) => {
  await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
  for (const name of ['draco.glb', 'basis.glb']) {
    const up = await request.post('/api/files/manager?action=upload', {
      multipart: {
        path: `${STORAGE}://`,
        'file[]': { name, mimeType: 'model/gltf-binary', buffer: readFileSync(path.join(MODELS, name)) },
      },
    });
    expect(up.ok(), `upload ${name}: ${up.status()}`).toBe(true);
  }
});
test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORAGE);
});

/** Opens `name` with everything but the filex server cut off, and waits for
 *  the model. `outside`: what the page asked of anybody else. */
async function open(page: Page, baseURL: string, name: string) {
  const own = new URL(baseURL).origin;
  const outside: string[] = [];
  const asked: string[] = [];
  await page.context().route(
    (u) => /^https?:$/.test(u.protocol) && u.origin !== own,
    (route) => {
      outside.push(route.request().url());
      return route.abort('internetdisconnected');
    },
  );
  page.on('request', (r) => asked.push(r.url()));
  await loginAs(page);
  await page.goto(`/admin/files/edit?path=${encodeURIComponent(`${STORAGE}://${name}`)}&type=glb&mode=view`);
  const model = page.locator('.filex-viewer-3d model-viewer');
  await expect(model).toBeVisible({ timeout: 20_000 });
  // Drawn by the processor, a model can hold the page longer than one action may take.
  await expect.poll(() => model.evaluate((m) => (m as Model).loaded, undefined, { timeout: 30_000 }), { timeout: 60_000 }).toBe(true);
  return { model, outside, asked };
}

/** A texture is decoded by the renderer, and there is none without WebGL:
 *  Firefox on GitHub's runner refuses a context ("AllowWebgl2:false restricts
 *  context creation on this system", run 51356600159). Firefox alone may skip,
 *  and only after nothing was asked of another host; a Chromium or a WebKit
 *  without WebGL is a red test. */
async function needsWebGL(page: Page, browserName: string, outside: string[]) {
  expect(outside).toEqual([]);
  const webgl = await page.evaluate(() => !!document.createElement('canvas').getContext('webgl2') || !!document.createElement('canvas').getContext('webgl'));
  test.skip(browserName === 'firefox' && !webgl, 'this Firefox has no WebGL: no renderer, so no texture is decoded');
}

test('a Draco-compressed mesh', async ({ page, baseURL }) => {
  test.setTimeout(90_000);
  const { model, outside, asked } = await open(page, baseURL!, 'draco.glb');
  // The square itself, 2 x 1: the size comes from the decoded corners.
  const size = await model.evaluate((m) => (m as Model).getDimensions());
  expect(size.x).toBeCloseTo(2, 1);
  expect(size.y).toBeCloseTo(1, 1);
  expect(asked.filter((u) => /\/dracoDecoder-[^/]*\.(js|wasm)$/.test(u))).toHaveLength(2);
  expect(outside).toEqual([]);
});

test('a Basis Universal texture', async ({ page, baseURL, browserName }) => {
  test.setTimeout(90_000);
  const { model, outside, asked } = await open(page, baseURL!, 'basis.glb');
  await needsWebGL(page, browserName, outside);
  // A texture that did not decode is left out of the material, not an error.
  expect(
    await model.evaluate((m) => !!(m as Model).model!.materials[0].pbrMetallicRoughness.baseColorTexture?.texture),
  ).toBe(true);
  expect(asked.filter((u) => /\/basisTranscoder-[^/]*\.(js|wasm)$/.test(u))).toHaveLength(2);
  expect(outside).toEqual([]);
});

// filex itself makes no Lottie texture; a host that puts one on the element
// it finds here does not reach the CDN either.
test('a Lottie texture', async ({ page, baseURL, browserName }) => {
  test.setTimeout(90_000);
  const { model, outside, asked } = await open(page, baseURL!, 'draco.glb');
  await needsWebGL(page, browserName, outside);
  const made = await model.evaluate(async (m) => {
    const animation = { v: '5.7.0', fr: 10, ip: 0, op: 10, w: 16, h: 16, nm: 'still', ddd: 0, assets: [], layers: [] };
    const url = URL.createObjectURL(new Blob([JSON.stringify(animation)], { type: 'application/json' }));
    return !!(await (m as Model).createLottieTexture(url))?.source;
  });
  expect(made).toBe(true);
  expect(asked.filter((u) => /\/lottieLoader-[^/]*\.js$/.test(u))).toHaveLength(1);
  expect(outside).toEqual([]);
});

test('an embed finds the decoders next to /embed.js', async ({ request }) => {
  const mv = path.resolve(MODELS, '../../../packages/core/node_modules/@google/model-viewer/package.json');
  const three = (JSON.parse(readFileSync(mv, 'utf8')) as { peerDependencies: { three: string } }).peerDependencies.three;
  const version = three.replace(/^\D+/, '').replace(/\./g, '_');
  for (const f of [`dracoDecoder-${version}.wasm`, `basisTranscoder-${version}.wasm`]) {
    for (const url of [`/${f}`, `/embed/${f}`]) {
      const res = await request.get(url);
      expect(res.status(), url).toBe(200);
      expect(res.headers()['content-type']).toBe('application/wasm');
      expect((await res.body()).subarray(0, 4).toString('latin1')).toBe('\0asm');
    }
  }
});
