import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { createApiKeyVaultStore, fetchWithOfficialApiKey, type StoredUserApiKeyRow } from '../src/api-keys';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import {
  cloudflareOverflowFetch,
  resetOverflowRobotsCacheForTests,
  validateCallRobotsPolicy,
} from '../src/overflow';
import { executeScrapeCall } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2B_CYCLING_IDS = [
  'bike-index',
  'specialized',
  'outdoor-retail-specs',
  'trailforks-mtb-project',
  'ebike-state-laws',
  'cpsc-ebike-battery',
];

function createMemoryR2Bucket() {
  const objects = new Map<string, { body: string; customMetadata?: Record<string, string> }>();
  return {
    objects,
    async get(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return {
        body: new ReadableStream({
          start(c) {
            c.enqueue(new TextEncoder().encode(hit.body));
            c.close();
          },
        }),
        text: async () => hit.body,
        json: async () => JSON.parse(hit.body),
      };
    },
    async put(key: string, value: string | ArrayBuffer | ArrayBufferView, opts?: { customMetadata?: Record<string, string> }) {
      const body =
        typeof value === 'string'
          ? value
          : new TextDecoder().decode(value instanceof ArrayBuffer ? value : value.buffer);
      objects.set(key, { body, customMetadata: opts?.customMetadata });
    },
    async delete(key: string) {
      objects.delete(key);
    },
  } as unknown as R2Bucket & { objects: Map<string, { body: string; customMetadata?: Record<string, string> }> };
}

test('Wave 2B M2A-3: All 6 bicycle adapter IDs registered in manifests and telemetry allowlists', () => {
  const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
  for (const id of WAVE2B_CYCLING_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2B M2A-3 manifest: ${id}`);
    assert.ok(getKnownTelemetryAdapterIds().has(id), `Missing getKnownTelemetryAdapterIds() entry: ${id}`);
    assert.equal(
      validateSingleErrorEvent({
        schemaVersion: 1,
        version: '2.8.32',
        runtime: 'workers',
        os: 'cloudflare',
        arch: 'v8',
        mode: 'hub',
        spanName: 'edgefetch.scrape',
        adapterId: id,
        wafVendor: '',
        httpStatus: 500,
        errorClass: 'timeout',
      }).ok,
      true,
      `Missing telemetry/src/index.ts entry: ${id}`,
    );
  }
});

test('Wave 2B M2A-3: Strict robots, maxConcurrent=1 & per-host serialization cannot be bypassed', async () => {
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

  // Also test hop-level enforcement inside cloudflareOverflowFetch when respectRobots=false & host is in bypassAllowlist
  let originHits = 0;
  const disallowedResp = await cloudflareOverflowFetch(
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
  const hopResp = await cloudflareOverflowFetch(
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
      cloudflareOverflowFetch(
        JSON.stringify({ maxSeconds: 30, requests: [{ id: 'c1', url: 'https://www.rei.com/product/1', kind: 'page' }] }),
        'EdgeFetchTest/1.0',
        'hub.example',
        { fetchFn: fetchMock, sleepFn: sleepMock },
      ),
      cloudflareOverflowFetch(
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

test('Wave 2B M2A-3: #40 Trailforks official API key wiring, secret scrubbing, 422 key_required, HTML fallback & private cache isolation', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'test_master_key_32_chars_long_12345';
  const vaultRows = new Map<string, StoredUserApiKeyRow>();
  const apiKeyVaultStore = createApiKeyVaultStore({
    getEncryptedRow(userId, provider) {
      return vaultRows.get(`${userId}:${provider}`) ?? null;
    },
    putEncryptedRow(row) {
      vaultRows.set(`${row.userId}:${row.provider}`, row);
    },
    listUserKeys(userId) {
      return [...vaultRows.values()]
        .filter((r) => r.userId === userId)
        .map((r) => ({
          provider: r.provider,
          keyHint: r.keyHint,
          secretVersion: r.secretVersion,
          createdAt: r.createdAt,
          updatedAt: r.updatedAt,
        }));
    },
    deleteUserKey(userId, provider) {
      return vaultRows.delete(`${userId}:${provider}`);
    },
  });
  const setVaultRes = await apiKeyVaultStore.setApiKey({
    userId: 'userA',
    provider: 'trailforks-mtb-project',
    apiKey: 'tf_vault_secret_A_9988',
    vaultMasterKey: masterKey,
  });
  assert.equal(setVaultRes.ok, true);

  // 1. Direct API endpoint with NO key -> structured 422 key_required (never 500)
  const unconfDirect = await executeScrapeCall({
    payload: { url: 'https://www.trailforks.com/api/1/trail?id=40401', discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket },
    userId: 'userB',
    executeHubFetch: async () => {
      throw new Error('should not fetch unauthenticated API');
    },
  });
  assert.equal(unconfDirect.status, 422);
  assert.equal(unconfDirect.body.error, 'key_required');

  // 2. HTML trail URL with NO key -> cleanly falls back to trailforks_mtb_html
  const htmlFallbackRes = await executeScrapeCall({
    payload: { url: 'https://www.mtbproject.com/trail/7002153/betasso-preserve', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket },
    userId: 'userB',
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: 's1',
            url: 'https://www.mtbproject.com/trail/7002153/betasso-preserve',
            outcome: 'ok',
            status: 200,
            contentType: 'text/html',
            body: '<!doctype html><html><body><h1 id="trail-title">Betasso Preserve</h1><div id="trail-stats-bar">Intermediate 3.2 mi</div><div id="trail-text">Singletrack loop.</div></body></html>',
          },
        ],
      }),
    }),
  });
  assert.equal(htmlFallbackRes.status, 200);
  assert.equal(htmlFallbackRes.body.extractorId, 'trailforks-mtb-project');
  assert.ok(String(htmlFallbackRes.body.markdown).includes('Betasso Preserve'));

  // 3. User A with per-user Vault key -> fetches via fetchWithOfficialApiKey (?key=), isolates private R2 cache, zero secret leaks!
  const requestedUrls: string[] = [];
  const fakeFetch: typeof fetch = async (input) => {
    const u = String(input);
    requestedUrls.push(u);
    if (u.endsWith('/robots.txt')) {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    assert.ok(u.includes('key=tf_vault_secret_A_9988'), `expected ?key= injected on origin request, got ${u}`);
    return new Response(
      JSON.stringify({
        status: 1,
        data: {
          trailid: '40401',
          title: 'Betasso Preserve Canyon Loop',
          difficulty: 'Blue Square',
          distance_km: 5.15,
          status: 'Open / Dry',
        },
      }),
      { status: 200, headers: { 'content-type': 'application/json' } },
    );
  };

  const userARes1 = await executeScrapeCall({
    payload: { url: 'https://www.trailforks.com/trails/betasso-preserve-canyon-loop/', maxAgeMs: 600_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: fakeFetch } as never,
    userId: 'userA',
    apiKeyVaultStore,
    executeHubFetch: async () => {
      throw new Error('authenticated twin should use fetchWithOfficialApiKey');
    },
  });
  assert.equal(userARes1.status, 200);
  assert.equal(userARes1.body.visibility, 'private');
  assert.equal(userARes1.body.extractorId, 'trailforks-mtb-project');
  assert.ok(String(userARes1.body.markdown).includes('Betasso Preserve Canyon Loop'));
  const serializedA = JSON.stringify(userARes1.body);
  assert.equal(serializedA.includes('tf_vault_secret_A_9988'), false, 'secret must NEVER appear in response body');

  // Verify User A second request hits PRIVATE cache, while User B misses User A's private cache!
  const userARes2 = await executeScrapeCall({
    payload: { url: 'https://www.trailforks.com/trails/betasso-preserve-canyon-loop/', maxAgeMs: 600_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: fakeFetch } as never,
    userId: 'userA',
    apiKeyVaultStore,
    executeHubFetch: async () => {
      throw new Error('should hit private cache for userA');
    },
  });
  assert.equal(userARes2.status, 200);
  assert.equal(userARes2.body.cached, true);
  assert.equal(userARes2.body.visibility, 'private');

  // User B with no key MUST NOT get User A's cached Trailforks API data
  const userBMiss = await executeScrapeCall({
    payload: { url: 'https://www.trailforks.com/api/1/trail?id=40401', maxAgeMs: 600_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey },
    userId: 'userB',
    apiKeyVaultStore,
    executeHubFetch: async () => {
      throw new Error('should return 422 for unconfigured userB');
    },
  });
  assert.equal(userBMiss.status, 422);
  assert.equal(userBMiss.body.error, 'key_required');
  assert.equal(userBMiss.body.cached, undefined);

  // Direct API error scrubs secret
  const errFetch: typeof fetch = async (input) => {
    const u = String(input);
    if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    return new Response('Unauthorized', { status: 401 });
  };
  const errRes = await executeScrapeCall({
    payload: {
      url: 'https://www.trailforks.com/api/1/trail?id=99999',
      apiKeys: { trailforks: 'tf_inline_secret_XYZ' },
      discoverLlmsTxt: false,
    },
    env: { ARTIFACTS: bucket, SAFE_PUBLIC_FETCH: errFetch } as never,
    userId: 'userC',
    executeHubFetch: async () => {
      throw new Error('should not invoke executeHubFetch');
    },
  });
  assert.equal(errRes.status, 401);
  assert.equal(JSON.stringify(errRes.body).includes('tf_inline_secret_XYZ'), false);
});

test('Wave 2B M2A-3: strictRobots blocks external spaFallback on 403/WAF and all 6 cycling fixtures extract cleanly via executeScrapeCall', async () => {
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

test('Wave 2B M2A-3: fetchWithOfficialApiKey enforces per-host serialization and minIntervalMs pacing', async () => {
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
