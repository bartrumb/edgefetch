/**
 * The real Go node, for tests. `scripts/run-tests.mjs` starts one process for all of them
 * (cmd/edgefetch/hub_test_node_test.go). Each connection is a node of its own, with its own caches, and its requests to
 * sites come back here: the test plays the internet.
 */
import { randomUUID } from 'node:crypto';
import { createServer } from 'node:http';

/** Describes a request or response. Sent and received by `testNetwork` in the Go file. */
const MESSAGE_HEADER = 'x-test-message';

// A test that replaces `fetch` must not cut off its node.
const realFetch = globalThis.fetch;
const connections = new Map();
let networkUrl;

async function readAll(req) {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  return Buffer.concat(chunks);
}

async function playInternet(fetchSite, req, res) {
  const asked = JSON.parse(Buffer.from(String(req.headers[MESSAGE_HEADER]), 'base64').toString('utf8'));
  const body = await readAll(req);
  const reply = (message, bytes) => {
    res.writeHead(200, { [MESSAGE_HEADER]: Buffer.from(JSON.stringify(message)).toString('base64') });
    res.end(bytes);
  };
  const gone = new AbortController();
  res.once('close', () => gone.abort());
  try {
    const answer = await fetchSite(asked.url, {
      method: asked.method,
      headers: Object.fromEntries(Object.entries(asked.headers).map(([k, v]) => [k.toLowerCase(), v.join(', ')])),
      redirect: 'manual',
      signal: gone.signal,
      ...(body.length > 0 ? { body: body.toString('utf8') } : {}),
    });
    const headers = {};
    for (const [k, v] of answer.headers) (headers[k.replace(/(^|-)([a-z])/g, (m) => m.toUpperCase())] ??= []).push(v);
    reply({ status: answer.status, headers }, new Uint8Array(await answer.arrayBuffer()));
  } catch (err) {
    const error = err instanceof Error ? err.message : String(err);
    reply({ error: error || 'fetch failed', noDNS: /ENOTFOUND|no such host/i.test(error) });
  }
}

function startNetwork() {
  return new Promise((resolve, reject) => {
    const server = createServer((req, res) => {
      const [, key = '', what] = (req.url ?? '').split('/');
      const to = connections.get(key)?.deref();
      const answered = async () => {
        if (!to) throw new Error('unknown test node');
        if (what !== 'search') return playInternet(to.fetchSite, req, res);
        const found = await to.search(JSON.parse((await readAll(req)).toString('utf8')));
        res.writeHead(200, { 'content-type': 'application/json' });
        res.end(JSON.stringify(found));
      };
      answered().catch((err) => {
        if (!res.headersSent) res.writeHead(500);
        res.end(String(err));
      });
    });
    // Neither the server nor an idle connection may keep a finished test file running.
    server.on('connection', (socket) => socket.unref());
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolve(`http://127.0.0.1:${server.address().port}`));
    server.unref();
  });
}

/**
 * Connects a node. `to.fetchSite` answers its requests to sites and `to.search` its web searches; the node lives as long
 * as `to` does. It does not pause between requests unless `to.waits` is set. Returns a function that gives it a job and resolves to the answer, as JSON text.
 */
export function connectTestNode(to) {
  const key = randomUUID();
  connections.set(key, new WeakRef(to));
  return async (job) => {
    const node = process.env.EDGEFETCH_TEST_NODE_URL;
    if (!node) throw new Error('EDGEFETCH_TEST_NODE_URL is not set: run the tests with `npm test`');
    networkUrl ??= startNetwork();
    const res = await realFetch(node, {
      method: 'POST',
      body: JSON.stringify({ key, network: `${await networkUrl}/${key}`, userAgent: to.userAgent, waits: to.waits, ...job }),
    });
    const text = await res.text();
    if (!res.ok) throw new Error(`test node: HTTP ${res.status} ${text}`);
    return text;
  };
}
