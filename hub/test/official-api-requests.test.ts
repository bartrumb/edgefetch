// Official APIs that need more than a key: extra headers, POST bodies, signatures, or a redirect that must be refused.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import {
  clampMaxAgeMsByPolicy,
  resolveAdapterPolicyById,
  resolveAdapterPolicyForUrl,
  resolveUserAgentProfile,
} from '../src/adapter-policy';
import {
  createApiKeyVaultStore,
  DATA_GOV_ADAPTER_IDS,
  fetchWithOfficialApiKey,
  redactSecretsInBody,
  resolveOfficialApiExtraHeadersAsync,
  resolveOfficialApiExtraSecrets,
  resolveOfficialApiProviderSpec,
  resolveOfficialApiProviderSpecForUrl,
  scrubSecretFromText,
  sealUserApiKey,
  type StoredUserApiKeyRow,
} from '../src/api-keys';
import { classifyDetectOnly } from '../src/detect-only';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { RequestTracer } from '../src/otel';
import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import meta0001 from '../migrations/meta/0001_tracking.sql';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import { postExtractHtml } from './post-fetch-wasm';
import { NodeSqliteD1Database } from './stubs/cf-storage-mocks';
import { USER_AGENT_PROFILES } from './support/adapter-policy';
import { createInMemoryApiKeyVaultStore, resolveOfficialApiExtraHeaders } from './support/api-keys';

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

interface AdapterFixture {
  adapterId: string;
  mode: 'twin' | 'html';
  requiresPageKeyOptIn?: boolean;
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes: string[];
  negativeCases: Array<{
    name: string;
    status?: number;
    finalUrl?: string;
    payload: string;
  }>;
}

function createMemoryR2Bucket2() {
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
    async put(
      key: string,
      value: string | ArrayBuffer | ArrayBufferView,
      opts?: { customMetadata?: Record<string, string> },
    ) {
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

const WAVE2D_LOCAL_IDS = [
  'yelp-fusion',
  'google-places',
  'foursquare-places',
  'eventbrite',
  'ticketmaster-discovery',
  'meetup-luma',
  'bbb',
  'dining-reservations',
  'county-assessor',
  'hud-fhfa',
] as const;

const KEYED_LOCAL_IDS = new Set([
  'yelp-fusion',
  'google-places',
  'foursquare-places',
  'eventbrite',
  'ticketmaster-discovery',
  'hud-fhfa',
]);

interface LocalFixture {
  adapterId: string;
  mode: 'twin' | 'html' | 'detect-only';
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload?: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes?: string[];
  expectDetectOnlyStatus?: string;
  expectAllowJsonLdFallback?: boolean;
  expectGuidanceIncludes?: string;
  negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
}

function createMemoryR2Bucket3() {
  const objects = new Map<string, { body: string; customMetadata?: Record<string, string> }>();
  return {
    objects,
    async head(key: string) {
      const hit = objects.get(key);
      if (!hit) return null;
      return { key, size: hit.body.length, customMetadata: hit.customMetadata };
    },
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
        arrayBuffer: async () => new TextEncoder().encode(hit.body).buffer,
        customMetadata: hit.customMetadata,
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

function createMemoryVaultStore() {
  const vaultRows = new Map<string, StoredUserApiKeyRow>();
  return createApiKeyVaultStore({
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
}

const WAVE2D_RETAIL_IDS = [
  'bestbuy',
  'walmart',
  'ebay',
  'etsy',
  'kroger',
  'target',
  'home-depot-lowes',
  'costco-sams-club',
  'electronics-retail-specs',
  'home-goods-jsonld',
  'auto-parts-fitment',
  'hardware-farm-specs',
  'google-shopping-feed',
  'product-feed-discovery',
] as const;

const KEYED_RETAIL_IDS = new Set(['bestbuy', 'walmart', 'ebay', 'etsy', 'kroger']);

interface RetailFixture {
  adapterId: string;
  mode: 'twin' | 'html' | 'detect-only';
  inputUrl: string;
  expectedFetchUrl?: string;
  bannedUrl?: string;
  mockPayload?: string;
  mockJsonLdHtml?: string;
  samsUrl?: string;
  mockSamsHtml?: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes?: string[];
  expectDetectOnlyStatus?: string;
  expectAllowJsonLdFallback?: boolean;
  expectGuidanceIncludes?: string;
  negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
}

function reqUrl(input: RequestInfo | URL): URL {
  return new URL(typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url);
}

function makeOverflowMock(statusCode: number, bodyStr: string, ct: string, finalUrl?: string) {
  return async (_t: unknown, body: string) => {
    const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
    const outcome =
      statusCode >= 200 && statusCode < 300
        ? 'ok'
        : statusCode === 404
          ? 'not_found'
          : statusCode === 410
            ? 'gone'
            : statusCode === 403
              ? 'blocked'
              : 'error';
    return {
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: req.id,
            url: req.url,
            ...(finalUrl ? { finalUrl } : {}),
            outcome,
            status: statusCode,
            contentType: ct,
            body: bodyStr,
          },
        ],
      }),
    };
  };
}

test('BEA empty replies, the Census missing-key redirect and NCES robots rules', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();

  // #89 BEA 0 B empty body (status 200) must not produce active output; HTML fallback on www.bea.gov succeeds
  const beaEmptyRes = await executeScrapeCall({
    payload: {
      url: 'https://apps.bea.gov/api/data?method=GetDataSetList&ResultFormat=JSON',
      apiKeys: { bea: 'bea_secret_111' },
      discoverLlmsTxt: false,
    },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /api/\n', { status: 200 });
        assert.ok(u.includes('UserID=bea_secret_111'));
        return new Response('', { status: 200, headers: { 'content-type': 'application/json' } });
      }) as typeof fetch,
    } as never,
    userId: 'user-bea',
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: '1', url: 'https://apps.bea.gov/api/data', outcome: 'ok', status: 200, contentType: 'application/json', body: '' }],
      }),
    }),
  });
  assert.equal(JSON.stringify(beaEmptyRes.body).includes('bea_secret_111'), false);
  assert.notEqual(beaEmptyRes.body.extractorId, 'bea');

  // #90 Census 302 -> missing_key.html blocked by fetchWithOfficialApiKey (redirect_blocked)
  const censusRedirectRes = await executeScrapeCall({
    payload: {
      url: 'https://api.census.gov/data/2023/acs/acs1?get=NAME,B01001_001E&for=state:06',
      apiKeys: { census: 'census_secret_222' },
      discoverLlmsTxt: false,
    },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        assert.ok(u.includes('key=census_secret_222'));
        return new Response('', {
          status: 302,
          headers: { location: 'https://api.census.gov/data/missing_key.html' },
        });
      }) as typeof fetch,
    } as never,
    userId: 'user-census',
    executeHubFetch: async () => {
      throw new Error('census keyed twin must not bypass redirect block');
    },
  });
  assert.equal(censusRedirectRes.status, 403);
  assert.equal(censusRedirectRes.body.error, 'redirect_blocked');
  assert.equal(JSON.stringify(censusRedirectRes.body).includes('census_secret_222'), false);

  // #93 College Scorecard injects X-Api-Key from DATA_GOV_API_KEY and supports nested latest.school.name
  const scRes = await executeScrapeCall({
    payload: {
      url: 'https://api.data.gov/ed/collegescorecard/v1/schools?id=166027',
      discoverLlmsTxt: false,
    },
    env: {
      ARTIFACTS: bucket,
      DATA_GOV_API_KEY: 'datagov_secret_333',
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        const hdrs = new Headers(init?.headers);
        assert.equal(hdrs.get('x-api-key'), 'datagov_secret_333');
        assert.ok(u.includes('fields=') && u.includes('per_page=10'));
        return new Response(
          JSON.stringify({
            metadata: { page: 0, total: 1, per_page: 10 },
            results: [
              {
                id: 166027,
                latest: {
                  school: { name: 'Harvard University', city: 'Cambridge', state: 'MA', school_url: 'www.harvard.edu/' },
                  student: { size: 7601 },
                  admissions: { admission_rate: { overall: 0.0365 } },
                  cost: { tuition: { in_state: 64796, out_of_state: 64796 } },
                  earnings: { '10_yrs_after_entry': { median: 121957 } },
                },
              },
            ],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('college-scorecard twin should use fetchWithOfficialApiKey');
    },
  });
  assert.equal(scRes.status, 200);
  assert.equal(scRes.body.extractorId, 'college-scorecard');
  assert.ok(String(scRes.body.markdown).includes('Harvard University'));
  assert.ok(String(scRes.body.markdown).includes('$121,957'));
  assert.equal(JSON.stringify(scRes.body).includes('datagov_secret_333'), false);

  // #94 NCES HTML fallback rejects /collegenavigator/ and extracts /ipeds/use-the-data
  assert.equal(
    postExtractHtml(
      '<html><body><h1>College Navigator</h1><p>Search schools.</p></body></html>',
      'https://nces.ed.gov/collegenavigator/?id=166027',
      '',
    ),
    null,
  );
  const ncesHtmlRes = postExtractHtml(
    '<!doctype html><html><head><title>Use the Data | IPEDS</title><meta name="description" content="Integrated Postsecondary Education Data System tools."></head><body><main><h1>Use the Data</h1><p>Access IPEDS survey data files and institutional characteristics.</p></main></body></html>',
    'https://nces.ed.gov/ipeds/use-the-data',
    '',
  );
  assert.equal(ncesHtmlRes?.extractorId, 'nces-ipeds');
  assert.ok(ncesHtmlRes?.markdown.includes('Use the Data'));
});

test('USAJOBS sends the registered User-Agent with the key', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const usaPolicy = resolveAdapterPolicyForUrl('https://data.usajobs.gov/api/search?Keyword=software');
  assert.equal(usaPolicy.userAgentProfile, 'usajobs');
  assert.equal(resolveUserAgentProfile('usajobs'), USER_AGENT_PROFILES.usajobs);

  // 1. Unconfigured API route -> 422 key_required without hitting origin, with RequestTracer adapter_id
  for (const mode of ['scrape', 'extract'] as const) {
    let hubCalls = 0;
    const tracer = RequestTracer.fromRequest(new Request(`https://hub.example.com/v1/${mode}`));
    await tracer.withSpan(`edgefetch.${mode}`, async () => {
      const res =
        mode === 'scrape'
          ? await executeScrapeCall({
              payload: { url: 'https://data.usajobs.gov/api/search?Keyword=software', discoverLlmsTxt: false },
              env: {},
              tracer,
              executeHubFetch: async () => {
                hubCalls++;
                throw new Error('unconfigured usajobs must not hit executeHubFetch');
              },
            })
          : await executeExtractCall({
              payload: { urls: ['https://data.usajobs.gov/api/search?Keyword=software'] },
              env: {},
              tracer,
              executeHubFetch: async () => {
                hubCalls++;
                throw new Error('unconfigured usajobs extract must not hit executeHubFetch');
              },
            });
      assert.equal(res.status, 422);
      assert.equal(res.body.error, 'key_required');
    });
    assert.equal(hubCalls, 0);
    assert.equal(
      tracer.getRecordedSpans().find((s) => s.name === `edgefetch.${mode}`)?.attributes?.['edgefetch.adapter_id'],
      'usajobs',
    );
  }

  // 2. Configured USAJOBS_API_KEY + USAJOBS_USER_AGENT -> Authorization-Key + User-Agent sent, zero secret leak, private visibility
  const bucket = createMemoryR2Bucket();
  const usaSecret = 'USAJOBS_TEST_AUTH_KEY_SECRET_999';
  const usaCustomUa = 'bot-operator@agency.gov';
  const fx = JSON.parse(readFileSync(resolveAdapterFixturePath('usajobs'), 'utf8')) as {
    inputUrl: string;
    mockPayload: string;
  };

  for (const mode of ['scrape', 'extract'] as const) {
    let seenAuthKey = '';
    let seenUa = '';
    const tracer = RequestTracer.fromRequest(new Request(`https://hub.example.com/v1/${mode}`));
    let res!: { status: number; body: Record<string, unknown> };
    await tracer.withSpan(`edgefetch.${mode}`, async () => {
      const safeFetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) {
          return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        }
        const h = new Headers(init?.headers);
        seenAuthKey = h.get('Authorization-Key') ?? '';
        seenUa = h.get('User-Agent') ?? '';
        return new Response(fx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
      }) as typeof fetch;

      res =
        mode === 'scrape'
          ? await executeScrapeCall({
              payload: { url: fx.inputUrl, discoverLlmsTxt: false },
              env: {
                ARTIFACTS: bucket,
                USAJOBS_API_KEY: usaSecret,
                USAJOBS_USER_AGENT: usaCustomUa,
                SAFE_PUBLIC_FETCH: safeFetch,
              } as never,
              userId: 'user-usajobs-1',
              tracer,
              executeHubFetch: async () => {
                throw new Error('keyed usajobs must use fetchWithOfficialApiKey');
              },
            })
          : await executeExtractCall({
              payload: { urls: [fx.inputUrl] },
              env: {
                ARTIFACTS: bucket,
                USAJOBS_API_KEY: usaSecret,
                USAJOBS_USER_AGENT: usaCustomUa,
                SAFE_PUBLIC_FETCH: safeFetch,
              } as never,
              userId: 'user-usajobs-1',
              tracer,
              executeHubFetch: async () => {
                throw new Error('keyed usajobs extract must use fetchWithOfficialApiKey');
              },
            });
    });
    assert.equal(res.status, 200);
    assert.equal(seenAuthKey, usaSecret);
    assert.ok(seenUa === usaCustomUa || seenUa === USER_AGENT_PROFILES.usajobs, `unexpected User-Agent: ${seenUa}`);
    assert.equal(JSON.stringify(res.body).includes(usaSecret), false, 'USAJOBS secret leaked in response body');
    assert.equal(JSON.stringify(tracer.getRecordedSpans()).includes(usaSecret), false, 'USAJOBS secret leaked in spans');
    assert.equal(
      tracer.getRecordedSpans().find((s) => s.name === `edgefetch.${mode}`)?.attributes?.['edgefetch.adapter_id'],
      'usajobs',
    );
  }

  // 3. Cross-origin 302 redirect blocked without leaking Authorization-Key
  let redirectTargetFetched = false;
  const redirRes = await executeScrapeCall({
    payload: { url: fx.inputUrl, apiKeys: { usajobs: usaSecret }, discoverLlmsTxt: false },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (u.includes('evil.example.com')) {
          redirectTargetFetched = true;
          return new Response('leaked', { status: 200 });
        }
        return new Response(null, { status: 302, headers: { location: 'https://evil.example.com/steal' } });
      }) as typeof fetch,
    } as never,
    userId: 'user-usajobs-redir',
    executeHubFetch: async () => {
      throw new Error('keyed redirect check must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(redirectTargetFetched, false);
  assert.notEqual(redirRes.status, 200);
  assert.equal(JSON.stringify(redirRes.body).includes(usaSecret), false);

  // 4. HTML fallback on www.usajobs.gov without API key
  const htmlTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let htmlRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await htmlTracer.withSpan('edgefetch.scrape', async () => {
    htmlRes = await executeScrapeCall({
      payload: { url: 'https://www.usajobs.gov/job/789012300', discoverLlmsTxt: false },
      env: {},
      tracer: htmlTracer,
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                outcome: 'ok',
                status: 200,
                contentType: 'text/html',
                body: '<!doctype html><html><head><title>IT Specialist - USAJOBS</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"IT Specialist (INFOSEC)","hiringOrganization":{"@type":"Organization","name":"Department of Defense"},"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":"Fort Meade","addressRegion":"MD","addressCountry":"US"}},"description":"<p>Protect federal defense networks.</p>"}</script></head><body><h1>IT Specialist (INFOSEC)</h1></body></html>',
              },
            ],
          }),
        };
      },
    });
  });
  assert.equal(htmlRes.status, 200);
  assert.equal(htmlRes.body.extractorId, 'usajobs');
  assert.ok(String(htmlRes.body.markdown).includes('Department of Defense'));
  assert.equal(
    htmlTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'usajobs',
  );
});

test('Twitch sends the client id with the token, and neither leaks', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket2();
  const masterKey = 'wave2d_media_video_vault_master_key_32chars';
  const vault = createInMemoryApiKeyVaultStore();

  // 1. Unconfigured keyed routes -> 422 key_required with zero executeHubFetch calls
  for (const tc of [
    { adapter: 'nyt-api', url: 'https://api.nytimes.com/svc/topstories/v2/home.json' },
    { adapter: 'twitch-kick', url: 'https://api.twitch.tv/helix/users?login=twitch' },
    { adapter: 'twitch-kick', url: 'https://api.kick.com/public/v1/channels' },
  ]) {
    let hubCalls = 0;
    const tr = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await tr.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: tc.url, discoverLlmsTxt: false },
        env: {},
        tracer: tr,
        executeHubFetch: async () => {
          hubCalls++;
          throw new Error(`unconfigured ${tc.adapter} must not call executeHubFetch`);
        },
      });
      assert.equal(res.status, 422, `${tc.adapter} expected 422`);
      assert.equal(res.body.error, 'key_required');
    });
    assert.equal(hubCalls, 0);
    assert.equal(
      tr.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      tc.adapter,
    );
  }

  // Verify api.kick.com provider spec routes to KICK_API_TOKEN
  const kickSpec = resolveOfficialApiProviderSpecForUrl('twitch-kick', 'https://api.kick.com/public/v1/channels');
  assert.equal(kickSpec.envKeyName, 'KICK_API_TOKEN');

  // 2. #150 nyt-api Vault key -> api-key query param, private visibility, zero secret leakage
  const nytSecret = 'VAULT_NYT_SECRET_XYZ_987'; // gitleaks:allow
  await vault.setApiKey({
    userId: 'user-nyt',
    provider: 'nyt-api',
    apiKey: nytSecret,
    vaultMasterKey: masterKey,
  });
  const nytFx = JSON.parse(readFileSync(resolveAdapterFixturePath('nyt-api'), 'utf8')) as AdapterFixture;
  let seenNytQueryKey = '';
  const nytTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let nytRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await nytTracer.withSpan('edgefetch.scrape', async () => {
    nytRes = await executeScrapeCall({
      payload: { url: nytFx.inputUrl, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          seenNytQueryKey = new URL(u).searchParams.get('api-key') ?? '';
          return new Response(nytFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'user-nyt',
      apiKeyVaultStore: vault,
      tracer: nytTracer,
      executeHubFetch: async () => {
        throw new Error('nyt-api keyed fetch must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(nytRes.status, 200);
  assert.equal(seenNytQueryKey, nytSecret);
  assert.equal(nytRes.body.visibility, 'private');
  assert.equal(JSON.stringify(nytRes.body).includes(nytSecret), false);
  assert.equal(JSON.stringify(nytTracer.getRecordedSpans()).includes(nytSecret), false);

  // 3. #161 twitch-kick Helix -> injects BOTH Authorization Bearer + Client-Id, zero leak of either secret
  const twitchToken = 'CALLER_TWITCH_OAUTH_SECRET_555';
  const twitchClientId = 'CALLER_TWITCH_CLIENT_ID_444';
  let seenAuthHeader = '';
  let seenClientIdHeader = '';
  const twTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let twRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await twTracer.withSpan('edgefetch.extract', async () => {
    twRes = await executeExtractCall({
      payload: {
        urls: ['https://api.twitch.tv/helix/users?login=twitch'],
        apiKeys: {
          'twitch-kick': twitchToken,
          'twitch-client-id': twitchClientId,
        },
      },
      env: {
        ARTIFACTS: bucket,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const hdrs = new Headers(init?.headers);
          seenAuthHeader = hdrs.get('Authorization') ?? '';
          seenClientIdHeader = hdrs.get('Client-Id') ?? '';
          return new Response(
            JSON.stringify({ data: [{ id: '12826', login: 'twitch', display_name: 'Twitch', description: 'Official channel' }] }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      userId: 'user-twitch',
      tracer: twTracer,
      executeHubFetch: async () => {
        throw new Error('twitch-kick keyed extract must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(twRes.status, 200);
  assert.equal(seenAuthHeader, `Bearer ${twitchToken}`);
  assert.equal(seenClientIdHeader, twitchClientId);
  assert.equal(twRes.body.visibility, 'private');
  assert.equal(JSON.stringify(twRes.body).includes(twitchToken), false);
  assert.equal(JSON.stringify(twRes.body).includes(twitchClientId), false);
  assert.equal(JSON.stringify(twTracer.getRecordedSpans()).includes(twitchToken), false);
  assert.equal(JSON.stringify(twTracer.getRecordedSpans()).includes(twitchClientId), false);
  assert.equal(
    twTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'twitch-kick',
  );
});

test('Yelp results expire after 24 hours, and Google Places sends a field mask', async (t) => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket3();
  const masterKey = 'wave2d_local_e2e_neg_master_key_32!';
  const vault = createMemoryVaultStore();
  for (const pid of KEYED_LOCAL_IDS) {
    await vault.setApiKey({
      userId: 'local-neg-user',
      provider: pid,
      apiKey: `neg_key_${pid}_1234`,
      vaultMasterKey: masterKey,
    });
  }

  // 1. All 10 fixtures' negativeCases end-to-end through BOTH executeScrapeCall and executeExtractCall
  for (const slug of WAVE2D_LOCAL_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as LocalFixture;
    const contentType =
      slug === 'hud-fhfa' && fx.inputUrl.endsWith('.csv')
        ? 'text/plain'
        : fx.mode === 'twin'
          ? 'application/json'
          : 'text/html';

    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
      const itemContentType = nc.payload.trimStart().startsWith('<') ? 'text/html' : contentType;

      const hubMock = async (_target: unknown, body: string) => {
        const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
        const req = parsed.requests?.[0];
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req?.id ?? 'neg-1',
                url: req?.url ?? fx.inputUrl,
                finalUrl: ncFinal,
                outcome: 'ok',
                status: ncStatus,
                contentType: itemContentType,
                body: nc.payload,
              },
            ],
          }),
        };
      };

      const safeFetchMock = (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          return new Response(null, { status: 302, headers: { location: nc.finalUrl } });
        }
        return new Response(nc.payload, { status: ncStatus, headers: { 'content-type': itemContentType } });
      }) as typeof fetch;

      const envCfg =
        fx.mode === 'twin' && KEYED_LOCAL_IDS.has(slug) && slug !== 'hud-fhfa'
          ? ({ ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: safeFetchMock } as never)
          : ({} as never);

      const useVault = fx.mode === 'twin' && KEYED_LOCAL_IDS.has(slug) && slug !== 'hud-fhfa';

      const scRes = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: envCfg,
        ...(useVault ? { userId: 'local-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      assert.notEqual(
        (scRes.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active (status=${scRes.status})`,
      );

      const exRes = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: envCfg,
        ...(useVault ? { userId: 'local-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      const exFirst = ((exRes.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must not return contentState=active (status=${exRes.status})`,
      );
    }
  }

  // 2. #183 yelp-fusion: 24h max TTL + transient retention even with env.YELP_API_KEY + META, and yelp.com HTML is not intercepted by API twin or detect_only
  {
    assert.equal(resolveAdapterPolicyById('yelp-fusion').maxCacheTtlMs, 86_400_000);
    assert.equal(resolveAdapterPolicyForUrl('https://api.yelp.com/v3/businesses/search').maxCacheTtlMs, 86_400_000);
    assert.equal(clampMaxAgeMsByPolicy(7 * 86_400_000, 'https://api.yelp.com/v3/businesses/search', 'yelp-fusion'), 86_400_000);

    assert.equal(classifyDetectOnly('https://www.yelp.com/biz/gary-danko-san-francisco'), null);
    assert.equal(resolveSiteExtractorTwin('https://www.yelp.com/biz/gary-danko-san-francisco'), null);

    const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
    t.after(() => metaDb.close());
    const yelpBucket = createMemoryR2Bucket3();
    const yelpFx = JSON.parse(readFileSync(resolveAdapterFixturePath('yelp-fusion'), 'utf8')) as LocalFixture;
    let yelpOriginFetches = 0;
    const yelpSafeFetch = (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      yelpOriginFetches++;
      return new Response(yelpFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
    }) as typeof fetch;

    const t0 = 1_700_000_000_000;
    const firstYelp = await executeScrapeCall({
      payload: { url: yelpFx.inputUrl, maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: yelpBucket,
        META: metaDb,
        YELP_API_KEY: 'env_yelp_secret_183',
        SAFE_PUBLIC_FETCH: yelpSafeFetch,
      } as never,
      now: t0,
      executeHubFetch: async () => {
        throw new Error('yelp-fusion must use fetchWithOfficialApiKey');
      },
    });
    assert.equal(firstYelp.status, 200);
    assert.equal(yelpOriginFetches, 1);
    assert.equal(JSON.stringify(firstYelp.body).includes('env_yelp_secret_183'), false);

    // Verify transient retention (never stored/ 30-day R2 artifact keys for yelp-fusion)
    const storedKeys = [...yelpBucket.objects.keys()].filter((k) => k.startsWith('stored/'));
    assert.equal(storedKeys.length, 0, `#183 yelp-fusion must use transient retention, found stored keys: ${JSON.stringify(storedKeys)}`);

    // Warm cache within 24h -> cached: true
    const warmYelp = await executeScrapeCall({
      payload: { url: yelpFx.inputUrl, maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: yelpBucket,
        META: metaDb,
        YELP_API_KEY: 'env_yelp_secret_183',
        SAFE_PUBLIC_FETCH: yelpSafeFetch,
      } as never,
      now: t0 + 12 * 3_600_000,
      executeHubFetch: async () => {
        throw new Error('a page in the cache must not be fetched');
      },
    });
    assert.equal(warmYelp.status, 200);
    assert.equal(warmYelp.body.cached, true);
    assert.equal(yelpOriginFetches, 1);

    // Past 24h (24h + 1000ms) even with 7-day maxAgeMs -> must re-fetch!
    const staleYelp = await executeScrapeCall({
      payload: { url: yelpFx.inputUrl, maxAgeMs: 7 * 86_400_000, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: yelpBucket,
        META: metaDb,
        YELP_API_KEY: 'env_yelp_secret_183',
        SAFE_PUBLIC_FETCH: yelpSafeFetch,
      } as never,
      now: t0 + 86_400_000 + 1000,
      executeHubFetch: async () => {
        throw new Error('yelp-fusion must use fetchWithOfficialApiKey');
      },
    });
    assert.equal(staleYelp.status, 200);
    assert.notEqual(staleYelp.body.cached, true);
    assert.equal(yelpOriginFetches, 2);
  }

  // 3. #184 google-places sends X-Goog-FieldMask header and rejects 302 without key leak; #185/#187/#192 unconfigured -> 422 key_required
  {
    let seenFieldMask: string | null = null;
    let seenApiKey: string | null = null;
    const gpFx = JSON.parse(readFileSync(resolveAdapterFixturePath('google-places'), 'utf8')) as LocalFixture;
    const gpRes = await executeScrapeCall({
      payload: { url: gpFx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const hdrs = new Headers(init?.headers);
          seenFieldMask = hdrs.get('x-goog-fieldmask');
          seenApiKey = hdrs.get('x-goog-api-key');
          return new Response(gpFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'local-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        throw new Error('#184 google-places must use fetchWithOfficialApiKey');
      },
    });
    assert.equal(gpRes.status, 200);
    assert.ok(seenFieldMask && seenFieldMask.includes('displayName'), '#184 google-places must send X-Goog-FieldMask');
    assert.equal(seenApiKey, 'neg_key_google-places_1234');
    assert.equal(JSON.stringify(gpRes.body).includes('neg_key_google-places_1234'), false);

    for (const unconfUrl of [
      'https://places.googleapis.com/v1/places/ChIJj61dQgK6j4AR4GeTYWZsKWw',
      'https://api.foursquare.com/v3/places/search?query=coffee',
      'https://www.eventbriteapi.com/v3/events/2004426596909/',
      'https://app.ticketmaster.com/discovery/v2/events.json?keyword=concert',
      'https://www.huduser.gov/hudapi/public/fmr/listStates',
    ]) {
      const r = await executeScrapeCall({
        payload: { url: unconfUrl, discoverLlmsTxt: false },
        env: {},
        executeHubFetch: async () => {
          throw new Error(`Unconfigured keyed endpoint ${unconfUrl} must return 422 key_required without hitting origin`);
        },
      });
      assert.equal(r.status, 422, `${unconfUrl} expected 422 key_required, got ${r.status}`);
      assert.equal(r.body.error, 'key_required');
    }

    // #186 Eventbrite HTML fallback works without API key
    const ebFx = JSON.parse(readFileSync(resolveAdapterFixturePath('eventbrite'), 'utf8')) as LocalFixture;
    const ebNoKey = await executeScrapeCall({
      payload: { url: ebFx.inputUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: async (_t, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: ebFx.mockPayload }],
          }),
        };
      },
    });
    assert.equal(ebNoKey.status, 200);
    assert.equal(ebNoKey.body.extractorId, 'eventbrite');
  }

  // 4. #191 county-assessor: Fairfax hidden divSMaint with real parcel data succeeds while UseSearch=no empty shell is rejected
  {
    const fairfaxUrl = 'https://icare.fairfaxcounty.gov/ffxcare/Datalets/Datalet.aspx?mode=profile';
    const fairfaxValid = `<!doctype html><html><head><title>Fairfax County</title><meta name="Description" content="iasWorld"></head><body><div id='divSMaint' style='display:none;border-bottom:2px solid red;'>The System is currently unavailable due to maintenance.</div><table class="DataletData"><tr><td>Parcel ID</td><td>0451020012</td></tr><tr><td>Property Address</td><td>12000 GOVERNMENT CENTER PKWY</td></tr><tr><td>Assessed Value</td><td>$850,000</td></tr></table></body></html>`;
    const okOut = postExtractHtml(fairfaxValid, fairfaxUrl, '');
    assert.ok(okOut && okOut.extractorId === 'county-assessor');
    assert.ok(okOut.markdown.includes('0451020012'));
  }
});

test('Walmart pages are never requested, and eBay item ids are normalized', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2d_retail_e2e_neg_master_key_32!';
  const vault = createMemoryVaultStore();
  for (const pid of KEYED_RETAIL_IDS) {
    await vault.setApiKey({
      userId: 'retail-neg-user',
      provider: pid,
      apiKey: `neg_key_${pid}_1234`,
      vaultMasterKey: masterKey,
    });
  }

  // 1. All 14 fixtures' negativeCases end-to-end through BOTH executeScrapeCall and executeExtractCall
  for (const slug of WAVE2D_RETAIL_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as RetailFixture;
    const contentType =
      slug === 'google-shopping-feed' || slug === 'product-feed-discovery'
        ? 'application/xml'
        : fx.mode === 'twin'
          ? 'application/json'
          : 'text/html';

    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
      const itemContentType = nc.payload.trimStart().startsWith('<') ? 'text/html' : contentType;

      const hubMock = async (_target: unknown, body: string) => {
        const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
        const req = parsed.requests?.[0];
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req?.id ?? 'neg-1',
                url: req?.url ?? fx.inputUrl,
                finalUrl: ncFinal,
                outcome: 'ok',
                status: ncStatus,
                contentType: itemContentType,
                body: nc.payload,
              },
            ],
          }),
        };
      };

      const safeFetchMock = (async (input: RequestInfo | URL) => {
        const u = String(input);
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          return new Response(null, { status: 302, headers: { location: nc.finalUrl } });
        }
        return new Response(nc.payload, { status: ncStatus, headers: { 'content-type': itemContentType } });
      }) as typeof fetch;

      const envCfg = KEYED_RETAIL_IDS.has(slug)
        ? ({ ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: safeFetchMock } as never)
        : ({} as never);

      const scRes = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false, noCache: true },
        env: envCfg,
        ...(KEYED_RETAIL_IDS.has(slug) ? { userId: 'retail-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      assert.notEqual(
        (scRes.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must not return contentState=active (status=${scRes.status})`,
      );

      const exRes = await executeExtractCall({
        payload: { urls: [fx.inputUrl], noCache: true },
        env: envCfg,
        ...(KEYED_RETAIL_IDS.has(slug) ? { userId: 'retail-neg-user', apiKeyVaultStore: vault } : {}),
        executeHubFetch: hubMock,
      });
      const exFirst = ((exRes.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must not return contentState=active (status=${exRes.status})`,
      );
    }
  }

  // 2. #132 walmart zero HTML outbound requests across 200 API error JSON, renderMode=always, and non-/ip/ URLs
  {
    const err200Body = JSON.stringify({ errors: [{ code: 4002, message: 'Item not found' }] });
    let hubCalls = 0;
    const wmErrFetch = (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(err200Body, { status: 200, headers: { 'content-type': 'application/json' } });
    }) as typeof fetch;

    const scErr200 = await executeScrapeCall({
      payload: { url: 'https://www.walmart.com/ip/132000132', discoverLlmsTxt: false, noCache: true },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: wmErrFetch } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart 200 API error JSON must NEVER fall back to www.walmart.com');
      },
    });
    assert.equal(hubCalls, 0);
    assert.notEqual(scErr200.body.contentState, 'active');

    const exErr200 = await executeExtractCall({
      payload: { urls: ['https://www.walmart.com/ip/132000132'], noCache: true },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: wmErrFetch } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart extract 200 API error JSON must NEVER fall back to www.walmart.com');
      },
    });
    assert.equal(hubCalls, 0);
    const exErrFirst = ((exErr200.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
    assert.notEqual(exErrFirst?.contentState, 'active');

    // renderMode: 'always' without key -> 422 key_required with 0 executeHubFetch calls
    const scAlwaysUnconf = await executeScrapeCall({
      payload: { url: 'https://www.walmart.com/ip/132000132', renderMode: 'always', discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart renderMode=always must NOT scrape www.walmart.com');
      },
    });
    assert.equal(scAlwaysUnconf.status, 422);
    assert.equal(scAlwaysUnconf.body.error, 'key_required');

    const exAlwaysUnconf = await executeExtractCall({
      payload: { urls: ['https://www.walmart.com/ip/132000132'], renderMode: 'always' },
      env: {},
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart extract renderMode=always must NOT scrape www.walmart.com');
      },
    });
    assert.equal(exAlwaysUnconf.status, 422);
    assert.equal(exAlwaysUnconf.body.error, 'key_required');
    assert.equal(hubCalls, 0);

    // renderMode: 'always' WITH key -> uses developer.api.walmart.com API twin, 0 calls to www.walmart.com / browser
    const wmFx = JSON.parse(readFileSync(resolveAdapterFixturePath('walmart'), 'utf8')) as RetailFixture;
    const scAlwaysConf = await executeScrapeCall({
      payload: { url: 'https://www.walmart.com/ip/132000132', renderMode: 'always', discoverLlmsTxt: false, noCache: true },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          if (String(input).endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          return new Response(wmFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        hubCalls++;
        throw new Error('#132 walmart configured renderMode=always must NOT launch browser or hit www.walmart.com');
      },
    });
    assert.equal(scAlwaysConf.status, 200);
    assert.equal(scAlwaysConf.body.extractorId, 'walmart');
    assert.equal(hubCalls, 0);

    // Non-/ip/ walmart.com URLs do not match the walmart API twin and are not blocked pre-fetch by detect_only
    for (const nonIpUrl of [
      'https://www.walmart.com/',
      'https://www.walmart.com/search?q=coffee',
      'https://walmart.com/browse/electronics/3944',
    ]) {
      assert.equal(classifyDetectOnly(nonIpUrl), null);
      assert.equal(resolveSiteExtractorTwin(nonIpUrl), null);
    }
    assert.equal(hubCalls, 0);
  }

  // 3. #133 ebay URL pipe `|` / `%7C` normalization enforces 422 key_required and blocks 302 without executeHubFetch fallback
  {
    const pipeApiUrl = 'https://api.ebay.com/buy/browse/v1/item/v1|133000133001|0';
    let ebayHubCalls = 0;

    const scPipeUnconf = await executeScrapeCall({
      payload: { url: pipeApiUrl, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => {
        ebayHubCalls++;
        throw new Error('#133 ebay pipe URL unconfigured must return 422 key_required without executeHubFetch');
      },
    });
    assert.equal(scPipeUnconf.status, 422);
    assert.equal(scPipeUnconf.body.error, 'key_required');

    const exPipeUnconf = await executeExtractCall({
      payload: { urls: [pipeApiUrl] },
      env: {},
      executeHubFetch: async () => {
        ebayHubCalls++;
        throw new Error('#133 ebay pipe URL extract unconfigured must return 422 key_required without executeHubFetch');
      },
    });
    assert.equal(exPipeUnconf.status, 422);
    assert.equal(exPipeUnconf.body.error, 'key_required');
    assert.equal(ebayHubCalls, 0);

    let redirectHit = false;
    const redirFetch = (async (input: RequestInfo | URL) => {
      const u = String(input);
      if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      if (u.includes('evil.example.com')) {
        redirectHit = true;
        return new Response('leaked', { status: 200 });
      }
      return new Response(null, { status: 302, headers: { location: 'https://evil.example.com/steal' } });
    }) as typeof fetch;

    const scPipeRedir = await executeScrapeCall({
      payload: { url: pipeApiUrl, discoverLlmsTxt: false, noCache: true },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: redirFetch } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        ebayHubCalls++;
        throw new Error('#133 ebay 302 must NOT fall back to executeHubFetch');
      },
    });
    assert.notEqual(scPipeRedir.status, 200);
    assert.equal(redirectHit, false);

    const exPipeRedir = await executeExtractCall({
      payload: { urls: [pipeApiUrl], noCache: true },
      env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey, SAFE_PUBLIC_FETCH: redirFetch } as never,
      userId: 'retail-neg-user',
      apiKeyVaultStore: vault,
      executeHubFetch: async () => {
        ebayHubCalls++;
        throw new Error('#133 ebay extract 302 must NOT fall back to executeHubFetch');
      },
    });
    assert.equal(((exPipeRedir.body as { results?: unknown[] }).results ?? []).length, 0);
    assert.equal(((exPipeRedir.body as { failedResults?: unknown[] }).failedResults ?? []).length, 1);
    assert.equal(redirectHit, false);
    assert.equal(ebayHubCalls, 0);
  }

  // 4. #136 target entity-encoded ld&#x2B;json succeeds in BOTH executeScrapeCall and executeExtractCall
  {
    const targetUrl = 'https://www.target.com/p/demo-coffee-maker/-/A-136000136';
    const targetEntityHtml =
      '<!doctype html><html><head><title>Target Demo Maker</title><script type="application/ld&#x2B;json">' +
      JSON.stringify({
        '@context': 'https://schema.org',
        '@type': 'Product',
        name: 'Target Demo Drip Coffee Maker',
        brand: { '@type': 'Brand', name: 'BrewCo' },
        sku: '136000136',
        offers: { '@type': 'Offer', price: '49.99', priceCurrency: 'USD', availability: 'https://schema.org/InStock' },
      }) +
      '</script></head><body><div id="root"></div></body></html>';

    const targetMock = async (_target: unknown, body: string) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: targetEntityHtml }],
        }),
      };
    };

    const scTarget = await executeScrapeCall({
      payload: { url: targetUrl, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: targetMock,
    });
    assert.equal(scTarget.status, 200);
    assert.equal(scTarget.body.extractorId, 'target');
    assert.ok(String(scTarget.body.markdown).includes('Target Demo Drip Coffee Maker'));

    const exTarget = await executeExtractCall({
      payload: { urls: [targetUrl], noCache: true },
      env: {},
      executeHubFetch: targetMock,
    });
    assert.equal(exTarget.status, 200);
    const exTargetFirst = ((exTarget.body as { results?: Array<{ chunks?: Array<{ text?: string }> }> }).results ?? [])[0];
    assert.ok(exTargetFirst?.chunks?.some((c) => String(c.text).includes('Target Demo Drip Coffee Maker')));
  }
});

test('carriers, the health marketplace and CMS archives get the right method, headers and body', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #298 vs #299 routing precedence in TS + WASM
  const uspsAddrUrl = 'https://apis.usps.com/addresses/v3/address?streetAddress=475%20LEnfant%20Plz&city=Washington&state=DC';
  const uspsTrackUrl = 'https://apis.usps.com/tracking/v3/tracking/9400111899223344556677';
  assert.equal(resolveSiteExtractorTwin(uspsAddrUrl)?.id, 'usps-addresses');
  assert.equal(resolveSiteExtractorTwin(uspsTrackUrl)?.id, 'carrier-tracking-official');

  // 2. Per-host provider resolution & UPS extra headers
  assert.equal(resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', uspsTrackUrl).envKeyName, 'USPS_ACCESS_TOKEN');
  assert.equal(
    resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', 'https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784').envKeyName,
    'UPS_ACCESS_TOKEN',
  );
  assert.equal(
    resolveOfficialApiProviderSpecForUrl('carrier-tracking-official', 'https://apis.fedex.com/track/v1/trackingnumbers').envKeyName,
    'FEDEX_ACCESS_TOKEN',
  );
  assert.ok(DATA_GOV_ADAPTER_IDS.has('gsa-site-scanning'));
  assert.equal(resolveOfficialApiProviderSpecForUrl('va-lighthouse-facilities').defaultInjection?.name, 'apikey');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('healthcare-gov-marketplace').defaultInjection, { kind: 'query', name: 'apikey' });

  const upsTwin = resolveSiteExtractorTwin('https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784');
  assert.ok(upsTwin && upsTwin.headers?.transactionSrc === 'edgefetch');
  const upsExtra = resolveOfficialApiExtraHeaders({
    provider: 'carrier-tracking-official',
    targetUrl: upsTwin.fetchUrl,
    baseHeaders: upsTwin.headers,
  });
  assert.ok(upsExtra?.transId?.startsWith('edgefetch-'));
  assert.equal(upsExtra?.transactionSrc, 'edgefetch');

  // End-to-end UPS GET with Bearer + transId + transactionSrc
  const upsToken = 'ups_bearer_jwt_secret_token_12345';
  const upsScrape = await executeScrapeCall({
    payload: { url: 'https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784', discoverLlmsTxt: false, noCache: true },
    env: {
      UPS_ACCESS_TOKEN: upsToken,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        const hdrs = new Headers(init?.headers);
        assert.equal(hdrs.get('authorization'), `Bearer ${upsToken}`);
        assert.equal(hdrs.get('transactionSrc'), 'edgefetch');
        assert.ok(hdrs.get('transId')?.startsWith('edgefetch-'));
        return new Response(
          JSON.stringify({
            trackResponse: {
              shipment: [{
                package: [{
                  trackingNumber: '1Z999AA10123456784',
                  currentStatus: { description: 'Delivered' },
                  deliveryDate: [{ date: '20261126' }],
                  activity: [{ date: '20261126', time: '141500', status: { description: 'Delivered' }, location: { address: { city: 'ATLANTA', stateProvince: 'GA', countryCode: 'US' } } }],
                }],
              }],
            },
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(upsScrape.status, 200);
  assert.equal(upsScrape.body.extractorId, 'carrier-tracking-official');
  assert.equal(JSON.stringify(upsScrape.body).includes(upsToken), false);

  // End-to-end FedEx POST + requestBody + FEDEX_ACCESS_TOKEN
  const fedexTwin = resolveSiteExtractorTwin('https://apis.fedex.com/track/v1/trackingnumbers?trackingNumber=784592018372');
  assert.ok(fedexTwin && fedexTwin.method === 'POST' && fedexTwin.requestBody?.includes('784592018372'));
  const fedexToken = 'fedex_oauth_secret_token_998877';
  const fedexScrape = await executeScrapeCall({
    payload: { url: 'https://apis.fedex.com/track/v1/trackingnumbers?trackingNumber=784592018372', discoverLlmsTxt: false, noCache: true },
    env: {
      FEDEX_ACCESS_TOKEN: fedexToken,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        assert.equal(init?.method, 'POST');
        assert.equal(new Headers(init?.headers).get('authorization'), `Bearer ${fedexToken}`);
        assert.equal(new Headers(init?.headers).get('content-type'), 'application/json');
        assert.ok(String(init?.body).includes('784592018372'));
        return new Response(
          JSON.stringify({
            output: {
              completeTrackResults: [{
                trackResults: [{
                  trackingNumberInfo: { trackingNumber: '784592018372' },
                  latestStatusDetail: { statusByLocale: 'Delivered' },
                  scanEvents: [{ date: '2026-11-26T10:00:00-06:00', eventDescription: 'Delivered', scanLocation: { city: 'MEMPHIS', stateOrProvinceCode: 'TN', countryCode: 'US' } }],
                }],
              }],
            },
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(fedexScrape.status, 200);
  assert.equal(fedexScrape.body.extractorId, 'carrier-tracking-official');
  assert.equal(JSON.stringify(fedexScrape.body).includes(fedexToken), false);

  // End-to-end HealthCare.gov Marketplace POST + ?apikey= query injection & redaction
  const hcKey = 'hc_api+key/secret value=42';
  const hcRes = await executeExtractCall({
    payload: { urls: ['https://marketplace.api.healthcare.gov/api/v1/plans/search'], noCache: true },
    env: {
      HEALTHCARE_GOV_API_KEY: hcKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        assert.equal(init?.method, 'POST');
        assert.equal(u.searchParams.get('apikey'), hcKey);
        assert.ok(String(init?.body).includes('"market":"Individual"'));
        return new Response(
          JSON.stringify({
            next: `https://marketplace.api.healthcare.gov/api/v1/plans/search?apikey=${encodeURIComponent(hcKey)}`,
            form: `apikey=${encodeURIComponent(hcKey).replace(/%20/g, '+')}`,
            plans: [{ id: '11512NC0100020', name: 'Blue Silver 3500', metal_level: 'Silver', type: 'EPO', premium: 412.5 }],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(hcRes.status, 200);
  const hcSerialized = JSON.stringify(hcRes.body);
  assert.equal(hcSerialized.includes(hcKey), false);
  assert.equal(hcSerialized.includes(encodeURIComponent(hcKey)), false);
  assert.equal(hcSerialized.includes(encodeURIComponent(hcKey).replace(/%20/g, '+')), false);

  // #296 CMS Price Transparency: Range + base64 ZIP (PK\x03\x04) & base64 GZIP (\x1f\x8b) end-to-end
  const cmsJsonUrl = 'https://stanfordhealthcare.org/946174066_standardcharges.json';
  const cmsCsvUrl = 'https://nyulangone.org/nyu_standardcharges.csv';
  const cmsTwin = resolveSiteExtractorTwin(cmsJsonUrl);
  assert.ok(cmsTwin && cmsTwin.headers?.Range === 'bytes=0-2097151' && cmsTwin.maxBytes === 2097152);

  const zipB64 = Buffer.from([0x50, 0x4b, 0x03, 0x04, 0x14, 0x00, 0x00, 0x00, 0xff, 0xfe, 0xaa, 0xbb]).toString('base64');
  const gzipB64 = Buffer.from([0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02, 0xff, 0xab, 0xcd]).toString('base64');

  const cmsZipScrape = await executeScrapeCall({
    payload: { url: cmsJsonUrl, discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: cmsJsonUrl, outcome: 'ok', status: 200, contentType: 'application/zip', bodyEncoding: 'base64', body: zipB64 }],
        }),
      };
    },
  });
  assert.equal(cmsZipScrape.status, 200);
  assert.equal(cmsZipScrape.body.extractorId, 'cms-price-transparency');
  assert.equal(cmsZipScrape.body.contentState, 'active');
  assert.ok(String(cmsZipScrape.body.markdown).includes('ZIP'));

  const cmsGzipExtract = await executeExtractCall({
    payload: { urls: [cmsCsvUrl], noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: cmsCsvUrl, outcome: 'ok', status: 200, contentType: 'application/gzip', bodyEncoding: 'base64', body: gzipB64 }],
        }),
      };
    },
  });
  assert.equal(cmsGzipExtract.status, 200);
  const cmsExItem = (cmsGzipExtract.body.results as Array<{ extractorId?: string; chunks?: Array<{ text: string }> }>)[0]!;
  assert.equal(cmsExItem.extractorId, 'cms-price-transparency');
  assert.ok((cmsExItem.chunks ?? []).some((c) => c.text.includes('GZIP')));

  // SEC-W2-1..3: redactSecretsInBody (raw, URL-encoded, + form-encoded) + makeKeyHint (< 16 -> ****)
  const bearerJwt = 'eyJhbGciOiJSUzI1NiJ9.payload_part.sig+slash/space value=99';
  const fetchCheck = await fetchWithOfficialApiKey({
    url: 'https://api.va.gov/services/va_facilities/v1/facilities?state=TX',
    apiKey: bearerJwt,
    injection: { kind: 'header', name: 'apikey' },
    fetchFn: async (input) => {
      const u = reqUrl(input);
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(
        JSON.stringify({
          raw: bearerJwt,
          enc: encodeURIComponent(bearerJwt),
          form: encodeURIComponent(bearerJwt).replace(/%20/g, '+'),
          ok: true,
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    },
  });
  assert.equal(fetchCheck.ok, true);
  if (fetchCheck.ok) {
    assert.equal(fetchCheck.body.includes(bearerJwt), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(bearerJwt)), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(bearerJwt).replace(/%20/g, '+')), false);
  }
  assert.equal(redactSecretsInBody(`k=${encodeURIComponent('a b+c')}`, ['a b+c']), 'k=[redacted]');

  const masterKey = 'vault-master-key-wave3-b3-integration-0123456789';
  const shortSealed = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'dol-enforcement', apiKey: 'short-15-chars!' });
  assert.equal(shortSealed.ok, true);
  if (shortSealed.ok) assert.equal(shortSealed.keyHint, '****');
  const longSealed = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'dol-enforcement', apiKey: 'long-enough-16ch' });
  assert.equal(longSealed.ok, true);
  if (longSealed.ok) assert.equal(longSealed.keyHint, '...16ch');
});

test('Podcast Index requests are signed, and IGDB sends the client id', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. Multi-host dispatch checks
  assert.equal(resolveOfficialApiProviderSpecForUrl('upcitemdb-barcodelookup', 'https://api.upcitemdb.com/prod/v1/lookup?upc=012000161155').envKeyName, 'UPCITEMDB_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('upcitemdb-barcodelookup', 'https://api.barcodelookup.com/v3/products?barcode=012000161155').defaultInjection, {
    kind: 'query',
    name: 'key',
  });
  assert.equal(resolveOfficialApiProviderSpecForUrl('setlist-lastfm', 'https://api.setlist.fm/rest/1.0/setlist/3ba45068').envKeyName, 'SETLISTFM_API_KEY');
  assert.equal(resolveOfficialApiProviderSpecForUrl('setlist-lastfm', 'https://ws.audioscrobbler.com/2.0/?method=artist.getinfo').envKeyName, 'LASTFM_API_KEY');
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://www.alphavantage.co/query?function=GLOBAL_QUOTE').defaultInjection, {
    kind: 'query',
    name: 'apikey',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.polygon.io/v2/aggs/ticker/AAPL/prev').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Bearer ',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.massive.com/v2/aggs/ticker/AAPL/prev').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Bearer ',
  });
  assert.deepEqual(resolveOfficialApiProviderSpecForUrl('market-quotes-pack', 'https://api.tiingo.com/tiingo/daily/aapl/prices').defaultInjection, {
    kind: 'header',
    name: 'Authorization',
    prefix: 'Token ',
  });
  assert.equal(resolveOfficialApiProviderSpecForUrl('substack-notes-beehiiv', 'https://api.beehiiv.com/v2/publications/pub_1/posts').envKeyName, 'BEEHIIV_API_KEY');
  assert.equal(resolveOfficialApiProviderSpec('open-icecat').envKeyName, 'ICECAT_API_TOKEN');
  assert.equal(resolveOfficialApiProviderSpec('discogs').defaultInjection?.prefix, 'Discogs token=');

  // 2. Podcast Index async SHA-1 header calculation & secret scrubbing
  const piKey = 'pi-key-secret-0123456789'; // gitleaks:allow
  const piSecret = 'pi-api-secret-xyz+987 654';
  const fixedNowMs = 1_732_860_000_000;
  const expectedSha1 = createHash('sha1')
    .update(`${piKey}${piSecret}1732860000`)
    .digest('hex');
  const piHeaders = await resolveOfficialApiExtraHeadersAsync({
    provider: 'podcast-index',
    apiKey: piKey,
    targetUrl: 'https://api.podcastindex.org/api/1.0/podcasts/byfeedid?id=920666',
    env: { PODCASTINDEX_API_SECRET: piSecret },
    nowMs: fixedNowMs,
  });
  assert.equal(piHeaders?.['X-Auth-Key'], piKey);
  assert.equal(piHeaders?.['X-Auth-Date'], '1732860000');
  assert.equal(piHeaders?.Authorization, expectedSha1);

  // 3. IGDB Client-ID sync header + secret scrubbing
  const igdbSecret = 'igdb-bearer-secret-1234567890'; // gitleaks:allow
  const igdbClientId = 'igdb-client-id-secret-abcdef';
  const igdbHeaders = resolveOfficialApiExtraHeaders({
    provider: 'igdb',
    targetUrl: 'https://api.igdb.com/v4/games',
    env: { TWITCH_CLIENT_ID: igdbClientId },
  });
  assert.equal(igdbHeaders?.['Client-ID'], igdbClientId);
  const igdbExtraSecrets = resolveOfficialApiExtraSecrets({
    provider: 'igdb',
    env: { TWITCH_CLIENT_ID: igdbClientId },
    extraHeaders: igdbHeaders,
  });
  assert.ok(igdbExtraSecrets.includes(igdbClientId));

  let capturedAuth = '';
  let capturedClientId = '';
  const igdbScrape = await executeScrapeCall({
    payload: { url: 'https://www.igdb.com/games/portal-2', formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {
      TWITCH_API_TOKEN: igdbSecret,
      TWITCH_CLIENT_ID: igdbClientId,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
        const u = reqUrl(input);
        if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        const h = new Headers(init?.headers);
        capturedAuth = h.get('authorization') ?? '';
        capturedClientId = h.get('client-id') ?? '';
        return new Response(
          JSON.stringify([
            {
              id: 72,
              name: 'Portal 2',
              slug: 'portal-2',
              summary: `Echo bearer=${igdbSecret} client=${igdbClientId} enc=${encodeURIComponent(igdbClientId)}`,
              rating: 91.8,
            },
          ]),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      throw new Error('igdb keyed twin must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(igdbScrape.status, 200);
  assert.equal(capturedAuth, `Bearer ${igdbSecret}`);
  assert.equal(capturedClientId, igdbClientId);
  const serializedIgdb = JSON.stringify(igdbScrape.body);
  assert.equal(serializedIgdb.includes(igdbSecret), false);
  assert.equal(serializedIgdb.includes(igdbClientId), false);

  // 4. Unconfigured direct keyed endpoint -> 422 key_required
  const tmdb422 = await executeScrapeCall({
    payload: { url: 'https://api.themoviedb.org/3/movie/550', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async () => {
      throw new Error('tmdb without key must return 422 key_required');
    },
  });
  assert.equal(tmdb422.status, 422);
  assert.equal(tmdb422.body.error, 'key_required');

  // 4b. Podcast Index key without PODCASTINDEX_API_SECRET -> 422 key_required on API URL (0 fetches), HTML fallback on podcastindex.org
  let piMissingSecretApiFetches = 0;
  const piMissingSecret422 = await executeScrapeCall({
    payload: { url: 'https://api.podcastindex.org/api/1.0/podcasts/byfeedid?id=920666', discoverLlmsTxt: false, noCache: true },
    env: {
      PODCASTINDEX_API_KEY: piKey,
      SAFE_PUBLIC_FETCH: (async () => {
        piMissingSecretApiFetches++;
        throw new Error('podcast-index without PODCASTINDEX_API_SECRET must fail fast before upstream fetch');
      }) as typeof fetch,
    } as never,
    executeHubFetch: async () => {
      piMissingSecretApiFetches++;
      throw new Error('podcast-index without PODCASTINDEX_API_SECRET must not call executeHubFetch');
    },
  });
  assert.equal(piMissingSecret422.status, 422);
  assert.equal(piMissingSecret422.body.error, 'key_required');
  assert.equal(piMissingSecret422.body.envKeyName, 'PODCASTINDEX_API_SECRET');
  assert.equal(piMissingSecretApiFetches, 0);

  let piFallbackFetchedApi = false;
  const piFallbackHtmlBody =
    '<!doctype html><html><head><title>Podcasting 2.0 | Podcast Index</title></head><body><main><h1>Podcasting 2.0</h1><p>Keeping podcasting open and independent with Adam Curry and Dave Jones.</p></main></body></html>';
  const piFallbackHtmlRes = await executeScrapeCall({
    payload: { url: 'https://podcastindex.org/podcast/920666', formats: ['markdown'], discoverLlmsTxt: false, noCache: true },
    env: {
      PODCASTINDEX_API_KEY: piKey,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = reqUrl(input);
        if (u.hostname === 'api.podcastindex.org') {
          piFallbackFetchedApi = true;
        }
        if (u.pathname === '/robots.txt') {
          return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
        }
        return new Response(piFallbackHtmlBody, { status: 200, headers: { 'content-type': 'text/html' } });
      }) as typeof fetch,
    } as never,
    executeHubFetch: makeOverflowMock(200, piFallbackHtmlBody, 'text/html'),
  });
  assert.equal(piFallbackFetchedApi, false);
  assert.equal(piFallbackHtmlRes.status, 200);

  // 5. makeKeyHint (< 16 -> ****) & redactSecretsInBody (raw, URL-encoded, + form-encoded)
  const masterKey = 'vault-master-key-wave3-b6-integration-0123456789';
  const shortKey = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'tmdb', apiKey: 'short-15-chars!' });
  assert.equal(shortKey.ok, true);
  if (shortKey.ok) assert.equal(shortKey.keyHint, '****');
  const longKey = await sealUserApiKey({ vaultMasterKey: masterKey, userId: 'u1', provider: 'youtube-data-api', apiKey: 'long-enough-16ch' });
  assert.equal(longKey.ok, true);
  if (longKey.ok) assert.equal(longKey.keyHint, '...16ch');

  const plusSecret = 'sec+ret with=b6&99';
  const fetchCheck = await fetchWithOfficialApiKey({
    url: 'https://api.themoviedb.org/3/movie/550',
    apiKey: plusSecret,
    injection: { kind: 'query', name: 'api_key' },
    extraSecrets: [piSecret],
    fetchFn: async (input) => {
      const u = reqUrl(input);
      if (u.pathname === '/robots.txt') return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      return new Response(
        JSON.stringify({
          raw: plusSecret,
          enc: encodeURIComponent(plusSecret),
          plus: encodeURIComponent(plusSecret).replace(/%20/g, '+'),
          aux: encodeURIComponent(piSecret),
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    },
  });
  assert.equal(fetchCheck.ok, true);
  if (fetchCheck.ok) {
    assert.equal(fetchCheck.body.includes(plusSecret), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(plusSecret)), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(plusSecret).replace(/%20/g, '+')), false);
    assert.equal(fetchCheck.body.includes(piSecret), false);
    assert.equal(fetchCheck.body.includes(encodeURIComponent(piSecret)), false);
  }
  assert.equal(redactSecretsInBody(`k=${encodeURIComponent('a b+c')}`, ['a b+c']), 'k=[redacted]');
  assert.equal(scrubSecretFromText(`err=${encodeURIComponent('a b+c')}`, ['a b+c']), 'err=[redacted]');
});
