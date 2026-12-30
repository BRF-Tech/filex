// The way to the server for a suite whose server is slow or away: the app and
// its engine are given the relay's address, which a browser's proxy setting
// would not reach.
//
// It runs on a thread of its own: a suite that reads a file of a mounted drive
// waits in that call, and the drive waits for the relay.
//
// ⚠ ./harness.mjs reads FILEX_SERVER when it is loaded, so it is loaded after
// this one with `await import()`: two static imports that both wait for
// something are carried out side by side.

import net from 'node:net';
import { Worker, isMainThread, parentPort, workerData } from 'node:worker_threads';

if (!isMainThread) {
  const upstream = new URL(workerData);
  const open = new Set();
  let way = { up: true, rate: 0 };
  const relay = net.createServer((c) => {
    if (!way.up) return void c.destroy();
    const s = net.connect(Number(upstream.port || 80), upstream.hostname);
    let due = 0;
    c.on('data', (d) => {
      s.write(d);
      if (!way.rate || d.length < 2000) return;
      due = Math.max(due, Date.now()) + (d.length / way.rate) * 1000;
      c.pause();
      setTimeout(() => c.resume(), due - Date.now());
    });
    c.on('end', () => s.end());
    s.pipe(c);
    for (const [a, b] of [[c, s], [s, c]]) {
      open.add(a);
      a.on('error', () => b.destroy());
      a.on('close', () => { open.delete(a); b.destroy(); });
    }
  });
  relay.listen(0, '127.0.0.1', () => parentPort.postMessage(relay.address().port));
  parentPort.on('message', (m) => {
    way = { ...way, ...m };
    if (!way.up) for (const s of open) s.destroy();
  });
}

const upstream = isMainThread ? new URL(process.env.FILEX_SERVER ?? '') : null;
if (upstream && upstream.protocol !== 'http:') throw new Error('FILEX_SERVER must be an http:// address: the relay carries plain bytes');
const relay = isMainThread ? new Worker(new URL(import.meta.url), { workerData: upstream.href }) : null;

/** The server itself, for what the suite asks it. */
export const DIRECT = upstream?.origin;
if (relay) {
  const port = await new Promise((resolve, reject) => relay.once('message', resolve).once('error', reject));
  process.env.FILEX_SERVER = `http://127.0.0.1:${port}`;
}

/** The server is there, or nobody answers. */
export const line = (up) => relay.postMessage({ up });

/** Bytes a second each connection may send to the server, 0 for all it can. */
export const slow = (rate) => relay.postMessage({ rate });

export const hangUp = () => relay.terminate();
