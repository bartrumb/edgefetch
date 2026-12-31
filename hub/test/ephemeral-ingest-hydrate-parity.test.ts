/**
 * Targeted parity tests for ephemeral/private isolation, fail-closed node token lookup,
 * DO-RPC-safe OAuth quota errors, inline body hydration/storage failure handling, and
 * ingest/R2 stream verification integrity.
 */
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';
import { gzipSync } from 'node:zlib';
import './stubs/cf-storage-mocks';

import { finishRun, startRun, type RunHost } from '../src/agent-run';
import { startOrExecuteAgentCall } from '../src/agent-runner';
import { hydrateReplyBodiesFromR2, resetDecodedArtifactsForTests, storeReplyBodies } from '../src/artifact-hydrate';
import { readArtifactPage } from '../src/artifact-read';
import { handleAgentArtifactUpload, resetRecentArtifactUploadsForTests } from '../src/artifact-upload';
import { bytesToBase64, sha256Base64Url } from '../src/bytes';
import { executeIngestPipeline, verifyStoredArtifact } from '../src/ingest';
import { createAskNode, type NodeCall, type NodeRelayStub } from '../src/node-processing';
import { authorizeNodeRoute, clearNodeTokenCache, lookupNodeTokenCached, type NodeTokenStore } from '../src/node-tokens';
import {
  DEFAULT_OAUTH_QUOTA_RETRY_AFTER_SEC,
  handleOAuthRoute,
  isOAuthQuotaExceededError,
  OAUTH_QUOTA_EXCEEDED_PREFIX,
  OAuthQuotaExceededError,
  parseOAuthQuotaExceededError,
  type OAuthHandlerDeps,
  type OAuthStore,
} from '../src/oauth';
import { sealConsent } from '../src/oauth/consent';
import { resolveValidSecContact } from '../src/routes/vertical-executors';
import { D1FtsSearchIndex } from '../src/search-index';
import {
  MAX_ARTIFACT_CONTENT_BYTES,
  r2ArtifactKey,
  r2DerivedKey,
  readVerifiedObject,
  SCRAPE_PIPELINE_VERSION,
  storeMarkdown,
  writeArtifactToR2,
} from '../src/storage';
import { deriveMarkdownDocument, renderStoredPage } from '../src/stored-pages';
import { MAX_WASM_INPUT_BYTES } from '../src/wasm-bridge';
import { createSqliteD1Tracker } from './helpers/d1-sqlite';

const sha256 = (data: Uint8Array | string) => createHash('sha256').update(data).digest('hex');

function createMemoryR2(opts?: { failPut?: boolean }) {
  const objects = new Map<string, { bytes: Uint8Array; customMetadata?: Record<string, string> }>();
  const deletes: string[] = [];
  const puts: string[] = [];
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
        async json() {
          return JSON.parse(new TextDecoder().decode(hit.bytes));
        },
        async arrayBuffer() {
          return hit.bytes.buffer.slice(hit.bytes.byteOffset, hit.bytes.byteOffset + hit.bytes.byteLength);
        },
      };
    },
    async head(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return { customMetadata: hit.customMetadata ?? {} };
    },
    async put(key: string, value: Uint8Array | string, putOpts?: { customMetadata?: Record<string, string> }) {
      puts.push(key);
      if (opts?.failPut) throw new Error('r2_write_unavailable');
      const bytes = typeof value === 'string' ? new TextEncoder().encode(value) : new Uint8Array(value);
      objects.set(key, { bytes, customMetadata: putOpts?.customMetadata });
      return {};
    },
    async delete(key: string) {
      deletes.push(key);
      objects.delete(key);
    },
  } as unknown as R2Bucket;
  return { bucket, objects, puts, deletes };
}

function createMetaSqliteD1(): { sqlite: DatabaseSync; db: D1Database } {
  const sqlite = new DatabaseSync(':memory:');
  const ddl = readFileSync(resolve('migrations/meta/0001_tracking.sql'), 'utf8');
  sqlite.exec(ddl);
  const { db } = createSqliteD1Tracker(sqlite);
  // Patch run() to also expose meta.changes matching D1Meta contract used by ingest/agent-store.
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

test('node-processing skips storePages, screenshots, and salary writes for ephemeral, keepNothing, and private calls', async () => {
  const { bucket, puts } = createMemoryR2();
  const { sqlite, db: metaDb } = createMetaSqliteD1();
  try {
    const replyBody = bytesToBase64(new TextEncoder().encode(JSON.stringify({ ok: true, markdown: '# Secret page' })));
    const shard: NodeRelayStub = {
      async relayToNode() {
        return {
          siteId: 's1',
          reply: {
            status: 200,
            bodyB64: replyBody,
            artifacts: [{ markdown: '# Stored artifact content' }],
            salaries: [
              {
                url: 'https://jobs.example/role-1',
                titleFamily: 'software_engineer',
                seniority: 'senior',
                companyKey: 'acme',
                locationBucket: 'us_remote',
                currency: 'USD',
                seenAt: 1_700_000_000_000,
              },
            ],
          },
        };
      },
    };
    const askNode = createAskNode({
      env: { ARTIFACTS: bucket, META: metaDb },
      shardsFor: () => [shard],
      robotsBypassHosts: async () => [],
    });

    // 1. ephemeral: true must write zero R2 objects and zero salary rows.
    const eph = await askNode({
      path: '/v1/jobs',
      payload: { query: 'engineer', ephemeral: true },
      userId: 'owner',
      source: 'test',
    });
    assert.equal(eph.status, 200);
    assert.equal(puts.length, 0, 'ephemeral request must skip storePages');
    const tablesAfterEph = sqlite
      .prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='jobs_salary_observations'")
      .all();
    assert.equal(tablesAfterEph.length, 0, 'ephemeral request must skip storeSalaryObservations');

    // 2. keepNothing: true must also write zero R2 objects and zero salary rows.
    await askNode({
      path: '/v1/jobs',
      payload: { query: 'engineer' },
      userId: 'owner',
      source: 'test',
      keepNothing: true,
    });
    assert.equal(puts.length, 0, 'keepNothing must skip storePages');
    assert.equal(
      sqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='jobs_salary_observations'").all().length,
      0,
      'keepNothing must skip storeSalaryObservations',
    );

    // 3. visibility: 'private' must skip global storeSalaryObservations (still allows private R2 artifact storage).
    await askNode({
      path: '/v1/jobs',
      payload: { query: 'engineer', visibility: 'private' },
      userId: 'owner',
      source: 'test',
    });
    assert.equal(
      sqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='jobs_salary_observations'").all().length,
      0,
      'private request must skip global storeSalaryObservations',
    );
    assert.equal(puts.length, 1, 'non-ephemeral private request stores under private user scope');
    assert.ok(puts[0]!.startsWith('private/owner/'), `expected private key, got ${puts[0]}`);
  } finally {
    sqlite.close();
  }
});

test('agent-run surfaces found.displayId in search_collection and propagates ephemeral/private to sub-tools with zero D1/R2 writes', async () => {
  const { bucket, puts } = createMemoryR2();
  const { sqlite: metaSqlite, db: metaDb } = createMetaSqliteD1();
  const searchSqlite = new DatabaseSync(':memory:');
  searchSqlite.exec(readFileSync(resolve('migrations/search/0001_fts.sql'), 'utf8'));
  const searchDb = createSqliteD1Tracker(searchSqlite).db as unknown as D1Database;

  try {
    // Seed a private member collection under its scoped key `private:gh_42:my-notes`.
    const index = new D1FtsSearchIndex(searchDb);
    await index.replacePageChunks({
      collectionId: 'private:gh_42:my-notes',
      documentId: 'doc_1',
      pageId: 'pg_1',
      url: 'https://notes.example/1',
      title: 'Private Note',
      markdown: '# Architecture\n\nSecret internal note about cache invalidation.',
      fetchedAt: Date.now(),
    });

    const nodeCalls: NodeCall[] = [];
    let llmTurn = 0;
    const host: RunHost = {
      env: { ARTIFACTS: bucket, META: metaDb, SEARCH: searchDb },
      askNode: async (call) => {
        nodeCalls.push(call);
        return {
          status: 200,
          via: 'agent:s1',
          body: { ok: true, url: 'https://target.example/', markdown: '# Page\n\n' + 'hello '.repeat(500) },
        };
      },
      llmConfig: { provider: 'openai', baseUrl: 'https://llm.example/v1', apiKey: 'test-key', model: 'gpt-test', isOfflineLocal: false },
      llmFetchFn: (async (_url: string | URL | Request, init?: RequestInit) => {
        llmTurn++;
        if (llmTurn === 1) {
          // Turn 1: call search_collection to verify found.displayId (no raw `private:gh_42:` key).
          return Response.json({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: '',
                  tool_calls: [
                    {
                      id: 'tc_1',
                      type: 'function',
                      function: {
                        name: 'search_collection',
                        arguments: JSON.stringify({ collectionId: 'my-notes', query: 'invalidation', limit: 5 }),
                      },
                    },
                  ],
                },
              },
            ],
          });
        }
        if (llmTurn === 2) {
          // Inspect the tool message sent back to the LLM for search_collection to verify no raw `private:gh_42:` key leaked!
          const reqBody = JSON.parse(String(init?.body ?? '{}')) as { messages?: Array<{ role: string; content: string; tool_call_id?: string }> };
          const colMsg = reqBody.messages?.find((m) => m.role === 'tool' && m.tool_call_id === 'tc_1');
          assert.ok(colMsg, 'expected search_collection tool result message');
          assert.ok(!colMsg.content.includes('private:gh_42:'), `raw internal collection key leaked: ${colMsg.content}`);
          assert.ok(colMsg.content.includes('my-notes'), `expected displayId in tool result: ${colMsg.content}`);
          // Turn 2: call scrape_url to verify ephemeral/private propagation to sub-tools and zero R2 writes.
          return Response.json({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: '',
                  tool_calls: [
                    {
                      id: 'tc_2',
                      type: 'function',
                      function: {
                        name: 'scrape_url',
                        arguments: JSON.stringify({ url: 'https://example.com/target' }),
                      },
                    },
                  ],
                },
              },
            ],
          });
        }
        return Response.json({
          choices: [{ message: { role: 'assistant', content: JSON.stringify({ answer: 'done' }) } }],
        });
      }) as typeof fetch,
      principal: 'oauth:gh_42',
      userId: 'gh_42',
      tracer: null,
      ephemeral: true,
      isPrivate: true,
    };

    const started = await startRun(
      'research',
      {
        agentId: 'agt_ephemeral_test',
        prompt: 'Search my notes and scrape target.example',
        seedUrls: ['https://example.com/target'],
        zeroDataRetention: true,
        private: true,
        hasSearchCollection: true,
        llm: { name: 'gpt-test' },
        effort: 'low',
        maxSteps: 3,
        maxPages: 2,
      },
      host,
    );
    assert.ok(!('refusalReply' in started), 'startRun should succeed');
    await finishRun(started, host);

    assert.equal(puts.length, 0, 'ephemeral agent run must write zero R2 objects (no markdownArtifactId persistence)');
    const scrapeCall = nodeCalls.find((c) => c.path === '/v1/scrape');
    assert.ok(scrapeCall, 'expected sub-tool scrape call');
    assert.equal(scrapeCall.keepNothing, true, 'ephemeral agent run must set keepNothing=true on askNode');
    assert.equal((scrapeCall.payload as Record<string, unknown>).ephemeral, true, 'ephemeral flag must propagate to sub-tool payload');
    assert.equal((scrapeCall.payload as Record<string, unknown>).visibility, 'private', 'visibility=private must propagate to sub-tool payload');
    const agentRunsTables = metaSqlite
      .prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='agent_runs'")
      .all();
    assert.equal(agentRunsTables.length, 0, 'ephemeral agent run must write zero agent_runs rows to D1');
  } finally {
    metaSqlite.close();
    searchSqlite.close();
  }
});

test('node-tokens fails closed on DO RPC error when siteHint is non-empty so shared AGENT_TOKEN cannot take over', async () => {
  clearNodeTokenCache();
  const failingStore: NodeTokenStore = {
    listNodeTokenRows: () => [],
    putNodeTokenRow: () => undefined,
    deleteNodeTokenRow: () => false,
    lookupNodeToken: async () => {
      throw new Error('DO RPC temporarily unavailable');
    },
  };

  const withHint = await lookupNodeTokenCached(failingStore, 'shared-secret-token-0123456789', 'dedicated-site');
  assert.deepEqual(withHint, { matchedSite: null, hintHasToken: true });

  const blankHint = await lookupNodeTokenCached(failingStore, 'shared-secret-token-0123456789', '   ');
  assert.deepEqual(blankHint, { matchedSite: null, hintHasToken: false });

  // End-to-end through authorizeNodeRoute: shared AGENT_TOKEN must be rejected for named site on DO failure.
  const sharedToken = 'shared-agent-token-0123456789abcdef';
  const req = new Request('https://hub.example.com/agent/ws?site=dedicated-site', {
    headers: { 'x-agent-token': sharedToken, 'x-agent-site': 'dedicated-site', upgrade: 'websocket' },
  });
  const auth = await authorizeNodeRoute(req, { AGENT_TOKEN: sharedToken }, failingStore);
  assert.equal(auth.ok, false, 'transient DO error must fail closed for named site instead of falling back to shared AGENT_TOKEN');
});

test('OAuthQuotaExceededError duck-typing handles DO-RPC-serialized plain Error objects in /oauth/token and /oauth/authorize', async () => {
  const localErr = new OAuthQuotaExceededError('User quota reached');
  assert.equal(isOAuthQuotaExceededError(localErr), true);
  assert.equal(localErr.retryAfterSec, DEFAULT_OAUTH_QUOTA_RETRY_AFTER_SEC);
  assert.ok(localErr.message.startsWith(OAUTH_QUOTA_EXCEEDED_PREFIX));

  // Simulated DO RPC serialization: prototype lost, instanceof is false.
  const rpcByName = Object.assign(new Error('Global token limit hit'), { name: 'OAuthQuotaExceededError' });
  assert.equal(rpcByName instanceof OAuthQuotaExceededError, false);
  assert.equal(isOAuthQuotaExceededError(rpcByName), true);
  assert.deepEqual(parseOAuthQuotaExceededError(rpcByName), { message: 'Global token limit hit', retryAfterSec: 60 });

  const rpcByPrefix = new Error(`${OAUTH_QUOTA_EXCEEDED_PREFIX} Too many active grants`);
  assert.equal(rpcByPrefix instanceof OAuthQuotaExceededError, false);
  assert.equal(isOAuthQuotaExceededError(rpcByPrefix), true);
  assert.deepEqual(parseOAuthQuotaExceededError(rpcByPrefix), { message: 'Too many active grants', retryAfterSec: 60 });

  const rpcCustomRetry = Object.assign(new Error(`${OAUTH_QUOTA_EXCEEDED_PREFIX} Slow down`), { retryAfterSec: 120 });
  assert.deepEqual(parseOAuthQuotaExceededError(rpcCustomRetry), { message: 'Slow down', retryAfterSec: 120 });

  assert.equal(isOAuthQuotaExceededError(new Error('unrelated database error')), false);
  assert.equal(isOAuthQuotaExceededError(null), false);

  const origin = 'https://hub.example.com';
  const secret = 'owner-secret-token-for-oauth-quota-test-123456';
  const verifier = 'dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk';
  const challenge = await sha256Base64Url(verifier);
  const now = 1_700_000_000_000;

  const baseStore = {
    getClient: async () => ({ clientId: 'cli_1', clientName: 'Test Client', redirectUris: ['http://127.0.0.1/cb'] }),
    consumeCode: async () => ({
      codeHash: 'h',
      clientId: 'cli_1',
      clientName: 'Test Client',
      redirectUri: 'http://127.0.0.1/cb',
      codeChallenge: challenge,
      scopes: ['mcp:tools'],
      resource: origin,
      userId: 'owner',
      userRole: 'owner' as const,
      expiresAt: now + 60_000,
    }),
    putTokenPair: async () => {
      throw new Error(`${OAUTH_QUOTA_EXCEEDED_PREFIX} Token table at capacity`);
    },
    putCode: async () => {
      throw Object.assign(new Error('Auth code table at capacity'), { name: 'OAuthQuotaExceededError', retryAfterSec: 90 });
    },
    checkAuthLockout: async () => ({ allowed: true, retryAfterSec: 0 }),
    recordAuthFailure: async () => ({ allowed: true, retryAfterSec: 0 }),
    clearAuthFailures: async () => undefined,
  } as unknown as OAuthStore;

  const deps: OAuthHandlerDeps = {
    store: baseStore,
    ownerSecret: secret,
    serviceName: 'EdgeFetch Hub',
    now: () => now,
  };

  // 1. POST /oauth/token catches DO-RPC-serialized quota error and returns 429 + Retry-After: 60.
  const tokenRes = await handleOAuthRoute(
    new Request(`${origin}/oauth/token`, {
      method: 'POST',
      headers: { 'content-type': 'application/x-www-form-urlencoded' },
      body: new URLSearchParams({
        grant_type: 'authorization_code',
        code: 'efc_testcode123',
        redirect_uri: 'http://127.0.0.1/cb',
        client_id: 'cli_1',
        code_verifier: verifier,
      }).toString(),
    }),
    new URL(`${origin}/oauth/token`),
    deps,
  );
  assert.ok(tokenRes);
  assert.equal(tokenRes.status, 429);
  assert.equal(tokenRes.headers.get('retry-after'), '60');
  const tokenBody = (await tokenRes.json()) as { error: string; error_description?: string };
  assert.equal(tokenBody.error, 'user_quota_exceeded');
  assert.ok(!String(tokenBody.error_description ?? '').includes(OAUTH_QUOTA_EXCEEDED_PREFIX));

  // 2. POST /oauth/authorize catches DO-RPC-serialized quota error and returns 429 + Retry-After: 90.
  const csrf = 'csrf-token-value-123456';
  const sealed = await sealConsent(secret, {
    clientId: 'cli_1',
    clientName: 'Test Client',
    redirectUri: 'http://127.0.0.1/cb',
    state: 'st1',
    codeChallenge: challenge,
    scopes: ['mcp:tools'],
    resource: origin,
    csrf,
    exp: now + 300_000,
  });
  const authRes = await handleOAuthRoute(
    new Request(`${origin}/oauth/authorize`, {
      method: 'POST',
      headers: {
        origin,
        'content-type': 'application/x-www-form-urlencoded',
        cookie: `__Host-ef_oauth_csrf=${csrf}`,
      },
      body: new URLSearchParams({
        decision: 'approve',
        sealed,
        csrf,
        owner_token: secret,
      }).toString(),
    }),
    new URL(`${origin}/oauth/authorize`),
    deps,
  );
  assert.ok(authRes);
  assert.equal(authRes.status, 429);
  assert.equal(authRes.headers.get('retry-after'), '90');
});

test('hydrateReplyBodiesFromR2 accounts for bodyBase64 and enforces perItemBytes omission after encoding', async () => {
  resetDecodedArtifactsForTests();
  const { bucket } = createMemoryR2();
  // Store a 900-byte binary (non-UTF-8) payload whose base64 encoding expands to 1200 bytes.
  const binBytes = new Uint8Array(900);
  for (let i = 0; i < binBytes.length; i++) binBytes[i] = 0xff;
  const stored = await writeArtifactToR2({ bucket, rawBytes: binBytes, retention: 'transient' });

  // Case 1: existing bodyBase64 consumes budget so left clamps to 0 and artifact is NOT hydrated.
  const reply1 = {
    results: [
      { id: 'r1', bodyBase64: 'A'.repeat(2_000) },
      {
        id: 'r2',
        kind: 'page',
        artifact: { blobSha256: stored.blobSha256, contentSha256: stored.contentSha256, contentBytes: 900, retention: 'transient' },
      },
    ],
  };
  const out1 = JSON.parse(await hydrateReplyBodiesFromR2(JSON.stringify(reply1), bucket, 1_500, 10_000)) as {
    results: Array<{ body?: string; bodyOmitted?: boolean }>;
  };
  assert.equal(out1.results[1]!.body, undefined);
  assert.equal(out1.results[1]!.bodyOmitted, true);

  // Case 2: perItemBytes=1000 — raw contentBytes is 900 (<= 1000), but base64 wire size is 1200 (> 1000),
  // so non-whole item must stay omitted.
  const reply2 = {
    results: [
      {
        id: 'r2',
        kind: 'page',
        artifact: { blobSha256: stored.blobSha256, contentSha256: stored.contentSha256, contentBytes: 900, retention: 'transient' },
      },
    ],
  };
  const out2 = JSON.parse(await hydrateReplyBodiesFromR2(JSON.stringify(reply2), bucket, 100_000, 1_000)) as {
    results: Array<{ body?: string; bodyOmitted?: boolean }>;
  };
  assert.equal(out2.results[0]!.body, undefined);
  assert.equal(out2.results[0]!.bodyOmitted, true);
});

test('storeReplyBodies clears unscoped node artifact and strips bodies with storage_failed on R2 write failure', async () => {
  const { bucket } = createMemoryR2({ failPut: true });
  const reply = {
    results: [
      {
        id: 'r1',
        outcome: 'ok',
        body: 'sensitive tenant page body',
        // Unscoped node-claimed artifact that must be stripped if tenant R2 write fails.
        artifact: { blobSha256: 'a'.repeat(64), contentSha256: 'b'.repeat(64), contentBytes: 26, retention: 'transient' },
      },
    ],
  };

  // stripBody=true (keepBodies=false): must clear unscoped artifact, strip body, and set bodyOmitted + artifactError.
  const outStripped = JSON.parse(
    await storeReplyBodies(JSON.stringify(reply), bucket, {
      retention: 'transient',
      tenant: { userId: 'gh_9', keepBodies: false },
    }),
  ) as { results: Array<Record<string, unknown>> };
  assert.equal(outStripped.results[0]!.artifact, undefined, 'unscoped node artifact must be removed on R2 write failure');
  assert.equal(outStripped.results[0]!.body, undefined, 'body must still be stripped when stripBody is true');
  assert.equal(outStripped.results[0]!.bodyOmitted, true);
  assert.equal(outStripped.results[0]!.artifactError, 'storage_failed');

  // Oversized body (>18 MiB inline budget) with keepBodies=true: must still clear artifact and strip oversized inline body.
  const hugeReply = {
    results: [
      {
        id: 'r2',
        outcome: 'ok',
        body: 'x'.repeat(18 * 1024 * 1024 + 1024),
        artifact: { blobSha256: 'c'.repeat(64), contentSha256: 'd'.repeat(64), contentBytes: 19_000_000, retention: 'transient' },
      },
    ],
  };
  const outHuge = JSON.parse(
    await storeReplyBodies(JSON.stringify(hugeReply), bucket, {
      retention: 'transient',
      tenant: { userId: 'gh_9', keepBodies: true },
    }),
  ) as { results: Array<Record<string, unknown>> };
  assert.equal(outHuge.results[0]!.artifact, undefined);
  assert.equal(outHuge.results[0]!.body, undefined, 'oversized inline body must be stripped on R2 failure');
  assert.equal(outHuge.results[0]!.bodyOmitted, true);
  assert.equal(outHuge.results[0]!.artifactError, 'storage_failed');
});

test('storage.ts and ingest.ts separate transient R2 stream I/O errors from corrupt gzip and preserve verified blobs while scrubbing false claimants', async () => {
  // 1. readVerifiedObject rethrows transient R2 stream I/O errors instead of classifying them as corrupt_gzip.
  const makeIoFailingObj = () =>
    ({
      body: new ReadableStream<Uint8Array>({
        pull() {
          throw new Error('r2_transient_network_reset');
        },
      }),
      customMetadata: {},
    }) as unknown as R2ObjectBody;
  await assert.rejects(() => readVerifiedObject(makeIoFailingObj(), undefined, 1024 * 1024), /r2_transient_network_reset/);

  // 2. readVerifiedObject still classifies genuine invalid gzip as 422 corrupt_gzip.
  const corruptObj = {
    body: new Blob([new Uint8Array([0x00, 0x01, 0x02, 0x03, 0x04])]).stream(),
    customMetadata: {},
  } as unknown as R2ObjectBody;
  const corruptRes = await readVerifiedObject(corruptObj, undefined, 1024 * 1024);
  assert.equal(corruptRes.ok, false);
  if (!corruptRes.ok) assert.equal(corruptRes.error, 'corrupt_gzip');

  // 3. verifyStoredArtifact: transient R2 stream I/O error rethrows and NEVER deletes the R2 blob!
  const { sqlite, db: metaDb } = createMetaSqliteD1();
  const { bucket, objects, deletes } = createMemoryR2();
  try {
    const rawText = new TextEncoder().encode('<html><body>Verified body</body></html>');
    const gzBytes = new Uint8Array(gzipSync(rawText));
    const blobSha = sha256(gzBytes);
    const contentSha = sha256(rawText);
    const r2Key = r2ArtifactKey('stored', blobSha);
    await bucket.put(r2Key, gzBytes);

    const flakyBucket = {
      ...bucket,
      async get(key: string) {
        if (key === r2Key) return makeIoFailingObj();
        return null;
      },
      async delete(key: string) {
        deletes.push(key);
        objects.delete(key);
      },
    } as unknown as R2Bucket;

    await assert.rejects(
      () =>
        verifyStoredArtifact({
          bucket: flakyBucket,
          metaDb,
          blobSha256: blobSha,
          expectedContentSha256: contentSha,
          expectedContentBytes: rawText.byteLength,
        }),
      /r2_transient_network_reset/,
    );
    assert.equal(deletes.length, 0, 'transient R2 stream I/O error must NEVER delete R2 blob');
    assert.ok(objects.has(r2Key), 'R2 blob must remain intact after transient I/O error');

    // 4. Verify blob legitimately, then submit a false claimant with a forged contentSha256:
    //    - Already-verified R2 blob and artifacts row MUST be preserved;
    //    - False claimant's fetches and pages rows MUST be scrubbed!
    sqlite
      .prepare(
        `INSERT INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at, verified_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, 100, 100, 100)`,
      )
      .run(blobSha, contentSha, r2Key, gzBytes.byteLength, rawText.byteLength);
    const forgedSha = 'f'.repeat(64);
    sqlite
      .prepare(
        `INSERT INTO pages (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, first_seen_at, last_fetched_at)
         VALUES ('pg_honest', 'https://honest.example/', 'honest.example', 'ft_honest', 200, 'ok', ?, 100, 100),
                ('pg_forged', 'https://forged.example/', 'forged.example', 'ft_forged', 200, 'ok', ?, 100, 100)`,
      )
      .run(contentSha, forgedSha);
    sqlite
      .prepare(
        `INSERT INTO fetches (id, job_id, request_id, page_id, via, final_host, status, outcome, robots_decision, attempts, duration_ms, content_sha256, blob_sha256, fetched_at)
         VALUES ('ft_honest', 'job_honest', 'req-1', 'pg_honest', 'agent:s1', 'honest.example', 200, 'ok', 'allowed', 1, 10, ?, ?, 100),
                ('ft_forged', 'job_forged', 'req-1', 'pg_forged', 'agent:s2', 'forged.example', 200, 'ok', 'allowed', 1, 10, ?, ?, 100)`,
      )
      .run(contentSha, blobSha, forgedSha, blobSha);

    const rejected = await verifyStoredArtifact({
      bucket,
      metaDb,
      blobSha256: blobSha,
      expectedContentSha256: forgedSha,
      expectedContentBytes: rawText.byteLength,
      jobId: 'job_forged',
    });
    assert.equal(rejected.status, 'rejected');
    assert.equal(deletes.length, 0, 'verified R2 blob must NOT be deleted by false claimant');
    assert.ok(objects.has(r2Key), 'verified R2 blob remains in R2');

    const artRow = sqlite.prepare('SELECT verified_at FROM artifacts WHERE blob_sha256 = ?').get(blobSha) as { verified_at: number };
    assert.equal(artRow.verified_at, 100, 'verified artifacts row must stay intact');

    const honestFetch = sqlite.prepare("SELECT outcome, blob_sha256 FROM fetches WHERE id = 'ft_honest'").get() as { outcome: string; blob_sha256: string };
    assert.equal(honestFetch.outcome, 'ok');
    assert.equal(honestFetch.blob_sha256, blobSha);

    const forgedFetch = sqlite.prepare("SELECT outcome, blob_sha256, content_sha256, problem FROM fetches WHERE id = 'ft_forged'").get() as {
      outcome: string;
      blob_sha256: string | null;
      content_sha256: string | null;
      problem: string;
    };
    assert.equal(forgedFetch.outcome, 'error');
    assert.equal(forgedFetch.blob_sha256, null);
    assert.equal(forgedFetch.content_sha256, null);
    assert.match(forgedFetch.problem, /content_hash_mismatch/);

    const forgedPage = sqlite.prepare("SELECT latest_content_sha256 FROM pages WHERE id = 'pg_forged'").get() as { latest_content_sha256: string | null };
    assert.equal(forgedPage.latest_content_sha256, null, 'unbacked forged page latest_content_sha256 must be scrubbed');

    const honestPage = sqlite.prepare("SELECT latest_content_sha256 FROM pages WHERE id = 'pg_honest'").get() as { latest_content_sha256: string | null };
    assert.equal(honestPage.latest_content_sha256, contentSha, 'honest page must remain untouched');
  } finally {
    sqlite.close();
  }
});

test('executeIngestPipeline verifies distinct claims sharing a blobSha256 and stored-pages caps oversized inputs safely', async () => {
  const { sqlite, db: metaDb } = createMetaSqliteD1();
  const { bucket } = createMemoryR2();
  try {
    const raw = new TextEncoder().encode('<html><body><h1>Hello</h1><p>Valid stored document content.</p></body></html>');
    const gz = new Uint8Array(gzipSync(raw));
    const blobSha = sha256(gz);
    const contentSha = sha256(raw);
    const forgedSha = 'e'.repeat(64);
    await bucket.put(r2ArtifactKey('stored', blobSha), gz);

    const manifestKey = 'tmp/manifests/job_dup_blob.json';
    await bucket.put(
      manifestKey,
      JSON.stringify({
        jobId: 'job_dup_blob',
        via: 'agent:s1',
        fetchedAt: 1_700_000_000_000,
        results: [
          {
            id: 'req-1',
            url: 'https://good.example/',
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            artifact: { blobSha256: blobSha, contentSha256: contentSha, contentBytes: raw.byteLength, storedBytes: gz.byteLength, encoding: 'gzip', retention: 'stored' },
          },
          {
            id: 'req-2',
            url: 'https://bad.example/',
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            artifact: { blobSha256: blobSha, contentSha256: forgedSha, contentBytes: raw.byteLength, storedBytes: gz.byteLength, encoding: 'gzip', retention: 'stored' },
          },
        ],
      }),
    );

    const res = await executeIngestPipeline({ ARTIFACTS: bucket, META: metaDb }, { manifestKey, jobId: 'job_dup_blob', via: 'agent:s1' });
    assert.equal(res.verifiedCount, 1, 'honest claim must verify');
    assert.equal(res.rejectedCount, 1, 'forged claim sharing the same blobSha256 must ALSO be checked and rejected');

    // stored-pages.ts: multi-byte UTF-8 string whose .length < 4 MiB but UTF-8 byteLength > 4 MiB must return null cleanly.
    const multiByteOverCap = '€'.repeat(Math.floor(MAX_WASM_INPUT_BYTES / 3) + 100);
    assert.ok(multiByteOverCap.length < MAX_WASM_INPUT_BYTES);
    assert.equal(renderStoredPage(multiByteOverCap, { contentType: 'text/html', url: 'https://example.com/' }), null);

    // deriveMarkdownDocument with invalid >4 MiB hash strings returns unverified cleanly instead of throwing.
    const badHashRes = await deriveMarkdownDocument({
      bucket,
      metaDb,
      blobSha256: 'a'.repeat(MAX_WASM_INPUT_BYTES + 10),
      contentSha256: contentSha,
    });
    assert.equal(badHashRes.status, 'unverified');
  } finally {
    sqlite.close();
  }
});

test('ephemeral agent runs keep read-only artifact QA/read working while skipping D1 agent_runs persistence', async () => {
  const { bucket, puts } = createMemoryR2();
  const { sqlite: metaSqlite, db: metaDb } = createMetaSqliteD1();
  try {
    const markdown = '# Stored Release Notes\n\nSecret answer is 42.';
    const artifactId = await storeMarkdown({ bucket, userId: 'owner', privateOnly: false, markdown });
    assert.ok(artifactId, 'expected storeMarkdown to return an artifactId');
    const putsBefore = puts.length;

    // 1. Direct startRun('question', ...) with host.ephemeral=true reads the stored artifact instead of returning 503 artifacts_not_configured.
    let qaTurn = 0;
    const qaHost: RunHost = {
      env: { ARTIFACTS: bucket, META: metaDb },
      askNode: async () => ({ status: 200, via: 'agent:s1', body: { ok: true } }),
      llmConfig: { provider: 'openai', baseUrl: 'https://llm.example/v1', apiKey: 'test-key', model: 'gpt-test', isOfflineLocal: false },
      llmFetchFn: (async () => {
        qaTurn++;
        if (qaTurn === 1) {
          return Response.json({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: '',
                  tool_calls: [
                    {
                      id: 'tc_read',
                      type: 'function',
                      function: { name: 'read_artifact', arguments: JSON.stringify({ offset: 0, limit: 200 }) },
                    },
                  ],
                },
              },
            ],
          });
        }
        return Response.json({
          choices: [{ message: { role: 'assistant', content: 'The secret answer is 42.' } }],
        });
      }) as typeof fetch,
      principal: 'api',
      userId: 'owner',
      tracer: null,
      ephemeral: true,
    };

    const startedQA = await startRun(
      'question',
      {
        agentId: 'agt_ephemeral_qa',
        artifactId,
        question: 'What is the secret answer?',
        hasLlm: true,
        llm: { name: 'gpt-test' },
        effort: 'low',
        maxSteps: 3,
        maxPages: 2,
      },
      qaHost,
    );
    assert.ok(!('refusalReply' in startedQA), `expected ephemeral artifact QA to start, got ${JSON.stringify(startedQA)}`);
    await finishRun(startedQA, qaHost);
    assert.equal(startedQA.record.status, 'completed');
    assert.equal(puts.length, putsBefore, 'ephemeral artifact QA must not write new R2 objects');
    assert.equal(
      metaSqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='agent_runs'").all().length,
      0,
      'ephemeral finishRun must not persist agent_runs to D1',
    );

    // 2. When zeroDataRetention: true is explicitly passed, StartArtifactQA returns 400 zdr_active (not 503 artifacts_not_configured).
    const zdrQA = await startRun(
      'question',
      {
        agentId: 'agt_zdr_qa',
        artifactId,
        question: 'What is the secret answer?',
        zeroDataRetention: true,
        hasLlm: true,
        llm: { name: 'gpt-test' },
      },
      qaHost,
    );
    assert.ok('refusalReply' in zdrQA, 'expected ZDR artifact QA refusal');
    assert.equal(zdrQA.refusalReply.status, 400);
    assert.equal(zdrQA.refusalReply.body.error, 'zdr_active');

    // 3. startOrExecuteAgentCall with ephemeral: true (without zeroDataRetention: true) skips D1 agent_runs persistence completely.
    const res = await startOrExecuteAgentCall({
      payload: {
        prompt: 'Briefly summarize example.com',
        ephemeral: true,
        async: true,
        llm: { provider: 'openai', baseUrl: 'https://llm.example/v1', apiKey: 'test-key', model: 'gpt-test' },
      },
      env: { ARTIFACTS: bucket, META: metaDb },
      askNode: async () => ({ status: 200, via: 'agent:s1', body: { ok: true, markdown: '# Example' } }),
      llmFetchFn: (async () =>
        Response.json({
          choices: [{ message: { role: 'assistant', content: 'Summary done.' } }],
        })) as typeof fetch,
      principal: 'api',
      userId: 'owner',
    });
    assert.equal(res.kind, 'json');
    assert.equal(res.status, 200, 'ephemeral + async must execute synchronously like zeroDataRetention');
    assert.equal(
      metaSqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='agent_runs'").all().length,
      0,
      'ephemeral: true agent run must write 0 rows to agent_runs D1 table',
    );
    assert.equal(puts.length, putsBefore, 'ephemeral: true agent run must write 0 objects to R2');
  } finally {
    metaSqlite.close();
  }
});

test('scrubFalseClaimantRows skips fetches UPDATE when sameHashAsRecorded is true and jobId is omitted', async () => {
  const { sqlite, db: metaDb } = createMetaSqliteD1();
  const { bucket, objects, deletes } = createMemoryR2();
  try {
    const rawText = new TextEncoder().encode('Verified artifact payload content');
    const gzBytes = new Uint8Array(gzipSync(rawText));
    const blobSha = sha256(gzBytes);
    const contentSha = sha256(rawText);
    const r2Key = r2ArtifactKey('stored', blobSha);
    await bucket.put(r2Key, gzBytes);

    sqlite
      .prepare(
        `INSERT INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at, verified_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, 100, 100, 100)`,
      )
      .run(blobSha, contentSha, r2Key, gzBytes.byteLength, rawText.byteLength);
    sqlite
      .prepare(
        `INSERT INTO pages (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, first_seen_at, last_fetched_at)
         VALUES ('pg_valid', 'https://valid.example/', 'valid.example', 'ft_valid', 200, 'ok', ?, 100, 100)`,
      )
      .run(contentSha);
    sqlite
      .prepare(
        `INSERT INTO fetches (id, job_id, request_id, page_id, via, final_host, status, outcome, robots_decision, attempts, duration_ms, content_sha256, blob_sha256, fetched_at)
         VALUES ('ft_valid', 'job_valid', 'req-1', 'pg_valid', 'agent:s1', 'valid.example', 200, 'ok', 'allowed', 1, 10, ?, ?, 100)`,
      )
      .run(contentSha, blobSha);

    // Call verifyStoredArtifact with the SAME contentSha as the verified artifact, wrong expectedContentBytes, and NO jobId.
    const rejected = await verifyStoredArtifact({
      bucket,
      metaDb,
      blobSha256: blobSha,
      expectedContentSha256: contentSha,
      expectedContentBytes: rawText.byteLength + 999,
    });
    assert.equal(rejected.status, 'rejected');
    assert.equal(deletes.length, 0, 'verified R2 blob must remain intact');
    assert.ok(objects.has(r2Key));

    // The legitimate fetches row must NOT be wiped when sameHashAsRecorded && !jobId!
    const validFetch = sqlite.prepare("SELECT outcome, blob_sha256, content_sha256 FROM fetches WHERE id = 'ft_valid'").get() as {
      outcome: string;
      blob_sha256: string | null;
      content_sha256: string | null;
    };
    assert.equal(validFetch.outcome, 'ok');
    assert.equal(validFetch.blob_sha256, blobSha);
    assert.equal(validFetch.content_sha256, contentSha);

    // Also verify SEC_CONTACT rejects bot@edgefetch.dev, placeholders, invalid/localhost domains, numeric TLDs, and CR/LF.
    for (const bad of [
      'bot@edgefetch.dev',
      'BOT@EDGEFETCH.DEV',
      'EdgeFetch (bot@edgefetch.dev)',
      'you@example.com',
      'your-email@yourdomain.com',
      'ops@sub.invalid',
      'ops@sub.localhost',
      'ops@example.123',
      'ops@example.com\r\nX-Injected: 1',
    ]) {
      assert.equal(resolveValidSecContact(bad), '', `expected ${JSON.stringify(bad)} to be rejected`);
    }
    assert.equal(resolveValidSecContact('AcmeBot (sec@acme.io)'), 'sec@acme.io');
  } finally {
    sqlite.close();
  }
});

test('artifact-upload scopes recent upload cache per R2Bucket and artifact-read caps oversized derived markdown objects', async () => {
  resetRecentArtifactUploadsForTests();
  const bucketA = createMemoryR2();
  const bucketB = createMemoryR2();

  const content = new TextEncoder().encode('# Separate Bucket Artifact\n\nScoped upload cache test.');
  const gz = new Uint8Array(gzipSync(content));
  const blobSha = sha256(gz);
  const contentSha = sha256(content);
  const uploadNow = 1_700_000_100_000;

  const makeUploadReq = () =>
    new Request(`https://hub.example.com/agent/artifacts/${blobSha}`, {
      method: 'PUT',
      headers: {
        'content-length': String(gz.byteLength),
        'x-content-sha256': contentSha,
        'x-content-bytes': String(content.byteLength),
        'x-artifact-retention': 'stored',
        'x-job-id': 'job_bucket_scope',
        'x-job-nonce': 'nonce_bucket_scope',
        'x-request-id': 'req_bucket_scope',
      },
      body: gz,
    });

  const resA = await handleAgentArtifactUpload({
    request: makeUploadReq(),
    blobSha256: blobSha,
    siteId: 's1',
    bucket: bucketA.bucket,
    authorizeJobUpload: async () => ({ ok: true }),
    now: uploadNow,
  });
  assert.equal(resA.status, 200);
  assert.equal(bucketA.puts.length, 1);

  // Without resetting module caches, uploading the exact same blob to a distinct R2Bucket must still write to bucketB.
  const resB = await handleAgentArtifactUpload({
    request: makeUploadReq(),
    blobSha256: blobSha,
    siteId: 's1',
    bucket: bucketB.bucket,
    authorizeJobUpload: async () => ({ ok: true }),
    now: uploadNow + 1_000,
  });
  assert.equal(resB.status, 200);
  const jsonB = (await resB.json()) as { ok: boolean; stored: boolean; deduplicated: boolean };
  assert.equal(jsonB.stored, true, 'distinct R2Bucket must not inherit recentUploads cache from bucketA');
  assert.equal(jsonB.deduplicated, false);
  assert.equal(bucketB.puts.length, 1);

  // artifact-read: oversized derived markdown object (`obj.size > MAX_ARTIFACT_CONTENT_BYTES`) must be rejected
  // without invoking arrayBuffer() and must cancel its R2 body stream.
  const mdSha = 'b'.repeat(64);
  const derivedKey = r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', mdSha);
  let arrayBufferCalled = false;
  let bodyCancelled = false;
  const oversizedBucket = {
    async get(key: string) {
      if (key !== derivedKey) return null;
      return {
        size: MAX_ARTIFACT_CONTENT_BYTES + 1,
        customMetadata: { pipelineVersion: String(SCRAPE_PIPELINE_VERSION) },
        body: new ReadableStream<Uint8Array>({
          pull(controller) {
            controller.enqueue(new Uint8Array(1024));
          },
          cancel() {
            bodyCancelled = true;
          },
        }),
        async arrayBuffer() {
          arrayBufferCalled = true;
          return new ArrayBuffer(0);
        },
      };
    },
  } as unknown as R2Bucket;

  const overSizeRes = await readArtifactPage({ bucket: oversizedBucket, blobSha256: `md:${mdSha}` });
  assert.equal(overSizeRes.ok, false);
  assert.equal(overSizeRes.status, 404);
  assert.equal(arrayBufferCalled, false, 'oversized derived markdown must never call arrayBuffer()');
  assert.equal(bodyCancelled, true, 'oversized derived markdown must cancel its R2 body stream');

  // When obj.size is omitted, streaming > MAX_ARTIFACT_CONTENT_BYTES must abort via readCapped without buffering all chunks.
  let pulledChunks = 0;
  let streamCancelled = false;
  const chunkSize = 2 << 20; // 2 MiB chunks
  const streamingOverCapBucket = {
    async get(key: string) {
      if (key !== derivedKey) return null;
      return {
        customMetadata: { pipelineVersion: String(SCRAPE_PIPELINE_VERSION) },
        body: new ReadableStream<Uint8Array>({
          pull(controller) {
            pulledChunks++;
            controller.enqueue(new Uint8Array(chunkSize));
          },
          cancel() {
            streamCancelled = true;
          },
        }),
        async arrayBuffer() {
          throw new Error('arrayBuffer must not be used when body stream is present');
        },
      };
    },
  } as unknown as R2Bucket;

  const overStreamRes = await readArtifactPage({ bucket: streamingOverCapBucket, blobSha256: `md:${mdSha}` });
  assert.equal(overStreamRes.ok, false);
  assert.equal(overStreamRes.status, 404);
  assert.ok(pulledChunks <= 10, `readCapped must stop shortly after 16 MiB cap (pulled ${pulledChunks} x 2 MiB chunks)`);
  assert.equal(streamCancelled, true, 'readCapped must cancel stream on TooLarge');
});
