// Does Playwright's WebKit lose its network process with no filex anywhere?
//
//   node e2e/lib/webkit-network-crash.mjs [minutes] [rest]
//
// A bare HTTP server, a page that keeps asking it for things, and a `goto`
// while it asks. Each loss is printed with the process id before and after
// (Linux: pgrep). `rest` lets every request end before the `goto`: the way a
// spec should leave a page. docs/CONTRIBUTING.md "Known flaky tests" has the
// numbers and what was made of them; run it again on a Playwright bump.
import { execSync } from 'node:child_process';
import http from 'node:http';
import { webkit } from '@playwright/test';

const minutes = Number(process.argv[2] ?? 8);
const rest = process.argv[3] === 'rest';

const page = (n) => `<!doctype html><title>${n}</title><p>${n}</p><script type=module>
for (let i = 0; i < 8; i++) import('/m' + i + '.js?${n % 3}');
window.busy = 0;
const ask = async (k) => {
  while (!window.rest) {
    window.busy++;
    try { await (await fetch('/api/' + k)).json(); } catch { /* left */ }
    window.busy--;
    await new Promise((r) => setTimeout(r, Math.random() * 8));
  }
};
for (let k = 0; k < 4; k++) ask(k);
</script>`;

let served = 0;
const server = http.createServer((q, r) => {
  const send = (type, body) => {
    r.writeHead(200, { 'content-type': type, 'cache-control': 'no-cache', 'set-cookie': 's=1; Path=/; HttpOnly' });
    r.end(body);
  };
  if (q.url.startsWith('/m')) send('text/javascript', `export const x = 1; /*${'a'.repeat(20_000)}*/`);
  else if (q.url.startsWith('/api')) setTimeout(() => send('application/json', JSON.stringify({ a: 'b'.repeat(3000) })), Math.random() * 6);
  else send('text/html', page(++served));
});
await new Promise((r) => server.listen(0, '127.0.0.1', r));
const base = `http://127.0.0.1:${server.address().port}`;
const pid = () => {
  try { return execSync('pgrep -f WebKitNetworkProcess', { stdio: ['ignore', 'pipe', 'ignore'] }).toString().trim().split('\n').join(','); } catch { return '?'; }
};

const browser = await webkit.launch();
console.log('webkit', browser.version());
let gotos = 0;
let lost = 0;
for (const end = Date.now() + minutes * 60_000; Date.now() < end;) {
  const context = await browser.newContext({ serviceWorkers: 'block' });
  const tab = await context.newPage();
  await tab.goto(`${base}/first`);
  let before = pid();
  for (let i = 0; i < 25; i++) {
    await tab.waitForTimeout(Math.random() * 60);
    if (rest) await tab.waitForFunction(() => { window.rest = true; return !window.busy; });
    gotos++;
    try {
      await tab.goto(`${base}/p${i}`);
    } catch (e) {
      lost++;
      console.log(new Date().toISOString(), `goto ${gotos}: ${e.message.split('\n')[0]}; network process ${before} -> ${(before = pid())}`);
    }
  }
  await context.close();
}
console.log(JSON.stringify({ gotos, lost, rest }));
await browser.close();
server.close();
