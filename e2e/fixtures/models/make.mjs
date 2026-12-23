// Makes e2e/fixtures/models: a square 2 x 1 (metres), once with its mesh
// Draco-compressed, once with a KTX2 / Basis Universal (UASTC) texture.
//   npm i --no-save three@0.182.0 && node make.mjs node_modules/three
import { readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';

const three = process.argv[2];
const lib = (f) => readFileSync(path.join(three, 'examples/jsm/libs', f), 'utf8');
/** three's package is "type": "module"; these two are CommonJS. */
function cjs(src) {
  const m = { exports: {} };
  vm.runInThisContext(`(function(module,exports,require,__dirname,__filename){${src}\n})`)(m, m.exports, () => ({}), '/', '/x.js');
  return m.exports;
}

const POS = new Float32Array([-1, -0.5, 0, 1, -0.5, 0, 1, 0.5, 0, -1, 0.5, 0]);
const UV = new Float32Array([0, 1, 1, 1, 1, 0, 0, 0]);
const IDX = new Uint32Array([0, 1, 2, 0, 2, 3]);
const bytes = (a) => Buffer.from(a.buffer, a.byteOffset, a.byteLength);
const pad = (b, fill = 0) => Buffer.concat([b, Buffer.alloc((4 - (b.length % 4)) % 4, fill)]);

function glb(json, parts) {
  let at = 0;
  const views = parts.map((p) => {
    const v = { buffer: 0, byteOffset: at, byteLength: p.length };
    at += pad(p).length;
    return v;
  });
  const bin = Buffer.concat(parts.map((p) => pad(p)));
  const doc = { asset: { version: '2.0' }, scene: 0, scenes: [{ nodes: [0] }], nodes: [{ mesh: 0 }], ...json, bufferViews: views, buffers: [{ byteLength: bin.length }] };
  const j = pad(Buffer.from(JSON.stringify(doc)), 0x20);
  const head = (n, t) => { const b = Buffer.alloc(8); b.writeUInt32LE(n, 0); b.writeUInt32LE(t, 4); return b; };
  const file = Buffer.alloc(12);
  file.writeUInt32LE(0x46546c67, 0); file.writeUInt32LE(2, 4); file.writeUInt32LE(12 + 8 + j.length + 8 + bin.length, 8);
  return Buffer.concat([file, head(j.length, 0x4e4f534a), j, head(bin.length, 0x004e4942), bin]);
}

async function draco() {
  // The module is thenable for ever: `await` on it never returns.
  const { D } = await new Promise((ok) => { cjs(lib('draco/gltf/draco_encoder.js'))({ onModuleLoaded: (m) => ok({ D: m }) }); });
  const b = new D.MeshBuilder();
  const mesh = new D.Mesh();
  b.AddFacesToMesh(mesh, 2, IDX);
  const id = b.AddFloatAttributeToMesh(mesh, D.POSITION, 4, 3, POS);
  const enc = new D.Encoder();
  enc.SetEncodingMethod(D.MESH_SEQUENTIAL_ENCODING);
  const out = new D.DracoInt8Array();
  const n = enc.EncodeMeshToDracoBuffer(mesh, out);
  if (n <= 0) throw new Error('draco: nothing encoded');
  const buf = Buffer.alloc(n);
  for (let i = 0; i < n; i++) buf[i] = out.GetValue(i);
  return glb({
    extensionsUsed: ['KHR_draco_mesh_compression'], extensionsRequired: ['KHR_draco_mesh_compression'],
    materials: [{ doubleSided: true }],
    meshes: [{ primitives: [{ attributes: { POSITION: 0 }, indices: 1, material: 0, extensions: { KHR_draco_mesh_compression: { bufferView: 0, attributes: { POSITION: id } } } }] }],
    accessors: [
      { componentType: 5126, count: 4, type: 'VEC3', min: [-1, -0.5, 0], max: [1, 0.5, 0] },
      { componentType: 5125, count: 6, type: 'SCALAR' },
    ],
  }, [buf]);
}

/** A 4 x 4 KTX2 of one UASTC block: mode 8, one colour. */
function ktx2([r, g, b, a]) {
  // Mode 8's code is the five bits 10111, then R, G, B, A, eight bits each.
  let bits = 0x17n | (BigInt(r) << 5n) | (BigInt(g) << 13n) | (BigInt(b) << 21n) | (BigInt(a) << 29n);
  const block = Buffer.alloc(16);
  for (let i = 0; i < 16; i++) { block[i] = Number(bits & 0xffn); bits >>= 8n; }
  // Data format descriptor: one basic block, colour model UASTC (166), one sample.
  const dfd = Buffer.alloc(44);
  dfd.writeUInt32LE(44, 0);
  dfd.writeUInt16LE(2, 8); dfd.writeUInt16LE(40, 10);
  dfd[12] = 166; dfd[13] = 1; dfd[14] = 2; dfd[15] = 0; // UASTC, BT.709, sRGB, straight alpha
  dfd[16] = 3; dfd[17] = 3; dfd[20] = 16;               // 4 x 4 texels, 16 bytes
  dfd[30] = 127; dfd[31] = 3;                           // 128 bits, channel RGBA
  dfd.writeUInt32LE(0xffffffff, 40);
  const head = Buffer.alloc(80 + 24);
  Buffer.from([0xab, 0x4b, 0x54, 0x58, 0x20, 0x32, 0x30, 0xbb, 0x0d, 0x0a, 0x1a, 0x0a]).copy(head);
  [0, 1, 4, 4, 0, 0, 1, 1, 0].forEach((v, i) => head.writeUInt32LE(v, 12 + 4 * i));
  head.writeUInt32LE(104, 48); head.writeUInt32LE(44, 52); // where the descriptor is
  const at = (104 + 44 + 15) & ~15;
  head.writeBigUInt64LE(BigInt(at), 80); head.writeBigUInt64LE(16n, 88); head.writeBigUInt64LE(16n, 96);
  return Buffer.concat([head, dfd, Buffer.alloc(at - 148), block]);
}

const magenta = ktx2([255, 0, 255, 255]);
{
  const B = await cjs(lib('basis/basis_transcoder.js'))({ wasmBinary: readFileSync(path.join(three, 'examples/jsm/libs/basis/basis_transcoder.wasm')) });
  B.initializeBasis();
  const f = new B.KTX2File(new Uint8Array(magenta));
  if (!f.isValid() || !f.isUASTC() || !f.startTranscoding()) throw new Error('basis: the texture is not readable');
  const RGBA32 = 13;
  const px = new Uint8Array(f.getImageTranscodedSizeInBytes(0, 0, 0, RGBA32));
  if (!f.transcodeImage(px, 0, 0, 0, RGBA32, 0, -1, -1) || px[0] !== 255 || px[1] !== 0 || px[2] !== 255) throw new Error(`basis: ${px.slice(0, 4)}`);
}
writeFileSync('basis.glb', glb({
  extensionsUsed: ['KHR_texture_basisu', 'KHR_materials_unlit'], extensionsRequired: ['KHR_texture_basisu'],
  materials: [{ doubleSided: true, extensions: { KHR_materials_unlit: {} }, pbrMetallicRoughness: { baseColorTexture: { index: 0 } } }],
  textures: [{ extensions: { KHR_texture_basisu: { source: 0 } } }],
  images: [{ bufferView: 3, mimeType: 'image/ktx2' }],
  meshes: [{ primitives: [{ attributes: { POSITION: 0, TEXCOORD_0: 1 }, indices: 2, material: 0 }] }],
  accessors: [
    { bufferView: 0, componentType: 5126, count: 4, type: 'VEC3', min: [-1, -0.5, 0], max: [1, 0.5, 0] },
    { bufferView: 1, componentType: 5126, count: 4, type: 'VEC2' },
    { bufferView: 2, componentType: 5125, count: 6, type: 'SCALAR' },
  ],
}, [bytes(POS), bytes(UV), bytes(IDX), magenta]));
writeFileSync('draco.glb', await draco());
