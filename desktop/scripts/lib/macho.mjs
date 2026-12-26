// Mach-O headers, read and joined without Apple's tools.
//
// The Mac App Store takes ONE package per app version, so a copy for both
// Apple silicon and Intel has to be universal: Electron's own files are
// joined by @electron/universal, and the sync engine (bin/filex) is joined
// here - `lipo` exists only on a Mac, and Go builds one architecture at a time.
// A universal file is a small table and the two files one after the other.

const THIN_64 = 0xfeedfacf;
const FAT = 0xcafebabe;
const CPUS = new Map([
  [0x01000007, 'amd64'],
  [0x0100000c, 'arm64'],
]);
/** 2^14: arm64's page size, what `lipo` aligns an arm64 slice to. */
const ALIGN_BITS = 14;

/** amd64 | arm64 | universal | macho-0x… for a Mach-O file's first bytes, or
 *  null for anything else. */
export function machoArch(b) {
  if (b.length < 8) return null;
  // ⚠ A Java class file starts with the same four bytes; its next word is a
  // version, never a slice count this small.
  if (b.readUInt32BE(0) === FAT && b.readUInt32BE(4) < 20) return 'universal';
  if (b.readUInt32LE(0) !== THIN_64) return null;
  const cpu = b.readUInt32LE(4);
  return CPUS.get(cpu) ?? `macho-0x${cpu.toString(16)}`;
}

/** One universal binary holding every given 64-bit Mach-O file. */
export function universalBinary(slices) {
  const seen = new Set();
  for (const s of slices) {
    const arch = machoArch(s);
    if (!arch || arch === 'universal') throw new Error('not a single-architecture 64-bit Mach-O file');
    if (seen.has(arch)) throw new Error(`two files of the same architecture (${arch})`);
    seen.add(arch);
  }
  const align = 1 << ALIGN_BITS;
  const up = (n) => Math.ceil(n / align) * align;
  const offsets = [];
  let end = 8 + slices.length * 20;
  for (const s of slices) {
    offsets.push(up(end));
    end = up(end) + s.length;
  }
  const out = Buffer.alloc(end);
  out.writeUInt32BE(FAT, 0);
  out.writeUInt32BE(slices.length, 4);
  slices.forEach((s, i) => {
    const at = 8 + i * 20;
    out.writeUInt32BE(s.readUInt32LE(4), at);
    out.writeUInt32BE(s.readUInt32LE(8), at + 4);
    out.writeUInt32BE(offsets[i], at + 8);
    out.writeUInt32BE(s.length, at + 12);
    out.writeUInt32BE(ALIGN_BITS, at + 16);
    s.copy(out, offsets[i]);
  });
  return out;
}
