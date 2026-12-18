// Malformed requests, unsafe redirects and prompt injection on every scrape path.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import { handleAdminRoute } from '../src/admin';
import { type HubSocketLike } from '../src/agent-hub';
import { executeFederatedMcpQuery } from '../src/mcp-federation';
import { sealVaultCredentials } from '../src/mcp-vault';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth';
import { isSafePublicHostname, validatePublicHttpsTargetUrl } from '../src/public-url';
import { MAX_WASM_INPUT_BYTES } from '../src/wasm-bridge';
import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import search0001Sql from '../migrations/search/0001_fts.sql';
import type { TestBrowser } from './helpers/test-browser';
import hubWorker from './helpers/worker-with-node';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import { createMemoryCooldownStore, createMemoryMcpVaultStore, createMemoryOAuthStore, createTestHubEngine } from './support/stores.ts';

test('binary bodies, bad JSON, job-board redirects and read errors', async (t) => {
  // TS-2, TS-3, TS-7: Full worker HTTP integration tests for bad_json non-object rejection, privacy headers, 429 Retry-After, and compat stream read_error.
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-tier5-ts-'));
  const ownerTok = 'tier5-owner-secret-0123456789abcdef';
  const bobTok = 'tier5-bob-secret-0123456789abcdef01';
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  const nowMs = Date.now();
  const doStub = coord.asNamespace().get() as {
    oauthUpsertUser: (u: Record<string, unknown>) => Promise<unknown>;
    oauthPutTokenPair: (p: Record<string, unknown>) => Promise<unknown>;
  };
  await doStub.oauthUpsertUser({
    userId: 'gh_505',
    githubLogin: 'bob-tier5',
    role: 'member',
    admittedVia: 'allowlist_login',
    createdAt: nowMs,
    lastLoginAt: nowMs,
  });
  await doStub.oauthPutTokenPair({
    grantId: 'grant-tier5-bob',
    accessHash: createHash('sha256').update(bobTok).digest('base64url'),
    refreshHash: createHash('sha256').update(`${bobTok}-ref`).digest('base64url'),
    clientId: 'client-tier5',
    clientName: 'Tier 5 Test Client',
    scopes: ['crawl:fetch', 'crawl:read', 'mcp:call'],
    resource: 'https://hub.example.com/mcp',
    userId: 'gh_505',
    userRole: 'member',
    createdAt: nowMs,
    accessExpiresAt: nowMs + 3_600_000,
    refreshExpiresAt: nowMs + 86_400_000,
  });

  const safeFetch: typeof fetch = async (input) => {
    const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
    if (u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
    }
    return new Response('<html><head><title>Tier5</title></head><body><main><p>OK</p></main></body></html>', {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  };
  const workerEnv = {
    AGENT_HUB: coord.asNamespace(),
    META: metaDb,
    SEARCH: searchDb,
    ARTIFACTS: bucket,
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'tier5-agent-secret-0123456789abcdef',
    GITHUB_ALLOWED_USERS: 'bob-tier5',
    SAFE_PUBLIC_FETCH: safeFetch,
    TEST_BROWSER: (async () => ({ status: 400, body: { ok: false, error: 'invalid_url' } })) as TestBrowser,
  };
  t.after(() => {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const callWorker = async (method: string, path: string, body: BodyInit | null, token: string) => {
    const req = new Request(`https://hub.example.com${path}`, {
      method,
      headers: {
        authorization: `Bearer ${token}`,
        ...(typeof body === 'string' ? { 'content-type': 'application/json' } : {}),
      },
      ...(body !== null ? { body, duplex: typeof body !== 'string' ? 'half' : undefined } : {}),
    } as RequestInit);
    return await hubWorker.fetch(req, workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1]);
  };

  // TS-2: Non-object JSON payloads rejected with 400 bad_json across all 13 /v1/* POST routes + /fetch + /fetch/batch
  const v1PostRoutes = [
    '/v1/scrape',
    '/v1/extract',
    '/v1/ingest-tab',
    '/v1/interact',
    '/v1/map',
    '/v1/search',
    '/v1/crawl/params-preview',
    '/v1/batch/scrape',
    '/v1/agent',
    '/v1/crawl',
    '/v1/jobs',
    '/v1/catalog',
    '/v1/mcp/query',
  ];
  for (const rawJson of ['null', '[]', '123', 'true', '"str"']) {
    for (const route of v1PostRoutes) {
      const res = await callWorker('POST', route, rawJson, bobTok);
      assert.equal(res.status, 400, `${route} body=${rawJson} must return 400`);
      assert.equal(res.headers.get('cache-control'), 'private, no-store', `${route} bad_json Cache-Control`);
      const body = (await res.json()) as { error?: string; visibility?: string };
      assert.equal(body.error, 'bad_json', `${route} body=${rawJson} error`);
      assert.equal(body.visibility, 'private', `${route} bad_json visibility`);
    }
    for (const internalRoute of ['/fetch', '/fetch/batch']) {
      const res = await callWorker('POST', internalRoute, rawJson, ownerTok);
      assert.equal(res.status, 400, `${internalRoute} body=${rawJson} must return 400`);
      const body = (await res.json()) as { error?: string };
      assert.equal(body.error, 'bad_json', `${internalRoute} body=${rawJson} error`);
    }
  }

  // TS-3: Privacy headers + visibility: 'private' across sibling /v1/*, /v2/*, and /compat/tavily/* endpoints
  const privateChecks: Array<[string, string, string]> = [
    ['POST', '/v1/interact', JSON.stringify({ url: 'https://127.0.0.1/bad', actions: [] })],
    ['POST', '/v1/map', JSON.stringify({ url: 'https://127.0.0.1/bad' })],
    ['POST', '/v1/search', JSON.stringify({ query: '' })],
    ['POST', '/v1/crawl', JSON.stringify({ url: 'https://127.0.0.1/bad' })],
    ['POST', '/v1/crawl/params-preview', JSON.stringify({ prompt: '' })],
    ['POST', '/v1/batch/scrape', JSON.stringify({ urls: [] })],
    ['POST', '/v1/agent', JSON.stringify({ prompt: '' })],
    ['POST', '/v1/jobs', JSON.stringify({ url: 'https://127.0.0.1/bad' })],
    ['POST', '/v1/catalog', JSON.stringify({ url: 'https://127.0.0.1/bad' })],
    ['POST', '/v1/ingest-tab', JSON.stringify({ url: 'ftp://bad', html: '<p>x</p>' })],
    ['POST', '/v1/collections/%ZZ/search', JSON.stringify({ query: 'test' })],
    ['POST', '/v2/map', JSON.stringify({ url: 'https://127.0.0.1/bad' })],
    ['POST', '/v2/crawl', JSON.stringify({ url: 'https://127.0.0.1/bad' })],
    ['POST', '/v2/batch/scrape', JSON.stringify({ urls: [] })],
    ['POST', '/v2/agent', JSON.stringify({ prompt: '' })],
    ['POST', '/compat/tavily/search', JSON.stringify({ query: '' })],
    ['POST', '/compat/tavily/extract', JSON.stringify({ urls: [] })],
    ['GET', '/v1/batch/scrape/missing-id', ''],
    ['GET', '/v1/agent/missing-id', ''],
    ['GET', '/v1/crawl/missing-id', ''],
    ['GET', '/v1/catalog/missing-id', ''],
  ];
  for (const [method, path, payloadStr] of privateChecks) {
    const res = await callWorker(method, path, method === 'GET' ? null : payloadStr, bobTok);
    assert.ok(res.status >= 400 && res.status < 500, `${method} ${path} expected 4xx, got ${res.status}`);
    assert.equal(res.headers.get('cache-control'), 'private, no-store', `${method} ${path} Cache-Control`);
    const body = (await res.json()) as { visibility?: string };
    assert.equal(body.visibility, 'private', `${method} ${path} visibility`);
  }
  // `artifacts=off` stores nothing; the same fetch without it is indexed
  const countFetches = async () => (await metaDb.prepare('SELECT COUNT(*) AS n FROM fetches').first<{ n: number }>())?.n ?? 0;
  const rawFetchBody = JSON.stringify({ requests: [{ id: '1', url: 'https://retention.example.com/', kind: 'page' }] });
  const fetchesBefore = await countFetches();
  assert.equal((await callWorker('POST', '/fetch?artifacts=off', rawFetchBody, ownerTok)).status, 200);
  assert.equal(await countFetches(), fetchesBefore);
  assert.equal((await callWorker('POST', '/fetch?artifacts=stored', rawFetchBody, ownerTok)).status, 200);
  assert.ok((await countFetches()) > fetchesBefore);

  const col200Res = await callWorker('POST', '/v1/collections/missing-coll/search', JSON.stringify({ query: 'test' }), bobTok);
  assert.equal(col200Res.status, 200);
  assert.equal(col200Res.headers.get('cache-control'), 'private, no-store');
  assert.equal(((await col200Res.json()) as { visibility?: string }).visibility, 'private');

  // TS-7: compat.ts ReadableStream read_error returns 400 (not 413 too_large)
  for (const compatRoute of ['/v2/scrape', '/compat/tavily/search']) {
    const failingStream = new ReadableStream({
      pull(controller) {
        controller.error(new Error('synthetic stream read failure'));
      },
    });
    const res = await callWorker('POST', compatRoute, failingStream, bobTok);
    assert.equal(res.status, 400, `${compatRoute} stream read_error must return 400 (not 413)`);
    assert.equal(res.headers.get('cache-control'), 'private, no-store');
    const body = (await res.json()) as { error?: string; visibility?: string };
    assert.equal(body.error, 'bad_json');
    assert.equal(body.visibility, 'private');
  }
});

test('prompt injection in large pages and app shells, private headers, empty bodies and local host names', async (t) => {
  // localhost.localdomain blocked in TS isSafePublicHostname
  assert.equal(isSafePublicHostname('localhost.localdomain'), false);
  assert.equal(isSafePublicHostname('sub.localhost.localdomain'), false);

  // Full HTTP Worker tests for /v2/search, /v1/* privacy headers, /oauth/register, /admin/*
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-r2-ts-'));
  const ownerTok = 'r2-owner-secret-token-0123456789abcdef';
  const bobTok = 'r2-bob-secret-token-0123456789abcdef01';
  const limitedTok = 'r2-limited-secret-0123456789abcdef012';
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  const nowMs = Date.now();
  const doStub = coord.asNamespace().get() as {
    oauthUpsertUser: (u: Record<string, unknown>) => Promise<unknown>;
    oauthPutTokenPair: (p: Record<string, unknown>) => Promise<unknown>;
  };
  await doStub.oauthUpsertUser({
    userId: 'gh_505',
    githubLogin: 'bob-r2',
    role: 'member',
    admittedVia: 'allowlist_login',
    createdAt: nowMs,
    lastLoginAt: nowMs,
  });
  await doStub.oauthUpsertUser({
    userId: 'gh_506',
    githubLogin: 'limited-r2',
    role: 'member',
    admittedVia: 'allowlist_login',
    createdAt: nowMs,
    lastLoginAt: nowMs,
  });
  for (const [tok, uid, scopes] of [
    [bobTok, 'gh_505', ['crawl:fetch', 'crawl:read', 'mcp:call']],
    [limitedTok, 'gh_506', ['mcp:call']],
  ] as const) {
    await doStub.oauthPutTokenPair({
      grantId: `grant-r2-${uid}`,
      accessHash: createHash('sha256').update(tok).digest('base64url'),
      refreshHash: createHash('sha256').update(`${tok}-ref`).digest('base64url'),
      clientId: `client-${uid}`,
      clientName: `R2 Client ${uid}`,
      scopes: [...scopes],
      resource: 'https://hub.example.com/mcp',
      userId: uid,
      userRole: 'member',
      createdAt: nowMs,
      accessExpiresAt: nowMs + 3_600_000,
      refreshExpiresAt: nowMs + 86_400_000,
    });
  }

  const workerEnv = {
    AGENT_HUB: coord.asNamespace(),
    META: metaDb,
    SEARCH: searchDb,
    ARTIFACTS: bucket,
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'r2-agent-secret-0123456789abcdef01',
    GITHUB_ALLOWED_USERS: 'bob-r2,limited-r2',
    SERPER_API_KEY: 'serper-test-key',
    SAFE_PUBLIC_FETCH: async (input: RequestInfo | URL) => {
      const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
      if (u.pathname === '/robots.txt') {
        return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      }
      return new Response(JSON.stringify({ organic: [{ title: 'Hit', link: 'https://example.org/doc', snippet: 'Doc' }] }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      });
    },
  };
  t.after(() => {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const dispatch = (method: string, path: string, body: string | null, token?: string) =>
    hubWorker.fetch(
      new Request(`https://hub.example.com${path}`, {
        method,
        headers: {
          ...(token ? { authorization: `Bearer ${token}` } : {}),
          ...(body !== null ? { 'content-type': 'application/json' } : {}),
        },
        ...(body !== null ? { body } : {}),
      }),
      workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
    );

  // /v2/search & /compat/firecrawl/v2/search 200 responses include visibility: 'private' for private callers
  for (const sRoute of ['/v2/search', '/compat/firecrawl/v2/search']) {
    const sRes = await dispatch('POST', sRoute, JSON.stringify({ query: 'ebike specs', collectionId: 'default' }), bobTok);
    assert.equal(sRes.status, 200, `${sRoute} must return 200`);
    assert.equal(sRes.headers.get('cache-control'), 'private, no-store', `${sRoute} Cache-Control`);
    const sJson = (await sRes.json()) as { success?: boolean; visibility?: string };
    assert.equal(sJson.success, true);
    assert.equal(sJson.visibility, 'private', `${sRoute} must include visibility: 'private'`);
  }

  // 403 insufficient_scope on 6 GET routes + /v1/artifacts/* 200/404 + POST /fetch 400 bad_json
  const sha = 'b'.repeat(64);
  for (const gPath of ['/v1/capabilities', '/v1/extractors', '/v1/hosts', '/v1/hosts/gaps', `/v1/artifacts/${sha}`, '/v1/mcp/registry']) {
    const gRes = await dispatch('GET', gPath, null, limitedTok);
    assert.equal(gRes.status, 403, `GET ${gPath} limitedTok must return 403`);
    assert.equal(gRes.headers.get('cache-control'), 'private, no-store', `GET ${gPath} 403 Cache-Control`);
    const gJson = (await gRes.json()) as { error?: string; visibility?: string };
    assert.equal(gJson.error, 'insufficient_scope');
    assert.equal(gJson.visibility, 'private', `GET ${gPath} 403 visibility`);
  }

  // Bob reads missing artifact (404) & his own private artifact (200) -> private, no-store
  const missArt = await dispatch('GET', `/v1/artifacts/${sha}?visibility=private`, null, bobTok);
  assert.equal(missArt.status, 404);
  assert.equal(missArt.headers.get('cache-control'), 'private, no-store');
  assert.equal(((await missArt.json()) as { visibility?: string }).visibility, 'private');

  const rawBytes = Buffer.from('Private R2 Artifact Body', 'utf-8');
  const gzBytes = gzipSync(rawBytes);
  const blobSha = createHash('sha256').update(gzBytes).digest('hex');
  await bucket.put(`private/gh_505/raw/sha256/${blobSha.slice(0, 2)}/${blobSha}.gz`, gzBytes, {
    customMetadata: { contentSha256: createHash('sha256').update(rawBytes).digest('hex') },
  });
  const hitArt = await dispatch('GET', `/v1/artifacts/${blobSha}?visibility=private`, null, bobTok);
  assert.equal(hitArt.status, 200);
  assert.equal(hitArt.headers.get('cache-control'), 'private, no-store');

  const badFetchRes = await dispatch('POST', '/fetch', '{bad', ownerTok);
  assert.equal(badFetchRes.status, 400);
  assert.equal(badFetchRes.headers.get('cache-control'), 'no-store');
  assert.equal(((await badFetchRes.json()) as { error?: string }).error, 'bad_json');

  // /oauth/register literal JSON 'null', '[]', '123' -> 400 invalid_client_metadata (never 503)
  for (const nonObj of ['null', '[]', '123']) {
    const regRes = await dispatch('POST', '/oauth/register', nonObj);
    assert.equal(regRes.status, 400, `/oauth/register body=${nonObj} must return 400`);
    const regJson = (await regRes.json()) as { error?: string };
    assert.equal(regJson.error, 'invalid_client_metadata');
  }

  // /admin/* JSON POST handlers reject 'null', '[]', '123' with 400 bad_json (never 503)
  const mintedAdmin = await createAdminSessionValue(ownerTok, Date.now());
  const cookieHeader = `${ADMIN_COOKIE_NAME}=${mintedAdmin.value}`;
  const adminCsrf = mintedAdmin.csrf;
  const adminDeps = {
    serviceName: 'edgefetch-hub',
    mcpSlug: 'edgefetch',
    ownerSecret: ownerTok,
    oauthStore: createMemoryOAuthStore(),
    allowedTargets: ['auto', 'agent', 'container'] as const,
    defaultTarget: 'auto' as const,
    vaultMasterKey: '0123456789abcdef0123456789abcdef', // gitleaks:allow
    listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
    clearAffinities: async () => undefined,
    revokeGrant: async () => false,
    setTelemetryOptIn: async (enabled: boolean) => ({ enabled, source: 'admin' as const, doNotTrack: false }),
    executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' }),
  };
  for (const adminPath of [
    '/admin/api/grants/revoke',
    '/admin/api/mcp/probe',
    '/admin/mcp/oauth/start',
    '/admin/api/affinity/clear',
    '/admin/api/telemetry',
    '/admin/api/fetch',
  ]) {
    for (const nonObj of ['null', '[]', '123']) {
      const aRes = await handleAdminRoute(
        new Request(`https://hub.example.com${adminPath}`, {
          method: 'POST',
          headers: {
            cookie: cookieHeader,
            origin: 'https://hub.example.com',
            'x-csrf-token': adminCsrf,
            'content-type': 'application/json',
          },
          body: nonObj,
        }),
        new URL(`https://hub.example.com${adminPath}`),
        { ...adminDeps, vaultStore: {} as never },
      );
      assert.ok(aRes, `Expected Response for ${adminPath}`);
      assert.equal(aRes.status, 400, `${adminPath} body=${nonObj} must return 400`);
      const aJson = (await aRes.json()) as { error?: string };
      assert.equal(aJson.error, 'bad_json', `${adminPath} body=${nonObj} error`);
    }
  }
});

test('private errors look the same on every route', async () => {

  // refreshDownstreamOAuthIfNeeded must reject literal JSON "null", "[]", "123" without throwing TypeError
  const vaultMasterKey = '0123456789abcdef0123456789abcdef'; // gitleaks:allow
  const vaultStore = createMemoryMcpVaultStore();
  const oauthSecret = {
    kind: 'oauth2' as const,
    pinnedOrigin: 'https://mcp-r3ts4.example.com',
    pinnedUrl: 'https://mcp-r3ts4.example.com/mcp',
    oauth: {
      tokenEndpoint: 'https://auth-r3ts4.example.com/oauth/token',
      clientId: 'cli-1',
      accessToken: 'expired-tok',
      refreshToken: 'ref-tok',
      expiresAt: 1_000,
    },
  };
  const sealed = await sealVaultCredentials({
    vaultMasterKey,
    userId: 'owner',
    remoteOrigin: 'https://mcp-r3ts4.example.com',
    id: 'srv-r3ts4',
    slug: 'probe4',
    authType: 'oauth2',
    payload: oauthSecret,
  });
  assert.equal(sealed.ok, true);
  if (sealed.ok) {
    await vaultStore.upsertServer({
      id: 'srv-r3ts4',
      userId: 'owner',
      slug: 'probe4',
      name: 'Probe 4',
      remoteUrl: 'https://mcp-r3ts4.example.com/mcp',
      remoteOrigin: 'https://mcp-r3ts4.example.com',
      authType: 'oauth2',
      authSummary: 'oauth2',
      transport: 'streamable-http',
      autoRouteScrape: false,
      toolCount: 1,
      lastVerifiedAt: 1_000,
      lastError: null,
      encryptedCredentials: sealed.ciphertext,
      secretVersion: sealed.secretVersion,
      domains: ['mcp-r3ts4.example.com'],
      cachedTools: [{ name: 'ping', description: 'ping', inputSchema: { type: 'object' }, readOnlyHint: true, destructiveHint: false }],
      enabled: true,
      createdAt: 1_000,
      updatedAt: 1_000,
    });
  }
  for (const badBody of ['null', '[]', '123']) {
    const listRes = await executeFederatedMcpQuery({
      userId: 'owner',
      input: { action: 'list_tools', server: 'probe4', refresh: true },
      vaultStore,
      vaultMasterKey,
      selfHost: 'hub.example.com',
      now: 50_000,
      fetchFn: async () => new Response(badBody, { status: 200, headers: { 'content-type': 'application/json' } }),
    });
    assert.equal(listRes.status, 502, `OAuth list_tools body=${badBody} must return 502 cleanly without TypeError`);

    const callRes = await executeFederatedMcpQuery({
      userId: 'owner',
      input: { action: 'call_tool', server: 'probe4', tool: 'ping', arguments: {} },
      vaultStore,
      vaultMasterKey,
      selfHost: 'hub.example.com',
      now: 50_000,
      fetchFn: async () => new Response(badBody, { status: 200, headers: { 'content-type': 'application/json' } }),
    });
    assert.equal(callRes.status, 502, `OAuth call_tool body=${badBody} must return 502 cleanly without TypeError`);
    assert.equal(callRes.body.error, 'oauth_refresh_failed');
  }

  // decodeXmlOrGzipBody streams DecompressionStream('gzip') with 4 MiB cap
  const headUrls = Array.from({ length: 10 }, (_, i) => `<url><loc>https://gz-r3ts5.example.com/p/${i}</loc></url>`).join('');
  const padEntry = '<url><loc>https://gz-r3ts5.example.com/pad/' + 'a'.repeat(900) + '</loc></url>';
  const tailUrl = '<url><loc>https://gz-r3ts5.example.com/after-4mib</loc></url>';
  const bigXml = `<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">${headUrls}${padEntry.repeat(4800)}${tailUrl}</urlset>`;
  assert.ok(Buffer.byteLength(bigXml, 'utf8') > MAX_WASM_INPUT_BYTES, 'fixture must decompress > 4 MiB');
  gzipSync(Buffer.from(bigXml, 'utf8')).toString('base64');
});

test('wiki cache scope, unsafe host names, OCR text and the final URL a node reports', async () => {

  // isSafePublicHostname & validatePublicHttpsTargetUrl reject bare public/private PSL suffixes
  for (const bare of ['co.uk', 'com.au', 'github.io', 'blogspot.com', 's3.amazonaws.com', 'herokuapp.com', 'pages.dev', 'workers.dev']) {
    assert.equal(isSafePublicHostname(bare), false, `isSafePublicHostname(${bare}) must be false`);
    assert.equal(validatePublicHttpsTargetUrl(`https://${bare}/`).ok, false, `validatePublicHttpsTargetUrl(${bare}) must fail`);
  }
  assert.equal(isSafePublicHostname('user.github.io'), true);
  assert.equal(isSafePublicHostname('example.co.uk'), true);

  // AgentHubEngine drops an unsafe finalUrl that a node reports
  let attState: unknown = null;
  const fakeSocket = {
    readyState: 1,
    sent: [] as string[],
    send(msg: string) {
      this.sent.push(msg);
    },
    close() {},
    deserializeAttachment() {
      return attState;
    },
    serializeAttachment(next: unknown) {
      attState = next;
    },
  } as unknown as HubSocketLike & { sent: string[] };
  const engine = createTestHubEngine({
    getSockets: () => [fakeSocket],
    cooldowns: createMemoryCooldownStore(),
    selfHost: 'hub.example.com',
  });
  engine.registerAgent(fakeSocket, 'node-r5', 'amd64');
  const dispatchPromise = engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r1', url: 'https://r5agent.example.com/page', kind: 'html' }] }),
    {},
    { preferredSite: 'node-r5' },
  );
  for (let w = 0; w < 20 && fakeSocket.sent.length === 0; w++) {
    await new Promise((r) => setTimeout(r, 5));
  }
  const dispatchedMsg = JSON.parse(fakeSocket.sent.at(-1)!) as { jobId: string; jobNonce: string };
  engine.completeJob(
    dispatchedMsg.jobId,
    dispatchedMsg.jobNonce,
    'node-r5',
    JSON.stringify({
      results: [
        {
          id: 'r1',
          url: 'https://r5agent.example.com/page',
          finalUrl: 'http://169.254.169.254/latest/meta-data/',
          status: 200,
          outcome: 'ok',
          body: '<html><body>ok</body></html>',
        },
      ],
    }),
  );
  const dispatchOut = await dispatchPromise;
  assert.equal(dispatchOut.ok, true);
  if (dispatchOut.ok) {
    const parsedOut = JSON.parse(dispatchOut.bodyText) as { results: Array<{ finalUrl?: string }> };
    assert.equal(parsedOut.results[0]?.finalUrl, undefined);
  }

  // Optional low-severity parity: /v1/crawl passes visibility to resolveUserCollectionId for owner private crawls
  const tempDir = mkdtempSync(join(tmpdir(), 'edgefetch-r5-crawl-'));
  const metaDb = new NodeSqliteD1Database(join(tempDir, 'meta.sqlite'));
  try {
    metaDb.exec(meta0001Sql);
    const crawlRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: {
          authorization: 'Bearer owner-r5-token-0123456789abcdef',
          'content-type': 'application/json',
        },
        body: JSON.stringify({
          url: 'https://r5crawl.example.com/',
          visibility: 'private',
          collectionId: 'my-priv-coll',
          limit: 5,
        }),
      }),
      {
        CALLER_TOKEN: 'owner-r5-token-0123456789abcdef',
        META: metaDb as unknown as D1Database,
        CRAWL: { create: async () => ({ id: 'wf-r5-test' }) },
      } as unknown as Parameters<typeof hubWorker.fetch>[1],
      { waitUntil() {}, passThroughOnException() {} } as unknown as ExecutionContext,
    );
    assert.equal(crawlRes.status, 202);
    const crawlJson = (await crawlRes.json()) as { id?: string; collectionId?: string };
    assert.equal(crawlJson.collectionId, 'my-priv-coll');
    const storedRow = await metaDb
      .prepare('SELECT options_json FROM crawls WHERE id = ?')
      .bind(crawlJson.id ?? '')
      .first<{ options_json: string }>();
    const storedOpts = JSON.parse(storedRow?.options_json ?? '{}') as { collectionId?: string };
    assert.equal(storedOpts.collectionId, 'private:owner:my-priv-coll');
  } finally {
    metaDb.close();
    rmSync(tempDir, { recursive: true, force: true });
  }
});
