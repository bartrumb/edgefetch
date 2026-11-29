import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { createApiKeyVaultStore, type StoredUserApiKeyRow } from '../src/api-keys';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { resetOverflowRobotsCacheForTests } from '../src/overflow';
import { RequestTracer } from '../src/otel';
import { executeScrapeCall, isSameApiEndpointOriginAndPath, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { classifyContentState } from '../src/waf';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2C_IP_ARCHIVES_IDS = [
  'uspto-patentsview',
  'uspto-tsdr',
  'uspto-ppubs',
  'copyright-office',
  'loc-gov',
  'chronicling-america',
  'national-archives',
  'dpla',
  'smithsonian-open-access',
  'hathitrust',
] as const;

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

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

test('Wave 2C Group C: All 10 IP, Archives & Culture adapter IDs registered in manifests and telemetry allowlists', () => {
  const registered = new Set(DECLARATIVE_SITE_ADAPTERS.map((a) => a.id));
  for (const id of WAVE2C_IP_ARCHIVES_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2C Group C manifest: ${id}`);
    assert.ok(KNOWN_TELEMETRY_ADAPTER_IDS.has(id), `Missing KNOWN_TELEMETRY_ADAPTER_IDS entry: ${id}`);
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

test('Wave 2C Group C: Routing, loc-gov vs chronicling-america coexistence, PPUBS & HathiTrust policies (#121-130)', () => {
  // #123 uspto-ppubs: exampleUrls use https://ppubs.uspto.gov/basic/ (never retired patft or scheme-downgrading ppubsbasic.html)
  const ppubs = DECLARATIVE_SITE_ADAPTERS.find((a) => a.id === 'uspto-ppubs');
  assert.ok(ppubs);
  assert.ok(ppubs.exampleUrls.includes('https://ppubs.uspto.gov/basic/'));
  for (const ex of ppubs.exampleUrls) {
    assert.equal(ex.includes('patft.uspto.gov'), false);
    assert.equal(ex.includes('ppubsbasic.html'), false);
  }
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Patent Public Search</title></head><body><div class="layout"></div><noscript>Enable JavaScript</noscript></body></html>',
      'https://ppubs.uspto.gov/pubwebapp/',
      '',
    ),
    null,
  );

  // #124 copyright-office: detailed-record rewrites to keyless simple_search_dsl API
  const coTwin = resolveSiteExtractorTwin('https://publicrecords.copyright.gov/detailed-record/voyager_32941460');
  assert.equal(coTwin?.id, 'copyright-office');
  assert.equal(coTwin?.authMode, 'pub');
  assert.equal(
    coTwin?.fetchUrl,
    'https://api.publicrecords.copyright.gov/search_service_external/simple_search_dsl?query=voyager_32941460&page_number=1&records_per_page=5',
  );

  // #125 loc-gov & #126 chronicling-america: coexistence, strict_robots, min_interval_ms >= 5000, direct www.loc.gov twin
  const locPol = resolveAdapterPolicyForUrl('https://www.loc.gov/item/2014645520/');
  assert.equal(locPol.strictRobots, true);
  assert.ok((locPol.minIntervalMs ?? 0) >= 5000);
  const locTwin = resolveSiteExtractorTwin('https://loc.gov/item/2014645520/');
  assert.equal(locTwin?.id, 'loc-gov');
  assert.equal(locTwin?.fetchUrl, 'https://www.loc.gov/item/2014645520/?fo=json');
  assert.equal(resolveSiteExtractorTwin('https://www.loc.gov/search/?q=lincoln'), null);

  const caPol = resolveAdapterPolicyForUrl('https://chroniclingamerica.loc.gov/lccn/sn83030214.json');
  assert.equal(caPol.strictRobots, true);
  assert.ok((caPol.minIntervalMs ?? 0) >= 5000);
  const caColTwin = resolveSiteExtractorTwin('https://www.loc.gov/collections/chronicling-america/');
  assert.equal(caColTwin?.id, 'chronicling-america');
  assert.equal(caColTwin?.fetchUrl, 'https://www.loc.gov/collections/chronicling-america/?fo=json');
  const caLccnTwin = resolveSiteExtractorTwin('https://chroniclingamerica.loc.gov/lccn/sn83030214.json');
  assert.equal(caLccnTwin?.id, 'chronicling-america');
  assert.equal(caLccnTwin?.fetchUrl, 'https://www.loc.gov/item/sn83030214/?fo=json');
  assert.equal(
    isTrustedTwinRedirectUrl('chronicling-america', caLccnTwin!.fetchUrl, { finalUrl: caLccnTwin!.fetchUrl }),
    true,
  );

  // #128 dpla: Crawl-delay >= 2000ms
  const dplaPol = resolveAdapterPolicyForUrl('https://dp.la/item/c3e08f4945e5b7d26386942a4a7f24a2');
  assert.ok((dplaPol.minIntervalMs ?? 0) >= 2000);

  // #130 hathitrust: strictRobots false + minIntervalMs >= 1000
  const htPol = resolveAdapterPolicyForUrl('https://catalog.hathitrust.org/api/volumes/brief/oclc/424023.json');
  assert.equal(Boolean(htPol.strictRobots), false);
  assert.ok((htPol.minIntervalMs ?? 0) >= 1000);
});

test('Wave 2C Group C: All 10 adapter fixtures pass positive & >=4 negative checks', () => {
  for (const slug of WAVE2C_IP_ARCHIVES_IDS) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as {
      adapterId: string;
      mode: 'twin' | 'html';
      inputUrl: string;
      expectedFetchUrl?: string;
      mockPayload: string;
      expectTitleIncludes?: string;
      expectMarkdownIncludes: string[];
      negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
    };
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    if (fx.mode === 'twin') {
      const twin = resolveSiteExtractorTwin(fx.inputUrl);
      assert.ok(twin && twin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
      if (fx.expectedFetchUrl) {
        assert.equal(twin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
      }
      const out = twin.formatTwin(fx.mockPayload, fx.inputUrl, noopHtmlToMd);
      assert.ok(out && out.markdown.trim().length > 0, `${slug}: positive formatTwin returned null/empty`);
      if (fx.expectTitleIncludes) {
        assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      for (const nc of fx.negativeCases) {
        if (nc.finalUrl && nc.finalUrl !== fx.inputUrl) {
          assert.equal(
            isTrustedTwinRedirectUrl(slug, fx.expectedFetchUrl || fx.inputUrl, { finalUrl: nc.finalUrl }),
            false,
            `${slug}:${nc.name} redirect to ${nc.finalUrl} must be rejected`,
          );
        } else {
          const neg = twin.formatTwin(nc.payload, fx.inputUrl, noopHtmlToMd);
          assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} must return null/empty`);
        }
      }
    } else {
      const out = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
      assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extract failed`);
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(out.markdown.includes(needle), `${slug}: HTML markdown missing "${needle}"`);
      }
      for (const nc of fx.negativeCases) {
        const neg = postExtractHtml(nc.payload, nc.finalUrl || fx.inputUrl, '');
        assert.equal(Boolean(neg && neg.extractorId === slug), false, `${slug}:${nc.name} must not match HTML extractor`);
      }
    }
  }
});

test('Wave 2C Group C: Unconfigured keyed APIs (#121, #122, #127, #128, #129) return 422 key_required + RequestTracer spans, while #122 statusview falls back to HTML', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  assert.equal(
    isSameApiEndpointOriginAndPath(
      'https://tsdrapi.uspto.gov/ts/cd/casestatus/sn78787878/info.json',
      'https://tsdr.uspto.gov/statusview/sn78787878',
    ),
    false,
  );

  const keyedCases = [
    { url: 'https://api.uspto.gov/api/v1/patent/applications/16330077', adapter: 'uspto-patentsview' },
    { url: 'https://tsdrapi.uspto.gov/ts/cd/casestatus/sn78787878/info.json', adapter: 'uspto-tsdr' },
    { url: 'https://catalog.archives.gov/api/v2/records/search?q=constitution', adapter: 'national-archives' },
    { url: 'https://api.dp.la/v2/items?q=kittens', adapter: 'dpla' },
    { url: 'https://api.si.edu/openaccess/api/v1.0/search?q=apollo', adapter: 'smithsonian-open-access' },
  ];

  for (const tc of keyedCases) {
    let hubFetchCalls = 0;
    const scrapeTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await scrapeTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: tc.url, discoverLlmsTxt: false },
        env: {},
        tracer: scrapeTracer,
        executeHubFetch: async () => {
          hubFetchCalls++;
          throw new Error(`unconfigured ${tc.adapter} scrape must never call executeHubFetch`);
        },
      });
      assert.equal(res.status, 422, `${tc.adapter} scrape expected 422`);
      assert.equal(res.body.error, 'key_required');
    });
    assert.equal(hubFetchCalls, 0);
    assert.equal(
      scrapeTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      tc.adapter,
    );

    const extractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    await extractTracer.withSpan('edgefetch.extract', async () => {
      const res = await executeExtractCall({
        payload: { urls: [tc.url] },
        env: {},
        tracer: extractTracer,
        executeHubFetch: async () => {
          hubFetchCalls++;
          throw new Error(`unconfigured ${tc.adapter} extract must never call executeHubFetch`);
        },
      });
      assert.equal(res.status, 422, `${tc.adapter} extract expected 422`);
      assert.equal(res.body.error, 'key_required');
    });
    assert.equal(hubFetchCalls, 0);
    assert.equal(
      extractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      tc.adapter,
    );
  }

  // #122 Keyless HTML fallback on https://tsdr.uspto.gov/statusview/sn78787878
  const tsdrStatusHTML = `<!doctype html><html><head><title>Trademark Status &amp; Document Retrieval</title></head><body><li class="tabCot" id="statusTab"><div id="summary" number="78787878"><div class="row"><div class="key">Mark:</div><div class="value markText">MAC MEMPHIS ATHLETIC CAMPUS</div></div><div class="row"><div class="key">US Serial Number:</div><div class="value">78787878</div></div><div class="row"><div class="key">Application Filing Date:</div><div class="value">Jan. 09, 2006</div></div></div></li></body></html>`;
  const tsdrTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let tsdrFallback!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await tsdrTracer.withSpan('edgefetch.scrape', async () => {
    tsdrFallback = await executeScrapeCall({
      payload: { url: 'https://tsdr.uspto.gov/statusview/sn78787878', discoverLlmsTxt: false },
      env: {},
      tracer: tsdrTracer,
      executeHubFetch: async (_target, body) => {
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, outcome: 'ok', status: 200, contentType: 'text/html', body: tsdrStatusHTML }],
          }),
        };
      },
    });
  });
  assert.equal(tsdrFallback.status, 200);
  assert.equal(tsdrFallback.body.extractorId, 'uspto-tsdr');
  assert.ok(String(tsdrFallback.body.markdown).includes('MAC MEMPHIS ATHLETIC CAMPUS'));
  assert.equal(
    tsdrTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'uspto-tsdr',
  );
});

test('Wave 2C Group C: Vault/private cache isolation, key injection & zero secret leak across scrape & extract', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const masterKey = 'wave2c_ip_archives_vault_key_32ch!';
  const vault = createMemoryVaultStore();

  await vault.setApiKey({ userId: 'userA', provider: 'uspto-patentsview', apiKey: 'odp_secret_A_1111', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'userA', provider: 'uspto-tsdr', apiKey: 'tsdr_secret_A_2222', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'userA', provider: 'national-archives', apiKey: 'nara_secret_A_3333', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'userA', provider: 'dpla', apiKey: 'dpla_secret_A_4444', vaultMasterKey: masterKey });
  await vault.setApiKey({ userId: 'userA', provider: 'api-data-gov', apiKey: 'datagov_secret_A_5555', vaultMasterKey: masterKey });

  // 1. #121 USPTO ODP X-Api-Key via Vault + private cache isolation
  const odpFx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'uspto-patentsview.json'), 'utf8'));
  const odpTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let odpRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await odpTracer.withSpan('edgefetch.scrape', async () => {
    odpRes = await executeScrapeCall({
      payload: { url: odpFx.inputUrl, maxAgeMs: 600_000, discoverLlmsTxt: false },
      env: {
        ARTIFACTS: bucket,
        API_KEY_VAULT_MASTER_KEY: masterKey,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const hdrs = new Headers(init?.headers);
          assert.equal(hdrs.get('x-api-key'), 'odp_secret_A_1111');
          return new Response(odpFx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
        }) as typeof fetch,
      } as never,
      userId: 'userA',
      apiKeyVaultStore: vault,
      tracer: odpTracer,
    });
  });
  assert.equal(odpRes.status, 200);
  assert.equal(odpRes.body.visibility, 'private');
  assert.equal(odpRes.body.extractorId, 'uspto-patentsview');
  assert.equal(JSON.stringify(odpRes.body).includes('odp_secret_A_1111'), false);
  assert.equal(JSON.stringify(odpTracer.getRecordedSpans()).includes('odp_secret_A_1111'), false);
  assert.equal(
    odpTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'uspto-patentsview',
  );

  // User B misses User A's private cache
  const odpMissB = await executeScrapeCall({
    payload: { url: odpFx.inputUrl, maxAgeMs: 600_000, discoverLlmsTxt: false },
    env: { ARTIFACTS: bucket, API_KEY_VAULT_MASTER_KEY: masterKey },
    userId: 'userB',
    apiKeyVaultStore: vault,
    executeHubFetch: async () => {
      throw new Error('userB must not hit userA private cache');
    },
  });
  assert.equal(odpMissB.status, 422);

  // 2. #122 TSDR USPTO-API-KEY header, #127 NARA X-Api-Key, #128 DPLA ?api_key=, #129 Smithsonian X-Api-Key in executeExtractCall
  const extractChecks = [
    {
      url: 'https://tsdrapi.uspto.gov/ts/cd/casestatus/sn78787878/info.json',
      adapter: 'uspto-tsdr',
      secret: 'tsdr_secret_A_2222',
      slug: 'uspto-tsdr',
      verifyReq: (u: string, hdrs: Headers) => {
        assert.equal(hdrs.get('uspto-api-key'), 'tsdr_secret_A_2222');
      },
    },
    {
      url: 'https://catalog.archives.gov/api/v2/records/search?naId=1667751',
      adapter: 'national-archives',
      secret: 'nara_secret_A_3333',
      slug: 'national-archives',
      verifyReq: (u: string, hdrs: Headers) => {
        assert.equal(hdrs.get('x-api-key'), 'nara_secret_A_3333');
      },
    },
    {
      url: 'https://api.dp.la/v2/items?q=kittens',
      adapter: 'dpla',
      secret: 'dpla_secret_A_4444',
      slug: 'dpla',
      verifyReq: (u: string) => {
        assert.equal(new URL(u).searchParams.get('api_key'), 'dpla_secret_A_4444');
      },
    },
    {
      url: 'https://api.si.edu/openaccess/api/v1.0/search?q=apollo',
      adapter: 'smithsonian-open-access',
      secret: 'datagov_secret_A_5555',
      slug: 'smithsonian-open-access',
      verifyReq: (_u: string, hdrs: Headers) => {
        assert.equal(hdrs.get('x-api-key'), 'datagov_secret_A_5555');
      },
    },
  ];

  for (const ec of extractChecks) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${ec.slug}.json`), 'utf8'));
    const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
    await tracer.withSpan('edgefetch.extract', async () => {
      exRes = await executeExtractCall({
        payload: { urls: [ec.url], maxAgeMs: 60_000 },
        env: {
          ARTIFACTS: bucket,
          API_KEY_VAULT_MASTER_KEY: masterKey,
          SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
            const u = String(input);
            if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
            ec.verifyReq(u, new Headers(init?.headers));
            return new Response(fx.mockPayload, { status: 200, headers: { 'content-type': 'application/json' } });
          }) as typeof fetch,
        } as never,
        userId: 'userA',
        apiKeyVaultStore: vault,
        tracer,
        executeHubFetch: async () => {
          throw new Error(`keyed ${ec.adapter} extract must use fetchWithOfficialApiKey`);
        },
      });
    });
    assert.equal(exRes.status, 200, `${ec.adapter} extract failed`);
    assert.equal(exRes.body.visibility, 'private');
    assert.equal(JSON.stringify(exRes.body).includes(ec.secret), false);
    const spans = tracer.getRecordedSpans();
    assert.equal(JSON.stringify(spans).includes(ec.secret), false);
    assert.equal(spans.find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], ec.adapter);
  }
});

test('Wave 2C Group C: #130 HathiTrust empty {"records":{},"items":[]} non-active + keyless adapters RequestTracer spans (#124, #125, #126, #130)', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const emptyHathi = '{"records":{},"items":[]}';
  const htTwin = resolveSiteExtractorTwin('https://catalog.hathitrust.org/api/volumes/brief/oclc/999999999999.json');
  assert.equal(htTwin?.id, 'hathitrust');
  assert.equal(htTwin?.formatTwin(emptyHathi, 'https://catalog.hathitrust.org/api/volumes/brief/oclc/999999999999.json', noopHtmlToMd), null);

  const cs = classifyContentState({
    status: 200,
    url: 'https://catalog.hathitrust.org/api/volumes/brief/oclc/999999999999.json',
    finalUrl: 'https://catalog.hathitrust.org/api/volumes/brief/oclc/999999999999.json',
    rawHtml: emptyHathi,
    markdown: '',
  });
  assert.notEqual(cs.state, 'active', 'HathiTrust empty {"records":{},"items":[]} must NEVER classify as active');

  // Verify keyless public adapters emit edgefetch.adapter_id in both executeScrapeCall and executeExtractCall
  for (const tc of [
    { slug: 'uspto-ppubs', contentType: 'text/html' },
    { slug: 'copyright-office', contentType: 'application/json' },
    { slug: 'loc-gov', contentType: 'application/json' },
    { slug: 'chronicling-america', contentType: 'application/json' },
    { slug: 'hathitrust', contentType: 'application/json' },
  ] as const) {
    const slug = tc.slug;
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8'));
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;

    const scrapeTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await scrapeTracer.withSpan('edgefetch.scrape', async () => {
      const res = await executeScrapeCall({
        payload: { url: fx.inputUrl, discoverLlmsTxt: false },
        env: {},
        tracer: scrapeTracer,
        executeHubFetch: async () => ({
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [{ id: `${slug}-scrape`, url: fetchUrl, outcome: 'ok', status: 200, contentType: tc.contentType, body: fx.mockPayload }],
          }),
        }),
      });
      assert.equal(res.status, 200, `${slug} scrape failed`);
      assert.equal(res.body.extractorId, slug);
    });
    assert.equal(
      scrapeTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      slug,
    );

    const extractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    await extractTracer.withSpan('edgefetch.extract', async () => {
      const res = await executeExtractCall({
        payload: { urls: [fx.inputUrl] },
        env: {},
        tracer: extractTracer,
        executeHubFetch: async (_target, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          return {
            status: 200,
            via: 'hub:overflow',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: fetchUrl, outcome: 'ok', status: 200, contentType: tc.contentType, body: fx.mockPayload }],
            }),
          };
        },
      });
      assert.equal(res.status, 200, `${slug} extract failed`);
    });
    assert.equal(
      extractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      slug,
    );
  }
});

test('Wave 2C Group C Remediations: loc-gov /error redirect, hathitrust empty JSON, and uspto-ppubs empty div.layout SPA shell are non-active in executeScrapeCall & executeExtractCall', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. loc-gov redirect to /error (status 200, generic "Error" body) -> soft_404 in both scrape & extract
  const locInputUrl = 'https://www.loc.gov/item/2014645520/';
  const locErrorUrl = 'https://www.loc.gov/error';
  const locErrHtml = '<!doctype html><html><head><title>Error</title></head><body><h1>Error</h1><p>Something went wrong on this request.</p></body></html>';
  const locScrape = await executeScrapeCall({
    payload: { url: locInputUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, finalUrl: locErrorUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: locErrHtml }],
        }),
      };
    },
  });
  assert.equal(locScrape.status, 200);
  assert.equal(locScrape.body.contentState, 'soft_404');

  const locExtract = await executeExtractCall({
    payload: { urls: [locInputUrl] },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, finalUrl: locErrorUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: locErrHtml }],
        }),
      };
    },
  });
  assert.equal(locExtract.status, 200);
  assert.equal((locExtract.body.results as Array<{ contentState?: string }>)[0]?.contentState, 'soft_404');

  // 2. HathiTrust empty {"records":{},"items":[]} -> empty_shell in both scrape & extract
  const hathiUrl = 'https://catalog.hathitrust.org/api/volumes/brief/oclc/999999999.json';
  const emptyHathi = '{"records":{},"items":[]}';
  const hathiScrape = await executeScrapeCall({
    payload: { url: hathiUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'hathi-neg-s', url: hathiUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: emptyHathi }],
      }),
    }),
  });
  assert.equal(hathiScrape.status, 200);
  assert.equal(hathiScrape.body.contentState, 'empty_shell');

  const hathiExtract = await executeExtractCall({
    payload: { urls: [hathiUrl] },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: hathiUrl, outcome: 'ok', status: 200, contentType: 'application/json', body: emptyHathi }],
        }),
      };
    },
  });
  assert.equal(hathiExtract.status, 200);
  assert.equal((hathiExtract.body.results as Array<{ contentState?: string }>)[0]?.contentState, 'empty_shell');

  // 3. USPTO PPUBS empty <div class="layout"></div> SPA shell with renderMode: 'off' -> empty_shell in both scrape & extract
  const ppubsUrl = 'https://ppubs.uspto.gov/basic/';
  const ppubsSpaHtml = '<!doctype html><html><head><title>Patent Public Search</title></head><body><div class="layout"></div><script src="main.js"></script></body></html>';
  const ppubsScrape = await executeScrapeCall({
    payload: { url: ppubsUrl, renderMode: 'off', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'ppubs-neg-s', url: ppubsUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: ppubsSpaHtml }],
      }),
    }),
  });
  assert.equal(ppubsScrape.status, 200);
  assert.equal(ppubsScrape.body.contentState, 'empty_shell');

  const ppubsExtract = await executeExtractCall({
    payload: { urls: [ppubsUrl], renderMode: 'off' },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: ppubsUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: ppubsSpaHtml }],
        }),
      };
    },
  });
  assert.equal(ppubsExtract.status, 200);
  assert.equal((ppubsExtract.body.results as Array<{ contentState?: string }>)[0]?.contentState, 'empty_shell');
});
