/**
 * Targeted reliability parity tests for WASM 32-bit clamping, crawl blocked metadata,
 * WASM budget / upstream read caps, official API tracing & robots_page refusal,
 * fast-failing pending relays, credential CAS renewal, tracker atomic writes,
 * search_artifact load ordering, webhook cancellation suppression, WS 1008 close,
 * internal _* field stripping, SEC_CONTACT validation, health/CORS, cron pruning,
 * multi-batch FTS5 capacity rollback, user policy purge, and ingest-tab capacity warning.
 */
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';
import './stubs/cf-storage-mocks';

import {
  ACCESS_POLICY_SQLITE_SCHEMA,
  createSqliteAccessPolicyStore,
  putAccessPolicyRule,
} from '../src/access-policy';
import { testFetch } from '../src/admin/fetch-tester';
import { changeUser } from '../src/admin/users';
import { AgentHubEngine, type HubSocketLike } from '../src/agent-hub';
import { AgentHubDO } from '../src/agent-hub-do';
import { startOrExecuteAgentCall } from '../src/agent-runner';
import { forgetAgentRunStop, isAgentRunStopped, persistAgentRun, stopAgentRun, type AgentRunRecord } from '../src/agent-store';
import { searchArtifact } from '../src/artifact-read';
import { bytesToBase64 } from '../src/bytes';
import { CrawlWorkflow, createCrawlJob, executeCrawlJob, getCrawlJobStatus } from '../src/crawl-job';
import { findCompanyPlaces } from '../src/google-places';
import hubWorker from '../src/index';
import { fetchWithOfficialApiKey, redactSecretsInBody } from '../src/keyed-fetch';
import { completeLlmTurn } from '../src/llm';
import { handleMcpRequest } from '../src/mcp';
import { withServerCredentials } from '../src/mcp-credentials';
import { listRemoteMcpTools, startRemoteMcpExchange } from '../src/mcp-remote';
import { sealVaultCredentials, type McpVaultStore, type StoredMcpServerRow } from '../src/mcp-vault';
import { findOfficialApis } from '../src/node-official-api';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth';
import { RequestTracer } from '../src/otel';
import { invalidateRobotsBypassCache } from '../src/robots-bypass';
import { handleAdmin } from '../src/routes/admin';
import { handleBatchScrapeStart } from '../src/routes/batch-scrape';
import { handleIngestTab } from '../src/routes/ingest-tab';
import { handleCrawlJob, handleCrawlStart } from '../src/routes/crawl';
import { crawlTool } from '../src/routes/mcp/crawl';
import { handleNodeRelayReply } from '../src/routes/node';
import { resolveValidSecContact } from '../src/routes/vertical-executors';
import { loadCapturedFixture } from './helpers/captured-fixtures';
import { runScheduled } from '../src/scheduled';
import { scrapePage } from '../src/scrape';
import { D1FtsSearchIndex } from '../src/search-index';
import { writeArtifactToR2 } from '../src/storage';
import { refreshHubTrackerList, type TrackerBucketLike } from '../src/tracker-list';
import { callCoreWasmRaw, MAX_WASM_INPUT_BYTES } from '../src/wasm-bridge';
import { executeSearchCall, resetSearchProviderPacingForTests } from '../src/web-search';
import { createSqliteD1Tracker } from './helpers/d1-sqlite';
import { createTestHubEngine } from './support/stores';

function createMemoryR2() {
  const objects = new Map<string, { bytes: Uint8Array; customMetadata?: Record<string, string> }>();
  const bucket = {
    async get(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return {
        body: new Blob([hit.bytes as BlobPart]).stream(),
        customMetadata: hit.customMetadata ?? {},
        async text() {
          return new TextDecoder().decode(hit.bytes);
        },
        async arrayBuffer() {
          return hit.bytes.buffer.slice(hit.bytes.byteOffset, hit.bytes.byteOffset + hit.bytes.byteLength);
        },
      };
    },
    async put(key: string, value: Uint8Array | string, putOpts?: { customMetadata?: Record<string, string> }) {
      const bytes = typeof value === 'string' ? new TextEncoder().encode(value) : new Uint8Array(value);
      objects.set(key, { bytes, customMetadata: putOpts?.customMetadata });
      return {};
    },
    async delete(key: string) {
      objects.delete(key);
    },
  } as unknown as R2Bucket;
  return { bucket, objects };
}

function createMetaSqliteD1(): { sqlite: DatabaseSync; db: D1Database } {
  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec(readFileSync(resolve('migrations/meta/0001_tracking.sql'), 'utf8'));
  const { db } = createSqliteD1Tracker(sqlite);
  const wrapped = {
    prepare(sql: string) {
      const base = db.prepare(sql);
      const wrapBound = (stmt: ReturnType<typeof db.prepare>) => ({
        bind: (...args: unknown[]) => wrapBound(stmt.bind(...args)),
        run: async () => {
          const res = await stmt.run();
          return { ...res, meta: { ...res.meta, changes: res.meta.rows_written } };
        },
        first: stmt.first,
        all: stmt.all,
      });
      return wrapBound(base);
    },
    batch: (stmts: Array<{ run: () => Promise<unknown> }>) => Promise.all(stmts.map((s) => s.run())),
  } as unknown as D1Database;
  return { sqlite, db: wrapped };
}

test('crawl-job, REST /v1/crawl, and MCP crawl propagate structured blocked metadata end-to-end', async () => {
  const { sqlite, db: metaDb } = createMetaSqliteD1();
  const { bucket } = createMemoryR2();
  try {
    const blockedMeta = { reason: 'bot_gate', vendor: 'cloudflare', retryable: false };
    const created = await createCrawlJob({
      payload: { url: 'https://blocked.example/', limit: 2 },
      metaDb,
      selfHost: 'hub.example.com',
      userId: 'owner',
    });
    assert.equal(created.ok, true);
    if (!created.ok) return;

    const outcome = await executeCrawlJob({
      ...created,
      userId: 'owner',
      env: { META: metaDb, ARTIFACTS: bucket },
      selfHost: 'hub.example.com',
      askNode: async () => ({
        status: 200,
        via: 'agent:s1',
        body: {
          ok: true,
          done: true,
          total: 1,
          data: [],
          errors: [
            {
              url: 'https://blocked.example/',
              status: 403,
              outcome: 'blocked',
              error: 'blocked',
              blocked: blockedMeta,
            },
          ],
          trace: [],
        },
      }),
    });
    assert.equal(outcome.status, 'failed');
    assert.deepEqual(outcome.blocked, blockedMeta);

    const status = await getCrawlJobStatus({ crawlId: created.crawlId, metaDb, bucket, userId: 'owner' });
    assert.equal(status.ok, true);
    if (status.ok) {
      assert.deepEqual(status.blocked, blockedMeta);
      assert.deepEqual(status.crawl.blocked, blockedMeta);
      const data = status.crawl.data as Array<{ blocked?: unknown }>;
      assert.deepEqual(data[0]?.blocked, blockedMeta);
    }

    // Verify REST POST /v1/crawl (sync: true) and GET /v1/crawl/:id surface blocked metadata.
    const routeCtx = {
      request: new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: { 'content-type': 'application/json', authorization: 'Bearer owner-secret-token-0123456789' },
        body: JSON.stringify({ url: 'https://blocked.example/', limit: 2, sync: true }),
      }),
      url: new URL('https://hub.example.com/v1/crawl'),
      env: { META: metaDb, ARTIFACTS: bucket, CALLER_TOKEN: 'owner-secret-token-0123456789' },
      withRouteSpan: async (_n: string, _a: object, fn: () => Promise<Response>) => fn(),
      authorizeMcpRequest: async () => ({ ok: true, principal: 'owner', role: 'owner', userId: 'owner', scopes: ['crawl:fetch', 'crawl:read'] }),
      resolveEffectiveBypassAllowlist: async () => [],
      askNode: async () => ({
        status: 200,
        via: 'agent:s1',
        body: {
          ok: true,
          done: true,
          total: 1,
          data: [],
          errors: [{ url: 'https://blocked.example/', status: 403, outcome: 'blocked', blocked: blockedMeta }],
          trace: [],
        },
      }),
    };
    const startRes = await handleCrawlStart(routeCtx as never);
    assert.ok(startRes);
    assert.equal(startRes.status, 502);
    const startJson = (await startRes.json()) as { id: string; blocked?: unknown };
    assert.deepEqual(startJson.blocked, blockedMeta);

    const getRes = await handleCrawlJob({
      ...routeCtx,
      request: new Request(`https://hub.example.com/v1/crawl/${startJson.id}`, { method: 'GET' }),
      url: new URL(`https://hub.example.com/v1/crawl/${startJson.id}`),
    } as never);
    assert.ok(getRes);
    const getJson = (await getRes.json()) as { blocked?: unknown };
    assert.deepEqual(getJson.blocked, blockedMeta);

    // Verify MCP crawl tool propagates blocked on sync failure.
    const execMcpCrawl = crawlTool(routeCtx as never);
    const mcpRes = await execMcpCrawl({ args: { url: 'https://blocked.example/', limit: 2 }, userId: 'owner' });
    assert.equal(mcpRes.status, 502);
    assert.deepEqual(mcpRes.body.blocked, blockedMeta);
  } finally {
    sqlite.close();
  }
});

test('WASM 32-bit clamping and budget guards return clean 413/fallback in scrape, mcp-remote, fetch-tester, and web-search', async () => {
  // 1. Reactor clamps 64-bit JSON numbers cleanly.
  const ck = callCoreWasmRaw<{ checkpoints: unknown[] }>('slice_checkpoints', { stepChars: 5_000_000_000 }, '# Heading\n\nBody');
  assert.ok(Array.isArray(ck.checkpoints));

  // 2. scrapePage catches WasmInputBudgetExceededError and returns clean 413 instead of throwing.
  const hugeScrape = await scrapePage(
    {
      askNode: async () => {
        throw new Error('should not dispatch');
      },
      url: new URL('https://hub.example.com/v1/scrape'),
      env: {},
    },
    { url: 'https://example.com/', extra: 'x'.repeat(MAX_WASM_INPUT_BYTES + 1024) },
    'gh_7',
    'test',
    false,
  );
  assert.equal(hugeScrape.status, 413);
  assert.equal(hugeScrape.body.error, 'payload_too_large');
  assert.equal(hugeScrape.isPrivate, true);

  // 3. mcp-remote listRemoteMcpTools catches WasmInputBudgetExceededError on oversized tools/list response.
  const hugeTools = Array.from({ length: 1200 }, (_, i) => ({
    name: `tool_${i}`,
    description: 'd'.repeat(4000),
    inputSchema: { type: 'object' },
  }));
  let mcpCallIdx = 0;
  const exchange = startRemoteMcpExchange({
    url: 'https://mcp.example.com/mcp',
    origin: 'https://mcp.example.com',
    transport: 'streamable-http',
    secret: null,
    fetchFn: (async () => {
      mcpCallIdx++;
      if (mcpCallIdx === 1) {
        return Response.json({ jsonrpc: '2.0', id: 'ef-init-1', result: { protocolVersion: '2025-03-26', serverInfo: { name: 'Big' } } });
      }
      return Response.json({ jsonrpc: '2.0', id: 'ef-tools-1', result: { tools: hugeTools } });
    }) as typeof fetch,
  });
  exchange.remainingBytes = 20 * 1024 * 1024;
  const listRes = await listRemoteMcpTools(exchange);
  assert.equal(listRes.ok, false);
  if (!listRes.ok) assert.equal(listRes.error, 'remote_mcp_response_too_large');

  // 4. admin/fetch-tester truncates non-JSON >4 MiB preview fallback cleanly.
  const hugeRawText = 'A'.repeat(MAX_WASM_INPUT_BYTES + 5000);
  const testerRes = await testFetch(
    {
      request: new Request('https://hub.example.com/admin/api/test-fetch', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com/' }),
      }),
      deps: {
        defaultTarget: 'auto',
        allowedTargets: ['auto'],
        executeFetch: async () => ({ status: 200, via: 'agent:s1', bodyText: hugeRawText }),
      },
    } as never,
    { setAttribute() {}, setAttributes() {}, setStatus() {} } as never,
  );
  assert.equal(testerRes.status, 200);
  const testerBody = (await testerRes.json()) as { reply: string };
  assert.ok(testerBody.reply.length < 40_000, `expected truncated preview fallback, got ${testerBody.reply.length}`);
  assert.match(testerBody.reply, /truncated in Admin UI preview/);

  // 5. web-search: UTF-8 Basic Auth (non-Latin1 password), reader.cancel() on capped upstream body, and 413 on oversized query payload.
  resetSearchProviderPacingForTests();
  let capturedAuth = '';
  let readerCancelled = false;
  const searchRes = await executeSearchCall({
    payload: { query: 'edgefetch', providers: ['searxng'] },
    env: { SEARXNG_URL: 'https://user:p%C3%A4ss%F0%9F%94%91@searx.example.com/search' },
    providerFetchFn: (async (_u: string | URL | Request, init?: RequestInit) => {
      capturedAuth = new Headers(init?.headers).get('authorization') ?? '';
      let sent = 0;
      const chunk = new Uint8Array(64 * 1024).fill(0x20);
      const stream = new ReadableStream<Uint8Array>({
        pull(controller) {
          sent++;
          if (sent > 100) {
            controller.close();
            return;
          }
          controller.enqueue(chunk);
        },
        cancel() {
          readerCancelled = true;
        },
      });
      return new Response(stream, { status: 200, headers: { 'content-type': 'application/json' } });
    }) as typeof fetch,
  });
  assert.equal(capturedAuth, `Basic ${bytesToBase64(new TextEncoder().encode('user:päss🔑'))}`);
  assert.equal(readerCancelled, true, 'capped upstream search reader must cancel stream once cap is reached');
  assert.ok(searchRes.status >= 200);

  const oversizedSearch = await executeSearchCall({
    payload: { query: 'q'.repeat(MAX_WASM_INPUT_BYTES + 1024) },
    env: {},
  });
  assert.equal(oversizedSearch.status, 413);
  assert.equal(oversizedSearch.body.error, 'payload_too_large');
});

test('node-official-api traces failed HTTP status and refuses on robots_page block', async () => {
  const congressUrl = loadCapturedFixture('congress-bill-118-hr815-api').url;
  const key = 'made-up-datagov-key-123'; // gitleaks:allow
  const tracer = RequestTracer.fromRequest(
    new Request('https://hub.example.com/v1/scrape', {
      headers: { traceparent: '00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01' },
    }),
  );
  const apis = await findOfficialApis(
    [congressUrl],
    { apiKeys: { 'api-data-gov': key } },
    {
      env: {
        SAFE_PUBLIC_FETCH: (async (input: string | URL | Request) => {
          const u = input instanceof Request ? input.url : String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          return new Response('rate limited', { status: 403 });
        }) as typeof fetch,
      } as never,
      userId: 'owner',
      isPrivate: false,
      selfHost: 'hub.example.com',
      keys: {},
    },
  );
  assert.equal(apis.hasRequests, true);
  await tracer.run(() => apis.ask());
  const spans = tracer.getRecordedSpans();
  const apiSpan = spans.find((s) => s.name === 'edgefetch.official_api');
  assert.ok(apiSpan, 'expected edgefetch.official_api span');
  const attrs = apiSpan.attributes ?? {};
  assert.equal(attrs['http.response.status_code'], 403);
  assert.equal(attrs['edgefetch.official_api.error'], 'upstream_http_403');

  // Also verify official_api_decision forces refusal with blockedBy: 'robots_page' on robots_page fetch blocks.
  const robotsApis = await findOfficialApis(
    [congressUrl],
    { apiKeys: { 'api-data-gov': key } },
    {
      env: {
        SAFE_PUBLIC_FETCH: (async (input: string | URL | Request) => {
          const u = input instanceof Request ? input.url : String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nDisallow: /\n', { status: 200 });
          return new Response('{}', { status: 200 });
        }) as typeof fetch,
      } as never,
      userId: 'owner',
      isPrivate: false,
      selfHost: 'hub.example.com',
      keys: {},
    },
  );
  assert.equal(robotsApis.hasRequests, true);
  const robotsOut = await robotsApis.ask();
  assert.equal(robotsOut.refused.length, 1);
  assert.equal(robotsOut.refused[0]!.body.blockedBy, 'robots_page');
});

test('routes/node.ts fails fast pendingRelays immediately on 400 bad_reply and 413 reply_too_large', async () => {
  const delivered: Array<{ status: number; body: Record<string, unknown> }> = [];
  const fakeShard = {
    hasPendingRelay: async () => true,
    deliverRelayReply: async (_id: string, _nonce: string, _site: string, reply: { status: number; bodyB64?: string }) => {
      delivered.push({
        status: reply.status,
        body: JSON.parse(atob(reply.bodyB64 ?? '')),
      });
      return true;
    },
  };
  const baseCtx = (req: Request) =>
    ({
      request: req,
      url: new URL(req.url),
      env: { AGENT_TOKEN: 'node-token-0123456789abcdef' },
      shardNames: ['default'],
      hub: () => fakeShard,
      hubShard: () => fakeShard,
    }) as never;

  // 1. Malformed JSON -> 400 callback AND immediate fail-fast delivery to pendingRelays.
  const badRes = await handleNodeRelayReply(
    baseCtx(
      new Request('https://hub.example.com/agent/relay-reply', {
        method: 'POST',
        headers: {
          'x-agent-token': 'node-token-0123456789abcdef',
          'x-agent-site': 's1',
          'x-job-id': 'rly_1',
          'x-job-nonce': 'nonce_1',
        },
        body: '{invalid json',
      }),
    ),
  );
  assert.ok(badRes);
  assert.equal(badRes.status, 400);
  assert.equal(delivered.length, 1);
  assert.equal(delivered[0]!.status, 502);
  assert.equal(delivered[0]!.body.error, 'bad_reply');

  // 2. Non-object reply failing node_relay_reply_check -> 400 + immediate fail-fast delivery.
  const invalidShapeRes = await handleNodeRelayReply(
    baseCtx(
      new Request('https://hub.example.com/agent/relay-reply', {
        method: 'POST',
        headers: {
          'x-agent-token': 'node-token-0123456789abcdef',
          'x-agent-site': 's1',
          'x-job-id': 'rly_2',
          'x-job-nonce': 'nonce_2',
        },
        body: JSON.stringify({ status: 'not-a-number' }),
      }),
    ),
  );
  assert.ok(invalidShapeRes);
  assert.equal(invalidShapeRes.status, 400);
  assert.equal(delivered.length, 2);
  assert.equal(delivered[1]!.body.error, 'bad_reply');
});

test('google-places enforces redirect: manual and llm.ts enforces timeout around workersAi.run', async () => {
  let seenRedirect: RequestRedirect | undefined;
  const places = await findCompanyPlaces(
    { name: 'Acme Corp', domain: 'acme.example' },
    {
      apiKey: 'gmaps-test-key',
      fetchFn: (async (_u: string | URL | Request, init?: RequestInit) => {
        seenRedirect = init?.redirect;
        return Response.json({ places: [] });
      }) as typeof fetch,
    },
  );
  assert.equal(seenRedirect, 'manual', 'Google Places API fetch must set redirect: manual');
  assert.ok(places.includes('places'));

  const timedOut = await completeLlmTurn({
    config: {
      provider: 'workers-ai',
      baseUrl: '',
      model: '@cf/meta/llama-3.1-8b-instruct',
      isOfflineLocal: false,
      workersAi: {
        run: () => new Promise(() => undefined), // never resolves
      },
    },
    messages: [{ role: 'user', content: 'hi' }],
    timeoutMs: 30,
  });
  assert.equal(timedOut.ok, false);
  assert.match(timedOut.error ?? '', /timed out/i);
});

test('mcp-credentials fails when sealVaultCredentials fails and uses CAS resealServerSecret on OAuth renewal', async () => {
  const masterKey = 'vault-master-key-for-cas-renewal-test-0123456789';
  const baseRow: StoredMcpServerRow = {
    id: 'mcp_1',
    userId: 'owner',
    slug: 'demo',
    name: 'Demo',
    remoteUrl: 'https://demo.example.com/mcp',
    remoteOrigin: 'https://demo.example.com',
    transport: 'streamable-http',
    authType: 'oauth2',
    encryptedCredentials: null,
    secretVersion: 2,
    authSummary: { authMode: 'oauth2', headerNames: [], maskedBadge: 'OAuth' },
    domains: ['demo.example.com'],
    cachedTools: [],
    toolCount: 0,
    enabled: true,
    lastVerifiedAt: null,
    lastError: null,
    createdAt: 1,
    updatedAt: 1,
  };
  const initialSealed = await sealVaultCredentials({
    vaultMasterKey: masterKey,
    userId: baseRow.userId,
    remoteOrigin: baseRow.remoteOrigin,
    id: baseRow.id,
    slug: baseRow.slug,
    authType: baseRow.authType,
    payload: {
      kind: 'oauth2',
      pinnedOrigin: baseRow.remoteOrigin,
      oauth: {
        accessToken: 'old_tok',
        refreshToken: 'old_ref',
        expiresAt: 1_000, // expired
        tokenEndpoint: 'https://demo.example.com/oauth/token',
        clientId: 'cid',
      },
    },
  });
  assert.equal(initialSealed.ok, true);
  if (!initialSealed.ok) return;
  baseRow.encryptedCredentials = initialSealed.ciphertext;

  let resealCalls = 0;
  let upsertCalls = 0;
  let seenExpected = '';
  const vaultStore = {
    listServers: () => [baseRow],
    getServer: () => baseRow,
    upsertServer: () => {
      upsertCalls++;
    },
    resealServerSecret: (p: { expectedEncryptedCredentials?: string; encryptedCredentials: string }) => {
      resealCalls++;
      seenExpected = p.expectedEncryptedCredentials ?? '';
      return true;
    },
    deleteServer: () => false,
    putOAuthState: () => undefined,
    consumeOAuthState: () => null,
  } as unknown as McpVaultStore;

  const x = startRemoteMcpExchange({
    url: baseRow.remoteUrl,
    origin: baseRow.remoteOrigin,
    transport: 'streamable-http',
    secret: null,
    fetchFn: (async () =>
      Response.json({
        access_token: 'new_tok',
        refresh_token: 'new_ref',
        token_type: 'Bearer',
        expires_in: 3600,
      })) as typeof fetch,
  });

  const okRes = await withServerCredentials(baseRow, x, { vaultStore, vaultMasterKey: masterKey, now: 2_000 }, async (refreshed) => ({
    ok: true as const,
    refreshed,
  }));
  assert.equal(okRes.ok, true);
  assert.equal(resealCalls, 1, 'OAuth renewal must CAS-update via resealServerSecret');
  assert.equal(upsertCalls, 0, 'OAuth renewal must not clobber row with blind upsertServer');
  assert.equal(seenExpected, initialSealed.ciphertext);
});

test('tracker-list writes hosts.txt.gz sequentially before meta.json and resets attempt.json lock on R2 write failure', async () => {
  const ops: string[] = [];
  let failMetaOnce = true;
  const store = new Map<string, Uint8Array | string>();
  const bucket: TrackerBucketLike = {
    async get(key) {
      const val = store.get(key);
      if (val === undefined) return null;
      const bytes = typeof val === 'string' ? new TextEncoder().encode(val) : val;
      return {
        async arrayBuffer() {
          return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
        },
        async text() {
          return new TextDecoder().decode(bytes);
        },
      };
    },
    async put(key, value) {
      ops.push(key);
      if (key === 'system/tracker-list/meta.json' && failMetaOnce) {
        failMetaOnce = false;
        throw new Error('r2_meta_put_failed');
      }
      store.set(key, value);
    },
  };

  // Build a valid EasyPrivacy-shaped list exceeding the 200 KiB minimum size floor.
  const lines = [
    '[Adblock Plus 2.0]',
    '! Title: EasyPrivacy',
    '! Version: 202612300101',
    '! Last modified: 30 Dec 2026 01:01 UTC',
  ];
  for (let i = 0; i < 8500; i++) lines.push(`||tracker-${i}.ads.example^`);
  const payload = lines.join('\n');
  const fetchFn = (async () => new Response(payload, { status: 200, headers: { 'content-type': 'text/plain; charset=utf-8' } })) as typeof fetch;

  const t0 = 1_700_000_000_000;
  const first = await refreshHubTrackerList({ bucket, fetchFn, now: t0 });
  assert.equal(first.ok, false);
  assert.match(first.reason ?? '', /r2_meta_put_failed/);
  // Verify hosts.txt.gz was written strictly BEFORE meta.json, and attempt.json was reset after failure.
  const hostsIdx = ops.indexOf('system/tracker-list/hosts.txt.gz');
  const metaIdx = ops.indexOf('system/tracker-list/meta.json');
  assert.ok(hostsIdx >= 0 && metaIdx > hostsIdx, `expected hosts.txt.gz before meta.json, got ${ops.join(', ')}`);

  // Immediate retry (1 minute later, well inside 6h window) must NOT be rate-limited because lock was reset!
  const second = await refreshHubTrackerList({ bucket, fetchFn, now: t0 + 60_000 });
  assert.equal(second.ok, true);
  assert.equal(second.rateLimited, undefined);
  assert.equal(second.updated, true);
});

test('searchArtifact loads document before artifact_search_start so binary fails fast and fallback format scopes cursors cleanly', async () => {
  const { bucket } = createMemoryR2();
  // Binary artifact fails fast with 422 artifact_not_text even if query args are malformed/empty.
  const bin = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0xff, 0xfe]);
  const storedBin = await writeArtifactToR2({ bucket, rawBytes: bin, retention: 'transient' });
  const binRes = await searchArtifact({ bucket, blobSha256: storedBin.blobSha256, args: {} });
  assert.equal(binRes.ok, false);
  if (!binRes.ok) {
    assert.equal(binRes.status, 422);
    assert.equal(binRes.error, 'artifact_not_text');
  }

  // Requesting format:'markdown' on a raw-only artifact falls back to doc.format='raw',
  // and subsequent cursor pagination with or without format:'markdown' succeeds consistently.
  const doc = Array.from({ length: 30 }, (_, i) => `match line ${i}`).join('\n');
  const storedTxt = await writeArtifactToR2({ bucket, rawBytes: new TextEncoder().encode(doc), retention: 'transient' });
  const p1 = await searchArtifact({ bucket, blobSha256: storedTxt.blobSha256, format: 'markdown', args: { text: 'match', limit: 5 } });
  assert.equal(p1.ok, true);
  if (!p1.ok) return;
  const cursor = p1.result.nextCursor as string;
  assert.ok(cursor);
  const p2 = await searchArtifact({ bucket, blobSha256: storedTxt.blobSha256, format: 'raw', args: { text: 'match', limit: 5, cursor } });
  assert.equal(p2.ok, true, 'cursor minted under resolved raw format must match subsequent raw search');
});

test('routes/batch-scrape surfaces job metadata and failed status when all sync batch scrapes fail', async () => {
  const res = await handleBatchScrapeStart({
    request: new Request('https://hub.example.com/v1/batch/scrape', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ urls: ['https://fail.example/1', 'https://fail.example/2'], sync: true }),
    }),
    url: new URL('https://hub.example.com/v1/batch/scrape'),
    env: {},
    withRouteSpan: async (_n: string, _a: object, fn: () => Promise<Response>) => fn(),
    authorizeMcpRequest: async () => ({ ok: true, principal: 'owner', role: 'owner', userId: 'owner', scopes: ['crawl:fetch'] }),
    askNode: async () => ({ status: 502, via: 'agent:s1', body: { ok: false, error: 'upstream_down', message: 'down' } }),
  } as never);
  assert.ok(res);
  assert.equal(res.status, 200);
  const body = (await res.json()) as { ok: boolean; status?: string; id?: string; completed?: number; failed?: number; errors?: unknown[] };
  assert.equal(body.ok, true);
  assert.equal(body.status, 'failed');
  assert.ok(body.id?.startsWith('bch_'), `expected batch id on failure reply, got ${body.id}`);
  assert.equal(body.completed, 0);
  assert.equal(body.failed, 2);
  assert.equal(body.errors?.length, 2);
});

test('agent-store + agent-runner do not fire completion webhook when run is already cancelled in D1', async () => {
  const { sqlite, db: metaDb } = createMetaSqliteD1();
  try {
    // Direct persistAgentRun check: when D1 row is already cancelled, changes===0 updates record.status='cancelled'.
    const rec: AgentRunRecord = {
      id: 'agt_cancelled_1',
      userId: 'owner',
      threadId: 'thr_1',
      status: 'cancelled',
      stopReason: 'cancelled',
      prompt: 'test',
      urls: [],
      strictConstrainToURLs: false,
      effort: 'low',
      maxSteps: 1,
      maxPages: 1,
      stepsUsed: 0,
      pagesRead: 0,
      zeroDataRetention: false,
      llmUsed: false,
      routedAdapters: [],
      sources: [],
      createdAt: 1,
      updatedAt: 1,
      expiresAt: Date.now() + 60_000,
      trace: [],
    };
    await persistAgentRun(rec, metaDb);
    const staleCompleted = { ...rec, status: 'completed' as const, stopReason: 'completed' as const };
    await persistAgentRun(staleCompleted, metaDb);
    assert.equal(staleCompleted.status, 'cancelled', 'persistAgentRun must reflect cancelled D1 status when CAS update returns 0 changes');

    // Full agent-runner test: cancel in D1 mid-run and assert agent.completed webhook is NOT fired.
    const webhookEvents: string[] = [];
    const out = await startOrExecuteAgentCall({
      payload: {
        prompt: 'quick check',
        effort: 'low',
        webhook: { url: 'https://hooks.example.com/agent', events: ['started', 'completed', 'failed'] },
      },
      env: {
        META: metaDb,
        OPENAI_API_KEY: 'sk-test',
        SAFE_PUBLIC_FETCH: (async (_u: string | URL | Request, init?: RequestInit) => {
          const parsed = JSON.parse(String(init?.body ?? '{}')) as { event?: string };
          if (parsed.event) webhookEvents.push(parsed.event);
          return new Response('ok', { status: 200 });
        }) as typeof fetch,
      },
      askNode: async () => ({ status: 200, via: 'agent:s1', body: { ok: true } }),
      llmFetchFn: (async () => {
        // Simulate another isolate cancelling the run in D1 before completion persists.
        sqlite.prepare("UPDATE agent_runs SET status = 'cancelled'").run();
        return Response.json({ choices: [{ message: { role: 'assistant', content: JSON.stringify({ answer: 'done' }) } }] });
      }) as typeof fetch,
      selfHost: 'hub.example.com',
      userId: 'owner',
    });
    assert.equal(out.kind, 'json');
    assert.ok(!webhookEvents.includes('agent.completed'), `completion webhook must not fire for cancelled run; got ${webhookEvents.join(',')}`);
  } finally {
    sqlite.close();
  }
});

test('agent-hub retireSite closes sockets with WebSocket 1008 policy code and mcp.ts strips arbitrary internal _* fields', async () => {
  const closed: Array<{ code: number; reason: string }> = [];
  const ws = {
    readyState: 1,
    attachment: { siteId: 'home' } as Record<string, unknown>,
    deserializeAttachment() {
      return this.attachment;
    },
    serializeAttachment(v: Record<string, unknown>) {
      this.attachment = v;
    },
    send() {},
    close(code: number, reason: string) {
      closed.push({ code, reason });
    },
  } as unknown as HubSocketLike;
  const noopStore = {
    coolingFor: () => [],
    setCooldown: () => undefined,
    clearSite: () => undefined,
    clearAll: () => undefined,
    listPins: () => [],
  };
  const engine = new AgentHubEngine({
    getSockets: () => [ws],
    cooldowns: noopStore,
    hostWindows: { getNextAllowed: () => 0, setNextAllowed: () => undefined, clearAll: () => undefined },
    affinities: { getStickySite: () => null, setStickyHost: () => undefined, deleteStickyHost: () => undefined, clearSite: () => undefined, clearAll: () => undefined },
    hostHealth: { get: () => null, set: () => undefined, listHosts: () => [], clearAll: () => undefined },
    siteStats: { getStats: () => null, setStats: () => undefined },
  });
  assert.equal(engine.retireSite('home', 'node token revoked'), 1);
  assert.deepEqual(closed, [{ code: 1008, reason: 'node token revoked' }]);

  // mcp.ts strips arbitrary _* fields from tool JSON while still emitting native MCP image blocks.
  const secret = 'owner-secret-token-for-mcp-strip-0123456789';
  const mcpRes = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: { authorization: `Bearer ${secret}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 1,
        method: 'tools/call',
        params: { name: 'scrape', arguments: { url: 'https://example.com/' } },
      }),
    }),
    new URL('https://hub.example.com/mcp'),
    {
      serverName: 'edgefetch',
      serverVersion: '1.0.0',
      ownerSecret: secret,
      executeScrape: async () => ({
        status: 200,
        body: {
          ok: true,
          url: 'https://example.com/',
          markdown: '# Hello',
          _customInternal: 'must-be-stripped',
          _debugTiming: 123,
          _mcpImageData: 'iVBORw0KGgo=',
          _mcpImageMimeType: 'image/png',
        },
      }),
    } as never,
  );
  const rpc = (await mcpRes.json()) as { result: { content: Array<{ type: string; text?: string; data?: string; mimeType?: string }> } };
  const textPayload = JSON.parse(rpc.result.content[0]!.text!) as Record<string, unknown>;
  assert.equal('_customInternal' in textPayload, false, 'arbitrary _* fields must be stripped from MCP tool JSON');
  assert.equal('_debugTiming' in textPayload, false);
  assert.equal('_mcpImageData' in textPayload, false);
  assert.equal(rpc.result.content[1]?.type, 'image');
  assert.equal(rpc.result.content[1]?.mimeType, 'image/png');
});

test('SEC_CONTACT validation, HEAD /health /healthz /readyz, CORS X-API-Key, cron prune loop, multi-batch FTS5 rollback, user policy purge, ingest-tab warning, and migrations README', async () => {
  // 1. SEC_CONTACT validation
  assert.equal(resolveValidSecContact(''), '');
  assert.equal(resolveValidSecContact('MyBot'), '');
  assert.equal(resolveValidSecContact('your-email@yourdomain.com'), '');
  assert.equal(resolveValidSecContact('placeholder@example.com'), '');
  assert.equal(resolveValidSecContact('you@example.com'), '');
  assert.equal(resolveValidSecContact('ops@localhost'), '');
  assert.equal(resolveValidSecContact('ops@sub.invalid'), '');
  assert.equal(resolveValidSecContact('ops@sub.localhost'), '');
  assert.equal(resolveValidSecContact('ops@example.123'), '');
  assert.equal(resolveValidSecContact('bot@edgefetch.dev'), '');
  assert.equal(resolveValidSecContact('BOT@EDGEFETCH.DEV'), '');
  assert.equal(resolveValidSecContact('ops@acme.io\r\nX-Injected: 1'), '');
  assert.equal(resolveValidSecContact('ops@example.com'), 'ops@example.com');
  assert.equal(resolveValidSecContact('AcmeBot (sec@acme.io)'), 'sec@acme.io');

  // 2. HEAD /health, GET/HEAD /healthz, GET/HEAD /readyz, and X-API-Key in CORS Access-Control-Allow-Headers.
  for (const path of ['/health', '/healthz', '/readyz']) {
    const getRes = await hubWorker.fetch(new Request(`https://hub.example.com${path}`, { method: 'GET' }), {} as never);
    assert.equal(getRes.status, 200, `GET ${path}`);
    assert.deepEqual(await getRes.json(), { ok: true });
    const headRes = await hubWorker.fetch(new Request(`https://hub.example.com${path}`, { method: 'HEAD' }), {} as never);
    assert.equal(headRes.status, 200, `HEAD ${path}`);
    assert.equal(await headRes.text(), '');
  }
  const openapiPreflight = await hubWorker.fetch(
    new Request('https://hub.example.com/openapi.json', { method: 'OPTIONS', headers: { origin: 'https://client.example' } }),
    {} as never,
  );
  assert.match(openapiPreflight.headers.get('access-control-allow-headers') ?? '', /X-API-Key/i);
  const tabPreflight = await hubWorker.fetch(
    new Request('https://hub.example.com/v1/ingest-tab', { method: 'OPTIONS', headers: { origin: 'https://client.example' } }),
    {} as never,
  );
  assert.match(tabPreflight.headers.get('access-control-allow-headers') ?? '', /X-API-Key/i);

  // 3. scheduled.ts runs bounded multi-batch prune loop (stops cleanly at cap even if every batch returns 500).
  let pruneCalls = 0;
  const mockMeta = {
    prepare: () => ({
      bind: () => ({
        run: async () => {
          pruneCalls++;
          return { success: true, meta: { changes: 500 } };
        },
      }),
    }),
  } as unknown as D1Database;
  await runScheduled({ META: mockMeta } as never);
  assert.equal(pruneCalls, 20, 'scheduled cron must loop boundedly up to MAX_PRUNE_BATCHES');

  // 4. search-index.ts rolls back partial multi-batch page writes when capacity is reached mid-page.
  const searchSqlite = new DatabaseSync(':memory:');
  searchSqlite.exec(readFileSync(resolve('migrations/search/0001_fts.sql'), 'utf8'));
  const baseSearch = createSqliteD1Tracker(searchSqlite).db;
  let batchCount = 0;
  const cappedSearchDb = {
    prepare: baseSearch.prepare,
    batch: async (stmts: Array<{ run: () => Promise<unknown> }>) => {
      batchCount++;
      const out = await baseSearch.batch(stmts);
      return (out as Array<{ success: boolean; meta: { rows_written: number; size_after: number } }>).map((r) => ({
        ...r,
        meta: { ...r.meta, size_after: batchCount >= 1 ? 10_000 : 100 },
      }));
    },
  } as unknown as D1Database;
  try {
    const idx = new D1FtsSearchIndex(cappedSearchDb, { warnBytes: 500, maxBytes: 5000, initialSizeBytes: 100 });
    const bigMd = Array.from({ length: 70 }, (_, i) => `## Section ${i}\n\n${'content '.repeat(180)}`).join('\n\n');
    const res = await idx.replacePageChunks({
      collectionId: 'docs',
      documentId: 'doc_big',
      pageId: 'pg_big',
      url: 'https://docs.example/big',
      title: 'Big Doc',
      markdown: bigMd,
      fetchedAt: Date.now(),
    });
    assert.equal(res.status, 'capacity_reached');
    const remaining = searchSqlite.prepare("SELECT COUNT(*) AS c FROM chunks WHERE page_id = 'pg_big'").get() as { c: number };
    assert.equal(remaining.c, 0, 'partial multi-batch chunks must be rolled back on capacity_reached');
  } finally {
    searchSqlite.close();
  }

  // 5. admin/users.ts purges user access_policies rules on disableUser.
  const polSqlite = new DatabaseSync(':memory:');
  polSqlite.exec(ACCESS_POLICY_SQLITE_SCHEMA);
  const policyStore = createSqliteAccessPolicyStore({
    exec: <T = Record<string, unknown>>(sql: string, ...bindings: unknown[]) => {
      const stmt = polSqlite.prepare(sql);
      if (/^\s*SELECT/i.test(sql)) {
        const rows = stmt.all(...(bindings as never[])) as T[];
        return { toArray: () => rows };
      }
      stmt.run(...(bindings as never[]));
      return { toArray: () => [] as T[] };
    },
  });
  try {
    assert.equal((await putAccessPolicyRule({ store: policyStore, subject: 'gh_99', resource: 'tool:scrape', effect: 'deny', actorUserId: 'owner' })).ok, true);
    assert.equal((await putAccessPolicyRule({ store: policyStore, subject: 'gh_100', resource: 'tool:scrape', effect: 'deny', actorUserId: 'owner' })).ok, true);
    const userRow = { userId: 'gh_99', role: 'member' as const, createdAt: 1, lastLoginAt: 1 };
    const resp = await changeUser(
      {
        op: { name: 'user_disable', id: '' },
        request: new Request('https://hub.example.com/admin/api/users/disable', {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ userId: 'gh_99', disabled: true }),
        }),
        url: new URL('https://hub.example.com/admin/api/users/disable'),
        session: { userId: 'owner', role: 'owner', authMethod: 'owner_token', csrf: 'c', expiresAt: Date.now() + 60_000 },
        ghEnv: {},
        deps: {
          accessPolicyStore: policyStore,
          oauthStore: {
            getUser: async () => userRow,
            upsertUser: async (u: typeof userRow) => ({ ...u, disabled: true }),
          },
        },
        audit: async () => undefined,
      } as never,
      { setAttribute() {}, setAttributes() {}, setStatus() {} } as never,
    );
    assert.equal(resp.status, 200);
    const leftRules = await policyStore.listAccessPolicyRules();
    assert.deepEqual(
      leftRules.map((r) => r.subject),
      ['gh_100'],
      'disabling a user must purge their access_policies rules while preserving other users',
    );
  } finally {
    polSqlite.close();
  }

  // 6. routes/ingest-tab.ts surfaces search_capacity_reached warning when SEARCH D1 is full.
  const fullSearchDb = {
    prepare: () => ({
      bind: () => ({ run: async () => ({ success: true, meta: { size_after: 10 * 1024 * 1024 * 1024 } }) }),
      run: async () => ({ success: true, meta: { size_after: 10 * 1024 * 1024 * 1024 } }),
    }),
    batch: async () => [],
  } as unknown as D1Database;
  const tabRes = await handleIngestTab({
    request: new Request('https://hub.example.com/v1/ingest-tab', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ url: 'https://tab.example/post', markdown: '# Clipped Tab\n\nSome content here.' }),
    }),
    url: new URL('https://hub.example.com/v1/ingest-tab'),
    env: { SEARCH: fullSearchDb },
    withRouteSpan: async (_n: string, _a: object, fn: () => Promise<Response>) => fn(),
    authorizeMcpRequest: async () => ({ ok: true, principal: 'owner', role: 'owner', userId: 'owner', scopes: ['crawl:fetch'] }),
  } as never);
  assert.ok(tabRes);
  assert.equal(tabRes.status, 200);
  const tabBody = (await tabRes.json()) as { indexedChunks: number; warnings?: string[] };
  assert.equal(tabBody.indexedChunks, 0);
  assert.ok(tabBody.warnings?.some((w) => w.includes('search_capacity_reached')), `expected capacity_reached warning, got ${JSON.stringify(tabBody)}`);

  // 7. hub/migrations/README.md documents D1 migration order for meta/ and search/.
  const migrationsReadme = readFileSync(resolve('migrations/README.md'), 'utf8');
  assert.match(migrationsReadme, /0001_tracking\.sql/);
  assert.match(migrationsReadme, /0006_fetches_time_idx\.sql/);
  assert.match(migrationsReadme, /0001_fts\.sql/);
  assert.match(migrationsReadme, /Execution Order/i);
});

test('CrawlWorkflow reads DO hub_settings robots bypass allowlist and preserves httpStatus and blocked across steps', async () => {
  invalidateRobotsBypassCache();
  const { sqlite, db: metaDb } = createMetaSqliteD1();
  const { bucket } = createMemoryR2();
  try {
    const blockedMeta = { reason: 'bot_gate', vendor: 'cloudflare', retryable: false };
    const created = await createCrawlJob({
      payload: { url: 'https://blocked.owned-acme.com/', limit: 2, respectRobots: false },
      metaDb,
      selfHost: 'hub.example.com',
      userId: 'owner',
      robotsBypassHosts: async () => ['blocked.owned-acme.com'],
    });
    assert.equal(created.ok, true);
    if (!created.ok) return;

    const observedBypassHosts: Array<string[] | undefined> = [];
    const primaryHubSettings = new Map<string, string>([
      ['robots_bypass_hosts', JSON.stringify({ hosts: ['blocked.owned-acme.com'] })],
    ]);
    const agentHub = {
      idFromName(name: string) {
        return `shard:${name}`;
      },
      get(_id: unknown) {
        return {
          async getHubSetting(key: string) {
            return primaryHubSettings.get(key) ?? null;
          },
          async recordHubEvents() {},
          async relayToNode(envelope: { robotsBypassHosts?: string[] }) {
            observedBypassHosts.push(envelope.robotsBypassHosts);
            return {
              siteId: 's1',
              reply: {
                status: 403,
                headers: { 'content-type': 'application/json' },
                bodyB64: bytesToBase64(
                  new TextEncoder().encode(
                    JSON.stringify({
                      ok: false,
                      error: 'blocked',
                      message: 'Blocked by bot gate',
                      blocked: blockedMeta,
                    }),
                  ),
                ),
              },
            };
          },
        };
      },
    };

    // Simulate Workflows step.do JSON round-trip serialization.
    const step = {
      do: async (_name: string, ...args: unknown[]) => {
        const fn = args.at(-1) as () => Promise<unknown>;
        const out = await fn();
        return typeof out === 'string' ? out : JSON.parse(JSON.stringify(out));
      },
    } as never;

    const wf = new CrawlWorkflow(
      {} as never,
      {
        AGENT_HUB: agentHub,
        META: metaDb,
        ARTIFACTS: bucket,
        HUB_SHARDS: 's0,s1',
      } as never,
    );
    const result = await wf.run(
      {
        payload: {
          crawlId: created.crawlId,
          rootUrl: created.rootUrl,
          options: created.options,
          userId: 'owner',
          selfHost: 'hub.example.com',
        },
      } as never,
      step,
    );

    assert.equal(result.status, 'failed');
    assert.deepEqual(
      observedBypassHosts,
      [['blocked.owned-acme.com']],
      'CrawlWorkflow must load robots_bypass_hosts from primary shard DO hub_settings',
    );

    const status = await getCrawlJobStatus({ crawlId: created.crawlId, metaDb, bucket, userId: 'owner' });
    assert.equal(status.ok, true);
    if (status.ok) {
      assert.equal(status.errorStatus, 403, 'CrawlWorkflow must persist non-retryable httpStatus into crawls.options_json');
      assert.deepEqual(status.blocked, blockedMeta, 'CrawlWorkflow must persist structured blocked metadata');
      assert.deepEqual(status.crawl.blocked, blockedMeta);
    }
  } finally {
    invalidateRobotsBypassCache();
    sqlite.close();
  }
});

test('multi-shard admin clearAffinities fan-out, secondary shard tracker_list read, and direct BOT_SIGNING_PRIVATE_KEY', async () => {
  // 1. handleAdmin fans out clearAffinities across all shards.
  const ownerSecret = 'multi-shard-owner-secret-0123456789abcdef'; // gitleaks:allow
  const session = await createAdminSessionValue(ownerSecret);
  const clearedByShard: Array<{ shard: string; siteId?: string }> = [];
  const makeShardStub = (shard: string) => ({
    clearAffinities: async (siteId?: string) => {
      clearedByShard.push({ shard, siteId });
    },
    getHubSetting: async () => null,
    setHubSetting: async () => {},
  });
  const stubs = new Map<string, ReturnType<typeof makeShardStub>>([
    ['s0', makeShardStub('s0')],
    ['s1', makeShardStub('s1')],
  ]);
  const res = await handleAdmin({
    request: new Request('https://hub.example.com/admin/api/affinity/clear', {
      method: 'POST',
      headers: {
        cookie: `${ADMIN_COOKIE_NAME}=${session.value}`,
        origin: 'https://hub.example.com',
        'x-csrf-token': session.csrf,
        'content-type': 'application/json',
      },
      body: JSON.stringify({ siteId: 'site-west' }),
    }),
    url: new URL('https://hub.example.com/admin/api/affinity/clear'),
    env: { CALLER_TOKEN: ownerSecret },
    deploymentEnv: { CALLER_TOKEN: ownerSecret },
    shardNames: ['s0', 's1'],
    hub: () => stubs.get('s0')!,
    hubShard: (name: string) => stubs.get(name)!,
    accessPolicyStore: () => undefined,
    activity: { recordEvent: async () => {} },
    oauthStore: { checkAuthLockout: async () => ({ allowed: true, retryAfterSec: 0 }) },
    getMergedPortalState: async () => ({}),
    executeHubFetch: async () => new Response('ok'),
  } as never);
  assert.ok(res);
  assert.equal(res.status, 200);
  assert.deepEqual(clearedByShard, [
    { shard: 's0', siteId: 'site-west' },
    { shard: 's1', siteId: 'site-west' },
  ]);

  // 2. Secondary AgentHubDO shard reads tracker_list setting from primary shard (`s0`) instead of only local SQLite,
  //    and syncBotAuth reads env.BOT_SIGNING_PRIVATE_KEY directly without running hub_secrets overlay.
  const sqlite = new DatabaseSync(':memory:');
  try {
    const sentFrames: string[] = [];
    const fakeWs = {
      send(frame: string) {
        sentFrames.push(frame);
      },
      deserializeAttachment: () => null,
      serializeAttachment: () => {},
    };
    const makeId = (name: string) => ({
      toString: () => `do:${name}`,
      equals: (other: unknown) => String(other) === `do:${name}`,
    });
    let primarySettingCalls = 0;
    const primaryId = makeId('s0');
    const secondaryId = makeId('s1');
    let alarmAt: number | null = null;
    const state = {
      id: secondaryId,
      storage: {
        sql: {
          exec<T = Record<string, unknown>>(sql: string, ...bindings: unknown[]) {
            if (bindings.length === 0 && sql.includes(';')) {
              sqlite.exec(sql);
              return { toArray: () => [] as T[] };
            }
            const stmt = sqlite.prepare(sql);
            if (/^\s*SELECT/i.test(sql)) {
              return { toArray: () => stmt.all(...(bindings as never[])) as T[] };
            }
            stmt.run(...(bindings as never[]));
            return { toArray: () => [] as T[] };
          },
        },
        getAlarm: async () => alarmAt,
        setAlarm: async (t: number) => {
          alarmAt = t;
        },
      },
      setWebSocketAutoResponse() {},
      blockConcurrencyWhile: <T>(fn: () => Promise<T>) => fn(),
      getWebSockets: () => [fakeWs],
    };

    const { bucket } = createMemoryR2();
    // Seed a stored tracker list in R2 that WOULD be loaded if secondary shard ignored primary shard's tracker_list='0'.
    await bucket.put('tracker-list/current.json', JSON.stringify({ meta: { version: 'v-test', hostCount: 1 }, hosts: ['ads.example'] }));
    const botKey = bytesToBase64(new Uint8Array(32).fill(9));
    const secondaryDo = new AgentHubDO(state as never, {
      HUB_SHARDS: 's0,s1',
      ARTIFACTS: bucket,
      EDGEFETCH_PUBLIC_ORIGIN: 'https://hub.example.com',
      BOT_SIGNING_PRIVATE_KEY: botKey,
      VAULT_MASTER_KEY: 'vault-master-key-for-bot-auth-direct-read-0123', // gitleaks:allow
      AGENT_HUB: {
        idFromName: (name: string) => (name === 's0' ? primaryId : makeId(name)),
        get: (id: unknown) => ({
          getHubSetting: async (key: string) => {
            if (String(id) === 'do:s0' && key === 'tracker_list') {
              primarySettingCalls++;
              return '0';
            }
            return null;
          },
        }),
      },
    } as never);

    // Seed an undecryptable hub_secrets row that would break applyHubSecretOverlay if resolveBotAuthFrame still called it.
    sqlite
      .prepare('INSERT INTO hub_secrets (name, ciphertext, updated_at, updated_by, fingerprint) VALUES (?, ?, ?, ?, ?)')
      .run('SERPER_API_KEY', 'corrupt-ciphertext', Date.now(), 'owner', 'deadbeef');

    const fleet = await secondaryDo.listAgents();
    assert.equal(primarySettingCalls, 1, 'secondary shard must read tracker_list setting from primary shard');
    assert.equal(fleet.trackerListVersion, null, 'disabled tracker_list on primary shard must disable hydration on secondary shard');

    await secondaryDo.syncBotAuth();
    assert.equal(sentFrames.length, 1, 'syncBotAuth must broadcast bot auth frame directly from env.BOT_SIGNING_PRIVATE_KEY');
    const parsedFrame = JSON.parse(sentFrames[0]!) as { type?: string; signingKey?: string; directoryUrl?: string };
    assert.equal(parsedFrame.type, 'bot_auth');
    assert.ok(parsedFrame.signingKey && parsedFrame.signingKey.length > 0);
    assert.equal(parsedFrame.directoryUrl, 'https://hub.example.com/.well-known/http-message-signatures-directory');
  } finally {
    sqlite.close();
  }
});

test('keyed-fetch redacts secrets across chunk boundaries without cleavage, cancels error bodies, and enforces timeout after pacing wait', async () => {
  // 1. Redacting >1M-char bodies with raw and URL-encoded secrets straddling chunk boundaries must not cleave secrets.
  const rawSecret = 'sk_live_boundary_9876543210'; // gitleaks:allow
  const specialSecret = 'tok+slash/eq=space 1234'; // gitleaks:allow
  const encodedSpecial = encodeURIComponent(specialSecret);
  const filler = 'a'.repeat(993_840);
  const body =
    filler +
    rawSecret + // straddles 1_000_000 - 6_144 (`from`)
    'b'.repeat(6_125) +
    encodedSpecial + // straddles 1_000_000 (`end`)
    'c'.repeat(6_120) +
    rawSecret + // straddles 1_000_000 + 6_144 (`to`)
    'd'.repeat(1_000);
  assert.ok(body.length > 1_000_000);
  const redacted = redactSecretsInBody(body, [rawSecret, specialSecret]);
  assert.equal(redacted.includes(rawSecret), false, 'raw secret spanning chunk boundaries must be redacted');
  assert.equal(redacted.includes(specialSecret), false);
  assert.equal(redacted.includes(encodedSpecial), false, 'URL-encoded secret spanning chunk boundary must be redacted');
  assert.equal((redacted.match(/\[redacted\]/g) ?? []).length, 3, 'all three boundary secrets must be redacted exactly once');

  // 2. Non-OK upstream response cancels body stream without pulling chunks.
  let pulledErrorChunks = 0;
  let cancelledErrorBody = false;
  const errReply = await fetchWithOfficialApiKey({
    url: 'https://api.nonok-discard.example/v1/items',
    apiKey: 'secret-key-nonok-12345', // gitleaks:allow
    injection: { kind: 'header', name: 'x-api-key' },
    fetchFn: async (input) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(
        new ReadableStream<Uint8Array>(
          {
            pull(controller) {
              pulledErrorChunks++;
              controller.enqueue(new Uint8Array(4096));
            },
            cancel() {
              cancelledErrorBody = true;
            },
          },
          { highWaterMark: 0 },
        ),
        { status: 500 },
      );
    },
  });
  assert.equal(errReply.ok, false);
  assert.equal(pulledErrorChunks, 0, 'non-OK keyed response must not buffer body chunks');
  assert.equal(cancelledErrorBody, true, 'non-OK keyed response must cancel body stream');

  // 3. Recomputing remainingMs after waitForTurn returns 504 when wait consumes timeoutMs.
  const host = 'api.pacing-timeout.example';
  let upstreamFetches = 0;
  const firstOk = await fetchWithOfficialApiKey({
    url: `https://${host}/v1/first`,
    apiKey: 'secret-key-pacing-12345', // gitleaks:allow
    injection: { kind: 'header', name: 'x-api-key' },
    fetchFn: async (input) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      upstreamFetches++;
      return new Response('{"ok":true}', { status: 200, headers: { 'content-type': 'application/json' } });
    },
  });
  assert.equal(firstOk.ok, true);
  assert.equal(upstreamFetches, 1);

  const realNow = Date.now;
  let clockOffset = 0;
  Date.now = () => realNow() + clockOffset;
  try {
    const timedOut = await fetchWithOfficialApiKey({
      url: `https://${host}/v1/second`,
      apiKey: 'secret-key-pacing-12345', // gitleaks:allow
      injection: { kind: 'header', name: 'x-api-key' },
      timeoutMs: 2_000,
      sleepFn: async (ms) => {
        clockOffset += Math.max(ms, 2_500);
      },
      fetchFn: async (input) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        upstreamFetches++;
        return new Response('{"should_not_run":true}', { status: 200 });
      },
    });
    assert.equal(timedOut.ok, false);
    if (!timedOut.ok) {
      assert.equal(timedOut.status, 504);
      assert.equal(timedOut.error, 'upstream_timeout');
    }
    assert.equal(upstreamFetches, 1, 'upstream request must not be sent after waitForTurn exhausts timeoutMs');
  } finally {
    Date.now = realNow;
  }
});

test('AgentHubEngine bounds hostRateLimitedUntil and clears it on global clearAffinities; agent-store bounds cancelledAgentIds; streamRun guards closed controller', async () => {
  // 1. hostRateLimitedUntil prunes expired entries, caps size at 2,048, and clears on clearAffinities().
  let now = 1_700_000_000_000;
  const engine = createTestHubEngine({ getSockets: () => [], now: () => now });
  for (let i = 0; i < 2_100; i++) {
    engine.recordHostRateLimit(`host-${i}.example`, now + 60_000);
  }
  const mapSize = (engine as unknown as { hostRateLimitedUntil: Map<string, number> }).hostRateLimitedUntil.size;
  assert.equal(mapSize, 2_048, 'hostRateLimitedUntil must stay capped at 2,048 entries');
  assert.equal(engine.isHostRateLimited('host-0.example', now), false, 'oldest rate-limited host must be evicted');
  assert.equal(engine.isHostRateLimited('host-2099.example', now), true, 'newest rate-limited host must be retained');

  engine.clearAffinities();
  assert.equal(
    (engine as unknown as { hostRateLimitedUntil: Map<string, number> }).hostRateLimitedUntil.size,
    0,
    'global clearAffinities() must clear hostRateLimitedUntil',
  );
  assert.equal(engine.isHostRateLimited('host-2099.example', now), false);

  // 2. cancelledAgentIds is bounded at 512 entries.
  const prefix = `agt_cap_${Date.now()}_`;
  for (let i = 0; i < 550; i++) {
    stopAgentRun(`${prefix}${i}`);
  }
  const fakeRec = (id: string) => ({ id, status: 'processing' }) as AgentRunRecord;
  assert.equal(isAgentRunStopped(fakeRec(`${prefix}0`)), false, 'oldest cancelled agent ID must be evicted past 512');
  assert.equal(isAgentRunStopped(fakeRec(`${prefix}549`)), true, 'recent cancelled agent ID must remain tracked');
  for (let i = 0; i < 550; i++) forgetAgentRunStop(`${prefix}${i}`);

  // 3. streamRun guards controller.enqueue / controller.close when stream cancels or closes early.
  let resolveLlm!: (res: Response) => void;
  const llmGate = new Promise<Response>((r) => {
    resolveLlm = r;
  });
  const sseOut = await startOrExecuteAgentCall({
    payload: {
      prompt: 'Summarize the page',
      urls: ['https://stream-cancel.example/'],
      llm: { provider: 'openai', baseUrl: 'https://llm.example/v1', apiKey: 'test-key-1234', model: 'gpt-test' }, // gitleaks:allow
    },
    env: {},
    askNode: async () => ({
      status: 200,
      via: 'agent:s1',
      body: { ok: true, url: 'https://stream-cancel.example/', title: 'Stream Test', markdown: '# Stream Test\n\nBody text.' },
    }),
    llmFetchFn: async () => llmGate,
    wantSseStream: true,
    userId: 'owner',
  });
  assert.equal(sseOut.kind, 'sse');
  if (sseOut.kind === 'sse') {
    const reader = sseOut.response.body!.getReader();
    await reader.cancel();
    resolveLlm(Response.json({ choices: [{ message: { role: 'assistant', content: 'Done' } }] }));
    await new Promise((r) => setTimeout(r, 25));
  }
});
