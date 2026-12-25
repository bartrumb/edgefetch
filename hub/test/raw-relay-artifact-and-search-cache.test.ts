import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { type HubSocketLike } from '../src/agent-hub';
import { readArtifactPage } from '../src/artifact-read';
import { bytesToBase64, gzip, sha256Hex } from '../src/bytes';
import { handleMcpRequest } from '../src/mcp';
import { type McpServerDeps } from '../src/mcp-call';
import { storeMarkdown, storeRawRelayArtifact } from '../src/storage';
import { executeSearchCall, resetSearchProviderPacingForTests } from '../src/web-search';
import { NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';
import { createMemoryOAuthStore, createTestHubEngine } from './support/stores.ts';

async function withBucket(fn: (bucket: R2Bucket) => Promise<void>): Promise<void> {
  const dir = mkdtempSync(join(tmpdir(), 'ef-raw-relay-'));
  try {
    await fn(new NodeFsR2Bucket(dir) as unknown as R2Bucket);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

test('storeRawRelayArtifact persists unescaped HTML verbatim, enforces tenant privacy, and rejects hash mismatches', async () => {
  await withBucket(async (bucket) => {
    const html = `<html lang="en"><body><p lang="fr">Il ne s’agit pas d’un service ; à éviter.</p><p lang="ru">Пример.</p></body></html>`;
    const rawBytes = new TextEncoder().encode(html);
    const packed = await gzip(rawBytes);
    const blobSha256 = await sha256Hex(packed);
    const contentSha256 = await sha256Hex(rawBytes);
    const rawGzipB64 = bytesToBase64(packed);

    await storeRawRelayArtifact({
      bucket,
      userId: 'gh_42',
      privateOnly: true,
      rawGzipB64,
      blobSha256,
      contentSha256,
      contentBytes: rawBytes.byteLength,
    });

    // Reading with format omitted AND format:'raw' returns exact unescaped HTML (zero &lt; escaping).
    for (const fmt of [undefined, 'raw'] as const) {
      const page = await readArtifactPage({
        bucket,
        blobSha256,
        userId: 'gh_42',
        ...(fmt ? { format: fmt } : {}),
        offset: 50,
        limit: 500,
      });
      assert.equal(page.ok, true);
      if (!page.ok) return;
      assert.equal(page.page.format, 'raw');
      assert.equal(page.page.content, html.slice(50));
      assert.equal(page.page.content?.includes('&lt;'), false);
    }

    // Another user cannot read gh_42's private raw HTML artifact.
    const denied = await readArtifactPage({ bucket, blobSha256, userId: 'gh_other', offset: 0, limit: 100 });
    assert.equal(denied.ok, false);
    if (!denied.ok) assert.equal(denied.status, 404);

    // Tampered blobSha256 or contentSha256 is rejected before writing to R2.
    await assert.rejects(
      storeRawRelayArtifact({
        bucket,
        userId: 'owner',
        privateOnly: false,
        rawGzipB64,
        blobSha256: '0'.repeat(64),
        contentSha256,
        contentBytes: rawBytes.byteLength,
      }),
      /raw_artifact_blob_hash_mismatch/,
    );
    await assert.rejects(
      storeRawRelayArtifact({
        bucket,
        userId: 'owner',
        privateOnly: false,
        rawGzipB64,
        blobSha256,
        contentSha256: 'f'.repeat(64),
        contentBytes: rawBytes.byteLength,
      }),
      /raw_artifact_content_hash_mismatch/,
    );
  });
});

test('AgentHubEngine.relayToNode preserves stickyHost while sticky node has spare maxJobs capacity and fails over at capacity', async () => {
  let now = 1_796_200_000_000;
  let seq = 0;
  const dispatches: Array<{ siteId: string; jobId: string; jobNonce: string; hold: boolean }> = [];
  let holdHost = '';

  const makeSocket = (siteId: string, maxJobs: number, connectedAt: number): HubSocketLike => {
    let att: unknown = {
      siteId,
      arch: 'arm64',
      version: '2.9.12',
      capabilities: ['artifacts-v1'],
      maxJobs,
      connectedAt,
      lastJobAt: 0,
      jobsOk: 0,
      jobsErr: 0,
    };
    return {
      readyState: 1,
      send(raw: string) {
        const msg = JSON.parse(raw) as { type?: string; jobId?: string; jobNonce?: string; relay?: { bodyB64?: string } };
        if (msg.type !== 'relay' || !msg.jobId || !msg.jobNonce) return;
        const bodyText = msg.relay?.bodyB64 ? atob(msg.relay.bodyB64) : '';
        const shouldHold = Boolean(holdHost && bodyText.includes(holdHost));
        dispatches.push({ siteId, jobId: msg.jobId, jobNonce: msg.jobNonce, hold: shouldHold });
        if (!shouldHold) {
          queueMicrotask(() => {
            engine.deliverRelayReply(msg.jobId!, msg.jobNonce!, siteId, {
              status: 200,
              headers: { 'content-type': 'application/json' },
              bodyB64: btoa('{"ok":true}'),
            });
          });
        }
      },
      close() {},
      deserializeAttachment: () => att,
      serializeAttachment: (v) => {
        att = v;
      },
    };
  };

  const socks = [makeSocket('site-arm64', 3, now - 2000), makeSocket('site-x86', 3, now - 1000)];
  const engine = createTestHubEngine({
    getSockets: () => socks,
    now: () => now,
    uuid: () => `00000000-0000-0000-0000-${String(++seq).padStart(12, '0')}`,
  });

  const makeEnv = (url: string) => ({
    method: 'POST',
    path: '/v1/scrape',
    headers: { 'content-type': 'application/json' },
    bodyB64: btoa(JSON.stringify({ url })),
  });

  // 1. Warm sticky affinity for example.org on the first node (site-arm64).
  const warm = await engine.relayToNode(makeEnv('https://example.org/'), { stickyHost: 'example.org' });
  assert.ok(warm);
  const stickySite = warm!.siteId;
  assert.equal(stickySite, 'site-arm64');

  // 2. Start 1 unrelated in-flight relay on site-arm64 (load = 1 < maxJobs 3).
  holdHost = 'other.example';
  const held1 = engine.relayToNode(makeEnv('https://other.example/1'), { site: stickySite });
  await Promise.resolve();

  // Sticky request to example.org must STILL route to site-arm64 while load < maxJobs!
  const stickyHit = await engine.relayToNode(makeEnv('https://example.org/'), { stickyHost: 'example.org' });
  assert.equal(stickyHit?.siteId, stickySite, 'sticky host must stay on warm node while load < maxJobs');

  // 3. Fill remaining capacity on site-arm64 (load = 3 === maxJobs 3) -> sticky request must fail over to site-x86.
  const held2 = engine.relayToNode(makeEnv('https://other.example/2'), { site: stickySite });
  const held3 = engine.relayToNode(makeEnv('https://other.example/3'), { site: stickySite });
  await Promise.resolve();

  const overflow = await engine.relayToNode(makeEnv('https://example.org/'), { stickyHost: 'example.org' });
  assert.equal(overflow?.siteId, 'site-x86', 'sticky host must fail over when sticky node reaches maxJobs');

  // Release held relays cleanly so timers don't linger.
  for (const d of dispatches.filter((x) => x.hold)) {
    engine.deliverRelayReply(d.jobId, d.jobNonce, d.siteId, {
      status: 200,
      headers: { 'content-type': 'application/json' },
      bodyB64: btoa('{"ok":true}'),
    });
  }
  await Promise.all([held1, held2, held3]);
});

test('AgentHubEngine.relayToNode immediately fails over when an in-flight node socket disconnects or reconnects', async () => {
  const now = 1_798_200_000_000;
  let seq = 0;
  const envelope = {
    method: 'POST',
    path: '/v1/map',
    headers: { 'content-type': 'application/json' },
    bodyB64: btoa(JSON.stringify({ url: 'https://edgefetch.dev/', limit: 15 })),
  };

  type MockSock = HubSocketLike & {
    siteId: string;
    tags: string[];
    readyState: number;
    relays: Array<{ jobId: string; jobNonce: string }>;
  };

  const makeSocket = (siteId: string, connectedAt: number, opts: { hold?: boolean; keepOpenOnClose?: boolean } = {}): MockSock => {
    let att: unknown = {
      siteId,
      arch: 'amd64',
      version: '2.9.18',
      capabilities: ['artifacts-v1'],
      maxJobs: 3,
      connectedAt,
      lastJobAt: 0,
      jobsOk: 0,
      jobsErr: 0,
    };
    const sock: MockSock = {
      siteId,
      tags: [`site:${siteId}`],
      readyState: 1,
      relays: [],
      send(raw: string) {
        const msg = JSON.parse(raw) as { type?: string; jobId?: string; jobNonce?: string };
        if (msg.type !== 'relay' || !msg.jobId || !msg.jobNonce) return;
        sock.relays.push({ jobId: msg.jobId, jobNonce: msg.jobNonce });
        if (!opts.hold) {
          queueMicrotask(() => {
            engine.deliverRelayReply(msg.jobId!, msg.jobNonce!, siteId, {
              status: 200,
              headers: { 'content-type': 'application/json' },
              bodyB64: btoa('{"ok":true}'),
            });
          });
        }
      },
      close() {
        if (!opts.keepOpenOnClose) sock.readyState = 3;
      },
      deserializeAttachment: () => att,
      serializeAttachment: (v) => {
        if (sock.readyState !== 1) throw new Error('WebSocket is closed');
        att = v;
      },
    };
    return sock;
  };

  // Case 1: handleDisconnect mid-relay fails over immediately to site-b instead of waiting timeoutMs.
  const sockets: MockSock[] = [];
  let engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    now: () => now,
    uuid: () => `00000000-0000-0000-0000-${String(++seq).padStart(12, '0')}`,
  });

  const wsA = makeSocket('site-a', now - 2000, { hold: true });
  const wsB = makeSocket('site-b', now - 1000, { hold: false });
  sockets.push(wsA, wsB);

  const t0 = Date.now();
  const p1 = engine.relayToNode(envelope, { timeoutMs: 2_000 });
  await new Promise((r) => setImmediate(r));
  assert.equal(wsA.relays.length, 1, 'first attempt should route to site-a');
  const firstMsg = wsA.relays[0]!;
  wsA.readyState = 3;
  engine.handleDisconnect(wsA, 'socket_closed');
  const res1 = await p1;
  const elapsed1 = Date.now() - t0;
  assert.equal(res1?.siteId, 'site-b', 'disconnect should immediately fail over to site-b');
  assert.equal(res1?.reply.status, 200);
  assert.ok(elapsed1 < 500, `failover took ${elapsed1}ms, expected < 500ms`);
  assert.equal(engine.hasPendingRelay(firstMsg.jobId, firstMsg.jobNonce, 'site-a'), false);

  // Case 2: registerAgent supersede (container restart) aborts old socket's relay and fails over immediately.
  sockets.length = 0;
  engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    now: () => now,
    uuid: () => `00000000-0000-0000-0000-${String(++seq).padStart(12, '0')}`,
  });
  const wsA1 = makeSocket('site-a', now - 2000, { hold: true, keepOpenOnClose: true });
  const wsB2 = makeSocket('site-b', now - 1000, { hold: false });
  sockets.push(wsA1, wsB2);

  const t1 = Date.now();
  const p2 = engine.relayToNode(envelope, { timeoutMs: 2_000 });
  await new Promise((r) => setImmediate(r));
  assert.equal(wsA1.relays.length, 1, 'attempt should route to site-a before restart');
  const wsA2 = makeSocket('site-a', now, { hold: false });
  sockets.push(wsA2);
  engine.registerAgent(wsA2, 'site-a', { arch: 'amd64', version: '2.9.18' });
  assert.equal((wsA1.deserializeAttachment() as { replaced?: boolean }).replaced, true, 'retireSocket marks old socket replaced');
  const res2 = await p2;
  const elapsed2 = Date.now() - t1;
  assert.equal(res2?.siteId, 'site-b', 'superseding site-a should immediately fail over to site-b');
  assert.equal(res2?.reply.status, 200);
  assert.ok(elapsed2 < 500, `supersede failover took ${elapsed2}ms, expected < 500ms`);
  assert.equal((wsA1.deserializeAttachment() as { replaced?: boolean }).replaced, true, 'recordSocketJob must not clobber replaced: true on superseded socket');

  // Case 3: sole node disconnect returns 502 relay_node_unreachable immediately instead of waiting for timeoutMs.
  sockets.length = 0;
  engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    now: () => now,
    uuid: () => `00000000-0000-0000-0000-${String(++seq).padStart(12, '0')}`,
  });
  const wsOnly = makeSocket('site-only', now - 1000, { hold: true });
  sockets.push(wsOnly);

  const t2 = Date.now();
  const p3 = engine.relayToNode(envelope, { timeoutMs: 2_000 });
  await new Promise((r) => setImmediate(r));
  wsOnly.readyState = 3;
  engine.handleDisconnect(wsOnly, 'socket_closed');
  const res3 = await p3;
  const elapsed3 = Date.now() - t2;
  assert.equal(res3?.reply.status, 502);
  assert.match(atob(res3!.reply.bodyB64!), /relay_node_unreachable/);
  assert.ok(elapsed3 < 500, `sole-node disconnect took ${elapsed3}ms, expected < 500ms`);
});

test('executeSearchCall caches OAuth member RRF queries (including 0-hit Brave) via WASM search_step and D1', async () => {
  resetSearchProviderPacingForTests();
  const db = new NodeSqliteD1Database(':memory:');
  const calls: string[] = [];
  const origFetch = globalThis.fetch;
  globalThis.fetch = (async (input: string | URL | Request) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    calls.push(u);
    if (u.includes('serper.dev')) {
      return new Response(
        JSON.stringify({
          organic: [{ title: 'EdgeFetch Guide', link: 'https://edgefetch.dev/guide/', snippet: 'Self-hosted guide' }],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }
    if (u.includes('api.search.brave.com')) {
      return new Response(JSON.stringify({ web: { results: [] } }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      });
    }
    throw new Error(`unexpected fetch: ${u}`);
  }) as typeof fetch;

  try {
    const env = {
      META: db as unknown as D1Database,
      SERPER_API_KEY: 'test-serper-key',
      BRAVE_API_KEY: 'test-brave-key',
    };
    const r1 = await executeSearchCall({
      payload: { query: 'EdgeFetch guide site:edgefetch.dev', maxResults: 5 },
      env,
      userId: 'gh_42',
      directSurface: true,
    });
    assert.equal(r1.status, 200);
    assert.equal(r1.body.cached, false);
    assert.equal(r1.body.visibility, 'private');
    assert.equal(calls.length, 2, 'first call queries Serper and Brave');

    const r2 = await executeSearchCall({
      payload: { query: 'EdgeFetch guide site:edgefetch.dev', maxResults: 5 },
      env,
      userId: 'gh_42',
      directSurface: true,
    });
    assert.equal(r2.status, 200);
    assert.equal(r2.body.cached, true, 'second identical OAuth call must hit D1 tenant cache');
    assert.equal(r2.body.costUsd, 0, 'cached RRF call including 0-hit Brave must incur $0 cost');
    const trace = r2.body.trace as Array<{ step: string; code?: string }>;
    assert.equal(trace[0]?.step, 'cache');
    assert.equal(trace[0]?.code, 'hit');
    assert.equal(calls.length, 2, 'zero upstream fetches on second identical call');

    // Different OAuth user stays isolated and misses gh_42's private cache.
    const rOther = await executeSearchCall({
      payload: { query: 'EdgeFetch guide site:edgefetch.dev', maxResults: 5 },
      env,
      userId: 'gh_99',
      directSurface: true,
    });
    assert.equal(rOther.status, 200);
    assert.equal(rOther.body.cached, false);
    assert.equal(calls.length, 4);
  } finally {
    globalThis.fetch = origFetch;
  }
});

test('fused search cache skips live edge-map node and OpenRouter rerank calls on warm repeat', async () => {
  resetSearchProviderPacingForTests();
  const db = new NodeSqliteD1Database(':memory:');
  let providerCalls = 0;
  let rerankCalls = 0;
  let nodeCalls = 0;
  const origFetch = globalThis.fetch;
  globalThis.fetch = (async (input: string | URL | Request) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    if (u.includes('openrouter.ai')) {
      rerankCalls++;
      return new Response(
        JSON.stringify({
          results: [
            { index: 1, relevance_score: 0.99 },
            { index: 0, relevance_score: 0.4 },
          ],
        }),
        {
          status: 200,
          headers: { 'content-type': 'application/json' },
        },
      );
    }
    if (u.includes('serper.dev')) {
      providerCalls++;
      return new Response(
        JSON.stringify({
          organic: [
            { title: 'EdgeFetch Search', link: 'https://edgefetch.dev/concepts/search/', snippet: 'Fused RRF search' },
            { title: 'EdgeFetch Architecture', link: 'https://edgefetch.dev/concepts/architecture/', snippet: 'Hub architecture' },
          ],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }
    if (u.includes('api.search.brave.com')) {
      providerCalls++;
      return new Response(JSON.stringify({ web: { results: [] } }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      });
    }
    throw new Error(`unexpected fetch: ${u}`);
  }) as typeof fetch;

  const askNode = async () => {
    nodeCalls++;
    return {
      status: 200,
      via: 'agent:site-arm64',
      body: { entries: [{ url: 'https://edgefetch.dev/concepts/search/', title: 'Search', description: 'Docs' }] },
    };
  };

  try {
    const searchDb = new NodeSqliteD1Database(':memory:');
    const env = {
      META: db as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      SERPER_API_KEY: 'test-serper-key',
      BRAVE_API_KEY: 'test-brave-key',
      OPENROUTER_API_KEY: 'test-openrouter-key',
      SEARCH_RERANK_MODEL: 'cohere/rerank-5-fast',
    };
    const r1 = await executeSearchCall({
      payload: { query: 'search site:edgefetch.dev', limit: 5 },
      env,
      askNode,
      userId: 'gh_alice',
      directSurface: true,
    });
    assert.equal(r1.status, 200);
    assert.equal(r1.body.cached, false);
    assert.equal(nodeCalls, 1);
    assert.equal(rerankCalls, 1);
    assert.equal(providerCalls, 2);

    const r2 = await executeSearchCall({
      payload: { query: 'search site:edgefetch.dev', limit: 5 },
      env,
      askNode,
      userId: 'gh_alice',
      directSurface: true,
    });
    assert.equal(r2.status, 200);
    assert.equal(r2.via, 'cache:d1(edge-map+serper+brave)');
    assert.equal(r2.body.cached, true);
    assert.equal(r2.body.costUsd, 0);
    assert.equal(nodeCalls, 1, 'warm fused search must make 0 live edge-map node calls');
    assert.equal(rerankCalls, 1, 'warm fused search must make 0 live OpenRouter rerank calls');
    assert.equal(providerCalls, 2, 'warm fused search must make 0 live provider calls');
    const trace = r2.body.trace as Array<{ step: string; code?: string }>;
    assert.equal(trace[0]?.step, 'cache');
    assert.equal(trace[0]?.code, 'hit');
    const rerank = r2.body.rerank as { applied?: boolean; latencyMs?: number };
    assert.equal(rerank?.applied, true);
    assert.equal(rerank?.latencyMs, 0);
  } finally {
    globalThis.fetch = origFetch;
  }
});

test('readArtifactPage honors format=raw on md: artifacts and sets syntheticFences on fence-repaired pages', async () => {
  await withBucket(async (bucket) => {
    const md = '```ts\n' + 'const x = 1;\n'.repeat(30) + '```\n';
    const mdId = await storeMarkdown({ bucket, userId: 'owner', privateOnly: false, markdown: md });

    const pageMd = await readArtifactPage({ bucket, blobSha256: mdId, format: 'markdown', offset: 0, limit: 80 });
    assert.equal(pageMd.ok, true);
    assert.equal(pageMd.page.format, 'markdown');
    assert.equal(pageMd.page.syntheticFences, true);
    assert.ok(pageMd.page.content?.endsWith('```'), 'markdown mode closes unclosed fence');

    const pageRaw = await readArtifactPage({ bucket, blobSha256: mdId, format: 'raw', offset: 0, limit: 80 });
    assert.equal(pageRaw.ok, true);
    assert.equal(pageRaw.page.format, 'raw');
    assert.equal(pageRaw.page.syntheticFences, undefined);
    assert.equal(pageRaw.page.content, md.slice(0, 80), 'format=raw returns exact verbatim slice without synthetic fences');
  });
});

test('MCP list_agents and find_extractors include top-level via and durationMs', async () => {
  const deps: McpServerDeps = {
    serverName: 'edgefetch-test',
    serverVersion: '2.9.15',
    ownerSecret: 'test-owner-secret-token-1234567890',
    oauthStore: createMemoryOAuthStore(),
    listFleet: async () => ({ connected: 1, agents: [], affinities: [] }),
    findExtractors: () => [{ id: 'pypi-project', name: 'PyPI' }],
    executeFetch: async () => ({ status: 503, via: 'hub', bodyText: '{}' }),
  };
  for (const [name, args] of [
    ['list_agents', {}],
    ['find_extractors', { query: 'pypi' }],
  ] as const) {
    const res = await handleMcpRequest(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: 'Bearer test-owner-secret-token-1234567890', 'content-type': 'application/json' },
        body: JSON.stringify({ jsonrpc: '2.0', id: name, method: 'tools/call', params: { name, arguments: args } }),
      }),
      new URL('https://hub.example.com/mcp'),
      deps,
    );
    assert.equal(res.status, 200);
    const rpc = (await res.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } };
    assert.notEqual(rpc.result.isError, true);
    const body = JSON.parse(rpc.result.content[0]!.text) as { via?: string; durationMs?: number };
    assert.equal(body.via, 'hub', `${name} must include via: "hub"`);
    assert.ok(typeof body.durationMs === 'number' && body.durationMs >= 0, `${name} must include numeric durationMs`);
  }
});

test('MCP fetch_url floors top-level durationMs to stageTimingsMs.totalHubMs while preserving per-result durationMs', async () => {
  const deps: McpServerDeps = {
    serverName: 'edgefetch-test',
    serverVersion: '2.9.16',
    ownerSecret: 'test-owner-secret-token-1234567890',
    oauthStore: createMemoryOAuthStore(),
    executeFetch: async () => ({
      status: 200,
      via: 'agent:node-1',
      stageTimingsMs: { dispatchMs: 176, hydrateR2Ms: 0, totalHubMs: 176 },
      bodyText: JSON.stringify({
        durationMs: 0,
        results: [
          {
            id: 'mcp-1',
            url: 'https://definitely-does-not-exist.invalid/',
            outcome: 'dns_not_found',
            problem: 'domain does not exist (DNS NXDOMAIN)',
            durationMs: 0,
          },
        ],
        summary: { total: 1, byOutcome: { dns_not_found: 1 } },
      }),
    }),
  };
  const res = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: { authorization: 'Bearer test-owner-secret-token-1234567890', 'content-type': 'application/json' },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 'nx-dur',
        method: 'tools/call',
        params: { name: 'fetch_url', arguments: { url: 'https://definitely-does-not-exist.invalid/' } },
      }),
    }),
    new URL('https://hub.example.com/mcp'),
    deps,
  );
  assert.equal(res.status, 200);
  const rpc = (await res.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } };
  assert.equal(rpc.result.isError, true);
  const body = JSON.parse(rpc.result.content[0]!.text) as {
    outcome?: string;
    durationMs?: number;
    results?: Array<{ durationMs?: number }>;
  };
  assert.equal(body.outcome, 'dns_not_found');
  assert.equal(body.durationMs, 176, 'top-level durationMs must floor to stageTimingsMs.totalHubMs');
  assert.equal(body.results?.[0]?.durationMs, 0, 'per-result node durationMs stays untouched');
});
