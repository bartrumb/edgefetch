// robots.txt, crawl delays, User-Agents and cache limits that an adapter sets and a caller cannot turn off.

import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import {
  clampMaxAgeMsByPolicy,
  resolveAdapterPolicyById,
  resolveAdapterPolicyForUrl,
  resolveUserAgentProfile,
} from '../src/adapter-policy';
import { fetchWithOfficialApiKey } from '../src/api-keys';
import { executeCatalogCall } from '../src/catalog';
import { classifyDetectOnly } from '../src/detect-only';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { handleMcpRequest, MCP_TOOL_SCHEMAS } from '../src/mcp';
import { validateCallRobotsPolicy } from '../src/overflow';
import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { buildSessionCookieRejectedBody, findCallerCookieRejection } from '../src/storage';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import meta0001 from '../migrations/meta/0001_tracking.sql';
import search0001 from '../migrations/search/0001_fts.sql';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { fakeNodeFetch, resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import hubWorker from './helpers/worker-with-node';
import { postExtractHtml } from './post-fetch-wasm';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import { USER_AGENT_PROFILES } from './support/adapter-policy';
import { createMemoryOAuthStore } from './support/oauth';

test('sites that were once refused up front are fetched', async () => {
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

test('User-Agent, pacing, the 24 hour Yelp limit and refused cookies', async (t) => {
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

  await fakeNodeFetch(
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

test('strict robots rules, one request at a time and the crawl delay cannot be bypassed', async () => {
  resetOverflowRobotsCacheForTests();

  const reiPol = resolveAdapterPolicyForUrl('https://www.rei.com/product/230456/co-op');
  assert.equal(reiPol.minIntervalMs, 5000);
  assert.equal(reiPol.maxConcurrent, 1);
  assert.equal(reiPol.strictRobots, true);

  const mtbPol = resolveAdapterPolicyForUrl('https://www.mtbproject.com/trail/7002153');
  assert.equal(mtbPol.minIntervalMs, 60000);
  assert.equal(mtbPol.maxConcurrent, 1);
  assert.equal(mtbPol.strictRobots, true);

  // ROBOTS_BYPASS_HOSTS allowlist MUST NOT bypass strictRobots hosts
  const bypassRes = validateCallRobotsPolicy(
    JSON.stringify({
      options: { respectRobots: false },
      requests: [{ id: 'r1', url: 'https://www.rei.com/product/230456/co-op', kind: 'page' }],
    }),
    ['rei.com', 'www.rei.com'],
  );
  assert.equal(bypassRes.ok, false);
  if (!bypassRes.ok) {
    assert.equal(bypassRes.error, 'robots_required');
  }

  // Also test hop-level enforcement inside fakeNodeFetch when respectRobots=false & host is in bypassAllowlist
  let originHits = 0;
  const disallowedResp = await fakeNodeFetch(
    JSON.stringify({
      maxSeconds: 5,
      options: { respectRobots: false },
      requests: [{ id: 'r-disallowed', url: 'https://www.rei.com/checkout/cart', kind: 'page' }],
    }),
    'EdgeFetchTest/1.0',
    'hub.example',
    {
      bypassAllowlist: ['rei.com', 'www.rei.com'],
      fetchFn: async (u) => {
        const urlStr = String(u);
        if (urlStr.endsWith('/robots.txt')) {
          return new Response('User-agent: *\nDisallow: /checkout/\n', { status: 200 });
        }
        originHits++;
        return new Response('<html><body>Secret</body></html>', { status: 200 });
      },
    },
  );
  assert.equal(disallowedResp.status, 400, 'strictRobots host must reject respectRobots=false even when in bypassAllowlist');
  const disallowedJson = (await disallowedResp.json()) as { error?: string };
  assert.equal(disallowedJson.error, 'robots_required');
  assert.equal(originHits, 0);

  // Redirect hop onto a strictRobots host must STILL enforce robots.txt even if caller passed respectRobots=false for an allowlisted hop-0 host
  const hopResp = await fakeNodeFetch(
    JSON.stringify({
      maxSeconds: 5,
      options: { respectRobots: false },
      requests: [{ id: 'r-hop', url: 'https://allowed.example/go', kind: 'page' }],
    }),
    'EdgeFetchTest/1.0',
    'hub.example',
    {
      bypassAllowlist: ['allowed.example', 'rei.com', 'www.rei.com'],
      fetchFn: async (u) => {
        const urlStr = String(u);
        if (urlStr === 'https://allowed.example/go') {
          return new Response('', { status: 302, headers: { location: 'https://www.rei.com/checkout/cart' } });
        }
        if (urlStr === 'https://www.rei.com/robots.txt') {
          return new Response('User-agent: *\nDisallow: /checkout/\n', { status: 200 });
        }
        originHits++;
        return new Response('<html><body>Secret</body></html>', { status: 200 });
      },
    },
  );
  assert.equal(hopResp.status, 200);
  const hopJson = (await hopResp.json()) as { results?: Array<{ outcome?: string }> };
  assert.equal(hopJson.results?.[0]?.outcome, 'skip');
  assert.equal(originHits, 0, 'enforceRobotsOnHop must enforce robots.txt on redirect hop to strictRobots host');

  // Verify maxConcurrent=1 + per-host interval lock prevents two concurrent calls from overlapping or racing past minIntervalMs
  resetOverflowRobotsCacheForTests();
  let activeInFlight = 0;
  let maxObservedInFlight = 0;
  const fetchStarts: number[] = [];
  const sleepDurations: number[] = [];
  let fakeClockOffsetMs = 0;
  const realDateNow = Date.now;
  // Fully fake clock: real event-loop time must not leak into the pacing math,
  // or slow runners shave the computed sleep below the asserted floor.
  const fakeClockBaseMs = realDateNow();
  Date.now = () => fakeClockBaseMs + fakeClockOffsetMs;
  try {
    const fetchMock: typeof fetch = async (u) => {
      const s = String(u);
      if (s.endsWith('/robots.txt')) {
        return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      }
      activeInFlight++;
      maxObservedInFlight = Math.max(maxObservedInFlight, activeInFlight);
      fetchStarts.push(Date.now());
      await new Promise((r) => setTimeout(r, 15));
      fakeClockOffsetMs += 15;
      activeInFlight--;
      return new Response('<html><head><title>OK</title></head><body><h1>Product</h1></body></html>', {
        status: 200,
        headers: { 'content-type': 'text/html' },
      });
    };
    const sleepMock = async (ms: number) => {
      sleepDurations.push(ms);
      fakeClockOffsetMs += ms;
    };

    const [r1, r2] = await Promise.all([
      fakeNodeFetch(
        JSON.stringify({ maxSeconds: 30, requests: [{ id: 'c1', url: 'https://www.rei.com/product/1', kind: 'page' }] }),
        'EdgeFetchTest/1.0',
        'hub.example',
        { fetchFn: fetchMock, sleepFn: sleepMock },
      ),
      fakeNodeFetch(
        JSON.stringify({ maxSeconds: 30, requests: [{ id: 'c2', url: 'https://www.rei.com/product/2', kind: 'page' }] }),
        'EdgeFetchTest/1.0',
        'hub.example',
        { fetchFn: fetchMock, sleepFn: sleepMock },
      ),
    ]);
    assert.equal(r1.status, 200);
    assert.equal(r2.status, 200);
    assert.equal(maxObservedInFlight, 1, 'maxConcurrent=1 host lock must serialize concurrent fetches');
    assert.equal(fetchStarts.length, 2);
    assert.ok(fetchStarts[1]! - fetchStarts[0]! >= 5000, 'second concurrent fetch must wait full 5000ms policy interval');
    assert.ok(sleepDurations.some((d) => d >= 4900), `expected >= 4900ms pacing sleep, got ${JSON.stringify(sleepDurations)}`);
  } finally {
    Date.now = realDateNow;
  }
});

test('strict robots rules stop the external fallback for a blocked page', async () => {
  resetIsolateBudgetForTests();

  // Strict-robots host 403 must NOT trigger Firecrawl/Crawl4AI spaFallback
  let spaFallbackCalled = false;
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async () => {
    spaFallbackCalled = true;
    return new Response('{}', { status: 200 });
  }) as typeof fetch;
  try {
    const blockedRei = await executeScrapeCall({
      payload: { url: 'https://www.rei.com/product/230456/co-op', spaFallback: 'auto', discoverLlmsTxt: false },
      env: { FIRECRAWL_API_KEY: 'fc-dummy' } as never,
      executeHubFetch: async () => ({
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: '1', url: 'https://www.rei.com/product/230456/co-op', outcome: 'blocked', status: 403, problem: 'HTTP 403 WAF' }],
        }),
      }),
    });
    assert.equal(blockedRei.status, 422);
    assert.equal(spaFallbackCalled, false, 'strictRobots host must NEVER auto-trigger spaFallback on 403');
  } finally {
    globalThis.fetch = originalFetch;
  }

  // Check Specialized zero-JSON-LD PDP & BikeLeague empty #lab-state-content negative guard
  const specFx = JSON.parse(readFileSync(resolveAdapterFixturePath('specialized'), 'utf8'));
  const specRes = await executeScrapeCall({
    payload: { url: specFx.inputUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 's', url: specFx.inputUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: specFx.mockPayload }],
      }),
    }),
  });
  assert.equal(specRes.status, 200);
  assert.equal(specRes.body.extractorId, 'specialized');
  assert.ok(String(specRes.body.markdown).includes('13999.99 USD'));
  assert.ok(String(specRes.body.markdown).includes('FACT 12r Carbon'));
  assert.equal(String(specRes.body.markdown).includes('**Availability**: 44'), false);

  // #42 cpsc-ebike-battery must NEVER hijack third-party domains or unrelated ul.com corporate pages
  const ulBatterySample =
    '<!doctype html><html><head><title>E-Bikes Certification UL 2849</title></head><body><main><article><h1>E-Bikes Certification UL 2849</h1><p>ANSI/CAN/UL 2849 tests e-bike battery and electrical drive train systems.</p></article></main></body></html>';
  const offDomainRes = postExtractHtml(
    ulBatterySample,
    'https://example.com/blog/ebike-safety-2026',
    '',
  );
  assert.notEqual(offDomainRes?.extractorId, 'cpsc-ebike-battery');

  const ulLeadershipRes = postExtractHtml(
    '<!doctype html><html><head><title>Our Leadership | UL Solutions</title><meta name="description" content="Executive leadership team."></head><body><main><h1>Our Leadership</h1><p>Our executive leadership team oversees safety science globally.</p></main></body></html>',
    'https://www.ul.com/about/leadership',
    '',
  );
  assert.equal(ulLeadershipRes, null);

  const ulPositiveRes = postExtractHtml(
    ulBatterySample,
    'https://www.ul.com/services/e-bikes-certificationevaluating-and-testing-ul-2849',
    '',
  );
  assert.equal(ulPositiveRes?.extractorId, 'cpsc-ebike-battery');

  const emptyBikeLeague = await executeScrapeCall({
    payload: { url: 'https://bikeleague.org/bike-laws/state-bike-laws/?state=Invalid', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'bl',
            url: 'https://bikeleague.org/bike-laws/state-bike-laws/?state=Invalid',
            outcome: 'ok',
            status: 200,
            contentType: 'text/html',
            body: '<!doctype html><html><head><title>State Bike Laws</title></head><body><main><div id="lab-state-content"></div></main></body></html>',
          },
        ],
      }),
    }),
  });
  assert.notEqual(emptyBikeLeague.body.extractorId, 'ebike-state-laws', 'empty #lab-state-content must be rejected');

  // Verify BikeIndex twin resolution & Trailforks non-cross-domain safety
  assert.equal(resolveSiteExtractorTwin('https://bikeindex.org/bikes/3550041')?.id, 'bike-index');
  assert.equal(resolveSiteExtractorTwin('https://www.mtbproject.com/data/trails/1'), null);
});

test('keyed requests to one host run one at a time, with the crawl delay between them', async () => {
  resetOverflowRobotsCacheForTests();
  let activeInFlight = 0;
  let maxObservedInFlight = 0;
  const fetchStarts: number[] = [];
  const sleepDurations: number[] = [];
  let fakeClockOffsetMs = 0;
  const realDateNow = Date.now;
  // Fully fake clock: real event-loop time must not leak into the pacing math,
  // or slow runners shave the computed sleep below the asserted floor.
  const fakeClockBaseMs = realDateNow();
  Date.now = () => fakeClockBaseMs + fakeClockOffsetMs;
  try {
    const fetchMock: typeof fetch = async (input) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) {
        return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      }
      activeInFlight++;
      maxObservedInFlight = Math.max(maxObservedInFlight, activeInFlight);
      fetchStarts.push(Date.now());
      await new Promise((r) => setTimeout(r, 15));
      fakeClockOffsetMs += 15;
      activeInFlight--;
      return new Response(JSON.stringify({ status: 1, data: { trailid: '1', title: 'Test Trail' } }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      });
    };
    const sleepMock = async (ms: number) => {
      sleepDurations.push(ms);
      fakeClockOffsetMs += ms;
    };

    const [a, b] = await Promise.all([
      fetchWithOfficialApiKey({
        url: 'https://www.trailforks.com/api/1/trail?id=1',
        apiKey: 'tf_key_1',
        injection: { kind: 'query', name: 'key' },
        fetchFn: fetchMock,
        sleepFn: sleepMock,
      }),
      fetchWithOfficialApiKey({
        url: 'https://www.trailforks.com/api/1/trail?id=2',
        apiKey: 'tf_key_2',
        injection: { kind: 'query', name: 'key' },
        fetchFn: fetchMock,
        sleepFn: sleepMock,
      }),
    ]);

    assert.equal(a.ok, true);
    assert.equal(b.ok, true);
    assert.equal(maxObservedInFlight, 1, 'concurrent fetchWithOfficialApiKey calls to same host must serialize');
    assert.equal(fetchStarts.length, 2);
    assert.ok(fetchStarts[1]! - fetchStarts[0]! >= 1000, 'second call must respect trailforks.com minIntervalMs=1000');
    assert.ok(sleepDurations.some((d) => d >= 900), `expected >= 900ms pacing sleep, got ${JSON.stringify(sleepDurations)}`);
  } finally {
    Date.now = realDateNow;
    resetOverflowRobotsCacheForTests();
  }
});
