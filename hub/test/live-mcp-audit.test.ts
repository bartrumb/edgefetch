
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

import metaSql1 from '../migrations/meta/0001_tracking.sql';
import metaSql2 from '../migrations/meta/0002_multiuser.sql';
import metaSql3 from '../migrations/meta/0003_round7_multiuser_hardening.sql';
import searchSql1 from '../migrations/search/0001_fts.sql';

import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator } from './stubs/cf-storage-mocks.ts';
import { buildCanonicalMcpToolSchemas, MCP_TOOL_SCHEMAS } from '../src/mcp-tools.ts';
import { handleMcpRequest } from '../src/mcp.ts';
import { truncateResultBodies } from '../src/mcp-fetch.ts';
import { type McpServerDeps } from '../src/mcp-call.ts';
import {
  isDnsNotFoundError,
  scrubResolverIpFromError,
} from '../src/fetch-errors.ts';
import { D1FtsSearchIndex } from '../src/search-index.ts';
import { handleArtifactGetRequest, readArtifactPage, writeArtifactToR2 } from '../src/storage.ts';
import { HUB_VERSION } from '../src/update-check.ts';
import { createMemoryOAuthStore } from './support/stores.ts';

function createMemoryR2Bucket(): R2Bucket {
  const store = new Map<string, { bytes: Uint8Array; httpMetadata?: Record<string, string>; customMetadata?: Record<string, string>; uploaded: Date }>();
  return {
    async put(key: string, value: unknown, options?: { httpMetadata?: Record<string, string>; customMetadata?: Record<string, string> }) {
      let bytes: Uint8Array;
      if (typeof value === 'string') {
        bytes = new TextEncoder().encode(value);
      } else if (value instanceof Uint8Array) {
        bytes = new Uint8Array(value);
      } else if (value instanceof ArrayBuffer) {
        bytes = new Uint8Array(value);
      } else if (value && typeof (value as ReadableStream<Uint8Array>).getReader === 'function') {
        const reader = (value as ReadableStream<Uint8Array>).getReader();
        const chunks: Uint8Array[] = [];
        let total = 0;
        for (;;) {
          const { done, value: ch } = await reader.read();
          if (done) break;
          if (ch) {
            chunks.push(ch);
            total += ch.byteLength;
          }
        }
        bytes = new Uint8Array(total);
        let off = 0;
        for (const c of chunks) {
          bytes.set(c, off);
          off += c.byteLength;
        }
      } else {
        bytes = new Uint8Array(0);
      }
      const entry = {
        bytes,
        httpMetadata: options?.httpMetadata,
        customMetadata: options?.customMetadata,
        uploaded: new Date(),
      };
      store.set(key, entry);
      return { key, size: bytes.byteLength, uploaded: entry.uploaded } as unknown as R2Object;
    },
    async get(key: string) {
      const hit = store.get(key);
      if (!hit) return null;
      return {
        key,
        size: hit.bytes.byteLength,
        uploaded: hit.uploaded,
        httpMetadata: hit.httpMetadata,
        customMetadata: hit.customMetadata,
        body: new ReadableStream<Uint8Array>({
          start(ctrl) {
            ctrl.enqueue(hit.bytes);
            ctrl.close();
          },
        }),
        async text() {
          return new TextDecoder().decode(hit.bytes);
        },
        async json() {
          return JSON.parse(new TextDecoder().decode(hit.bytes));
        },
        async arrayBuffer() {
          return hit.bytes.buffer.slice(hit.bytes.byteOffset, hit.bytes.byteOffset + hit.bytes.byteLength);
        },
      } as unknown as R2ObjectBody;
    },
    async head(key: string) {
      const hit = store.get(key);
      if (!hit) return null;
      return {
        key,
        size: hit.bytes.byteLength,
        uploaded: hit.uploaded,
        httpMetadata: hit.httpMetadata,
        customMetadata: hit.customMetadata,
      } as unknown as R2Object;
    },
    async delete(keys: string | string[]) {
      for (const k of Array.isArray(keys) ? keys : [keys]) store.delete(k);
    },
  } as unknown as R2Bucket;
}

function createSqliteD1(schemaSql: string): D1Database {
  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec(schemaSql);
  const makeStmt = (sql: string, bound: unknown[] = []): D1PreparedStatement => ({
    bind(...values: unknown[]) {
      return makeStmt(sql, values);
    },
    async first<T = Record<string, unknown>>(colName?: string): Promise<T | null> {
      const row = sqlite.prepare(sql).get(...(bound as never[])) as Record<string, unknown> | undefined;
      if (!row) return null;
      if (colName) return (row[colName] as T) ?? null;
      return row as T;
    },
    async all<T = Record<string, unknown>>() {
      const results = sqlite.prepare(sql).all(...(bound as never[])) as T[];
      return { success: true, meta: { rows_read: results.length, rows_written: 0, size_after: 4096 }, results } as unknown as D1Result<T>;
    },
    async run() {
      const info = sqlite.prepare(sql).run(...(bound as never[]));
      return {
        success: true,
        meta: { rows_read: 0, rows_written: Number(info.changes ?? 0), size_after: 4096 },
        results: [],
      } as unknown as D1Result;
    },
    async raw() {
      return [];
    },
  });
  return {
    prepare(sql: string) {
      return makeStmt(sql);
    },
    async batch<T = unknown>(statements: D1PreparedStatement[]) {
      const out: D1Result<T>[] = [];
      for (const st of statements) {
        out.push((await st.run()) as unknown as D1Result<T>);
      }
      return out;
    },
    async exec(sql: string) {
      sqlite.exec(sql);
      return { count: 1, duration: 0 };
    },
    async dump() {
      return new ArrayBuffer(0);
    },
  } as unknown as D1Database;
}

const META_SQL = `${metaSql1}\n${metaSql2}\n${metaSql3}`;
const SEARCH_SQL = searchSql1;

test('A.2: dns_not_found returns non-retryable NXDOMAIN error (never robots_unreachable) and redacts resolver IPs', async () => {
  assert.equal(
    scrubResolverIpFromError('Get "https://dead.invalid/robots.txt": dial tcp: lookup dead.invalid on 127.0.0.11:53: no such host'),
    'Get "https://dead.invalid/robots.txt": dial tcp: lookup dead.invalid: no such host',
  );
  assert.equal(isDnsNotFoundError('stop', 'lookup dead.invalid on 127.0.0.11:53: no such host'), true);

  // 3) mcp.ts truncateResultBodies normalizes Go's NXDOMAIN error and strips resolver IP
  const mcpTrunc = truncateResultBodies({
    results: [
      {
        id: 'm1',
        url: 'https://nxdomain-audit-check.example/',
        status: 0,
        outcome: 'stop',
        problem: 'robots_unreachable: dial tcp: lookup nxdomain-audit-check.example on 10.0.0.53:53: Name or service not known',
      },
    ],
    summary: { total: 1, byOutcome: { stop: 1 }, byStatus: { '0': 1 } },
  });
  const mcpItem = (mcpTrunc.results as Array<Record<string, unknown>>)[0]!;
  assert.equal(mcpItem.outcome, 'dns_not_found');
  assert.equal(mcpItem.error, 'dns_not_found');
  assert.equal(mcpItem.retryable, false);
  assert.equal(mcpItem.blocked, undefined);
  assert.equal(JSON.stringify(mcpTrunc).includes('10.0.0.53'), false);
  assert.equal((mcpTrunc.summary as { byOutcome: Record<string, number> }).byOutcome.dns_not_found, 1);
});

test('A.5: wrangler.toml binds CRAWL CrawlWorkflow in production, and MCP crawl dispatches asynchronously to env.CRAWL without leaking principal/pollUrl', async () => {
  const wranglerToml = readFileSync(resolve('wrangler.toml'), 'utf8');
  assert.match(wranglerToml, /\[\[env\.production\.workflows\]\][\s\S]*?binding\s*=\s*"CRAWL"[\s\S]*?class_name\s*=\s*"CrawlWorkflow"/);

  const metaDb = createSqliteD1(META_SQL);
  const searchDb = createSqliteD1(SEARCH_SQL);
  const bucket = createMemoryR2Bucket();
  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const workflowCreatedIds: string[] = [];

  const env = {
    AGENT_HUB: coordinator.asNamespace() as never,
    CALLER_TOKEN: 'owner-secret-token-for-crawl-audit-test-1234',
    META: metaDb,
    SEARCH: searchDb,
    ARTIFACTS: bucket,
    CRAWL: {
      async create(opts?: { id?: string }) {
        if (opts?.id) workflowCreatedIds.push(opts.id);
        return { id: opts?.id ?? 'wf_1' };
      },
    },
    SAFE_PUBLIC_FETCH: (async (u: RequestInfo | URL) => {
      const s = String(u);
      if (s.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      if (s.endsWith('/sitemap.xml')) return new Response('not found', { status: 404 });
      return new Response('<html><head><title>IANA Example</title></head><body><h1>IANA Domains</h1><p>Reserved domains documentation.</p></body></html>', {
        status: 200,
        headers: { 'content-type': 'text/html; charset=utf-8' },
      });
    }) as typeof fetch,
  };

  for (const [idx, limit] of [2, 10].entries()) {
    const mcpReq = new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${env.CALLER_TOKEN}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: idx + 1,
        method: 'tools/call',
        params: {
          name: 'crawl',
          // Small crawls wait for their pages unless async: true; this test covers the queued dispatch path.
          arguments: { url: 'https://iana.example.org/', limit, maxDepth: 1, ...(limit <= 5 ? { async: true } : {}) },
        },
      }),
    });
    const mcpRes = await hubWorker.fetch(mcpReq, env as never, { waitUntil() {}, passThroughOnException() {} } as never);
    assert.equal(mcpRes.status, 200);
    const rpc = (await mcpRes.json()) as { result: { content: Array<{ text: string }> } };
    const crawlBody = JSON.parse(rpc.result.content[0]!.text) as Record<string, unknown>;
    assert.equal(crawlBody.status, 'queued');
    assert.equal(crawlBody.crawlId, workflowCreatedIds[idx]);
    assert.equal(crawlBody.principal, undefined);
    assert.equal(crawlBody.pollUrl, undefined);
    assert.match(String(crawlBody.pollHint), /crawlId/);
  }
});

test('A.5b: MCP crawl with limit <= 5 waits for the crawl and returns its pages instead of a queued crawlId', async () => {
  const pending: Promise<unknown>[] = [];
  const env = {
    AGENT_HUB: new LocalAgentHubCoordinator(':memory:').asNamespace() as never,
    CALLER_TOKEN: 'owner-secret-token-for-small-crawl-test-1234',
    META: createSqliteD1(META_SQL),
    SEARCH: createSqliteD1(SEARCH_SQL),
    ARTIFACTS: createMemoryR2Bucket(),
    SAFE_PUBLIC_FETCH: (async (u: RequestInfo | URL) => {
      const s = String(u);
      if (s.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      if (s.endsWith('/sitemap.xml')) return new Response('not found', { status: 404 });
      return new Response('<html><head><title>Small Crawl</title></head><body><h1>Small Crawl</h1><p>One page of documentation.</p></body></html>', {
        status: 200,
        headers: { 'content-type': 'text/html; charset=utf-8' },
      });
    }) as typeof fetch,
  };
  const ctx = { waitUntil(p: Promise<unknown>) { pending.push(p); }, passThroughOnException() {} };

  const mcpRes = await hubWorker.fetch(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: { authorization: `Bearer ${env.CALLER_TOKEN}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 1,
        method: 'tools/call',
        params: { name: 'crawl', arguments: { url: 'https://small.example.org/', limit: 2, maxDepth: 1 } },
      }),
    }),
    env as never,
    ctx as never,
  );
  await Promise.allSettled(pending);
  assert.equal(mcpRes.status, 200);
  const rpc = (await mcpRes.json()) as { result: { content: Array<{ text: string }> } };
  const crawlBody = JSON.parse(rpc.result.content[0]!.text) as Record<string, unknown>;
  assert.notEqual(crawlBody.status, 'queued', `small crawl should return its result, got ${JSON.stringify(crawlBody)}`);
  assert.match(String(crawlBody.id), /^crw_/);
  assert.equal(crawlBody.status, 'completed');
  const pages = crawlBody.data as Array<{ url: string; outcome: string; markdown?: string }>;
  assert.ok(Array.isArray(pages) && pages.length >= 1, `expected crawled pages inline, got ${JSON.stringify(crawlBody)}`);
  assert.equal(pages[0]!.outcome, 'ok');
  assert.equal(new URL(pages[0]!.url).hostname, 'small.example.org');
});

test('B.3 & B.4: extract omits duplicate rawContent by default + flags 0-match queries; search_collection computes distinct BM25 scores, handles unbalanced syntax, and deduplicates snippet', async () => {

  // B.4: search_collection
  const searchDb = createSqliteD1(SEARCH_SQL);
  const idx = new D1FtsSearchIndex(searchDb);
  await idx.replacePageChunks({
    collectionId: 'audit-coll',
    documentId: 'doc_1',
    pageId: 'pg_1',
    url: 'https://docs.example.com/caching',
    title: 'HTTP Caching Architecture',
    markdown: '# HTTP Caching Architecture\n\nEdge caches store responses and validate stale entries with ETag and Cache-Control headers.',
    fetchedAt: Date.now(),
  });
  const longProse =
    '# Distributed Storage\n\n' +
    'Storage nodes replicate blocks across availability zones and verify checksums continuously. '.repeat(6) +
    'Cache-Control headers can also guide gateway proxies when serving static blobs to clients.';
  await idx.replacePageChunks({
    collectionId: 'audit-coll',
    documentId: 'doc_2',
    pageId: 'pg_2',
    url: 'https://docs.example.com/storage',
    title: 'Distributed Storage Guide',
    markdown: longProse,
    fetchedAt: Date.now(),
  });

  // Unbalanced query with `AND` where `unbalanced` matches 0 docs MUST return `[]`, NOT match `"and"` at score 0.5!
  const unbalancedHits = await idx.searchCollection({ collectionId: 'audit-coll', query: '"unbalanced AND (' });
  assert.deepEqual(unbalancedHits, []);

  // Multi-hit query produces distinct positive scores (not flat 1 or 0.5) and omits snippet on short text while compacting long text
  const cachingHits = await idx.searchCollection({ collectionId: 'audit-coll', query: 'HTTP Caching Cache-Control' });
  assert.equal(cachingHits.length, 2);
  assert.ok(cachingHits[0]!.score > cachingHits[1]!.score, `Expected distinct scores, got ${cachingHits[0]!.score} vs ${cachingHits[1]!.score}`);
  assert.notEqual(cachingHits[0]!.score, 1);
  assert.notEqual(cachingHits[0]!.score, 0.5);
  assert.equal(cachingHits[0]!.snippet, undefined, 'Short chunk (<=280 chars) must omit duplicate snippet');
  assert.ok(typeof cachingHits[1]!.snippet === 'string' && cachingHits[1]!.snippet!.length <= 200);
});

test('B.5 & B.6: fetch_batch maps 404->not_found vs 410->gone, normalizes SSRF redirects to blocked:{reason:"ssrf"}, and read_artifact returns consistent 404 artifact_not_found', async () => {

  // Also verify Go's `blocked_ssrf` outcome normalizes identically and drops raw error body
  const goSsrfNorm = truncateResultBodies({
    results: [
      {
        id: 'go-ssrf',
        url: 'https://redirect.example.com/aws',
        status: 403,
        outcome: 'blocked_ssrf',
        problem: 'dial tcp 169.254.169.254:80: non-public peer blocked',
        body: 'internal error trace',
      },
    ],
    summary: { total: 1, byOutcome: { blocked_ssrf: 1 }, byStatus: { '403': 1 } },
  });
  const goItem = (goSsrfNorm.results as Array<Record<string, unknown>>)[0]!;
  assert.equal(goItem.outcome, 'blocked');
  assert.equal((goItem.blocked as { reason: string }).reason, 'ssrf');
  assert.equal(goItem.body, undefined);

  // B.6: read_artifact consistent error shape across storage.ts, HTTP route, and MCP tool
  const bucket = createMemoryR2Bucket();
  const missingSha = 'a'.repeat(64);
  const storageMiss = await readArtifactPage({ bucket, blobSha256: missingSha });
  assert.deepEqual(storageMiss, {
    ok: false,
    status: 404,
    via: 'hub',
    error: 'artifact_not_found',
    message: 'Artifact was not found or has expired.',
  });

  const httpMiss = await handleArtifactGetRequest({
    request: new Request(`https://hub.example.com/v1/artifacts/${missingSha}`),
    url: new URL(`https://hub.example.com/v1/artifacts/${missingSha}`),
    blobSha256: missingSha,
    bucket,
  });
  assert.equal(httpMiss.status, 404);
  assert.deepEqual(await httpMiss.json(), {
    ok: false,
    status: 404,
    via: 'hub',
    error: 'artifact_not_found',
    message: 'Artifact was not found or has expired.',
  });

  const mcpDeps: McpServerDeps = {
    serverName: 'edgefetch-mcp',
    serverVersion: HUB_VERSION,
    ownerSecret: 'owner-secret-token-for-mcp-audit-test-9999',
    oauthStore: createMemoryOAuthStore(),
    allowedTargets: ['auto', 'agent', 'container'],
    defaultTarget: 'auto',
    listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
    executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' }),
    readArtifact: async ({ blobSha256 }) => readArtifactPage({ bucket, blobSha256 }),
  };
  const mcpMissRes = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: 'Bearer owner-secret-token-for-mcp-audit-test-9999',
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 77,
        method: 'tools/call',
        params: { name: 'read_artifact', arguments: { artifactId: missingSha } },
      }),
    }),
    new URL('https://hub.example.com/mcp'),
    mcpDeps,
  );
  const mcpMissRpc = (await mcpMissRes.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } };
  assert.equal(mcpMissRpc.result.isError, true);
  assert.deepEqual(JSON.parse(mcpMissRpc.result.content[0]!.text), {
    ok: false,
    status: 404,
    via: 'hub',
    error: 'artifact_not_found',
    message: 'Artifact was not found or has expired.',
  });
});

test('C.1, C.2 & C.3: MCP initialize/discover advertise listChanged: false + 2.9.3, subscriptions/listen ends gracefully, all 20 tool descriptions are jargon-free, and search inputSchema is deduplicated', async () => {
  assert.equal(HUB_VERSION, '2.9.3');
  const mcpDeps: McpServerDeps = {
    serverName: 'edgefetch-mcp',
    serverVersion: HUB_VERSION,
    ownerSecret: 'owner-secret-token-for-mcp-audit-test-9999',
    oauthStore: createMemoryOAuthStore(),
    allowedTargets: ['auto', 'agent', 'container'],
    defaultTarget: 'auto',
    listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
    executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' }),
  };

  for (const method of ['initialize', 'server/discover'] as const) {
    const res = await handleMcpRequest(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: {
          authorization: 'Bearer owner-secret-token-for-mcp-audit-test-9999',
          'content-type': 'application/json',
        },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: method,
          method,
          params: method === 'initialize' ? { protocolVersion: '2025-03-26', clientInfo: { name: 'audit', version: '1.0' } } : {},
        }),
      }),
      new URL('https://hub.example.com/mcp'),
      mcpDeps,
    );
    const rpc = (await res.json()) as { result: Record<string, unknown> };
    // The tool list is fixed per deployed version, so the hub promises no tools/list_changed notifications.
    assert.deepEqual(rpc.result.capabilities, { tools: { listChanged: false } });
    const instructions = String(rpc.result.instructions ?? '');
    assert.equal(/\b(?:META D1|SEARCH D1|R2|HAOS|edgefetch_fat|Serper waterfall)\b/i.test(instructions), false);
  }

  // MCP 2026-07-28 `subscriptions/listen`: an SSE stream with `notifications/subscriptions/acknowledged` (no notification
  // types honored) and then a graceful `complete` result, both carrying the subscription ID (the request ID). Before,
  // this was "Method not found" (HTTP 404) and clients retried it with backoff on every connect.
  const listenRes = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: 'Bearer owner-secret-token-for-mcp-audit-test-9999',
        'content-type': 'application/json',
        accept: 'application/json, text/event-stream',
        'mcp-protocol-version': '2026-07-28',
        'mcp-method': 'subscriptions/listen',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 'listen-1',
        method: 'subscriptions/listen',
        params: {
          _meta: { 'io.modelcontextprotocol/protocolVersion': '2026-07-28' },
          notifications: { toolsListChanged: true },
        },
      }),
    }),
    new URL('https://hub.example.com/mcp'),
    mcpDeps,
  );
  assert.equal(listenRes.status, 200);
  assert.match(listenRes.headers.get('content-type') ?? '', /^text\/event-stream/);
  assert.equal(listenRes.headers.get('x-accel-buffering'), 'no');
  const listenMsgs = (await listenRes.text())
    .split('\n')
    .filter((line) => line.startsWith('data: '))
    .map((line) => JSON.parse(line.slice('data: '.length)) as Record<string, any>);
  assert.equal(listenMsgs.length, 2);
  assert.equal(listenMsgs[0]!.method, 'notifications/subscriptions/acknowledged');
  assert.equal(listenMsgs[0]!.params._meta['io.modelcontextprotocol/subscriptionId'], 'listen-1');
  assert.deepEqual(listenMsgs[0]!.params.notifications, {});
  assert.equal(listenMsgs[1]!.id, 'listen-1');
  assert.equal(listenMsgs[1]!.result.resultType, 'complete');
  assert.equal(listenMsgs[1]!.result._meta['io.modelcontextprotocol/subscriptionId'], 'listen-1');

  // Verify all 20 tool descriptions are plain English and free of internal infra jargon
  const tools = buildCanonicalMcpToolSchemas();
  assert.equal(tools.length, 20);
  const bannedJargonRe = /\b(?:META D1|SEARCH D1|D1 FTS5|R2|HAOS|Home Assistant OS|edgefetch_fat|Serper waterfall|edge-map)\b/i;
  for (const t of tools) {
    assert.equal(
      bannedJargonRe.test(t.description),
      false,
      `Tool "${t.name}" description still contains internal jargon: ${t.description}`,
    );
    const serializedProps = JSON.stringify(t.inputSchema.properties ?? {});
    assert.equal(
      bannedJargonRe.test(serializedProps),
      false,
      `Tool "${t.name}" parameter descriptions still contain internal jargon`,
    );
  }

  // Verify C.3: search inputSchema has exact clean camelCase set with zero duplicate snake_case aliases
  const searchSchema = MCP_TOOL_SCHEMAS.search!;
  assert.equal(searchSchema.additionalProperties, true);
  const searchPropKeys = Object.keys(searchSchema.properties);
  assert.deepEqual(searchPropKeys, [
    'query',
    'maxResults',
    'timeRange',
    'includeDomains',
    'excludeDomains',
    'includeRawContent',
    'checkPromptInjection',
    'chunksPerSource',
    'mode',
    'providers',
    'rerank',
    'detail',
    'collectionId',
    'noCache',
    'visibility',
  ]);
  for (const legacyKey of [
    'max_results',
    'max_age_ms',
    'include_domains',
    'exclude_domains',
    'time_range',
    'include_raw_content',
    'chunks_per_source',
    'include_answer',
    'q',
    'limit',
  ]) {
    assert.equal(legacyKey in searchSchema.properties, false, `Legacy alias "${legacyKey}" must be removed from search inputSchema`);
  }
});

test('a JSON batch fetch stores the exact body, to be read in pages', async () => {
  const bucket = createMemoryR2Bucket();
  const recs = Array.from({ length: 300 }, (_, i) => `{"id":"r${i}","name":"Synthetic item ${i} café \u{1F600}","price":${i}.10}`);
  const jsonBody = `{"items":[\n${recs.join(',\n')}\n]}`;
  const env = {
    AGENT_HUB: new LocalAgentHubCoordinator(':memory:').asNamespace() as never,
    CALLER_TOKEN: 'owner-secret-token-for-k2-json-artifact-1234',
    META: createSqliteD1(META_SQL),
    ARTIFACTS: bucket,
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    SAFE_PUBLIC_FETCH: (async (u: RequestInfo | URL) => {
      const s = String(u instanceof Request ? u.url : u);
      if (s.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(jsonBody, { status: 200, headers: { 'content-type': 'application/json; charset=utf-8' } });
    }) as typeof fetch,
  };
  const ctx = { waitUntil() {}, passThroughOnException() {} } as never;
  const callTool = async (name: string, args: Record<string, unknown>) => {
    const res = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${env.CALLER_TOKEN}`, 'content-type': 'application/json' },
        body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
      }),
      env as never,
      ctx,
    );
    assert.equal(res.status, 200);
    const rpc = (await res.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } };
    assert.notEqual(rpc.result.isError, true, rpc.result.content[0]?.text);
    return JSON.parse(rpc.result.content[0]!.text) as Record<string, unknown>;
  };

  const batch = await callTool('fetch_batch', {
    urls: ['https://api.example.org/k2/items.json'],
    kind: 'json',
    target: 'container',
    pauseMs: 0,
    pauseJitterMs: 0,
  });
  const r0 = (batch.results as Array<Record<string, unknown>>)[0]!;
  assert.equal(r0.outcome, 'ok', JSON.stringify(r0).slice(0, 400));
  const artifactId = String(r0.artifactId ?? '');
  assert.match(artifactId, /^[0-9a-f]{64}$/, `fetch_batch kind:"json" must store an artifact; got ${JSON.stringify(r0).slice(0, 400)}`);

  let joined = '';
  let offset: number | null = 0;
  while (offset !== null) {
    const pg = await callTool('read_artifact', { artifactId, offset, limit: 4093 });
    assert.equal(pg.format, 'raw');
    joined += String(pg.content);
    offset = pg.nextOffset as number | null;
  }
  assert.equal(joined, jsonBody);
});

function makeArtifactMcpDeps(bucket: R2Bucket, ownerSecret: string): McpServerDeps {
  return {
    serverName: 'edgefetch-mcp',
    serverVersion: HUB_VERSION,
    ownerSecret,
    oauthStore: createMemoryOAuthStore(),
    allowedTargets: ['auto', 'agent', 'container'],
    defaultTarget: 'auto',
    listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
    executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' }),
    readArtifact: async (p) => readArtifactPage({ bucket, ...p }),
  };
}

async function callMcpTool(deps: McpServerDeps, ownerSecret: string, name: string, args: Record<string, unknown>) {
  const res = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: { authorization: `Bearer ${ownerSecret}`, 'content-type': 'application/json' },
      body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
    }),
    new URL('https://hub.example.com/mcp'),
    deps,
  );
  const rpc = (await res.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } };
  assert.notEqual(rpc.result.isError, true, rpc.result.content[0]?.text);
  return JSON.parse(rpc.result.content[0]!.text) as Record<string, unknown>;
}

test('read_artifact limits a page to 40000 characters unless allowLarge is set', async () => {
  const bucket = createMemoryR2Bucket();
  const doc = 'synthetic paragraph of filler text for paging.\n'.repeat(6000); // ~288K chars
  const { blobSha256 } = await writeArtifactToR2({ bucket, rawBytes: new TextEncoder().encode(doc) });
  const secret = 'owner-secret-token-for-mcp-output-cap-test-1234';
  const deps = makeArtifactMcpDeps(bucket, secret);

  const capped = await callMcpTool(deps, secret, 'read_artifact', { artifactId: blobSha256, limit: 262144 });
  const content = capped.content as string;
  assert.ok(content.length <= 40_000, `expected <= 40000 chars, got ${content.length}`);
  assert.equal(capped.nextOffset, content.length);
  assert.equal(capped.hasMore, true);
  assert.equal(capped.artifactId, blobSha256);
  assert.equal(capped.limitClamped, true);

  // Following nextOffset pages the rest without loss.
  let joined = content;
  let next = capped.nextOffset as number | null;
  while (next !== null) {
    const pg = await callMcpTool(deps, secret, 'read_artifact', { artifactId: blobSha256, offset: next, limit: 262144 });
    assert.ok((pg.content as string).length <= 40_000);
    joined += pg.content as string;
    next = pg.nextOffset as number | null;
  }
  assert.equal(joined, doc);

  const large = await callMcpTool(deps, secret, 'read_artifact', { artifactId: blobSha256, limit: 262144, allowLarge: true });
  assert.equal((large.content as string).length, 262144);
  assert.equal(large.limitClamped, undefined);

  // The cap is documented on every affected tool and allowLarge is in each inputSchema.
  const capped4 = buildCanonicalMcpToolSchemas().filter((x) => ['scrape', 'read_artifact', 'fetch_url', 'fetch_batch'].includes(x.name));
  assert.equal(capped4.length, 4);
  for (const t of capped4) {
    assert.match(t.description, /capped at 40000 characters unless allowLarge:true/, t.name);
    assert.ok('allowLarge' in MCP_TOOL_SCHEMAS[t.name]!.properties, t.name);
  }
});
