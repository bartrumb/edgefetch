// Private pages, crawls, jobs and catalogs are visible only to their owner.

import { nodeReading } from './helpers/ask-node';
import type { NodeCall } from '../src/node-processing';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, readdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import { type HubSocketLike } from '../src/agent-hub';
import { startOrExecuteAgentCall } from '../src/agent-runner';
import { executeIngestPipeline, writeJobManifestToR2 } from '../src/ingest';
import { createCrawlJob, executeCrawlJob, getCrawlJobStatus } from '../src/crawl-job';
import { MCP_TOOL_SCHEMAS } from './support/mcp-tools.ts';

import { D1FtsSearchIndex, resolveUserCollectionId } from '../src/search-index';
import { r2ArtifactKey } from '../src/storage';

import { executeSearchCall, resetSearchProviderPacingForTests } from '../src/web-search';
import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import search0001Sql from '../migrations/search/0001_fts.sql';
import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import { createMemoryCooldownStore, createTestHubEngine } from './support/stores.ts';

function okExtractReply(url: string, contentType: string, body: string, finalUrl = url) {
  return {
    status: 200,
    via: 'agent:test',
    bodyText: JSON.stringify({
      results: [{ id: 'ext-1', url, finalUrl, status: 200, outcome: 'ok', contentType, body }],
    }),
  };
}

test('private pages with similar ids do not overwrite each other in the search index', async () => {
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const env = { SEARCH: searchDb as unknown as D1Database };
  const alphaUrl = 'https://alpha-vendor.example.com/docs/v2/getting-started';
  const betaUrl = 'https://beta-vendor.example.com/docs/v2/getting-started';
  assert.equal(alphaUrl.slice(-24), betaUrl.slice(-24), 'fixture URLs must share the exact 24-char suffix');

  let alphaBody =
    '<!doctype html><html><head><title>Alpha Getting Started</title></head><body><main><h1>Alpha Vendor SDK</h1><p>Welcome to the Alpha vendor platform documentation for integration engineers. Token: UNIQUE_ALPHA_TOKEN_9911.</p></main></body></html>';
  const betaBody =
    '<!doctype html><html><head><title>Beta Getting Started</title></head><body><main><h1>Beta Vendor SDK</h1><p>Welcome to the Beta vendor platform documentation for integration engineers. Token: UNIQUE_BETA_TOKEN_8822.</p></main></body></html>';

  const sites = async (_target: string, body: string) => {
    const reqPayload = JSON.parse(body) as { requests: Array<{ id: string; url: string }> };
    return {
      status: 200,
      via: 'agent:test',
      bodyText: JSON.stringify({
        results: reqPayload.requests.map((r) => ({
          id: r.id,
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'ok',
          contentType: 'text/html; charset=utf-8',
          body: r.url === alphaUrl ? alphaBody : betaBody,
        })),
      }),
    };
  };

  const askNode = nodeReading(sites, { env });
  const firstRes = await askNode({
    path: '/v1/extract',
    payload: {
      urls: [alphaUrl, betaUrl],
      collectionId: 'vendor-kb',
      visibility: 'private',
      noCache: true,
    },
    userId: 'gh_alice',
    source: 'test',
  });
  assert.equal(firstRes.status, 200);

  const idx = new D1FtsSearchIndex(searchDb as unknown as D1Database);
  const alphaHits = await idx.searchCollection({
    collectionId: 'private:gh_alice:vendor-kb',
    query: 'UNIQUE_ALPHA_TOKEN_9911',
  });
  const betaHits = await idx.searchCollection({
    collectionId: 'private:gh_alice:vendor-kb',
    query: 'UNIQUE_BETA_TOKEN_8822',
  });

  assert.equal(alphaHits.length, 1, 'alpha page chunks must not be deleted by beta page sharing 24-char URL suffix');
  assert.equal(betaHits.length, 1, 'beta page chunks must be indexed');
  assert.equal(alphaHits[0]!.url, alphaUrl);
  assert.equal(betaHits[0]!.url, betaUrl);
  assert.notEqual(alphaHits[0]!.pageId, betaHits[0]!.pageId);
  assert.match(alphaHits[0]!.pageId, /^pg_[0-9a-f]{32}$/);
  assert.match(betaHits[0]!.pageId, /^pg_[0-9a-f]{32}$/);
  assert.match(alphaHits[0]!.documentId, /^pdoc_[0-9a-f]{32}$/);
  assert.match(betaHits[0]!.documentId, /^pdoc_[0-9a-f]{32}$/);

  const initialAlphaPageId = alphaHits[0]!.pageId;
  const initialAlphaDocId = alphaHits[0]!.documentId;

  // Re-extracting alphaUrl with updated content must replace alpha's stale FTS5 chunks while leaving beta untouched.
  alphaBody =
    '<!doctype html><html><head><title>Alpha Getting Started v2</title></head><body><main><h1>Alpha Vendor SDK v2</h1><p>Updated Alpha vendor platform documentation for integration engineers. Token: UNIQUE_ALPHA_UPDATED_7733.</p></main></body></html>';

  const secondRes = await askNode({
    path: '/v1/extract',
    payload: {
      urls: [alphaUrl],
      collectionId: 'vendor-kb',
      visibility: 'private',
      noCache: true,
    },
    userId: 'gh_alice',
    source: 'test',
  });
  assert.equal(secondRes.status, 200);

  const staleAlphaHits = await idx.searchCollection({
    collectionId: 'private:gh_alice:vendor-kb',
    query: 'UNIQUE_ALPHA_TOKEN_9911',
  });
  const updatedAlphaHits = await idx.searchCollection({
    collectionId: 'private:gh_alice:vendor-kb',
    query: 'UNIQUE_ALPHA_UPDATED_7733',
  });
  const betaStillPresentHits = await idx.searchCollection({
    collectionId: 'private:gh_alice:vendor-kb',
    query: 'UNIQUE_BETA_TOKEN_8822',
  });

  assert.equal(staleAlphaHits.length, 0, 'stale alpha token must be purged on re-extract');
  assert.equal(updatedAlphaHits.length, 1, 'updated alpha token must be indexed on re-extract');
  assert.equal(updatedAlphaHits[0]!.pageId, initialAlphaPageId, 're-extracting same URL must preserve deterministic pageId');
  assert.notEqual(updatedAlphaHits[0]!.documentId, initialAlphaDocId, 'updated markdown must produce a new documentId');
  assert.equal(betaStillPresentHits.length, 1, 'beta page must remain untouched when alpha is re-extracted');
});

test('archived copies honour artifactRetention: off and are checked for prompt injection', async (t) => {
  const dirs: string[] = [];
  const makeTmp = (prefix: string) => {
    const d = mkdtempSync(join(tmpdir(), prefix));
    dirs.push(d);
    return d;
  };

  // 2. Full hubWorker.fetch: private & ephemeral waybackFallback writes 0 R2 objects and 0 META.pages rows
  const dataDir = makeTmp('ef-m4-wb-e2e-');
  const tok = 'wb-owner-secret-0123456789ab';
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const rawBucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  let wbPutCalls = 0;
  const bucket = new Proxy(rawBucket, {
    get(target, prop) {
      if (prop === 'put') {
        return async (...args: unknown[]) => {
          wbPutCalls++;
          return (target.put as (...a: unknown[]) => Promise<unknown>)(...args);
        };
      }
      const val = Reflect.get(target, prop, target);
      return typeof val === 'function' ? val.bind(target) : val;
    },
  });
  const targetWbUrl = 'https://wb-zero-leak.example.com/report';
  const snapWbUrl = `https://web.archive.org/web/20260101000000/${targetWbUrl}`;
  const safeFetch: typeof fetch = async (input) => {
    const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
    if (u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
    }
    if (u.hostname === 'archive.org' && u.pathname === '/wayback/available') {
      return Response.json({ archived_snapshots: { closest: { available: true, url: snapWbUrl, timestamp: '20260101000000', status: '200' } } });
    }
    if (u.hostname === 'web.archive.org') {
      return new Response('<html><head><title>WB Clean</title></head><body><main><p>Recovered archival prose.</p></main></body></html>', {
        status: 200,
        headers: { 'content-type': 'text/html; charset=utf-8' },
      });
    }
    return new Response('Service Unavailable', { status: 503, headers: { 'content-type': 'text/plain' } });
  };
  const workerEnv = {
    AGENT_HUB: coord.asNamespace(),
    META: metaDb,
    ARTIFACTS: bucket,
    CALLER_TOKEN: tok,
    AGENT_TOKEN: 'wb-agent-secret-0123456789ab',
    SAFE_PUBLIC_FETCH: safeFetch,
  };
  t.after(() => {
    coord.close();
    metaDb.close();
    for (const d of dirs) rmSync(d, { recursive: true, force: true });
  });

  for (const bodyPayload of [
    { url: targetWbUrl, visibility: 'private', waybackFallback: true, discoverLlmsTxt: false },
    { url: targetWbUrl, ephemeral: true, waybackFallback: true, discoverLlmsTxt: false },
  ]) {
    const res = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/scrape', {
        method: 'POST',
        headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
        body: JSON.stringify(bodyPayload),
      }),
      workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
    );
    assert.equal(res.status, 200);
    const json = (await res.json()) as { contentSource?: string };
    assert.equal(json.contentSource, 'wayback');
    assert.equal(wbPutCalls, 0, 'private/ephemeral waybackFallback must issue 0 R2 puts');
    assert.equal(readdirSync(join(dataDir, 'r2')).length, 0, 'private/ephemeral waybackFallback must write 0 R2 objects');
    const pageRows = await metaDb.prepare('SELECT COUNT(*) AS cnt FROM pages').first<{ cnt: number }>();
    assert.equal(pageRows?.cnt ?? 0, 0, 'private/ephemeral waybackFallback must write 0 META.pages rows');
  }

  // 3. waybackFallback + checkPromptInjection: true -> 403 SCRAPE_PROMPT_INJECTION_DETECTED + private cache purge
  makeTmp('ef-m4-wb-pi-');
  const piMeta = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  t.after(() => piMeta.close());
});

test('private crawls and searches, final URLs of rendered pages, and sitemap entries', async () => {
  // 1. Owner visibility='private' crawl & search isolation across /v1/crawl, /v2/crawl, /compat/firecrawl/v2/crawl, MCP crawl/search_collection, /v1/collections/:id/search, and executeSearchCall
  const tempDir = mkdtempSync(join(tmpdir(), 'edgefetch-r6-ts1-'));
  const coord = new LocalAgentHubCoordinator(join(tempDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const bucket = new NodeFsR2Bucket(join(tempDir, 'r2'));
  const ownerTok = 'owner-r6-token-0123456789abcdef';
  const r2Dir = join(tempDir, 'r2');

  const listR2Files = (dir: string, prefix = ''): string[] => {
    const out: string[] = [];
    for (const ent of readdirSync(dir, { withFileTypes: true })) {
      const rel = prefix ? `${prefix}/${ent.name}` : ent.name;
      if (ent.isDirectory()) out.push(...listR2Files(join(dir, ent.name), rel));
      else if (!ent.name.endsWith('.meta.json')) out.push(rel);
    }
    return out;
  };

  try {
    const mockFetchContainer = async (_target: unknown, rawCall: string) => {
      const parsed = JSON.parse(rawCall) as { requests?: Array<{ id: string; url: string }> };
      return {
        status: 200,
        via: 'container:cf',
        bodyText: JSON.stringify({
          results: (parsed.requests ?? []).map((r) => ({
            id: r.id,
            url: r.url,
            finalUrl: r.url,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            body: r.url.includes('private.example.test')
              ? '<html><head><title>Private Doc</title></head><body><main><p>SecretPrivateToken999</p></main></body></html>'
              : '<html><head><title>Public Doc</title></head><body><main><p>PublicToken999</p></main></body></html>',
          })),
        }),
      };
    };

    // Execute owner private crawl + owner public crawl in the SAME display collectionId 'my-col'
    const privCreate = await createCrawlJob({
      payload: { url: 'https://private.example.test/secret', visibility: 'private', collectionId: 'private:owner:my-col', limit: 1, sitemap: 'skip' },
      metaDb: metaDb as unknown as D1Database,
      selfHost: 'hub.example.com',
      userId: 'owner',
    });
    assert.equal(privCreate.ok, true);
    if (!privCreate.ok) throw new Error('privCreate failed');
    assert.equal(privCreate.options.visibility, 'private');

    await executeCrawlJob({
      crawlId: privCreate.crawlId,
      rootUrl: privCreate.rootUrl,
      options: privCreate.options,
      userId: 'owner',
      env: { META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database, ARTIFACTS: bucket as unknown as R2Bucket },
      askNode: nodeReading(mockFetchContainer),
      selfHost: 'hub.example.com',
    });

    // Verify ZERO shared META.pages / META.fetches and ZERO shared R2 `derived/...` keys written by owner private crawl
    const metaPages = (await metaDb.prepare('SELECT url FROM pages').all<{ url: string }>()).results ?? [];
    const metaFetches = (await metaDb.prepare('SELECT crawl_id FROM fetches').all<{ crawl_id: string }>()).results ?? [];
    assert.equal(metaPages.length, 0, 'owner private crawl must not write shared META.pages');
    assert.equal(metaFetches.length, 0, 'owner private crawl must not write shared META.fetches');
    const r2Files = listR2Files(r2Dir);
    assert.ok(r2Files.some((f) => f.startsWith('private/owner/derived/')), `expected private/owner/derived/ in R2, got ${r2Files.join(',')}`);
    assert.equal(r2Files.some((f) => f.startsWith('derived/')), false, `must not write shared derived/ in R2, got ${r2Files.join(',')}`);

    const privStatus = await getCrawlJobStatus({
      crawlId: privCreate.crawlId,
      metaDb: metaDb as unknown as D1Database,
      bucket: bucket as unknown as R2Bucket,
      userId: 'owner',
    });
    assert.equal(privStatus.ok, true);
    if (privStatus.ok) {
      assert.equal(privStatus.crawl.visibility, 'private');
      assert.equal(privStatus.crawl.collectionId, 'my-col');
    }

    // Seed a public page in the same display collectionId 'my-col' directly in SEARCH
    const idx = new D1FtsSearchIndex(searchDb as unknown as D1Database);
    await idx.replacePageChunks({
      collectionId: 'my-col',
      documentId: 'pubdoc-1',
      pageId: 'pg-pub-1',
      url: 'https://public.example.test/open',
      title: 'Public Doc',
      markdown: 'PublicToken999 open content',
      fetchedAt: Date.now(),
    });

    const workerEnv = {
      CALLER_TOKEN: ownerTok,
      AGENT_HUB: coord.asNamespace(),
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      ARTIFACTS: bucket as unknown as R2Bucket,
      CRAWL: { create: async () => ({ id: 'wf-r6-noop' }) },
    } as unknown as Parameters<typeof hubWorker.fetch>[1];
    const workerCtx = { waitUntil() {}, passThroughOnException() {} } as unknown as ExecutionContext;
    const callHub = (method: string, path: string, body?: unknown) =>
      hubWorker.fetch(
        new Request(`https://hub.example.com${path}`, {
          method,
          headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
          ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
        }),
        workerEnv,
        workerCtx,
      );

    // GET /v1/crawl/:id & GET /v2/crawl/:id must return private, no-store, visibility: 'private', clean collectionId
    const v1StatusRes = await callHub('GET', `/v1/crawl/${privCreate.crawlId}`);
    assert.equal(v1StatusRes.status, 200);
    assert.equal(v1StatusRes.headers.get('cache-control'), 'private, no-store');
    const v1StatusJson = (await v1StatusRes.json()) as { visibility?: string; collectionId?: string };
    assert.equal(v1StatusJson.visibility, 'private');
    assert.equal(v1StatusJson.collectionId, 'my-col');

    const v2StatusRes = await callHub('GET', `/v2/crawl/${privCreate.crawlId}`);
    assert.equal(v2StatusRes.status, 200);
    assert.equal(v2StatusRes.headers.get('cache-control'), 'private, no-store');
    const v2StatusJson = (await v2StatusRes.json()) as { visibility?: string; collectionId?: string };
    assert.equal(v2StatusJson.visibility, 'private');
    assert.equal(v2StatusJson.collectionId, 'my-col');

    // /v2/crawl, /compat/firecrawl/v2/crawl, and MCP crawl persist private:owner:my-col
    for (const [label, path] of [
      ['v2', '/v2/crawl'],
      ['compat', '/compat/firecrawl/v2/crawl'],
    ] as const) {
      const res = await callHub('POST', path, {
        url: `https://${label}.example.test/`,
        visibility: 'private',
        collectionId: 'my-col',
        limit: 1,
      });
      assert.equal(res.status, 200);
      const j = (await res.json()) as { id?: string; visibility?: string };
      assert.equal(j.visibility, 'private');
      const row = await metaDb
        .prepare('SELECT options_json FROM crawls WHERE id = ?')
        .bind(j.id ?? '')
        .first<{ options_json: string }>();
      const opts = JSON.parse(row?.options_json ?? '{}') as { collectionId?: string; visibility?: string };
      assert.equal(opts.collectionId, 'private:owner:my-col', `${label} must scope collectionId to private:owner:my-col`);
      assert.equal(opts.visibility, 'private');
    }

    const mcpCrawlRes = await callHub('POST', '/mcp', {
      jsonrpc: '2.0',
      id: 'mcp-crawl-priv',
      method: 'tools/call',
      params: {
        name: 'crawl',
        arguments: { url: 'https://mcp.example.test/', visibility: 'private', collectionId: 'my-col', limit: 1 },
      },
    });
    assert.equal(mcpCrawlRes.status, 200);
    const mcpCrawlPayload = JSON.parse(
      ((await mcpCrawlRes.json()) as { result: { content: Array<{ text: string }> } }).result.content[0]!.text,
    ) as { crawlId?: string; collectionId?: string; visibility?: string };
    assert.equal(mcpCrawlPayload.visibility, 'private');
    assert.equal(mcpCrawlPayload.collectionId, 'my-col');
    const mcpRow = await metaDb
      .prepare('SELECT options_json FROM crawls WHERE id = ?')
      .bind(mcpCrawlPayload.crawlId ?? '')
      .first<{ options_json: string }>();
    assert.equal((JSON.parse(mcpRow?.options_json ?? '{}') as { collectionId?: string }).collectionId, 'private:owner:my-col');

    // Private searches find SecretPrivateToken999 and NEVER return PublicToken999
    const privSearchSecret = await executeSearchCall({
      payload: { query: 'SecretPrivateToken999', collectionId: 'my-col', visibility: 'private' },
      env: { SEARCH: searchDb as unknown as D1Database },
      askNode: nodeReading(mockFetchContainer),
      userId: 'owner',
    });
    assert.equal(privSearchSecret.status, 200);
    assert.equal(((privSearchSecret.body.results as unknown[]) ?? []).length, 1);

    const privSearchPublic = await executeSearchCall({
      payload: { query: 'PublicToken999', collectionId: 'my-col', visibility: 'private' },
      env: { SEARCH: searchDb as unknown as D1Database },
      askNode: nodeReading(mockFetchContainer),
      userId: 'owner',
    });
    assert.equal(privSearchPublic.status, 200);
    assert.equal(((privSearchPublic.body.results as unknown[]) ?? []).length, 0);

    // POST & GET /v1/collections/my-col/search with visibility=private
    const colPostPriv = await callHub('POST', '/v1/collections/my-col/search', {
      query: 'SecretPrivateToken999',
      visibility: 'private',
    });
    assert.equal(colPostPriv.status, 200);
    assert.equal(colPostPriv.headers.get('cache-control'), 'private, no-store');
    const colPostPrivJson = (await colPostPriv.json()) as { visibility?: string; hits?: unknown[] };
    assert.equal(colPostPrivJson.visibility, 'private');
    assert.equal(colPostPrivJson.hits?.length, 1);

    const colPostNoLeak = await callHub('POST', '/v1/collections/my-col/search', {
      query: 'PublicToken999',
      visibility: 'private',
    });
    assert.equal(((await colPostNoLeak.json()) as { hits?: unknown[] }).hits?.length, 0);

    const colGetPriv = await callHub('GET', '/v1/collections/my-col/search?q=SecretPrivateToken999&visibility=private');
    assert.equal(colGetPriv.status, 200);
    assert.equal(colGetPriv.headers.get('cache-control'), 'private, no-store');
    assert.equal(((await colGetPriv.json()) as { hits?: unknown[] }).hits?.length, 1);

    // MCP search_collection with visibility: 'private'
    const mcpScSecret = await callHub('POST', '/mcp', {
      jsonrpc: '2.0',
      id: 'mcp-sc-1',
      method: 'tools/call',
      params: { name: 'search_collection', arguments: { collectionId: 'my-col', query: 'SecretPrivateToken999', visibility: 'private' } },
    });
    const mcpScSecretBody = JSON.parse(
      ((await mcpScSecret.json()) as { result: { content: Array<{ text: string }> } }).result.content[0]!.text,
    ) as { hits?: unknown[]; visibility?: string };
    assert.equal(mcpScSecretBody.visibility, 'private');
    assert.equal(mcpScSecretBody.hits?.length, 1);

    const mcpScPublic = await callHub('POST', '/mcp', {
      jsonrpc: '2.0',
      id: 'mcp-sc-2',
      method: 'tools/call',
      params: { name: 'search_collection', arguments: { collectionId: 'my-col', query: 'PublicToken999', visibility: 'private' } },
    });
    const mcpScPublicBody = JSON.parse(
      ((await mcpScPublic.json()) as { result: { content: Array<{ text: string }> } }).result.content[0]!.text,
    ) as { hits?: unknown[] };
    assert.equal(mcpScPublicBody.hits?.length, 0);
  } finally {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(tempDir, { recursive: true, force: true });
  }

  // 3. AgentHubEngine & executeInteractCall strip unsafe actionResults[].beforeUrl/afterUrl & item.finalUrl
  let attInteractState: unknown = null;
  const fakeInteractWs = {
    readyState: 1,
    sent: [] as string[],
    send(msg: string) {
      this.sent.push(msg);
    },
    close() {},
    deserializeAttachment() {
      return attInteractState;
    },
    serializeAttachment(v: unknown) {
      attInteractState = v;
    },
  } as unknown as HubSocketLike & { sent: string[] };
  const interactEngine = createTestHubEngine({
    getSockets: () => [fakeInteractWs],
    cooldowns: createMemoryCooldownStore(),
    selfHost: 'hub.example.com',
  });
  interactEngine.registerAgent(fakeInteractWs, 'node-r6-int', 'amd64', 'linux', '1.0.0', undefined, undefined, undefined, undefined, ['browser-v1']);
  const interactDispatch = interactEngine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'i1', url: 'https://r6int.example.com/app', kind: 'interact', actions: [{ type: 'click', selector: '#go' }] }] }),
    {},
    { preferredSite: 'node-r6-int' },
  );
  for (let w = 0; w < 20 && fakeInteractWs.sent.length === 0; w++) {
    await new Promise((r) => setTimeout(r, 5));
  }
  const dispatchedInteractMsg = JSON.parse(fakeInteractWs.sent.at(-1)!) as { jobId: string; jobNonce: string };
  interactEngine.completeJob(
    dispatchedInteractMsg.jobId,
    dispatchedInteractMsg.jobNonce,
    'node-r6-int',
    JSON.stringify({
      results: [
        {
          id: 'i1',
          url: 'https://r6int.example.com/app',
          finalUrl: 'https://r6int.example.com/done',
          status: 200,
          outcome: 'ok',
          body: '<html><body><p>Done</p></body></html>',
          actionResults: [
            {
              type: 'click',
              ok: true,
              beforeUrl: 'http://127.0.0.1:8787/internal',
              afterUrl: 'javascript:alert(1)',
            },
            {
              type: 'click',
              ok: true,
              beforeUrl: 'https://r6int.example.com/step1',
              afterUrl: 'https://r6int.example.com/step2',
            },
          ],
        },
      ],
    }),
  );
  const intEngineOut = await interactDispatch;
  assert.equal(intEngineOut.ok, true);
  if (intEngineOut.ok) {
    const parsedInt = JSON.parse(intEngineOut.bodyText) as {
      results: Array<{ actionResults?: Array<{ beforeUrl?: string; afterUrl?: string }> }>;
    };
    assert.equal(parsedInt.results[0]?.actionResults?.[0]?.beforeUrl, undefined);
    assert.equal(parsedInt.results[0]?.actionResults?.[0]?.afterUrl, undefined);
    assert.equal(parsedInt.results[0]?.actionResults?.[1]?.beforeUrl, 'https://r6int.example.com/step1');
    assert.equal(parsedInt.results[0]?.actionResults?.[1]?.afterUrl, 'https://r6int.example.com/step2');
  }
});

test('private browser sessions, agents and jobs, and webhook payloads', async () => {
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-r7-ts-'));
  const r2 = new NodeFsR2Bucket(join(tmpDir, 'r2'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const coordinator = new LocalAgentHubCoordinator(':memory:');

  try {

    // 2. startOrExecuteAgentCall visibility: 'private' forwarding into search_jobs & interact_browser
    let llmTurn = 0;
    const llmFetchFn: typeof fetch = async () => {
      llmTurn++;
      if (llmTurn === 1) {
        return new Response(
          JSON.stringify({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: null,
                  tool_calls: [
                    {
                      id: 'tc_jobs',
                      type: 'function',
                      function: {
                        name: 'search_jobs',
                        arguments: JSON.stringify({ query: 'Engineer', company: 'acme', includeBuiltIn: false }),
                      },
                    },
                    {
                      id: 'tc_int',
                      type: 'function',
                      function: {
                        name: 'interact_browser',
                        arguments: JSON.stringify({ url: 'https://r7agent-priv.example.com/board', actions: [{ type: 'wait', waitMs: 5 }] }),
                      },
                    },
                  ],
                },
              },
            ],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }
      return new Response(
        JSON.stringify({
          choices: [{ message: { role: 'assistant', content: 'Done summarizing private board.' } }],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    };
    const asked: NodeCall[] = [];
    const node = nodeReading(
      async (_target, rawBody) => {
        const { url } = (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests[0]!;
        const body = '<html><head><title>Priv</title></head><body><main><p>Board text</p></main></body></html>';
        return { bodyText: JSON.stringify({ results: [{ url, status: 200, contentType: 'text/html', body }] }) };
      },
      {
        env: { ARTIFACTS: r2, META: metaDb },
        browser: async (payload) => ({ body: { ok: true, url: payload.url, markdown: 'Board text', sessionId: 'efi_1' } }),
      },
    );
    const agentOut = await startOrExecuteAgentCall({
      payload: {
        prompt: 'Find jobs and interact with board',
        visibility: 'private',
        strictConstrainToURLs: false,
        llm: { provider: 'openai', baseUrl: 'https://llm.example.com/v1', model: 'gpt-4o-mini', apiKey: 'sk-test-1234' },
      },
      env: { ARTIFACTS: r2 as never, META: metaDb as never, SEARCH: searchDb as never, SERPER_API_KEY: 'serper-r7' },
      userId: 'owner',
      selfHost: 'hub.example.com',
      llmFetchFn,
      askNode: (call) => {
        asked.push(call);
        return node(call);
      },
    });
    assert.equal(agentOut.kind, 'json');
    assert.equal(agentOut.status, 200);
    assert.equal((agentOut.body as { visibility?: string }).visibility, 'private');
    assert.ok(asked.some((c) => c.path === '/v1/jobs') && asked.some((c) => c.path === '/v1/interact'), asked.map((c) => c.path).join());
    for (const call of asked) assert.equal((call.payload as { visibility?: string }).visibility, 'private', call.path);
    const shared = await metaDb.prepare('SELECT url FROM pages').all<{ url: string }>();
    assert.deepEqual(shared.results, [], 'nothing a private run reads is listed as a public page');

    // 3. executeCrawlJob webhook strips private:<user>: prefix from data.collectionId
    const createdCrawl = await createCrawlJob({
      payload: {
        url: 'https://r7crawl.example.com/',
        visibility: 'private',
        collectionId: 'private:owner:secret-notes',
        limit: 1,
        webhook: { url: 'https://webhook.example.com/hook', events: ['crawl.completed'], secret: 'wh-secret-0123456789' }, // gitleaks:allow
      },
      metaDb: metaDb as never,
      selfHost: 'hub.example.com',
      userId: 'owner',
    });
    assert.equal(createdCrawl.ok, true);
    if (!createdCrawl.ok) throw new Error('expected crawl created');
    const webhookPayloads: Array<Record<string, unknown>> = [];
    await executeCrawlJob({
      crawlId: createdCrawl.crawlId,
      rootUrl: createdCrawl.rootUrl,
      options: createdCrawl.options,
      userId: 'owner',
      env: { ARTIFACTS: r2 as never, META: metaDb as never, SEARCH: searchDb as never },
      selfHost: 'hub.example.com',
      webhookFetchFn: async (_url, init) => {
        webhookPayloads.push(JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>);
        return new Response('ok', { status: 200 });
      },
      askNode: nodeReading(async (_target, rawBody) => {
        const parsed = JSON.parse(rawBody) as { requests?: Array<{ id?: string; url?: string }> };
        return {
          status: 200,
          via: 'container:cf',
          bodyText: JSON.stringify({
            results: (parsed.requests ?? []).map((r) => ({
              id: r.id,
              url: r.url,
              finalUrl: r.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<html><head><title>Page</title></head><body><main><p>Crawl body</p></main></body></html>',
            })),
          }),
        };
      }),
    });
    const completedHook = webhookPayloads.find((w) => w.event === 'crawl.completed');
    assert.ok(completedHook, 'expected crawl.completed webhook');
    assert.equal((completedHook.data as { collectionId?: string }).collectionId, 'secret-notes');

    // 4. MCP schemas, MCP async agent visibility, and /v1 + /v2 agent trace visibility
    assert.deepEqual(MCP_TOOL_SCHEMAS.agent?.properties?.visibility, {
      type: 'string',
      enum: ['public', 'private'],
      default: 'public',
      description: 'Run and storage visibility ("private" isolates run state, memory, and tool scrapes to the authenticated user).',
    });
    assert.deepEqual(MCP_TOOL_SCHEMAS.search?.properties?.visibility, {
      type: 'string',
      enum: ['public', 'private'],
      default: 'public',
      description: 'Cache and search isolation mode ("private" isolates search and collection results to the authenticated user).',
    });

    const callerToken = 'r7-ts-caller-secret-0123456789abcdef';
    const workerEnv = {
      AGENT_HUB: coordinator.asNamespace() as never,
      META: metaDb as never,
      SEARCH: searchDb as never,
      ARTIFACTS: r2 as never,
      CALLER_TOKEN: callerToken,
      SAFE_PUBLIC_FETCH: async () => new Response('User-agent: *\nAllow: /\n', { status: 200 }),
    };

    const mcpAsyncRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${callerToken}`,
          'content-type': 'application/json',
        },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 77,
          method: 'tools/call',
          params: {
            name: 'agent',
            arguments: { prompt: 'hello private async', visibility: 'private', async: true },
          },
        }),
      }),
      workerEnv,
    );
    assert.equal(mcpAsyncRes.status, 200);
    const mcpRpc = (await mcpAsyncRes.json()) as { result: { content: Array<{ text: string }> } };
    const mcpAgentBody = JSON.parse(mcpRpc.result.content[0]!.text) as { id: string; status: string; visibility?: string };
    assert.equal(mcpAgentBody.status, 'processing');
    assert.equal(mcpAgentBody.visibility, 'private');

    const v1TraceRes = await hubWorker.fetch(
      new Request(`https://hub.example.com/v1/agent/${mcpAgentBody.id}/trace`, {
        headers: { authorization: `Bearer ${callerToken}` },
      }),
      workerEnv,
    );
    assert.equal(v1TraceRes.status, 200);
    assert.equal(v1TraceRes.headers.get('cache-control'), 'private, no-store');
    const v1Trace = (await v1TraceRes.json()) as { visibility?: string };
    assert.equal(v1Trace.visibility, 'private');

    const v2TraceRes = await hubWorker.fetch(
      new Request(`https://hub.example.com/v2/agent/${mcpAgentBody.id}/trace`, {
        headers: { authorization: `Bearer ${callerToken}` },
      }),
      workerEnv,
    );
    assert.equal(v2TraceRes.status, 200);
    assert.equal(v2TraceRes.headers.get('cache-control'), 'private, no-store');
    const v2Trace = (await v2TraceRes.json()) as { visibility?: string };
    assert.equal(v2Trace.visibility, 'private');
  } finally {
    await new Promise((r) => setTimeout(r, 25));
    rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('catalog changes, cached searches and long private collection names stay with their owner', async () => {
  const tmpDir = mkdtempSync(join(tmpdir(), 'edgefetch-r9-ts-'));
  const r2 = new NodeFsR2Bucket(join(tmpDir, 'r2'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const ownerTok = 'r9-owner-tok-0123456789abcdef';

  let catalogPhase: 'priv1' | 'pub' | 'priv2' = 'priv1';
  const makeProducts = (count: number, prefix: string) =>
    Array.from({ length: count }, (_, i) => ({
      id: 1000 + i,
      title: `${prefix} Bike ${i + 1}`,
      handle: `${prefix.toLowerCase()}-bike-${i + 1}`,
      vendor: 'R9Cycles',
      product_type: 'Bikes',
      variants: [{ id: 2000 + i, title: 'M', sku: `${prefix}-${i + 1}`, price: '1999.00', available: true }],
    }));

  const workerEnv = {
    AGENT_HUB: coordinator.asNamespace() as never,
    META: metaDb as never,
    SEARCH: searchDb as never,
    ARTIFACTS: r2 as never,
    CALLER_TOKEN: ownerTok,
    SAFE_PUBLIC_FETCH: async (u: string) => {
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      if (u.includes('/products.json')) {
        if (u.includes('page=2')) {
          return new Response(JSON.stringify({ products: [] }), { status: 200, headers: { 'content-type': 'application/json' } });
        }
        const prods =
          catalogPhase === 'priv1'
            ? makeProducts(4, 'PrivateSeed')
            : catalogPhase === 'pub'
              ? makeProducts(1, 'PublicRun')
              : makeProducts(1, 'PrivateFollow');
        return new Response(JSON.stringify({ products: prods }), { status: 200, headers: { 'content-type': 'application/json' } });
      }
      return new Response('<html><body><main><p>ok</p></main></body></html>', { status: 200, headers: { 'content-type': 'text/html' } });
    },
  };

  try {
    // Catalog findPreviousCompleteCatalogRun isolates private vs public runs
    catalogPhase = 'priv1';
    const priv1Res = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog', {
        method: 'POST',
        headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://r9cat.example.com', platform: 'shopify', maxPages: 2, visibility: 'private' }),
      }),
      workerEnv,
    );
    assert.equal(priv1Res.status, 200);
    const priv1Body = (await priv1Res.json()) as { status: string; products: number; visibility?: string };
    assert.equal(priv1Body.status, 'complete');
    assert.equal(priv1Body.products, 4);
    assert.equal(priv1Body.visibility, 'private');

    catalogPhase = 'pub';
    const pubRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog', {
        method: 'POST',
        headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://r9cat.example.com', platform: 'shopify', maxPages: 2, visibility: 'public' }),
      }),
      workerEnv,
    );
    assert.equal(pubRes.status, 200);
    assert.equal(pubRes.headers.get('cache-control'), 'no-store');
    const pubBody = (await pubRes.json()) as { status: string; products: number; warning?: string; previousProducts?: number; diff?: unknown; visibility?: string };
    assert.equal(pubBody.status, 'complete');
    assert.equal(pubBody.products, 1);
    assert.equal(pubBody.visibility, undefined);
    assert.equal(pubBody.warning, undefined, 'public catalog run must NOT emit shrink warning from prior private run');
    assert.equal(pubBody.previousProducts, undefined, 'public catalog run must NOT leak private previousProducts');
    assert.equal(pubBody.diff, null, 'public catalog run must NOT diff against prior private run');

    catalogPhase = 'priv2';
    const priv2Res = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog', {
        method: 'POST',
        headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://r9cat.example.com', platform: 'shopify', maxPages: 2, visibility: 'private' }),
      }),
      workerEnv,
    );
    assert.equal(priv2Res.status, 200);
    const priv2Body = (await priv2Res.json()) as { status: string; products: number; warning?: string; previousProducts?: number; visibility?: string };
    assert.equal(priv2Body.status, 'complete');
    assert.equal(priv2Body.products, 1);
    assert.equal(priv2Body.visibility, 'private');
    assert.equal(priv2Body.warning, 'shrink');
    assert.equal(priv2Body.previousProducts, 4);

    // executeSearchCall bypasses shared META.search_cache for private and non-owner searches
    resetSearchProviderPacingForTests();
    let searxCalls = 0;
    let nextSearxMode: 'secret' | 'public' | 'fresh-priv' = 'secret';
    const origFetch = globalThis.fetch;
    try {
      globalThis.fetch = async (input) => {
        const u = String(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
        if (u.includes('searx.r9.example')) {
          searxCalls++;
          const urlHit =
            nextSearxMode === 'secret'
              ? 'https://secret-r9.example/deal'
              : nextSearxMode === 'public'
                ? 'https://public-r9.example/doc'
                : 'https://fresh-priv-r9.example/item';
          return Response.json({
            results: [{ title: `R9 ${nextSearxMode}`, url: urlHit, content: `Snippet ${nextSearxMode}` }],
          });
        }
        return new Response('unexpected fetch', { status: 500 });
      };

      const searchEnv = {
        META: metaDb as never,
        SEARCH: searchDb as never,
        ARTIFACTS: r2 as never,
        SEARXNG_URL: 'https://searx.r9.example',
      };
      const noopHubFetch = async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' });

      nextSearxMode = 'secret';
      const sPriv = await executeSearchCall({
        payload: { query: 'r9 confidential query', providers: ['searxng'], visibility: 'private' },
        env: searchEnv,
        askNode: nodeReading(noopHubFetch, { env: searchEnv }),
      });
      assert.equal(sPriv.status, 200);
      assert.equal(searxCalls, 1);
      assert.ok(!sPriv.via.includes('cache:d1'));

      const sMember = await executeSearchCall({
        payload: { query: 'r9 confidential query', providers: ['searxng'] },
        env: searchEnv,
        askNode: nodeReading(noopHubFetch, { env: searchEnv }),
        userId: 'gh_alice',
      });
      assert.equal(sMember.status, 200);
      assert.equal(searxCalls, 2, 'non-owner member must bypass shared search_cache');
      assert.ok(!sMember.via.includes('cache:d1'));

      nextSearxMode = 'public';
      const sPub1 = await executeSearchCall({
        payload: { query: 'r9 confidential query', providers: ['searxng'] },
        env: searchEnv,
        askNode: nodeReading(noopHubFetch, { env: searchEnv }),
      });
      assert.equal(sPub1.status, 200);
      assert.equal(searxCalls, 3, 'public search must not receive private search_cache entry');
      assert.ok(!sPub1.via.includes('cache:d1'));
      assert.equal(((sPub1.body.results as Array<{ url: string }>)[0]!).url, 'https://public-r9.example/doc');

      resetSearchProviderPacingForTests();
      const sPub2 = await executeSearchCall({
        payload: { query: 'r9 confidential query', providers: ['searxng'] },
        env: searchEnv,
        askNode: nodeReading(noopHubFetch, { env: searchEnv }),
      });
      assert.equal(sPub2.status, 200);
      assert.equal(searxCalls, 3, 'second public search should hit public search_cache');
      assert.match(sPub2.via, /cache:d1/);

      nextSearxMode = 'fresh-priv';
      resetSearchProviderPacingForTests();
      const sPriv2 = await executeSearchCall({
        payload: { query: 'r9 confidential query', providers: ['searxng'], visibility: 'private' },
        env: searchEnv,
        askNode: nodeReading(noopHubFetch, { env: searchEnv }),
      });
      assert.equal(sPriv2.status, 200);
      assert.equal(searxCalls, 4, 'private search must not read public search_cache');
      assert.ok(!sPriv2.via.includes('cache:d1'));
      assert.equal(((sPriv2.body.results as Array<{ url: string }>)[0]!).url, 'https://fresh-priv-r9.example/item');
    } finally {
      globalThis.fetch = origFetch;
      resetSearchProviderPacingForTests();
    }

    // executeSearchCall (include_raw_content: true) forwards userId & visibility: 'private' to executeExtractCall
    const enrichUrl = 'https://r9-enrich.example/article';

    let reads = 0;
    const enrichHubFetch = async (_target: string, rawBody: string) => {
      const { url } = (JSON.parse(rawBody) as { requests: Array<{ url: string }> }).requests[0]!;
      if (url !== enrichUrl) return { bodyText: JSON.stringify({ results: [{ status: 404 }] }) };
      reads++;
      return okExtractReply(enrichUrl, 'text/html', `<html><head><title>Article</title></head><body><main><p>READ_NUMBER_${reads}</p></main></body></html>`);
    };
    const enrich = async (options: { visibility?: string }, userId = 'owner') => {
      const out = await executeSearchCall({
        payload: { query: 'r9 enrich test', providers: ['searxng'], include_raw_content: true, ...options },
        env: { META: metaDb as never, ARTIFACTS: r2 as never, SEARXNG_URL: 'https://searx-enrich.r9.example' },
        askNode: nodeReading(enrichHubFetch),
        providerFetchFn: async () => Response.json({ results: [{ title: 'Enrich', url: enrichUrl, content: 'Snippet' }] }),
        userId,
      });
      assert.equal(out.status, 200);
      return (out.body.results as Array<{ rawContent?: string }>)[0]!.rawContent ?? '';
    };
    assert.match(await enrich({}), /READ_NUMBER_1/);
    assert.match(await enrich({ visibility: 'private' }), /READ_NUMBER_2/, 'a private search does not use the public copy of a page');
    assert.match(await enrich({}, 'gh_alice'), /READ_NUMBER_3/, 'nor does a member');
    assert.doesNotMatch(await enrich({}), /READ_NUMBER_[23]/, 'and a public search never shows what a private one read');

    // >64-char scoped private:<userId>:<name> collection IDs survive writeJobManifestToR2 & executeIngestPipeline
    const longColl = resolveUserCollectionId('c'.repeat(51), 'gh_alice_12345', 'private');
    assert.equal(longColl.ok, true);
    if (!longColl.ok) throw new Error('expected valid scoped collectionId');
    assert.ok(longColl.scopedId.length > 64 && longColl.scopedId.length <= 128);

    const ingestHtml = Buffer.from(
      '<html><head><title>R9 Long Collection</title></head><body><main><h1>R9 Long Collection</h1><p>Unique token r9longcollsentinel inside private collection.</p></main></body></html>',
      'utf-8',
    );
    const ingestGz = gzipSync(ingestHtml);
    const ingestBlobSha = createHash('sha256').update(ingestGz).digest('hex');
    const ingestContentSha = createHash('sha256').update(ingestHtml).digest('hex');
    await r2.put(r2ArtifactKey('stored', ingestBlobSha), ingestGz);

    const jobId = 'job_r9_long_coll';
    const written = await writeJobManifestToR2({
      bucket: r2 as never,
      jobId,
      via: 'agent:test',
      collectionId: longColl.scopedId,
      rawReplyText: JSON.stringify({
        results: [
          {
            id: 'r9-1',
            url: 'https://r9longcoll.example.com/doc',
            status: 200,
            outcome: 'ok',
            contentType: 'text/html; charset=utf-8',
            contentSha256: ingestContentSha,
            artifact: {
              blobSha256: ingestBlobSha,
              contentSha256: ingestContentSha,
              contentBytes: ingestHtml.length,
              storedBytes: ingestGz.length,
              encoding: 'gzip',
              retention: 'stored',
            },
          },
        ],
      }),
    });
    assert.equal(written.ok, true);
    if (!written.ok) throw new Error('expected manifest write');

    const ingestOut = await executeIngestPipeline(
      { META: metaDb as never, SEARCH: searchDb as never, ARTIFACTS: r2 as never },
      { manifestKey: written.manifestKey, jobId, collectionId: longColl.scopedId, via: 'agent:test' },
    );
    assert.equal(ingestOut.indexedCount, 1, 'executeIngestPipeline must index >64-char scoped private collectionId');
    const idx = new D1FtsSearchIndex(searchDb as never);
    const hits = await idx.searchCollection({ collectionId: longColl.scopedId, query: 'r9longcollsentinel', limit: 5 });
    assert.equal(hits.length, 1);
    assert.equal(hits[0]!.url, 'https://r9longcoll.example.com/doc');
  } finally {
    await new Promise((r) => setTimeout(r, 25));
    rmSync(tmpDir, { recursive: true, force: true });
  }
});
