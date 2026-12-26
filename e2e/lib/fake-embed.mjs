// A model server behind OpenAI's API for the AI search (e2e 581): it makes
// vectors that know a few subjects, so "what do I owe" is near a file about an
// invoice, and answers every chat with the same tags. It keeps every request.
//
//   const ai = await startFakeEmbed({ tags: ['Invoice'] });
//   ... point Admin, Settings, AI search at ai.url (OpenAI, fake-embed, fake-chat)
//   await ai.close();

import http from 'node:http';

const SUBJECTS = [
  ['invoice', 'bill', 'payment', 'owe'],
  ['holiday', 'beach', 'vacation', 'hotel'],
];

function vector(text) {
  const low = String(text).toLowerCase();
  return [...SUBJECTS.map((words) => words.reduce((n, w) => n + low.split(w).length - 1, 0)), 0.1];
}

export function startFakeEmbed({ tags }) {
  const requests = [];
  const server = http.createServer((req, res) => {
    let raw = '';
    req.on('data', (c) => (raw += c));
    req.on('end', () => {
      requests.push({ path: req.url ?? '', body: raw });
      const json = (v) => {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify(v));
      };
      if (req.url?.endsWith('/models')) return json({ data: [{ id: 'fake-embed' }, { id: 'fake-chat' }] });
      if (req.url?.endsWith('/embeddings')) {
        const { input } = JSON.parse(raw);
        return json({ data: input.map((text, index) => ({ index, embedding: vector(text) })) });
      }
      if (req.url?.endsWith('/chat/completions')) {
        res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
        const chunk = (delta, finish = null) =>
          res.write(`data: ${JSON.stringify({ choices: [{ delta, finish_reason: finish }] })}\n\n`);
        chunk({ content: JSON.stringify(tags) });
        chunk({}, 'stop');
        return res.end('data: [DONE]\n\n');
      }
      res.writeHead(404);
      return res.end();
    });
  });
  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      resolve({
        url: `http://127.0.0.1:${server.address().port}/v1`,
        requests,
        close: () => new Promise((r) => server.close(() => r())),
      });
    });
  });
}
