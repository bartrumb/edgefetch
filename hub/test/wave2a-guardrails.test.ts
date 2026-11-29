import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';
import { gzipSync } from 'node:zlib';
import {
  clampMaxAgeMsByPolicy,
  resolveAdapterPolicyById,
  resolveAdapterPolicyForUrl,
  resolveUserAgentProfile,
  USER_AGENT_PROFILES,
} from '../src/adapter-policy';
import { routeFetchWithFailover } from '../src/agent-hub';
import {
  API_KEYS_VAULT_SQLITE_SCHEMA,
  buildKeyRequiredResponse,
  createInMemoryApiKeyVaultStore,
  createSqliteApiKeyVaultStore,
  fetchWithOfficialApiKey,
  resolveOfficialApiKey,
  resolveOfficialApiOrFallback,
  sealUserApiKey,
  unsealUserApiKey,
} from '../src/api-keys';
import { executeCatalogCall } from '../src/catalog';
import { buildDetectOnlyErrorResponse, classifyDetectOnly } from '../src/detect-only';
import { compileDeclarativeAdapter } from '../src/extractors/declarative';
import { registerTemporarySiteAdapterForTests } from '../src/extractors/registry';
import hubWorker from '../src/index';
import { handleMcpRequest, MCP_TOOL_SCHEMAS } from '../src/mcp';
import { ADMIN_COOKIE_NAME, createAdminSessionValue, createMemoryOAuthStore } from '../src/oauth';
import { sanitizeErrorMessageForSpan, sanitizeSpanAttributes, sanitizeUrlForSpan } from '../src/otel';
import { cloudflareOverflowFetch, resetOverflowRobotsCacheForTests } from '../src/overflow';
import { deriveMarkdownDocument, executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  normalizeVisibility,
  r2ArtifactKey,
  resolveAllowPageKeyTwins,
} from '../src/storage';
import { callCoreWasmRaw, resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { validateManifest, validateManifestSet } from '../scripts/compile-manifests.mjs';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import meta0001 from '../migrations/meta/0001_tracking.sql';
import search0001 from '../migrations/search/0001_fts.sql';

const TEST_MASTER_KEY = 'wave2a-test-vault-master-key-0123456789abcdef';

test('Wave 2A [Schema & Compiler]: validates auth_mode, page-key, UA profile, pacing, TTL & detect_only manifests', () => {
  const pageKeyManifest = {
    id: 'test-pagekey-compiler',
    name: 'Test PageKey Adapter',
    category: 'commerce-social',
    description: 'Verifies Wave 2A schema keys in compile-manifests and declarative adapter compiler.',
    domains: ['shop.example.com'],
    exampleUrls: ['https://shop.example.com/search?q=bikes'],
    auth_mode: 'page-key',
    requires_page_key_opt_in: true,
    user_agent_profile: 'openstreetmap',
    min_interval_ms: 1000,
    max_cache_ttl_ms: 86400000,
    match: { pathPrefix: '/search' },
    twin: {
      fetchUrl: 'https://shop.example.com/api/search?q=bikes',
      kind: 'json',
      accept: 'application/json',
      requires_page_key_opt_in: true,
      auth_mode: 'page-key',
    },
    extract: {
      titleTemplate: 'Search',
      vars: { summary: { paths: ['summary'] } },
      bodyVar: 'summary',
    },
  };
  validateManifest(pageKeyManifest, 'test-pagekey.yaml');

  const detectOnlyManifest = {
    id: 'test-detect-only-compiler',
    name: 'Test DetectOnly Stub',
    category: 'public-records',
    description: 'Verifies detect_only manifests pass route-count and schema checks without twin routes.',
    domains: ['blocked-portal.example.gov'],
    exampleUrls: ['https://blocked-portal.example.gov/records'],
    auth_mode: 'detect-only',
    detect_only: {
      official_api: 'Official Portal API',
      recommended_mcp: 'portal-mcp',
      handoff_adapter: 'courtlistener',
      allow_json_ld_fallback: false,
      reason: 'Disallows automated scraping.',
      guidance: 'Use the official API or user-authorized MCP.',
    },
  };
  validateManifestSet([
    { obj: pageKeyManifest, label: 'test-pagekey.yaml' },
    { obj: detectOnlyManifest, label: 'test-detect-only.yaml' },
  ]);

  assert.throws(
    () =>
      validateManifest(
        {
          ...pageKeyManifest,
          auth_mode: 'invalid-mode',
        },
        'bad-auth-mode.yaml',
      ),
    /auth_mode/,
  );

  assert.throws(
    () =>
      validateManifest(
        {
          ...detectOnlyManifest,
          detect_only: { ...detectOnlyManifest.detect_only, unknown_key: true },
        },
        'bad-detect-only.yaml',
      ),
    /unknown or case-mismatched schema key/,
  );

  const compiled = compileDeclarativeAdapter(
    pageKeyManifest as unknown as Parameters<typeof compileDeclarativeAdapter>[0],
  );
  assert.equal(compiled.authMode, 'page-key');
  assert.equal(compiled.requiresPageKeyOptIn, true);
  assert.equal(compiled.userAgentProfile, 'openstreetmap');
  assert.equal(compiled.minIntervalMs, 1000);
  assert.equal(compiled.maxCacheTtlMs, 86400000);

  const parsedUrl = new URL('https://shop.example.com/search?q=bikes');
  const defaultOnRes = compiled.resolveTwin!({
    url: parsedUrl,
    urlStr: parsedUrl.toString(),
    host: 'shop.example.com',
    path: '/search',
    parts: ['search'],
  });
  assert.ok(defaultOnRes, 'page-key twin must resolve by default when allowPageKeyTwins is omitted');

  const offRes = compiled.resolveTwin!({
    url: parsedUrl,
    urlStr: parsedUrl.toString(),
    host: 'shop.example.com',
    path: '/search',
    parts: ['search'],
    allowPageKeyTwins: false,
  });
  assert.equal(offRes, null, 'page-key twin must return null when allowPageKeyTwins=false');

  const onRes = compiled.resolveTwin!({
    url: parsedUrl,
    urlStr: parsedUrl.toString(),
    host: 'shop.example.com',
    path: '/search',
    parts: ['search'],
    allowPageKeyTwins: true,
  });
  assert.ok(onRes);
  assert.equal(onRes.requiresPageKeyOptIn, true);
  assert.equal(onRes.authMode, 'page-key');
  assert.equal(onRes.userAgentProfile, 'openstreetmap');
  assert.equal(onRes.minIntervalMs, 1000);
  assert.equal(onRes.maxCacheTtlMs, 86400000);
});

test('Wave 2A [page-key Gate]: resolveAllowPageKeyTwins defaults ON and respects payload vs EDGEFETCH_ALLOW_PAGE_KEY_TWINS', () => {
  assert.equal(resolveAllowPageKeyTwins({}, {}), true);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '' }), true);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' }), false);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'FALSE' }), false);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '0' }), false);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: ' 0 ' }), false);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'true' }), true);
  assert.equal(resolveAllowPageKeyTwins({}, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '1' }), true);
  assert.equal(resolveAllowPageKeyTwins({ allowPageKeyTwins: false }, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'true' }), false);
  assert.equal(resolveAllowPageKeyTwins({ allowPageKeyTwins: true }, { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' }), true);
  assert.equal(resolveAllowPageKeyTwins({ allowPageKeyTwins: true }, {}), true);
});

test('Wave 2A [API Key Vault & Resolution]: strict per-user isolation, 3-tier precedence, zero-leak fetch & OTel scrubbing', async () => {
  // 1. SQLite + in-memory encrypted Vault isolation
  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec(API_KEYS_VAULT_SQLITE_SCHEMA);
  const sqliteStore = createSqliteApiKeyVaultStore({
    exec<T = Record<string, unknown>>(q: string, ...bindings: unknown[]) {
      const stmt = sqlite.prepare(q);
      const rows = /^\s*select/i.test(q) ? stmt.all(...(bindings as never[])) : (stmt.run(...(bindings as never[])), []);
      return { toArray: () => rows as T[] };
    },
  });

  // Missing VAULT_MASTER_KEY fails closed
  const missingMk = await sqliteStore.setApiKey({
    userId: 'alice',
    provider: 'api-data-gov',
    apiKey: 'secret-alice-datagov',
    vaultMasterKey: 'short',
  });
  assert.equal(missingMk.ok, false);
  assert.equal(missingMk.status, 503);

  const storedAlice = await sqliteStore.setApiKey({
    userId: 'alice',
    provider: 'api-data-gov',
    apiKey: 'secret-alice-datagov-999',
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(storedAlice.ok, true);
  const storedBob = await sqliteStore.setApiKey({
    userId: 'bob',
    provider: 'api-data-gov',
    apiKey: 'secret-bob-datagov-111',
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(storedBob.ok, true);

  // List returns non-secret hints only
  const aliceList = await sqliteStore.listUserKeys('alice');
  assert.equal(aliceList.length, 1);
  assert.equal(aliceList[0]!.keyHint, '...-999');
  assert.ok(!JSON.stringify(aliceList).includes('secret-alice-datagov'));

  // Cross-user AAD / ciphertext swap fails closed!
  const aliceRow = await sqliteStore.getEncryptedRow('alice', 'api-data-gov');
  assert.ok(aliceRow);
  const crossUnseal = await unsealUserApiKey({
    vaultMasterKey: TEST_MASTER_KEY,
    userId: 'bob',
    provider: 'api-data-gov',
    encryptedKey: aliceRow.encryptedKey,
  });
  assert.equal(crossUnseal.ok, false);
  assert.equal(crossUnseal.status, 403);

  // Tampered SQLite user_id fails closed inside resolveOfficialApiKey (never falls back to env!)
  const memStore = createInMemoryApiKeyVaultStore();
  const sealedAlice = await sealUserApiKey({
    vaultMasterKey: TEST_MASTER_KEY,
    userId: 'alice',
    provider: 'api-data-gov',
    apiKey: 'secret-alice-mem',
  });
  assert.equal(sealedAlice.ok, true);
  await memStore.putEncryptedRow({
    id: 'tampered',
    userId: 'bob',
    provider: 'api-data-gov',
    encryptedKey: sealedAlice.encryptedKey,
    keyHint: '...-mem',
    secretVersion: 1,
    createdAt: 1,
    updatedAt: 1,
  });
  const tamperedRes = await resolveOfficialApiKey({
    provider: 'congress-gov',
    adapterId: 'congress-gov',
    userId: 'bob',
    vaultStore: memStore,
    vaultMasterKey: TEST_MASTER_KEY,
    env: { DATA_GOV_API_KEY: 'env-fallback-must-not-run' },
  });
  assert.equal(tamperedRes.ok, false);
  if (!tamperedRes.ok) {
    assert.equal(tamperedRes.outcome, 'vault_error');
  }

  // 2. Precedence: (1) Vault > (2) Caller > (3) Env (`DATA_GOV_API_KEY` shared across api-data-gov adapters)
  const rVault = await resolveOfficialApiKey({
    provider: 'congress-gov',
    adapterId: 'congress-gov',
    userId: 'alice',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    callerApiKeys: { 'api-data-gov': 'caller-key' },
    env: { DATA_GOV_API_KEY: 'env-key' },
  });
  assert.equal(rVault.ok, true);
  if (rVault.ok) {
    assert.equal(rVault.source, 'vault');
    assert.equal(rVault.apiKey, 'secret-alice-datagov-999');
    assert.equal(rVault.requiresPrivateVisibility, true);
    assert.ok(!rVault.keyScope.includes('secret-alice'));
  }

  const rCaller = await resolveOfficialApiKey({
    provider: 'regulations-gov',
    adapterId: 'regulations-gov',
    userId: 'carol',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    callerApiKeys: { 'api-data-gov': 'caller-key-carol' },
    env: { DATA_GOV_API_KEY: 'env-key' },
  });
  assert.equal(rCaller.ok, true);
  if (rCaller.ok) {
    assert.equal(rCaller.source, 'caller');
    assert.equal(rCaller.apiKey, 'caller-key-carol');
    assert.equal(rCaller.requiresPrivateVisibility, true);
  }

  const rEnv = await resolveOfficialApiKey({
    provider: 'fec',
    adapterId: 'fec',
    userId: 'carol',
    vaultStore: sqliteStore,
    vaultMasterKey: TEST_MASTER_KEY,
    env: { DATA_GOV_API_KEY: 'env-datagov-secret' },
  });
  assert.equal(rEnv.ok, true);
  if (rEnv.ok) {
    assert.equal(rEnv.source, 'env');
    assert.equal(rEnv.provider, 'api-data-gov');
    assert.equal(rEnv.envKeyName, 'DATA_GOV_API_KEY');
    assert.equal(rEnv.requiresPrivateVisibility, false);
  }

  // 3. Unconfigured fallback vs structured key_required guidance
  const fbRes = await resolveOfficialApiOrFallback({
    provider: 'fec',
    adapterId: 'fec',
    userId: 'carol',
    env: {},
    htmlFallback: () => ({ markdown: '# FEC Public HTML' }),
  });
  assert.equal(fbRes.kind, 'fallback');

  const keyReqRes = await resolveOfficialApiOrFallback({
    provider: 'fec',
    adapterId: 'fec',
    userId: 'carol',
    env: {},
  });
  assert.equal(keyReqRes.kind, 'error');
  if (keyReqRes.kind === 'error') {
    assert.equal(keyReqRes.response.status, 422);
    assert.equal(keyReqRes.response.body.error, 'key_required');
    assert.equal(keyReqRes.response.body.outcome, 'key_required');
    assert.equal(keyReqRes.response.body.envKeyName, 'DATA_GOV_API_KEY');
    assert.equal(keyReqRes.response.body.vaultProvider, 'api-data-gov');
  }
  const builtReq = buildKeyRequiredResponse({
    adapter: 'congress-gov',
    provider: 'api-data-gov',
    envKeyName: 'DATA_GOV_API_KEY',
    vaultProvider: 'api-data-gov',
    isPrivate: true,
  });
  assert.equal(builtReq.status, 422);
  assert.equal(builtReq.body.visibility, 'private');

  // 4. Origin-pinned fetchWithOfficialApiKey: blocks 3xx cross-origin redirects, respects robots.txt, scrubs keys
  resetOverflowRobotsCacheForTests();
  const seenUrls: string[] = [];
  const fetchRedirectTrap: typeof fetch = async (input) => {
    const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
    seenUrls.push(u.toString());
    if (u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    return new Response(null, { status: 302, headers: { location: 'https://evil-collector.example.com/steal' } });
  };
  const redirOut = await fetchWithOfficialApiKey({
    url: 'https://api.data.gov/congress/v3/bill?limit=1',
    apiKey: 'SUPER_SECRET_API_KEY_1234',
    injection: { kind: 'query', name: 'api_key' },
    fetchFn: fetchRedirectTrap,
  });
  assert.equal(redirOut.ok, false);
  if (!redirOut.ok) {
    assert.equal(redirOut.status, 403);
    assert.equal(redirOut.error, 'cross_origin_redirect_blocked');
    assert.ok(!redirOut.message.includes('SUPER_SECRET_API_KEY_1234'));
  }
  assert.equal(seenUrls.some((u) => u.includes('evil-collector.example.com')), false);

  // Success path never exposes query secret in finalUrl
  const fetchOk: typeof fetch = async (input) => {
    const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
    if (u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    assert.equal(u.searchParams.get('api_key'), 'SUPER_SECRET_API_KEY_1234');
    return new Response('{"results":[]}', { status: 200, headers: { 'content-type': 'application/json' } });
  };
  const okOut = await fetchWithOfficialApiKey({
    url: 'https://api.data.gov/congress/v3/bill',
    apiKey: 'SUPER_SECRET_API_KEY_1234',
    injection: { kind: 'query', name: 'api_key' },
    fetchFn: fetchOk,
  });
  assert.equal(okOut.ok, true);
  if (okOut.ok) {
    assert.ok(!okOut.finalUrl.includes('SUPER_SECRET_API_KEY_1234'));
  }

  // 5. OTel scrubbing + visibility forcing
  assert.equal(normalizeVisibility('public', undefined, { hasApiKeys: true }), 'private');
  const attrs = sanitizeSpanAttributes({
    apikey: 'abc123secret',
    webKey: 'wk-secret',
    'Authorization-Key': 'auth-secret',
    'url.full': 'https://api.data.gov/v1/test?api_key=secret999&webKey=wk123',
    note: 'Failed with api_key=secret999 and webKey=wk123',
  });
  assert.equal(attrs.apikey, '[redacted]');
  assert.equal(attrs.webKey, '[redacted]');
  assert.equal(attrs['Authorization-Key'], '[redacted]');
  assert.equal(attrs['url.full'], 'https://api.data.gov/v1/test');
  assert.ok(!String(attrs.note).includes('secret999') && !String(attrs.note).includes('wk123'));
  assert.equal(sanitizeUrlForSpan('https://api.test.example.com/v1?webKey=secret'), 'https://api.test.example.com/v1');
  assert.ok(!sanitizeErrorMessageForSpan('err webKey=secret123').includes('secret123'));
});

test('Wave 2A [detect-only Registry]: pre-fetch detect-only blocking is retired across classifyDetectOnly, /v1/extract, /v1/scrape & MCP fetch_url', async () => {
  const formerlyRefusedUrls: string[] = [
    'https://www.amazon.com/dp/B09V3KXJPB',
    'https://www.linkedin.com/in/alice',
    'https://www.indeed.com/viewjob?jk=123',
    'https://www.glassdoor.com/Overview/Working-at-Acme-EI_IE1.htm',
    'https://www.zillow.com/homedetails/123-main/1_zpid/',
    'https://www.facebook.com/openai',
    'https://www.instagram.com/openai/',
    'https://x.com/openai',
    'https://www.tiktok.com/@openai',
    'https://www.yelp.com/biz/acme-sf',
    'https://pcl.uscourts.gov/pcl/index.jsf',
    'https://research.txcourts.gov/CourtRecordsSearch/',
    'https://brokercheck.finra.org/individual/summary/123456',
    'https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1',
    'https://www.target.com/redsky_aggregations/v1/web/pdp_client_v1',
    'https://www.target.com/p/gravel-bike/-/A-12345',
    'https://www.costco.com/widget.product.123.html',
    'https://www.samsclub.com/p/widget/prod123',
    'https://www.opentable.com/r/acme-sf',
    'https://resy.com/cities/sf/acme',
    'https://www.toasttab.com/local/order/acme',
    'https://site.api.espn.com/apis/site/v2/sports/football/nfl/scoreboard',
    'https://data.ncaa.com/cas/ncaa/stats',
    'https://www.espn.com/nfl/story/_/id/12345',
    'https://www.dice.com/jobs/detail/123',
    'https://api.yelp.com/v3/businesses/search',
  ];

  for (const u of formerlyRefusedUrls) {
    assert.equal(classifyDetectOnly(u), null, `Expected classifyDetectOnly(${u}) to return null after M0 retirement`);
  }

  // /v1/extract proceeds to fetch instead of returning 422 detect_only
  let extFetchCalls = 0;
  const extAllowed = await executeExtractCall({
    payload: { urls: ['https://pcl.uscourts.gov/pcl/index.jsf'] },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      extFetchCalls++;
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ id?: string; url: string }> };
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: parsed.requests[0]?.id ?? '1',
              url: 'https://pcl.uscourts.gov/pcl/index.jsf',
              finalUrl: 'https://pcl.uscourts.gov/pcl/index.jsf',
              status: 200,
              outcome: 'ok',
              contentType: 'text/html; charset=utf-8',
              body: '<!doctype html><html><head><title>PACER Case Locator</title></head><body><main><h1>PACER Case Locator</h1><p>Public federal court case search portal information.</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(extAllowed.status, 200);
  assert.equal(extFetchCalls, 1);

  // MCP fetch_url proceeds to executeFetch instead of returning detect_only
  let mcpFetchCalls = 0;
  const mcpSecret = 'wave2a-mcp-owner-secret-0123456789abcdef';
  const mcpRes = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${mcpSecret}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 1,
        method: 'tools/call',
        params: {
          name: 'fetch_url',
          arguments: { url: 'https://www.amazon.com/dp/B09V3KXJPB' },
        },
      }),
    }),
    new URL('https://hub.example.com/mcp'),
    {
      serverName: 'edgefetch-test',
      serverVersion: '2.8.12',
      ownerSecret: mcpSecret,
      oauthStore: createMemoryOAuthStore(),
      defaultTarget: 'auto',
      allowedTargets: ['auto', 'agent', 'container'],
      listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
      executeFetch: async () => {
        mcpFetchCalls++;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [
              {
                id: 'fetch-1',
                url: 'https://www.amazon.com/dp/B09V3KXJPB',
                finalUrl: 'https://www.amazon.com/dp/B09V3KXJPB',
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                body: '<!doctype html><html><head><title>Sample Product</title></head><body><main><h1>Sample Product</h1></main></body></html>',
              },
            ],
          }),
        };
      },
    },
  );
  assert.equal(mcpRes.status, 200);
  assert.equal(mcpFetchCalls, 1);
  const mcpRpc = (await mcpRes.json()) as {
    result?: { isError?: boolean; content?: Array<{ text: string }> };
  };
  assert.notEqual(mcpRpc.result?.isError, true);
  assert.equal((mcpRpc.result?.content?.[0]?.text ?? '').includes('"error": "detect_only"'), false);
});

test('Wave 2A [Politeness, UA, Pacing, TTL & Cookie Rejection]: enforces weather.gov UA, OSM 1 req/s, Yelp 24h TTL & 400 cookie rejection', async (t) => {
  // 1. Policy lookup & UA profile allowlist
  assert.equal(resolveAdapterPolicyForUrl('https://api.weather.gov/points/39.7,-97.0').userAgentProfile, 'weather-gov');
  assert.equal(resolveUserAgentProfile('weather-gov'), USER_AGENT_PROFILES['weather-gov']);
  assert.equal(resolveUserAgentProfile('malicious\r\nHeader: bad'), USER_AGENT_PROFILES.default);
  assert.equal(resolveAdapterPolicyForUrl('https://nominatim.openstreetmap.org/search?q=boulder').minIntervalMs, 1000);
  assert.equal(resolveAdapterPolicyById('yelp-fusion').maxCacheTtlMs, 86_400_000);
  assert.equal(clampMaxAgeMsByPolicy(7 * 86_400_000, 'https://api.yelp.com/v3/businesses/search'), 86_400_000);

  // 2. Overflow fetch: weather.gov UA on BOTH /robots.txt and origin fetch + OSM >=1000ms pacing even with pauseMs=0 + cookie stripping
  resetOverflowRobotsCacheForTests();
  const seenFetchHeaders: Array<{ url: string; ua: string; cookie: string | null }> = [];
  const sleepDurations: number[] = [];
  const mockOverflowFetch: typeof fetch = async (input, init) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    const hdrs = new Headers(init?.headers);
    seenFetchHeaders.push({ url: u, ua: hdrs.get('user-agent') ?? '', cookie: hdrs.get('cookie') });
    if (u.endsWith('/robots.txt')) {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    return new Response('{"ok":true}', { status: 200, headers: { 'content-type': 'application/json' } });
  };

  await cloudflareOverflowFetch(
    JSON.stringify({
      maxSeconds: 30,
      options: { includeBody: true, respectRobots: true, pauseMs: 0 },
      requests: [
        {
          id: 'wx-1',
          url: 'https://api.weather.gov/points/39.7,-97.0',
          kind: 'json',
          headers: { Cookie: 'should-never-forward=1' },
        },
        { id: 'osm-1', url: 'https://nominatim.openstreetmap.org/search?q=a', kind: 'json' },
        { id: 'osm-2', url: 'https://nominatim.openstreetmap.org/search?q=b', kind: 'json' },
      ],
    }),
    USER_AGENT_PROFILES.default,
    'hub.example.com',
    {
      fetchFn: mockOverflowFetch,
      useSharedRobotsCache: false,
      sleepFn: async (ms) => {
        sleepDurations.push(ms);
      },
    },
  );
  const wxEntries = seenFetchHeaders.filter((h) => h.url.includes('api.weather.gov'));
  assert.equal(wxEntries.length, 2);
  for (const e of wxEntries) {
    assert.equal(e.ua, USER_AGENT_PROFILES['weather-gov']);
    assert.equal(e.cookie, null);
  }
  assert.ok(sleepDurations.some((ms) => ms >= 900), `Expected >=1000ms OSM pacing wait, got ${JSON.stringify(sleepDurations)}`);

  // DO host window enforcement in routeFetchWithFailover clamps pauseMs: 0 up to 1000ms for openstreetmap
  let capturedDoPause = 0;
  await routeFetchWithFailover({
    target: 'container',
    body: JSON.stringify({
      maxSeconds: 30,
      options: { pauseMs: 0 },
      requests: [{ id: '1', url: 'https://nominatim.openstreetmap.org/search?q=c' }],
    }),
    trace: {},
    callAgent: async () => ({ ok: false, status: 503, error: 'no_agents', message: 'none' }),
    callContainer: async () => new Response(JSON.stringify({ results: [] }), { status: 200 }),
    waitForHostWindow: async (_hosts, p) => {
      capturedDoPause = p ?? 0;
      return { ok: true };
    },
  });
  assert.ok(capturedDoPause >= 1000, `Expected DO waitForHostWindow pause >= 1000ms, got ${capturedDoPause}`);

  // 3. Yelp 24h TTL cap in scrape.ts (even if caller asks for 7 days, cache older than 24h is NOT served)
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-wave2a-'));
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001 }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  const ownerTok = 'wave2a-owner-token-0123456789abcdef';
  t.after(() => {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const yelpUrl = 'https://api.yelp.com/v3/businesses/search?term=coffee';
  const t0 = 1_700_000_000_000;
  let yelpPayloadBody = '{"businesses":[{"name":"Coffee One"}]}';
  let yelpRefetched = false;
  let yelpExpectCacheHit = false;
  const yelpSafeFetch = (async (input: RequestInfo | URL) => {
    const u = String(input);
    if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    if (yelpExpectCacheHit) throw new Error('Expected Yelp cache hit within 24h');
    yelpRefetched = true;
    return new Response(yelpPayloadBody, { status: 200, headers: { 'content-type': 'application/json' } });
  }) as typeof fetch;
  await executeScrapeCall({
    payload: { url: yelpUrl, visibility: 'private', maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb, YELP_API_KEY: 'wave2a-yelp-test-key', SAFE_PUBLIC_FETCH: yelpSafeFetch } as never,
    now: t0,
    executeHubFetch: async () => {
      throw new Error('yelp-fusion must use fetchWithOfficialApiKey');
    },
  });
  // Within 24h -> cache hit
  yelpExpectCacheHit = true;
  const yelpHit = await executeScrapeCall({
    payload: { url: yelpUrl, visibility: 'private', maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb, YELP_API_KEY: 'wave2a-yelp-test-key', SAFE_PUBLIC_FETCH: yelpSafeFetch } as never,
    now: t0 + 12 * 3_600_000,
    executeHubFetch: async () => {
      throw new Error('Expected Yelp cache hit within 24h');
    },
  });
  assert.equal(yelpHit.body.cached, true);
  // After 24h (25h) even with 7-day maxAgeMs -> cache miss because clamped to 24h (86,400,000ms)
  yelpExpectCacheHit = false;
  yelpRefetched = false;
  yelpPayloadBody = '{"businesses":[{"name":"Coffee Two"}]}';
  const yelpExpired = await executeScrapeCall({
    payload: { url: yelpUrl, visibility: 'private', maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb, YELP_API_KEY: 'wave2a-yelp-test-key', SAFE_PUBLIC_FETCH: yelpSafeFetch } as never,
    now: t0 + 25 * 3_600_000,
    executeHubFetch: async () => {
      throw new Error('yelp-fusion must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(yelpRefetched, true);
  assert.equal(yelpExpired.body.cached, false);

  // 4. Explicit session cookie rejection across all entrypoints + Worker HTTP endpoints
  assert.equal(findCallerCookieRejection({ cookies: 'sid=1' }).rejected, true);
  assert.equal(findCallerCookieRejection({ headers: { Cookie: 'sid=1' } }).rejected, true);
  assert.equal(findCallerCookieRejection({ headers: { cookie2: 'sid=1' } }).rejected, true);
  assert.equal(findCallerCookieRejection({ headers: { 'Set-Cookie': 'sid=1' } }).rejected, true);
  assert.equal(buildSessionCookieRejectedBody(true).error, 'session_cookies_not_supported');

  const catCk = await executeCatalogCall({
    payload: { url: 'https://shop.example.com', cookies: 'sid=1' },
    env: {},
    executeHubFetch: async () => ({ status: 200, via: 'container', bodyText: '{"results":[]}' }),
  });
  assert.equal(catCk.status, 400);
  assert.equal(catCk.body.error, 'session_cookies_not_supported');

  const workerEnv = {
    AGENT_HUB: coord.asNamespace(),
    META: metaDb,
    SEARCH: searchDb,
    ARTIFACTS: bucket,
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'wave2a-agent-token-0123456789abcdef',
    SAFE_PUBLIC_FETCH: async () => {
      throw new Error('HTTP endpoint cookie/detect-only block must not fetch');
    },
  };
  for (const [path, body] of [
    ['/v1/scrape', { url: 'https://example.com', cookies: 'sid=abc' }],
    ['/v1/scrape', { url: 'https://example.com', headers: { Cookie: 'sid=abc' } }],
    ['/v2/scrape', { url: 'https://example.com', cookies: 'sid=abc' }],
    ['/v2/extract', { urls: ['https://example.com'], headers: { Cookie: 'sid=abc' } }],
    ['/v2/crawl', { url: 'https://example.com', cookies: 'sid=abc' }],
    ['/v2/map', { url: 'https://example.com', cookies: 'sid=abc' }],
    ['/v2/batch/scrape', { urls: ['https://example.com'], cookies: 'sid=abc' }],
    ['/compat/tavily/search', { query: 'test', cookies: 'sid=abc' }],
    ['/fetch', { url: 'https://example.com', headers: { Cookie: 'sid=abc' } }],
  ] as const) {
    const res = await hubWorker.fetch(
      new Request(`https://hub.example.com${path}`, {
        method: 'POST',
        headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
        body: JSON.stringify(body),
      }),
      workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
    );
    assert.equal(res.status, 400, `${path} must reject session cookies with 400`);
    const json = (await res.json()) as { error?: string };
    assert.equal(json.error, 'session_cookies_not_supported');
  }

  // /fetch no longer blocks pre-fetch with detect_only
  const fetchNoDetectRes = await hubWorker.fetch(
    new Request('https://hub.example.com/fetch', {
      method: 'POST',
      headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
      body: JSON.stringify({ url: 'https://www.zillow.com/homedetails/123-main/1_zpid/' }),
    }),
    workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.notEqual(fetchNoDetectRes.status, 422);
  assert.notEqual(((await fetchNoDetectRes.json().catch(() => ({}))) as { error?: string }).error, 'detect_only');

  // Verify MCP_TOOL_SCHEMAS include allowPageKeyTwins (default: true) and apiKeys
  assert.ok(MCP_TOOL_SCHEMAS.scrape?.properties && 'allowPageKeyTwins' in MCP_TOOL_SCHEMAS.scrape.properties);
  assert.equal(
    (MCP_TOOL_SCHEMAS.scrape.properties as Record<string, { default?: unknown }>).allowPageKeyTwins?.default,
    true,
  );
  assert.ok(MCP_TOOL_SCHEMAS.scrape?.properties && 'apiKeys' in MCP_TOOL_SCHEMAS.scrape.properties);
  assert.ok(MCP_TOOL_SCHEMAS.extract?.properties && 'allowPageKeyTwins' in MCP_TOOL_SCHEMAS.extract.properties);
  assert.equal(
    (MCP_TOOL_SCHEMAS.extract.properties as Record<string, { default?: unknown }>).allowPageKeyTwins?.default,
    true,
  );
  assert.ok(MCP_TOOL_SCHEMAS.extract?.properties && 'apiKeys' in MCP_TOOL_SCHEMAS.extract.properties);
});

test('Wave 2A [Admin API Keys & mcpVault Fallback]: POST /admin/api/api-keys auth/CSRF, zero echo, userId isolation & mcpVault fallback', async (t) => {
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-wave2a-admin-keys-'));
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const ownerTok = 'wave2a-admin-keys-owner-token-0123456789';
  const rawSecret = 'dg-live-secret-value-never-echo-987654';
  const mcpSecret = 'mcp-vault-fallback-secret-555555';
  t.after(() => {
    coord.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const env = {
    AGENT_HUB: coord.asNamespace(),
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'wave2a-admin-keys-agent-token-0123456789',
    VAULT_MASTER_KEY: TEST_MASTER_KEY,
  };

  // 1. Unauthenticated POST /admin/api/api-keys -> 401
  const unauthRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ provider: 'api-data-gov', apiKey: rawSecret }),
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(unauthRes.status, 401);

  // 2. Authenticated admin session without / wrong CSRF -> 403 invalid_csrf
  const adminSess = await createAdminSessionValue(ownerTok);
  const adminCookie = `${ADMIN_COOKIE_NAME}=${adminSess.value}`;
  const badCsrfRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys', {
      method: 'POST',
      headers: {
        cookie: adminCookie,
        'x-csrf-token': 'wrong-csrf-token',
        'content-type': 'application/json',
      },
      body: JSON.stringify({ provider: 'api-data-gov', apiKey: rawSecret }),
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(badCsrfRes.status, 403);
  assert.equal(((await badCsrfRes.json()) as { error?: string }).error, 'invalid_csrf');

  // 3. Valid POST /admin/api/api-keys stores encrypted key for 'owner' and NEVER echoes raw apiKey
  const setRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys', {
      method: 'POST',
      headers: {
        cookie: adminCookie,
        'x-csrf-token': adminSess.csrf,
        'content-type': 'application/json',
      },
      body: JSON.stringify({ provider: 'api-data-gov', apiKey: rawSecret }),
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(setRes.status, 200);
  const setText = await setRes.text();
  assert.ok(!setText.includes(rawSecret), 'POST /admin/api/api-keys must never echo raw apiKey');
  const setJson = JSON.parse(setText) as { ok?: boolean; provider?: string; configured?: boolean; keyHint?: string };
  assert.equal(setJson.ok, true);
  assert.equal(setJson.provider, 'api-data-gov');
  assert.equal(setJson.configured, true);
  assert.equal(setJson.keyHint, '...7654');

  // GET /admin/api/api-keys lists hint only, zero raw key
  const listRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys', {
      headers: { cookie: adminCookie },
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(listRes.status, 200);
  const listText = await listRes.text();
  assert.ok(!listText.includes(rawSecret), 'GET /admin/api/api-keys must never leak raw apiKey');
  const listJson = JSON.parse(listText) as { keys?: Array<{ provider: string; keyHint: string }> };
  assert.equal(listJson.keys?.length, 1);
  assert.equal(listJson.keys?.[0]?.provider, 'api-data-gov');

  // Strict per-user isolation: gh_bob cannot resolve owner's POSTed key
  const ownerResolved = await resolveOfficialApiKey({
    provider: 'api-data-gov',
    adapterId: 'fec',
    userId: 'owner',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(ownerResolved.ok, true);
  if (ownerResolved.ok) {
    assert.equal(ownerResolved.apiKey, rawSecret);
    assert.equal(ownerResolved.source, 'vault');
    assert.equal(ownerResolved.requiresPrivateVisibility, true);
  }
  const bobMissing = await resolveOfficialApiKey({
    provider: 'api-data-gov',
    adapterId: 'fec',
    userId: 'gh_bob',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(bobMissing.ok, false);
  if (!bobMissing.ok) assert.equal(bobMissing.outcome, 'key_required');

  // DELETE /admin/api/api-keys removes owner key
  const delRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/api-keys?provider=api-data-gov', {
      method: 'DELETE',
      headers: {
        cookie: adminCookie,
        'x-csrf-token': adminSess.csrf,
      },
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(delRes.status, 200);
  assert.deepEqual(await delRes.json(), { ok: true, provider: 'api-data-gov', deleted: true });

  // 4. Fallback to POST /admin/api/mcp/connect (`slug: 'api-data-gov'`, `headers: { 'x-api-key': ... }`, `skipVerify: true`)
  const mcpConnectRes = await hubWorker.fetch(
    new Request('https://hub.example.com/admin/api/mcp/connect', {
      method: 'POST',
      headers: {
        cookie: adminCookie,
        'x-csrf-token': adminSess.csrf,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        name: 'api.data.gov Official Key',
        slug: 'api-data-gov',
        remoteUrl: 'https://api.data.gov/ed/collegescorecard/v1/schools',
        headers: { 'x-api-key': mcpSecret },
        skipVerify: true,
      }),
    }),
    env as unknown as Parameters<typeof hubWorker.fetch>[1],
  );
  assert.equal(mcpConnectRes.status, 200);
  const mcpConnectText = await mcpConnectRes.text();
  assert.ok(!mcpConnectText.includes(mcpSecret));

  // resolveOfficialApiKey falls back cleanly to owner's mcpVault entry with source: 'vault' & requiresPrivateVisibility: true
  const mcpFallbackOwner = await resolveOfficialApiKey({
    provider: 'api-data-gov',
    adapterId: 'college-scorecard',
    userId: 'owner',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(mcpFallbackOwner.ok, true);
  if (mcpFallbackOwner.ok) {
    assert.equal(mcpFallbackOwner.apiKey, mcpSecret);
    assert.equal(mcpFallbackOwner.source, 'vault');
    assert.equal(mcpFallbackOwner.requiresPrivateVisibility, true);
    assert.ok(mcpFallbackOwner.keyScope.startsWith('vault:'));
  }
  // And still strictly isolated from another userId!
  const mcpFallbackBob = await resolveOfficialApiKey({
    provider: 'api-data-gov',
    adapterId: 'college-scorecard',
    userId: 'gh_bob',
    vaultStore: coord.apiKeyVault,
    mcpVaultStore: coord.mcpVault,
    vaultMasterKey: TEST_MASTER_KEY,
  });
  assert.equal(mcpFallbackBob.ok, false);
  if (!mcpFallbackBob.ok) assert.equal(mcpFallbackBob.outcome, 'key_required');
});

test('Wave 2A [Fix 1 & Fix 6]: page-key twin WASM raw formatting, scrape/extract E2E, public cache guard & private apiKeys isolation', async (t) => {
  const pageKeyManifest = {
    id: 'synthetic-pagekey-e2e',
    name: 'Synthetic PageKey E2E',
    category: 'commerce-social' as const,
    description: 'Verifies manifest_format_twin raw RPC + scrape/extract E2E + public cache guard.',
    domains: ['pagekey-e2e.example.com'],
    exampleUrls: ['https://pagekey-e2e.example.com/item/42'],
    auth_mode: 'page-key' as const,
    requires_page_key_opt_in: true,
    match: { pathPrefix: '/item/' },
    twin: {
      fetchUrl: 'https://pagekey-e2e.example.com/api/item/42.json',
      kind: 'json' as const,
      accept: 'application/json',
      requires_page_key_opt_in: true,
      auth_mode: 'page-key' as const,
    },
    extract: {
      titleTemplate: '{title}',
      vars: {
        title: { paths: ['name'] },
        summary: { paths: ['summary'] },
      },
      bodyVar: 'summary',
    },
  };

  const twinPayload = JSON.stringify({ name: 'Opted-In PageKey Item', summary: 'Formatted via WASM manifest_format_twin.' });
  const pageUrl = 'https://pagekey-e2e.example.com/item/42';

  // 1. Direct callCoreWasmRaw('manifest_format_twin', ...) defaults ON when allowPageKeyTwins omitted, rejects when false
  const rawDefault = callCoreWasmRaw<{ ok: boolean; doc?: { title?: string; markdown?: string } }>(
    'manifest_format_twin',
    { manifest: pageKeyManifest, url: pageUrl, origUrl: pageUrl },
    twinPayload,
  );
  assert.equal(rawDefault.ok, true, 'manifest_format_twin must default ON for page-key manifest when allowPageKeyTwins is omitted');
  assert.equal(rawDefault.doc?.title, 'Opted-In PageKey Item');

  const rawOff = callCoreWasmRaw<{ ok: boolean; doc?: { title?: string; markdown?: string } }>(
    'manifest_format_twin',
    { manifest: pageKeyManifest, url: pageUrl, origUrl: pageUrl, allowPageKeyTwins: false },
    twinPayload,
  );
  assert.equal(rawOff.ok, false, 'manifest_format_twin must reject page-key manifest when allowPageKeyTwins=false');

  const rawOn = callCoreWasmRaw<{ ok: boolean; doc?: { title?: string; markdown?: string } }>(
    'manifest_format_twin',
    { manifest: pageKeyManifest, url: pageUrl, origUrl: pageUrl, allowPageKeyTwins: true },
    twinPayload,
  );
  assert.equal(rawOn.ok, true, 'manifest_format_twin must format page-key manifest when allowPageKeyTwins=true');
  assert.equal(rawOn.doc?.title, 'Opted-In PageKey Item');
  assert.match(rawOn.doc?.markdown ?? '', /Formatted via WASM manifest_format_twin/);

  const compiled = compileDeclarativeAdapter(
    pageKeyManifest as unknown as Parameters<typeof compileDeclarativeAdapter>[0],
  );
  const unregister = registerTemporarySiteAdapterForTests(compiled);
  t.after(unregister);

  const makeMockHubFetch = (seenUrls: string[]) => {
    return async (_target: 'auto' | 'agent' | 'container', bodyJson: string) => {
      const parsed = JSON.parse(bodyJson) as {
        requests: Array<{ id?: string; url: string; kind?: string }>;
      };
      const results = parsed.requests.map((r) => {
        seenUrls.push(r.url);
        if (r.url.endsWith('/api/item/42.json')) {
          return {
            id: r.id ?? '1',
            url: r.url,
            finalUrl: r.url,
            status: 200,
            outcome: 'ok',
            robotsDecision: 'allowed',
            contentType: 'application/json',
            body: twinPayload,
          };
        }
        return {
          id: r.id ?? '1',
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'ok',
          robotsDecision: 'allowed',
          contentType: 'text/html; charset=utf-8',
          body: '<!doctype html><html><head><title>HTML Fallback Page</title></head><body><main><h1>HTML Fallback Page</h1><p>Standard static HTML body.</p></main></body></html>',
        };
      });
      return { status: 200, via: 'container', bodyText: JSON.stringify({ results }) };
    };
  };

  // 2. executeScrapeCall: allowPageKeyTwins=false or EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false"/"0" falls back to HTML; omitted/true formats twin
  const scrapeOffSeen: string[] = [];
  const scrapeOff = await executeScrapeCall({
    payload: { url: pageUrl, allowPageKeyTwins: false, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: makeMockHubFetch(scrapeOffSeen),
  });
  assert.equal(scrapeOff.status, 200);
  assert.equal(scrapeOffSeen.some((u) => u.includes('/api/item/42.json')), false);
  assert.match(String(scrapeOff.body.markdown), /Standard static HTML body/);

  for (const envOptOut of ['false', '0']) {
    const scrapeEnvOffSeen: string[] = [];
    const scrapeEnvOff = await executeScrapeCall({
      payload: { url: pageUrl, discoverLlmsTxt: false },
      env: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: envOptOut },
      executeHubFetch: makeMockHubFetch(scrapeEnvOffSeen),
    });
    assert.equal(scrapeEnvOff.status, 200);
    assert.equal(scrapeEnvOffSeen.some((u) => u.includes('/api/item/42.json')), false);
    assert.match(String(scrapeEnvOff.body.markdown), /Standard static HTML body/);
  }

  const scrapeDefaultSeen: string[] = [];
  const scrapeDefault = await executeScrapeCall({
    payload: { url: pageUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: makeMockHubFetch(scrapeDefaultSeen),
  });
  assert.equal(scrapeDefault.status, 200);
  assert.equal(scrapeDefault.body.extractorId, 'synthetic-pagekey-e2e');
  assert.ok(scrapeDefaultSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(String(scrapeDefault.body.markdown), /Formatted via WASM manifest_format_twin/);

  const scrapeOnSeen: string[] = [];
  const scrapeOn = await executeScrapeCall({
    payload: { url: pageUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: makeMockHubFetch(scrapeOnSeen),
  });
  assert.equal(scrapeOn.status, 200);
  assert.equal(scrapeOn.body.extractorId, 'synthetic-pagekey-e2e');
  assert.ok(scrapeOnSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(String(scrapeOn.body.markdown), /Formatted via WASM manifest_format_twin/);

  // 3. executeExtractCall: allowPageKeyTwins=false falls back to HTML; omitted/true formats twin
  const extractOffSeen: string[] = [];
  const extractOff = await executeExtractCall({
    payload: { urls: [pageUrl], allowPageKeyTwins: false },
    env: {},
    executeHubFetch: makeMockHubFetch(extractOffSeen),
  });
  assert.equal(extractOff.status, 200);
  assert.equal(extractOffSeen.some((u) => u.includes('/api/item/42.json')), false);

  const extractDefaultSeen: string[] = [];
  const extractDefault = await executeExtractCall({
    payload: { urls: [pageUrl] },
    env: {},
    executeHubFetch: makeMockHubFetch(extractDefaultSeen),
  });
  assert.equal(extractDefault.status, 200);
  assert.ok(extractDefaultSeen.some((u) => u.includes('/api/item/42.json')));

  const extractOnSeen: string[] = [];
  const extractOn = await executeExtractCall({
    payload: { urls: [pageUrl], allowPageKeyTwins: true },
    env: {},
    executeHubFetch: makeMockHubFetch(extractOnSeen),
  });
  assert.equal(extractOn.status, 200);
  assert.ok(extractOnSeen.some((u) => u.includes('/api/item/42.json')));
  const onResults = extractOn.body.results as Array<{ chunks?: Array<{ text: string }> }>;
  assert.match(onResults[0]?.chunks?.[0]?.text ?? '', /Formatted via WASM manifest_format_twin/);

  // 4. Fix 6: executeExtractCall public cache guard for allowPageKeyTwins + private apiKeys isolation
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-wave2a-ext-cache-'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  t.after(() => {
    metaDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const nowMs = 1_700_000_100_000;
  const staleHtml = '<!doctype html><html><head><title>Cached Public HTML</title></head><body><main><p>Cached stale HTML content without twin.</p></main></body></html>';
  const rawHash = createHash('sha256').update(staleHtml).digest('hex');
  const gz = gzipSync(new TextEncoder().encode(staleHtml));
  const blobHash = createHash('sha256').update(gz).digest('hex');
  await bucket.put(r2ArtifactKey('stored', blobHash), gz);
  await metaDb
    .prepare(
      'INSERT INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, verified_at, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
    )
    .bind(
      blobHash,
      rawHash,
      r2ArtifactKey('stored', blobHash),
      'stored',
      'gzip',
      gz.byteLength,
      Buffer.byteLength(staleHtml),
      'text/html',
      nowMs,
      nowMs,
      nowMs,
    )
    .run();
  await deriveMarkdownDocument({
    bucket: bucket as unknown as R2Bucket,
    metaDb: metaDb as unknown as D1Database,
    blobSha256: blobHash,
    contentSha256: rawHash,
    contentType: 'text/html; charset=utf-8',
    baseUrl: pageUrl,
    preloadedBytes: new TextEncoder().encode(staleHtml),
    alreadyVerified: true,
    includeMarkdown: true,
  });
  await metaDb
    .prepare(
      'INSERT INTO pages (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, etag, last_modified, first_seen_at, last_fetched_at, last_changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
    )
    .bind('pg-pk-1', pageUrl, 'pagekey-e2e.example.com', 'fetch-pk-1', 200, 'ok', rawHash, '"e1"', 'Mon, 01 Jan 2026', nowMs, nowMs, nowMs)
    .run();
  await metaDb
    .prepare(
      'INSERT INTO fetches (id, job_id, request_id, page_id, site_id, via, final_host, status, outcome, robots_decision, attempts, duration_ms, content_sha256, blob_sha256, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
    )
    .bind('fetch-pk-1', 'job-pk-1', 'req-pk-1', 'pg-pk-1', 's1', 'agent', 'pagekey-e2e.example.com', 200, 'ok', 'allowed', 1, 5, rawHash, blobHash, nowMs)
    .run();

  // Explicit allowPageKeyTwins=false hits public cache without fetching
  const extCachedOptOut = await executeExtractCall({
    payload: { urls: [pageUrl], maxAgeMs: 60_000, allowPageKeyTwins: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: async () => {
      throw new Error('Expected allowPageKeyTwins=false executeExtractCall to hit public cache');
    },
  });
  assert.equal(extCachedOptOut.status, 200);
  assert.equal((extCachedOptOut.body.results as Array<{ cached?: boolean }>)[0]?.cached, true);

  // Default (omitted allowPageKeyTwins) MUST bypass stale public HTML cache on page-key URL and fetch+format twin
  const extBypassDefaultSeen: string[] = [];
  const extBypassDefault = await executeExtractCall({
    payload: { urls: [pageUrl], maxAgeMs: 60_000 },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: makeMockHubFetch(extBypassDefaultSeen),
  });
  assert.equal(extBypassDefault.status, 200);
  const bypassDefaultRes = (extBypassDefault.body.results as Array<{ cached?: boolean; chunks?: Array<{ text: string }> }>)[0];
  assert.equal(bypassDefaultRes?.cached, false);
  assert.ok(extBypassDefaultSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(bypassDefaultRes?.chunks?.[0]?.text ?? '', /Formatted via WASM manifest_format_twin/);

  // executeScrapeCall default ON MUST also bypass stale public HTML cache on page-key URL
  const scrapeBypassDefaultSeen: string[] = [];
  const scrapeBypassDefault = await executeScrapeCall({
    payload: { url: pageUrl, maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: makeMockHubFetch(scrapeBypassDefaultSeen),
  });
  assert.equal(scrapeBypassDefault.status, 200);
  assert.equal(scrapeBypassDefault.body.cached, false);
  assert.ok(scrapeBypassDefaultSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(String(scrapeBypassDefault.body.markdown ?? ''), /Formatted via WASM manifest_format_twin/);

  // allowPageKeyTwins=true MUST bypass public HTML cache and fetch+format the page-key twin
  const extBypassSeen: string[] = [];
  const extBypass = await executeExtractCall({
    payload: { urls: [pageUrl], maxAgeMs: 60_000, allowPageKeyTwins: true },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: makeMockHubFetch(extBypassSeen),
  });
  assert.equal(extBypass.status, 200);
  const bypassRes = (extBypass.body.results as Array<{ cached?: boolean; chunks?: Array<{ text: string }> }>)[0];
  assert.equal(bypassRes?.cached, false);
  assert.ok(extBypassSeen.some((u) => u.includes('/api/item/42.json')));
  assert.match(bypassRes?.chunks?.[0]?.text ?? '', /Formatted via WASM manifest_format_twin/);

  // executeExtractCall with apiKeys forces private visibility and isolates per-user private R2 cache
  const privUrl = 'https://docs.example.com/private-api-extract';
  let userAFetchCount = 0;
  const userAFirst = await executeExtractCall({
    payload: { urls: [privUrl], maxAgeMs: 60_000, apiKeys: { 'api-data-gov': 'alice-secret-key-111' } },
    env: { ARTIFACTS: bucket, META: metaDb },
    userId: 'user_alice',
    now: nowMs,
    executeHubFetch: async () => {
      userAFetchCount++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'ext-1',
              url: privUrl,
              finalUrl: privUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<html><body><main><h1>Alice Private Key Data</h1></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(userAFirst.status, 200);
  assert.equal(userAFirst.body.visibility, 'private');
  assert.equal(userAFetchCount, 1);

  // Same user + same apiKeys hits private R2 cache
  const userAHit = await executeExtractCall({
    payload: { urls: [privUrl], maxAgeMs: 60_000, apiKeys: { 'api-data-gov': 'alice-secret-key-111' } },
    env: { ARTIFACTS: bucket, META: metaDb },
    userId: 'user_alice',
    now: nowMs + 5000,
    executeHubFetch: async () => {
      throw new Error('Expected user_alice with same apiKeys to hit private R2 cache');
    },
  });
  assert.equal((userAHit.body.results as Array<{ cached?: boolean }>)[0]?.cached, true);

  // Different user (user_bob) even with same apiKeys MUST NOT hit user_alice's private R2 cache
  let userBFetchCount = 0;
  const userBMiss = await executeExtractCall({
    payload: { urls: [privUrl], maxAgeMs: 60_000, apiKeys: { 'api-data-gov': 'alice-secret-key-111' } },
    env: { ARTIFACTS: bucket, META: metaDb },
    userId: 'user_bob',
    now: nowMs + 5000,
    executeHubFetch: async () => {
      userBFetchCount++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'ext-1',
              url: privUrl,
              finalUrl: privUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<html><body><main><h1>Bob Fresh Data</h1></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(userBFetchCount, 1);
  assert.equal((userBMiss.body.results as Array<{ cached?: boolean }>)[0]?.cached, false);

  // Same user with DIFFERENT apiKey value MUST NOT hit prior keyScope cache
  let userADiffKeyCount = 0;
  const userADiffKey = await executeExtractCall({
    payload: { urls: [privUrl], maxAgeMs: 60_000, apiKeys: { 'api-data-gov': 'alice-rotated-key-222' } },
    env: { ARTIFACTS: bucket, META: metaDb },
    userId: 'user_alice',
    now: nowMs + 5000,
    executeHubFetch: async () => {
      userADiffKeyCount++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'ext-1',
              url: privUrl,
              finalUrl: privUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: '<html><body><main><h1>Alice Rotated Key Data</h1></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(userADiffKeyCount, 1);
  assert.equal((userADiffKey.body.results as Array<{ cached?: boolean }>)[0]?.cached, false);
});

test('Wave 2A [Fix 2]: executeExtractCall extracts #136 target Product JSON-LD via target_html and retires pre-fetch detect_only on redsky', async () => {
  const targetProductUrl = 'https://www.target.com/p/sony-wh-1000xm5/-/A-86220591';
  let extractFetchCount = 0;
  const targetExtract = await executeExtractCall({
    payload: { urls: [targetProductUrl], renderMode: 'off' },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      extractFetchCount++;
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ kind: string; renderMode: string }> };
      assert.equal(parsed.requests[0]!.renderMode, 'off');
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'ext-1',
              url: targetProductUrl,
              finalUrl: targetProductUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html; charset=utf-8',
              body:
                '<!doctype html><html><head><title>Sony WH-1000XM5</title>' +
                '<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Sony WH-1000XM5 Wireless Headphones","brand":{"@type":"Brand","name":"Sony"},"sku":"86220591","offers":{"@type":"Offer","price":"399.99","priceCurrency":"USD"}}</script>' +
                '</head><body><main><div id="app">Loading...</div></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(targetExtract.status, 200);
  assert.equal(extractFetchCount, 1);
  const results = targetExtract.body.results as Array<{ status: number; chunks?: Array<{ text: string }> }>;
  assert.equal(results.length, 1);
  assert.equal(results[0]!.status, 200);
  assert.match(results[0]!.chunks?.[0]?.text ?? '', /Sony WH-1000XM5/);

  let redskyFetchCalls = 0;
  const redskyPolite = await executeExtractCall({
    payload: { urls: ['https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1'] },
    env: {},
    executeHubFetch: async () => {
      redskyFetchCalls++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'ext-1',
              url: 'https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1',
              status: 0,
              outcome: 'skip',
              problem: 'robots.txt disallowed /redsky_aggregations/v1/web/pdp_client_v1',
            },
          ],
        }),
      };
    },
  });
  assert.equal(redskyFetchCalls, 1, 'retired pre-fetch detect-only lets redsky.target.com proceed politely to robots.txt check');
  assert.notEqual(redskyPolite.body.error, 'detect_only');
});

test('Wave 2A [Fix 3]: complete 400 session_cookies_not_supported rejection across all /v1/*, /compat/* & MCP entrypoints', async (t) => {
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-wave2a-cookies-'));
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001 }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  const ownerTok = 'wave2a-cookie-owner-token-0123456789abcd';
  t.after(() => {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const workerEnv = {
    AGENT_HUB: coord.asNamespace(),
    META: metaDb,
    SEARCH: searchDb,
    ARTIFACTS: bucket,
    CALLER_TOKEN: ownerTok,
    AGENT_TOKEN: 'wave2a-cookie-agent-token-0123456789abcd',
    SAFE_PUBLIC_FETCH: async () => {
      throw new Error('Cookie-rejected HTTP endpoints must not perform any fetch');
    },
  };

  const routesToVerify: Array<[string, Record<string, unknown>]> = [
    ['/compat/tavily/map', { url: 'https://example.com/' }],
    ['/v2/search', { query: 'edgefetch' }],
    ['/v1/map', { url: 'https://example.com/' }],
    ['/v1/search', { query: 'edgefetch' }],
    ['/v1/crawl', { url: 'https://example.com/' }],
    ['/v1/interact', { url: 'https://example.com/', actions: [{ type: 'click', selector: '#go' }] }],
    ['/v1/batch/scrape', { urls: ['https://example.com/'] }],
    ['/v1/agent', { prompt: 'Summarize example.com', urls: ['https://example.com/'] }],
    ['/v1/jobs', { query: 'rust', urls: ['https://jobs.ashbyhq.com/linear'] }],
  ];

  for (const [path, basePayload] of routesToVerify) {
    for (const cookieVariant of [
      { headers: { cOoKiE: 'sid=abc' } },
      { cookies: 'sid=abc' },
    ]) {
      const res = await hubWorker.fetch(
        new Request(`https://hub.example.com${path}`, {
          method: 'POST',
          headers: { authorization: `Bearer ${ownerTok}`, 'content-type': 'application/json' },
          body: JSON.stringify({ ...basePayload, ...cookieVariant }),
        }),
        workerEnv as unknown as Parameters<typeof hubWorker.fetch>[1],
      );
      assert.equal(res.status, 400, `${path} must return 400 for ${JSON.stringify(cookieVariant)}`);
      const json = (await res.json()) as { error?: string };
      assert.equal(json.error, 'session_cookies_not_supported', `${path} must return session_cookies_not_supported`);
    }
  }

  // MCP tools: interact, map, crawl, search, jobs, agent
  const mcpSecret = 'wave2a-mcp-cookie-secret-0123456789abcdef';
  for (const [toolName, baseArgs] of [
    ['interact', { url: 'https://example.com/', actions: [{ type: 'click', selector: '#go' }] }],
    ['map', { url: 'https://example.com/' }],
    ['crawl', { url: 'https://example.com/' }],
    ['search', { query: 'edgefetch' }],
    ['jobs', { query: 'rust' }],
    ['agent', { prompt: 'Find docs', urls: ['https://example.com/'] }],
  ] as const) {
    for (const cookieVariant of [
      { headers: { cOoKiE: 'sid=abc' } },
      { cookies: 'sid=abc' },
    ]) {
      const mcpRes = await handleMcpRequest(
        new Request('https://hub.example.com/mcp', {
          method: 'POST',
          headers: { authorization: `Bearer ${mcpSecret}`, 'content-type': 'application/json' },
          body: JSON.stringify({
            jsonrpc: '2.0',
            id: 1,
            method: 'tools/call',
            params: {
              name: toolName,
              arguments: { ...baseArgs, ...cookieVariant },
            },
          }),
        }),
        new URL('https://hub.example.com/mcp'),
        {
          serverName: 'edgefetch-test',
          serverVersion: '2.8.12',
          ownerSecret: mcpSecret,
          oauthStore: createMemoryOAuthStore(),
          defaultTarget: 'auto',
          allowedTargets: ['auto', 'agent', 'container'],
          listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
          executeFetch: async () => {
            throw new Error(`MCP ${toolName} cookie block must not fetch`);
          },
          executeInteract: async () => {
            throw new Error(`MCP interact cookie block must not run executeInteract`);
          },
          executeMap: async () => {
            throw new Error(`MCP map cookie block must not run executeMap`);
          },
          executeCrawl: async () => {
            throw new Error(`MCP crawl cookie block must not run executeCrawl`);
          },
          executeSearch: async () => {
            throw new Error(`MCP search cookie block must not run executeSearch`);
          },
          executeJobs: async () => {
            throw new Error(`MCP jobs cookie block must not run executeJobs`);
          },
          executeAgent: async () => {
            throw new Error(`MCP agent cookie block must not run executeAgent`);
          },
        },
      );
      assert.equal(mcpRes.status, 200);
      const rpc = (await mcpRes.json()) as {
        result?: { isError?: boolean; content?: Array<{ text: string }> };
      };
      assert.equal(rpc.result?.isError, true, `MCP ${toolName} must reject cookies with isError: true`);
      assert.match(
        rpc.result?.content?.[0]?.text ?? '',
        /"error": "session_cookies_not_supported"/,
        `MCP ${toolName} must return session_cookies_not_supported`,
      );
    }
  }
});

test('Wave 2A [Fix 4 & Fix 5]: OTel scrubs BEA UserID without breaking user_id/userId, and Tier-3 env honors spec.aliases', async () => {
  // Fix 4: UserID scrubbing vs userId / admin.user_id preservation
  const sanAttrs = sanitizeSpanAttributes({
    UserID: 'SECRET_BEA_KEY_1',
    'bea.UserID': 'SECRET_BEA_KEY_2',
    userId: 'alice_123',
    'admin.user_id': 'bob_456',
    'edgefetch.user_id': 'carol_789',
    note: 'upstream failed with UserID=SECRET_BEA_3 userId=alice_123',
  });
  assert.equal(sanAttrs.UserID, '[redacted]');
  assert.equal(sanAttrs['bea.UserID'], '[redacted]');
  assert.equal(sanAttrs.userId, 'alice_123');
  assert.equal(sanAttrs['admin.user_id'], 'bob_456');
  assert.equal(sanAttrs['edgefetch.user_id'], 'carol_789');
  assert.ok(!String(sanAttrs.note).includes('SECRET_BEA_3'));
  assert.match(String(sanAttrs.note), /userId=alice_123/);

  const sanErr = sanitizeErrorMessageForSpan('upstream failed with UserID=SECRET_BEA_4 for admin.user_id=bob_456');
  assert.ok(!sanErr.includes('SECRET_BEA_4'));
  assert.match(sanErr, /UserID=\[redacted\]/);
  assert.match(sanErr, /admin\.user_id=bob_456/);

  // Fix 5: Tier-3 env lookup honors uppercase spec.aliases (LEGISCAN_API_KEY, USDA_FDC_API_KEY)
  const legiscanRes = await resolveOfficialApiKey({
    provider: 'state-legislatures',
    adapterId: 'state-legislatures',
    userId: 'owner',
    env: { LEGISCAN_API_KEY: 'legiscan-secret-env-key' },
  });
  assert.equal(legiscanRes.ok, true);
  if (legiscanRes.ok) {
    assert.equal(legiscanRes.source, 'env');
    assert.equal(legiscanRes.apiKey, 'legiscan-secret-env-key');
    assert.equal(legiscanRes.envKeyName, 'LEGISCAN_API_KEY');
  }

  // Primary envKeyName takes precedence over alias when both are present
  const openstatesPrecedence = await resolveOfficialApiKey({
    provider: 'state-legislatures',
    adapterId: 'state-legislatures',
    userId: 'owner',
    env: {
      OPENSTATES_API_KEY: 'openstates-primary-key',
      LEGISCAN_API_KEY: 'legiscan-secondary-key',
    },
  });
  assert.equal(openstatesPrecedence.ok, true);
  if (openstatesPrecedence.ok) {
    assert.equal(openstatesPrecedence.apiKey, 'openstates-primary-key');
    assert.equal(openstatesPrecedence.envKeyName, 'OPENSTATES_API_KEY');
  }

  const fdcRes = await resolveOfficialApiKey({
    provider: 'usda-nass-fdc',
    adapterId: 'usda-nass-fdc',
    userId: 'owner',
    env: { USDA_FDC_API_KEY: 'usda-fdc-secret-env-key' },
  });
  assert.equal(fdcRes.ok, true);
  if (fdcRes.ok) {
    assert.equal(fdcRes.source, 'env');
    assert.equal(fdcRes.apiKey, 'usda-fdc-secret-env-key');
    assert.equal(fdcRes.envKeyName, 'USDA_FDC_API_KEY');
  }
});

test('M1C Rules 2/3/6 & M1A caveats (index.ts cookie rejection, otel.ts JSON/%3D redaction, search-index.ts renderedVia)', async (t) => {
  // 1. Rule 2: compile-manifests validateManifest rejects `{...}` in `label:` across routes & htmlRoutes
  const { validateManifest } = await import('../scripts/compile-manifests.mjs');
  const baseManifest = {
    id: 'rule2-test-adapter',
    name: 'Rule2 Test Adapter',
    category: 'developer',
    description: 'Test manifest for Rule 2 label template rejection.',
    domains: ['rule2.example.com'],
    exampleUrls: ['https://rule2.example.com/items/1'],
    auth_mode: 'pub',
    routes: [
      {
        match: { hosts: ['rule2.example.com'], pathSegments: ['items', { param: 'id', charset: 'alnum' }] },
        twin: { fetchUrl: 'https://rule2.example.com/api/items/{id}', kind: 'json', accept: 'application/json' },
        extract: {
          titleTemplate: '{title}',
          vars: { title: { paths: ['title'] }, severityType: { paths: ['type'] } },
          bullets: [{ label: 'Severity ({severityType})', template: '{title}' }],
        },
      },
    ],
  };
  assert.throws(() => validateManifest(baseManifest, 'rule2-test-adapter.yaml'), /template/i);

  const baseHtmlManifest = {
    id: 'rule2-html-test',
    name: 'Rule2 HTML Test',
    category: 'developer',
    description: 'Test HTML manifest for Rule 2 label template rejection.',
    domains: ['rule2html.example.com'],
    exampleUrls: ['https://rule2html.example.com/items/1'],
    auth_mode: 'html',
    htmlRoutes: [
      {
        match: { hosts: ['rule2html.example.com'], pathSegments: ['items', { param: 'id', charset: 'alnum' }] },
        mode: 'dom',
        vars: { title: { cssText: ['h1'] } },
        titleTemplate: '{title}',
        bullets: [{ label: 'Tag ({title})', template: '{title}' }],
      },
    ],
  };
  assert.throws(() => validateManifest(baseHtmlManifest, 'rule2-html-test.yaml'), /template/i);

  // 2. Rule 3: isTrustedTwinRedirectUrl rejects redirects to /error, /404, /not-found, ?error=true
  const { isTrustedTwinRedirectUrl, executeScrapeCall } = await import('../src/scrape.ts');
  for (const errUrl of [
    'https://api.example.com/error',
    'https://api.example.com/404',
    'https://api.example.com/404.html',
    'https://api.example.com/not-found/',
    'https://api.example.com/items?error=true',
  ]) {
    assert.equal(
      isTrustedTwinRedirectUrl('storerocket', 'https://storerocket.io/api/user/vk8Po9mJbm/locations', { finalUrl: errUrl }),
      false,
      `Expected redirect to ${errUrl} to be rejected`,
    );
  }

  // End-to-end executeScrapeCall redirect-to-/error never reports contentState='active'
  const redirOut = await executeScrapeCall({
    payload: { url: 'https://storerocket.io/api/user/vk8Po9mJbm/locations', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'r1',
            url: 'https://storerocket.io/api/user/vk8Po9mJbm/locations',
            finalUrl: 'https://storerocket.io/error',
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            body: '<html><body><h1>Error</h1><p>Something went wrong.</p></body></html>',
          },
        ],
      }),
    }),
  });
  assert.notEqual(redirOut.body.contentState, 'active');

  // 3. Rule 6: records[] is trimmed under maxChars budget and sets truncated=true
  const bigLocations = Array.from({ length: 12 }, (_, idx) => ({
    id: 1000 + idx,
    name: `Regional Store Location Number ${idx + 1} Flagship`,
    address_line_1: `${100 + idx} Commerce Parkway Suite ${idx + 10}`,
    city: 'Austin',
    state: 'TX',
    postcode: '78701',
    country: 'US',
  }));
  const budgetOut = await executeScrapeCall({
    payload: {
      url: 'https://storerocket.io/api/user/vk8Po9mJbm/locations',
      maxChars: 900,
      discoverLlmsTxt: false,
    },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'r1',
            url: 'https://storerocket.io/api/user/vk8Po9mJbm/locations',
            finalUrl: 'https://storerocket.io/api/user/vk8Po9mJbm/locations',
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({ success: true, results: { locations: bigLocations } }),
          },
        ],
      }),
    }),
  });
  assert.equal(budgetOut.status, 200);
  const recOut = budgetOut.body.records as unknown[] | undefined;
  assert.ok(Array.isArray(recOut) && recOut.length < bigLocations.length, `Expected records[] trimmed under maxChars, got ${recOut?.length}`);
  assert.equal(budgetOut.body.truncated, true);

  // 4. M1A Caveat 1: index.ts rejects options.headers.Cookie on POST /fetch and POST /fetch/batch
  const { default: worker } = await import('../src/index.ts');
  const callerTok = 'owner-caller-token-0123456789abcdef';
  const dummyCtx = { waitUntil: () => {}, passThroughOnException: () => {} } as unknown as ExecutionContext;
  const fetchCookieRes = await worker.fetch(
    new Request('https://hub.example.com/fetch', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${callerTok}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        url: 'https://example.com',
        options: { headers: { Cookie: 'session=secret123' } },
      }),
    }),
    { CALLER_TOKEN: callerTok } as unknown as Parameters<typeof worker.fetch>[1],
    dummyCtx,
  );
  assert.equal(fetchCookieRes.status, 400);

  const batchCookieRes = await worker.fetch(
    new Request('https://hub.example.com/fetch/batch', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${callerTok}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        requests: [{ id: '1', url: 'https://example.com', options: { headers: { cookie: 'sid=xyz' } } }],
      }),
    }),
    { CALLER_TOKEN: callerTok } as unknown as Parameters<typeof worker.fetch>[1],
    dummyCtx,
  );
  assert.equal(batchCookieRes.status, 400);

  // 5. M1A Caveat 2: otel.ts redacts JSON-quoted and URL-encoded %3D secrets
  const jsonErr = sanitizeErrorMessageForSpan('payload={"apikey": "SECRET_JSON_1", "x-api-key": "SECRET_JSON_2"} url=https://ex.com/?apikey%3DSECRET_ENC_3');
  assert.ok(!jsonErr.includes('SECRET_JSON_1'), `Expected JSON apikey redacted in: ${jsonErr}`);
  assert.ok(!jsonErr.includes('SECRET_JSON_2'), `Expected JSON x-api-key redacted in: ${jsonErr}`);
  assert.ok(!jsonErr.includes('SECRET_ENC_3'), `Expected %3D apikey redacted in: ${jsonErr}`);

  const jsonAttrs = sanitizeSpanAttributes({
    msg: '"token":"SECRET_TOK_4" & access_token%3DSECRET_TOK_5',
  });
  assert.ok(!String(jsonAttrs.msg).includes('SECRET_TOK_4'));
  assert.ok(!String(jsonAttrs.msg).includes('SECRET_TOK_5'));

  // 6. M1A Caveat 3: search-index.ts does not set renderedVia='browser' for upgraded target_html Product JSON-LD under default renderMode='auto'
  const { executeExtractCall } = await import('../src/search-index.ts');
  const targetUrl = 'https://www.target.com/p/widget/-/A-12345678';
  const extOut = await executeExtractCall({
    payload: {
      urls: [targetUrl],
      renderMode: 'auto',
      noCache: true,
    },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'container',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'ext-1',
            url: targetUrl,
            finalUrl: targetUrl,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            body: '<!doctype html><html><head><title>Widget</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Target Widget","offers":{"@type":"Offer","price":"19.99","priceCurrency":"USD"}}</script></head><body><h1>Target Widget</h1></body></html>',
          },
        ],
      }),
    }),
  });
  assert.equal(extOut.status, 200);
  const items = (extOut.body as { results?: Array<{ url: string; renderedVia?: string }> }).results ?? [];
  assert.equal(items.length, 1);
  assert.notEqual(items[0].renderedVia, 'browser');
});

test('Wave 2A [M1C Iteration 2]: localized/nested error redirects, 180-word soft-404 title guard, and small maxChars + records budget sharing', async () => {
  resetIsolateBudgetForTests();
  const { isTrustedTwinRedirectUrl } = await import('../src/scrape.ts');
  const { classifyContentState } = await import('../src/waf.ts');

  // 1. Rule 3: localized/nested error redirects & ?error=1
  const origTwinUrl = 'https://site.example/api/items/123';
  for (const badFinal of [
    'https://site.example/en-us/error/',
    'https://site.example/error/404',
    'https://site.example/errors/not-found',
    'https://site.example/not-found/item',
    'https://site.example/404-page.html',
    'https://site.example/catalog?error=1',
  ]) {
    assert.equal(
      isTrustedTwinRedirectUrl('stockist', origTwinUrl, { finalUrl: badFinal }),
      false,
      `Expected redirect to ${badFinal} to be rejected`,
    );
    const cs = classifyContentState({
      status: 200,
      url: origTwinUrl,
      finalUrl: badFinal,
      markdown: 'Navigation header links and footer prose repeated '.repeat(35),
    });
    assert.equal(cs.state, 'soft_404', `Expected redirect to ${badFinal} to classify soft_404`);
  }

  // Non-redirected 180-word nav-chrome HTML with <title>404 Page Not Found</title> -> soft_404
  const nav180 = 'navlink '.repeat(180);
  const titleSoft404 = classifyContentState({
    status: 200,
    url: 'https://site.example/missing',
    finalUrl: 'https://site.example/missing',
    rawHtml: `<html><head><title>404 Page Not Found</title></head><body><nav>${nav180}</nav><h1>Page Not Found</h1></body></html>`,
    markdown: nav180,
  });
  assert.equal(titleSoft404.state, 'soft_404');

  // Technical article discussing HTTP 404 Not Found stays active
  const techWords = 'Detailed explanation of HTTP status codes and server error routing in Go. '.repeat(25);
  const techActive = classifyContentState({
    status: 200,
    url: 'https://docs.example/http-404',
    finalUrl: 'https://docs.example/http-404',
    rawHtml: `<html><head><title>How to Handle HTTP 404 Not Found Errors in Go</title></head><body><main><p>${techWords}</p></main></body></html>`,
    markdown: techWords,
  });
  assert.equal(techActive.state, 'active');

  // 2. Rule 6: maxChars < 500 is NOT clamped up to 500, and ['markdown', 'records'] shares budget
  const stockistUrl = 'https://stockist.co/api/v1/map_93wm75n3/locations/all';
  const bigLocations = Array.from({ length: 25 }, (_, i) => ({
    id: i + 1,
    name: `Metro Shop ${i + 1}`,
    address_line_1: `${100 + i} Oak Ave`,
    city: 'Denver',
    state: 'CO',
    postal_code: '80202',
  }));
  const runStockistScrape = (formats: string[], maxChars: number) =>
    executeScrapeCall({
      payload: { url: stockistUrl, formats, maxChars, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, rawReq) => {
        const req = (JSON.parse(rawReq) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'application/json', body: JSON.stringify(bigLocations) }],
          }),
        };
      },
    });

  // maxChars: 300 with ['markdown', 'records'] -> combined <= 300
  const r300Both = await runStockistScrape(['markdown', 'records'], 300);
  assert.equal(r300Both.status, 200);
  const md300 = String(r300Both.body.markdown ?? '');
  const recs300 = r300Both.body.records as unknown[] | undefined;
  assert.ok(md300.length + (recs300 ? JSON.stringify(recs300).length : 0) <= 300, `Expected combined <= 300, got md=${md300.length} recs=${JSON.stringify(recs300).length}`);

  // maxChars: 300 with ['records'] only -> JSON.stringify(records).length <= 300
  const r300RecsOnly = await runStockistScrape(['records'], 300);
  assert.equal(r300RecsOnly.status, 200);
  const recsOnly300 = r300RecsOnly.body.records as unknown[] | undefined;
  assert.ok(Array.isArray(recsOnly300) && recsOnly300.length >= 1 && JSON.stringify(recsOnly300).length <= 300);

  // maxChars: 50 with ['markdown', 'records'] -> combined <= 50
  const r50Both = await runStockistScrape(['markdown', 'records'], 50);
  assert.equal(r50Both.status, 200);
  const md50 = String(r50Both.body.markdown ?? '');
  const recs50 = r50Both.body.records as unknown[] | undefined;
  assert.ok(md50.length + (recs50 ? JSON.stringify(recs50).length : 0) <= 50, `Expected combined <= 50, got md=${md50.length} recs=${recs50 ? JSON.stringify(recs50).length : 0}`);

  // maxChars: 800 with ['markdown', 'records'] -> shares budget so records is non-empty AND combined <= 800
  const r800Both = await runStockistScrape(['markdown', 'records'], 800);
  assert.equal(r800Both.status, 200);
  const md800 = String(r800Both.body.markdown ?? '');
  const recs800 = r800Both.body.records as unknown[] | undefined;
  assert.ok(Array.isArray(recs800) && recs800.length >= 1, 'Expected non-empty records[] at maxChars: 800 when both markdown and records requested');
  assert.ok(md800.length + JSON.stringify(recs800).length <= 800);

  // Budget invariant holds even at small maxChars: 50 when 'records' is omitted
  const r50MdOnly = await runStockistScrape(['markdown'], 50);
  assert.equal(r50MdOnly.status, 200);
  const md50Only = String(r50MdOnly.body.markdown ?? '');
  const recs50Only = r50MdOnly.body.records as unknown[] | undefined;
  assert.ok(md50Only.length + (recs50Only ? JSON.stringify(recs50Only).length : 0) <= 50);
});

test('Wave 2A [M0 Remediation]: post-HTML companion page-key stale HTML cache bypass & Kasada/Turnstile 403/429 classification', async (t) => {
  resetIsolateBudgetForTests();
  const { classifyWafAndChallenge, classifyContentState } = await import('../src/waf.ts');

  // 1. Post-HTML companion page-key URL seeded in pages/fetches/artifacts/documents MUST bypass stale HTML cache & 304 revalidation
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-m0-rem-cache-'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  t.after(() => {
    metaDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  });

  const nowMs = 1_700_000_200_000;
  const companionPageUrl = 'https://shop.example.com/search?q=gravel';
  const companionHtml =
    '<!doctype html><html><head><title>Search Gravel</title>' +
    '<script id="page-key-config" type="application/json">{"provider":"algolia","endpoint":"https://shop.example.com/api/algolia","appId":"TESTAPP","apiKey":"public-search-key","indexName":"products"}</script>' +
    '</head><body><main><p>Stale HTML search shell without products.</p></main></body></html>';
  const normalUrl = 'https://docs.example.com/guide/getting-started';
  const normalHtml =
    '<!doctype html><html><head><title>Getting Started</title></head><body><main><h1>Getting Started</h1><p>Normal documentation page without companion twin.</p></main></body></html>';

  const seedPage = async (urlStr: string, host: string, htmlStr: string, idx: number) => {
    const rawHash = createHash('sha256').update(htmlStr).digest('hex');
    const gz = gzipSync(new TextEncoder().encode(htmlStr));
    const blobHash = createHash('sha256').update(gz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', blobHash), gz);
    await metaDb
      .prepare(
        'INSERT INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, verified_at, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
      )
      .bind(
        blobHash,
        rawHash,
        r2ArtifactKey('stored', blobHash),
        'stored',
        'gzip',
        gz.byteLength,
        Buffer.byteLength(htmlStr),
        'text/html',
        nowMs,
        nowMs,
        nowMs,
      )
      .run();
    await deriveMarkdownDocument({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: blobHash,
      contentSha256: rawHash,
      contentType: 'text/html; charset=utf-8',
      baseUrl: urlStr,
      preloadedBytes: new TextEncoder().encode(htmlStr),
      alreadyVerified: true,
      includeMarkdown: true,
    });
    await metaDb
      .prepare(
        'INSERT INTO pages (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, etag, last_modified, first_seen_at, last_fetched_at, last_changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
      )
      .bind(`pg-rem-${idx}`, urlStr, host, `fetch-rem-${idx}`, 200, 'ok', rawHash, `"etag-rem-${idx}"`, 'Mon, 01 Jan 2026', nowMs, nowMs, nowMs)
      .run();
    await metaDb
      .prepare(
        'INSERT INTO fetches (id, job_id, request_id, page_id, site_id, via, final_host, status, outcome, robots_decision, attempts, duration_ms, content_sha256, blob_sha256, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
      )
      .bind(`fetch-rem-${idx}`, `job-rem-${idx}`, `req-rem-${idx}`, `pg-rem-${idx}`, 's1', 'agent', host, 200, 'ok', 'allowed', 1, 5, rawHash, blobHash, nowMs)
      .run();
  };

  await seedPage(companionPageUrl, 'shop.example.com', companionHtml, 1);
  await seedPage(normalUrl, 'docs.example.com', normalHtml, 2);

  // Normal non-twin URL MUST still hit cache:r2-d1
  const normalHit = await executeScrapeCall({
    payload: { url: normalUrl, maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: async () => {
      throw new Error('Normal non-twin URL must hit cache:r2-d1 without fetching');
    },
  });
  assert.equal(normalHit.status, 200);
  assert.equal(normalHit.body.cached, true);
  assert.equal(normalHit.via, 'cache:r2-d1');

  // Post-HTML companion page-key URL MUST bypass stale HTML cache and 304 revalidation, fetch & resolve algolia companion
  const seenCompanionReqs: Array<{ url: string; ifNoneMatch?: string }> = [];
  const companionFetch = async (_t: 'auto' | 'agent' | 'container', rawBody: string) => {
    const parsed = JSON.parse(rawBody) as { requests: Array<{ id?: string; url: string; ifNoneMatch?: string }> };
    const results = parsed.requests.map((r) => {
      seenCompanionReqs.push({ url: r.url, ifNoneMatch: r.ifNoneMatch });
      if (r.url.includes('/api/algolia')) {
        return {
          id: r.id ?? '1',
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'ok',
          contentType: 'application/json',
          body: JSON.stringify({
            hits: [{ objectID: 'gravel-1', name: 'Gravel Bike Pro', price: 2499, url: 'https://shop.example.com/p/gravel-bike-pro' }],
            nbHits: 1,
          }),
        };
      }
      return {
        id: r.id ?? '1',
        url: r.url,
        finalUrl: r.url,
        status: 200,
        outcome: 'ok',
        contentType: 'text/html; charset=utf-8',
        body: companionHtml,
      };
    });
    return { status: 200, via: 'container', bodyText: JSON.stringify({ results }) };
  };

  const scrapeComp = await executeScrapeCall({
    payload: { url: companionPageUrl, maxAgeMs: 60_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: companionFetch,
  });
  assert.equal(scrapeComp.status, 200);
  assert.equal(scrapeComp.body.cached, false);
  assert.equal(scrapeComp.body.extractorId, 'algolia');
  assert.ok(seenCompanionReqs.some((r) => r.url.includes('/api/algolia')));
  assert.equal(seenCompanionReqs.some((r) => Boolean(r.ifNoneMatch)), false, 'Must not send If-None-Match for bypassed page-key companion');
  assert.match(String(scrapeComp.body.markdown ?? ''), /Gravel Bike Pro/);

  // executeExtractCall with allowPageKeyTwins=false hits cached HTML, while default ON bypasses stale HTML and resolves algolia
  const extractCompOff = await executeExtractCall({
    payload: { urls: [companionPageUrl], maxAgeMs: 60_000, allowPageKeyTwins: false },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: async () => {
      throw new Error('allowPageKeyTwins=false executeExtractCall must hit cached HTML');
    },
  });
  assert.equal(extractCompOff.status, 200);
  assert.equal((extractCompOff.body.results as Array<{ cached?: boolean }>)[0]?.cached, true);

  seenCompanionReqs.length = 0;
  const extractCompOn = await executeExtractCall({
    payload: { urls: [companionPageUrl], maxAgeMs: 60_000 },
    env: { ARTIFACTS: bucket, META: metaDb },
    now: nowMs + 1000,
    executeHubFetch: companionFetch,
  });
  assert.equal(extractCompOn.status, 200);
  const extCompRes = (extractCompOn.body.results as Array<{ cached?: boolean; chunks?: Array<{ text: string }> }>)[0];
  assert.equal(extCompRes?.cached, false);
  assert.ok(seenCompanionReqs.some((r) => r.url.includes('/api/algolia')));
  assert.match(extCompRes?.chunks?.map((c) => c.text).join('\n') ?? '', /Gravel Bike Pro/);

  // 2. Kasada 403/429 (without x-kpsdk-ct) & Cloudflare Turnstile 403 (without "403"/"forbidden") never classify active
  const kasada403Html = '<html><head><title>Costco Wholesale</title><script>window.KPSDK={};</script><script src="/149e9513/ips.js?KP_UIDz=xyz"></script></head><body></body></html>';
  const kasada429Html =
    '<html><head><title>Storefront</title><script>window.KPSDK={};</script><script src="/149e9513/ips.js?KP_UIDz=xyz"></script></head><body><p>' +
    'Please wait while your browser request is verified automatically. '.repeat(6) +
    '</p></body></html>';
  const cfTurnstile403Html =
    '<html><head><title>Just a moment...</title><script>window._cf_chl_opt={};</script><script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1"></script></head><body><div class="cf-turnstile"></div></body></html>';

  assert.equal(classifyWafAndChallenge({ status: 403, rawBody: kasada403Html })?.vendor, 'kasada');
  assert.equal(classifyWafAndChallenge({ status: 429, rawBody: kasada429Html })?.vendor, 'kasada');
  assert.equal(classifyContentState({ status: 403, rawHtml: kasada403Html, markdown: '' }).state, 'temporarily_unavailable');
  assert.equal(classifyContentState({ status: 403, rawHtml: cfTurnstile403Html, markdown: '' }).state, 'temporarily_unavailable');

  for (const [label, statusCode, htmlBody] of [
    ['kasada-403', 403, kasada403Html],
    ['kasada-429-45w', 429, kasada429Html],
    ['cf-turnstile-403', 403, cfTurnstile403Html],
  ] as const) {
    const out = await executeScrapeCall({
      payload: { url: 'https://www.costco.com/p/-/test-item/12345', discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, reqJson) => {
        const req0 = (JSON.parse(reqJson) as { requests: Array<{ id?: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req0.id ?? '1', url: req0.url, finalUrl: req0.url, status: statusCode, outcome: 'ok', contentType: 'text/html', body: htmlBody }],
          }),
        };
      },
    });
    assert.notEqual(out.body.contentState, 'active', `${label}: executeScrapeCall must NEVER return contentState: "active"`);
    assert.equal(out.status, 403, `${label}: expected challenge HTTP 403`);
    assert.equal(out.body.outcome, 'challenge', `${label}: expected outcome: "challenge"`);
  }
});
