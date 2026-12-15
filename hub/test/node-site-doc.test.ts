import assert from 'node:assert/strict';
import test from 'node:test';
import { AgentHubEngine, createMemoryHostWindowStore, type HubSocketLike } from '../src/agent-hub.ts';
import { executeScrapeCall } from '../src/scrape.ts';

type HubRequest = { id?: string; url: string; siteDoc?: { pageUrl: string; source?: string } };

/** Scrapes `url` against a node that answers `feedUrlPart` with `item`; returns the reply and the feed requests. */
async function scrapeWithNodeItem(url: string, feedUrlPart: string, item: Record<string, unknown>, payload: Record<string, unknown> = {}) {
  const feedRequests: HubRequest[] = [];
  const reply = await executeScrapeCall({
    payload: { url, formats: ['markdown'], noCache: true, ...payload },
    env: {},
    executeHubFetch: async (_target: unknown, body: string) => {
      const req = (JSON.parse(body) as { requests: HubRequest[] }).requests[0]!;
      const isFeed = req.url.includes(feedUrlPart);
      if (isFeed) feedRequests.push(req);
      const result = isFeed
        ? { contentType: 'application/json', finalUrl: req.url, ...item }
        : { outcome: 'ok', status: 200, contentType: 'text/html', body: '<html><body><h1>Generic page</h1><p>Plain text.</p></body></html>' };
      return { status: 200, via: 'agent:site-a', bodyText: JSON.stringify({ results: [{ id: req.id, url: req.url, ...result }] }) };
    },
  } as unknown as Parameters<typeof executeScrapeCall>[0]);
  return { body: reply.body as Record<string, unknown>, feedRequests };
}

const board = {
  outcome: 'ok',
  status: 200,
  bodyOmitted: true,
  siteDocAdapter: 'ashby-board',
  siteDoc: {
    title: 'Acme Jobs (1)',
    markdown: '# Acme — Open Roles (1)\n\n- **[Engineer](https://jobs.ashbyhq.com/acme/job-1)**',
    jobs: [{ title: 'Engineer', company: 'Acme', url: 'https://jobs.ashbyhq.com/acme/job-1', locations: [], source: 'ashby' }],
    total: 1,
    returned: 1,
    truncated: false,
  },
};
const ASHBY = ['https://jobs.ashbyhq.com/acme', 'api.ashbyhq.com'] as const;

test('a job board the node finished from an over-budget feed is served as the adapter result', async () => {
  const { body, feedRequests } = await scrapeWithNodeItem(...ASHBY, board);
  assert.deepEqual(feedRequests[0]?.siteDoc, { pageUrl: ASHBY[0], source: 'ats' });
  assert.equal(body.extractorId, 'ashby-board');
  assert.match(String(body.markdown), /Open Roles \(1\)/);
  assert.equal((body.jobs as unknown[]).length, 1);
  assert.equal(feedRequests.length, 1);
});

test('a declarative adapter document from the node is served, and sanitized like any other', async () => {
  const { body, feedRequests } = await scrapeWithNodeItem('https://packagist.org/packages/acme/big', 'acme/big.json', {
    outcome: 'ok',
    status: 200,
    bodyOmitted: true,
    siteDocAdapter: 'packagist',
    siteDoc: { title: 'acme/big', markdown: '# acme/big\n\n- **Latest Version**: `v9.1.0`\n\n[x](javascript:alert(1))' },
  });
  assert.equal(feedRequests[0]?.siteDoc?.pageUrl, 'https://packagist.org/packages/acme/big');
  assert.equal(body.extractorId, 'packagist');
  assert.match(String(body.markdown), /v9\.1\.0/);
  assert.doesNotMatch(String(body.markdown), /javascript:/);
});

test('a node document is ignored when the adapter or the redirect target is not the one the hub resolved', async () => {
  for (const bad of [{ siteDocAdapter: 'lever-board' }, { finalUrl: 'https://evil.example.com/feed' }, { siteDoc: { markdown: '  ' } }, { siteDoc: 'x' }]) {
    const { body } = await scrapeWithNodeItem(...ASHBY, { ...board, ...bad });
    assert.notEqual(body.extractorId, 'ashby-board', JSON.stringify(bad));
  }
});

test('an older node that only reports too_large falls back as before', async () => {
  const { body } = await scrapeWithNodeItem(...ASHBY, { outcome: 'too_large', status: 200, truncated: true, problem: 'body over 4194304 bytes' });
  assert.notEqual(body.extractorId, 'ashby-board');
});

test('a feed whose adapter reads a companion document is never finished on the node', async () => {
  const { body, feedRequests } = await scrapeWithNodeItem('https://www.npmjs.com/package/left-pad', 'registry.npmjs.org', {
    outcome: 'ok',
    status: 200,
    body: '{"name":"left-pad","version":"1.3.0","description":"String left pad","readme":"Pads a string on the left."}',
  });
  assert.ok(feedRequests.length > 0);
  assert.equal(feedRequests[0]?.siteDoc, undefined);
  assert.match(String(body.markdown), /Pads a string on the left/);
});

test('jsonFilter asks for the raw records, not a finished document', async () => {
  const { feedRequests } = await scrapeWithNodeItem(...ASHBY, { outcome: 'ok', status: 200, body: '{"jobs":[]}' }, { jsonFilter: 'title~engineer' });
  assert.equal(feedRequests[0]?.siteDoc, undefined);
});

test('adapter feeds go to a node that can finish large ones, and to an older node when there is no other', async () => {
  const dispatch = async (nodes: Array<[string, string[]]>, siteDoc: boolean) => {
    const used: string[] = [];
    const sockets: Array<HubSocketLike & { tags: string[] }> = [];
    const engine = new AgentHubEngine({
      getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
      cooldowns: { isCooledDown: () => false, setCooldown() {}, clearSite() {} },
      hostWindows: createMemoryHostWindowStore(),
    } as unknown as ConstructorParameters<typeof AgentHubEngine>[0]);
    for (const [i, [siteId, capabilities]] of nodes.entries()) {
      let attachment: unknown;
      const sock = {
        tags: [`site:${siteId}`],
        readyState: 1,
        send(raw: string) {
          const job = JSON.parse(raw) as { type?: string; jobId?: string; jobNonce?: string };
          if (job.type !== 'dispatch' || !job.jobId || !job.jobNonce) return;
          used.push(siteId);
          const results = [{ id: 'f', url: 'https://api.ashbyhq.com/x', outcome: 'ok', status: 200, body: '{}' }];
          queueMicrotask(() => engine.completeJob(job.jobId!, job.jobNonce!, siteId, JSON.stringify({ results })));
        },
        close() {},
        serializeAttachment(a: unknown) {
          attachment = a;
        },
        deserializeAttachment: () => attachment,
      } as unknown as HubSocketLike & { tags: string[] };
      sockets.push(sock);
      engine.registerAgent(sock, siteId, 'amd64', { version: '2.8.52', publicIp: `203.0.113.${i + 1}`, capabilities });
    }
    const body = { requests: [{ id: 'f', url: 'https://api.ashbyhq.com/x', kind: 'json', ...(siteDoc ? { siteDoc: { pageUrl: ASHBY[0] } } : {}) }] };
    const res = await engine.dispatchFetch(JSON.stringify(body), {}, {});
    assert.equal(res.ok, true, JSON.stringify(res));
    return used;
  };
  const older: [string, string[]] = ['site-old', ['artifacts-v1']];
  const newer: [string, string[]] = ['site-new', ['artifacts-v1', 'site-doc-v1']];
  assert.deepEqual(await dispatch([older, newer], true), ['site-new']);
  assert.deepEqual(await dispatch([newer, older], true), ['site-new']);
  assert.deepEqual(await dispatch([older], true), ['site-old']);
});

// A twin document inside its adapter's maxBytes can still overflow the 4 MiB WASM input ceiling once it is escaped into
// a request. Production v2.8.66: npm's zod packument (4,183,150 bytes, 1,013 versions) became 4,620,326 bytes in the
// README check, the adapter failed as twin_exception and the scrape fell back to the plain page. The adapter's own
// result must stand; only the optional README step is skipped.
test('twin: a document that overflows WASM once escaped still returns the adapter result, not twin_exception', async () => {
  const versions: Record<string, { name: string; version: string }> = {};
  for (let i = 0; i < 80_000; i++) versions[`0.0.${i}`] = { name: 'bigpkg', version: `0.0.${i}` };
  const fullPackument = JSON.stringify({
    name: 'bigpkg',
    'dist-tags': { latest: '9.9.9' },
    description: 'Quote-heavy packument, like a package with a thousand versions.',
    license: 'MIT',
    readme: '',
    versions,
  });
  assert.ok(fullPackument.length < 4 * 1024 * 1024, 'fits the twin maxBytes, as zod did');
  const requested: string[] = [];
  const reply = await executeScrapeCall({
    payload: { url: 'https://www.npmjs.com/package/bigpkg', formats: ['markdown'], noCache: true },
    env: {},
    executeHubFetch: async (_target: unknown, body: string) => {
      const req = (JSON.parse(body) as { requests: Array<{ url: string }> }).requests[0]!;
      requested.push(req.url);
      let item: Record<string, unknown>;
      if (/registry\.npmjs\.org\/bigpkg(\/latest)?$/.test(req.url)) {
        const doc = req.url.endsWith('/latest') ? JSON.stringify({ name: 'bigpkg', version: '9.9.9', license: 'MIT' }) : fullPackument;
        item = { outcome: 'ok', status: 200, contentType: 'application/json', body: doc };
      } else if (req.url.includes('cdn.jsdelivr.net')) {
        item = { outcome: 'ok', status: 200, contentType: 'text/markdown', body: '# bigpkg\n\nREADME from the tarball.' };
      } else {
        item = { outcome: 'ok', status: 200, contentType: 'text/html', body: '<html><body><h1>Generic page</h1></body></html>' };
      }
      return {
        status: 200,
        via: 'agent:test',
        bodyText: JSON.stringify({ results: [{ id: 'r', url: req.url, finalUrl: req.url, ...item }] }),
      };
    },
  });
  const body = reply.body as { extractorId?: string; markdown?: string; warnings?: string[] };
  assert.equal(reply.status, 200);
  assert.equal(body.extractorId, 'npm-registry', `warnings: ${JSON.stringify(body.warnings)}; requested: ${JSON.stringify(requested)}`);
  assert.match(String(body.markdown), /bigpkg@9\.9\.9/);
  assert.ok(!(body.warnings ?? []).some((w) => /twin_exception/.test(w)), JSON.stringify(body.warnings));
});
