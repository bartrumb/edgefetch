import { resetOverflowRobotsCacheForTests } from './helpers/fake-node';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';

import { RequestTracer } from '../src/otel';
import { executeScrapeCall, isSameApiEndpointOriginAndPath, isTrustedTwinRedirectUrl } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2C_ECON_IDS = [
  'fred',
  'bls',
  'bea',
  'census',
  'eia',
  'usda-nass-fdc',
  'college-scorecard',
  'nces-ipeds',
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

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

test('Wave 2C Cat K: All 8 Economy & Statistics adapter IDs registered in manifests and telemetry allowlists', () => {
  const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
  for (const id of WAVE2C_ECON_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2C Cat K manifest: ${id}`);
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

test('Wave 2C Cat K: Routing, path-scoping, policies & robots guardrails for #87-94', () => {
  // #87 fred: file_type=json forced on API twin + minIntervalMs >= 1000
  const fredPol = resolveAdapterPolicyForUrl('https://fred.stlouisfed.org/series/GDP');
  assert.ok((fredPol.minIntervalMs ?? 0) >= 1000, 'fred must honor >= 1000ms crawl-delay');
  const fredApiTwin = resolveSiteExtractorTwin('https://api.stlouisfed.org/fred/series?series_id=GDP');
  assert.equal(fredApiTwin?.id, 'fred');
  assert.ok(fredApiTwin?.fetchUrl.includes('file_type=json'), `fred twin must force file_type=json: ${fredApiTwin?.fetchUrl}`);
  const fredPageTwin = resolveSiteExtractorTwin('https://fred.stlouisfed.org/series/GDP');
  assert.equal(fredPageTwin?.id, 'fred');
  assert.equal(
    fredPageTwin?.fetchUrl,
    'https://api.stlouisfed.org/fred/series/observations?series_id=GDP&file_type=json&limit=25&sort_order=desc',
  );

  // #88 bls: v1 pub vs v2 key + strictRobots
  const blsV1 = resolveSiteExtractorTwin('https://api.bls.gov/publicAPI/v1/timeseries/data/CUUR0000SA0');
  const blsV2 = resolveSiteExtractorTwin('https://api.bls.gov/publicAPI/v2/timeseries/data/CUUR0000SA0');
  assert.equal(blsV1?.id, 'bls');
  assert.equal(blsV1?.authMode, 'pub');
  assert.equal(blsV2?.id, 'bls');
  assert.equal(blsV2?.authMode, 'key');
  assert.equal(resolveAdapterPolicyForUrl('https://api.bls.gov/publicAPI/v1/timeseries/data/CUUR0000SA0').strictRobots, true);

  // #90 census: /data/{year}/... is key, /data.json is pub, /data/missing_key.html does NOT resolve
  const censusDataTwin = resolveSiteExtractorTwin('https://api.census.gov/data/2023/acs/acs1?get=NAME,B01001_001E&for=state:06');
  const censusDcatTwin = resolveSiteExtractorTwin('https://api.census.gov/data.json');
  assert.equal(censusDataTwin?.authMode, 'key');
  assert.equal(censusDcatTwin?.authMode, 'pub');
  assert.equal(resolveSiteExtractorTwin('https://api.census.gov/data/missing_key.html'), null);

  // #93 college-scorecard: strictly scoped to api.data.gov/ed/collegescorecard
  const scTwin = resolveSiteExtractorTwin('https://api.data.gov/ed/collegescorecard/v1/schools?id=166027');
  assert.equal(scTwin?.id, 'college-scorecard');
  assert.equal(scTwin?.authMode, 'key');
  assert.ok(scTwin?.fetchUrl.includes('fields='), 'college-scorecard twin must set default fields=');
  assert.ok(scTwin?.fetchUrl.includes('per_page=10'), 'college-scorecard twin must set default per_page=10');
  assert.equal(resolveSiteExtractorTwin('https://api.data.gov/nasa/planetary/apod'), null);

  // #94 nces-ipeds: strictRobots + minIntervalMs >= 1000 + never /collegenavigator/ in exampleUrls
  const ncesAdapter = getDeclarativeSiteAdapters().find((a) => a.id === 'nces-ipeds');
  assert.ok(ncesAdapter);
  for (const ex of ncesAdapter.exampleUrls) {
    assert.equal(ex.toLowerCase().includes('/collegenavigator/'), false, `nces-ipeds exampleUrls must never include /collegenavigator/: ${ex}`);
  }
  const ncesPol = resolveAdapterPolicyForUrl('https://nces.ed.gov/ipeds/use-the-data');
  assert.equal(ncesPol.strictRobots, true);
  assert.ok((ncesPol.minIntervalMs ?? 0) >= 1000);
});

test('Wave 2C Cat K: All 8 adapter fixtures pass positive & >=4 negative checks', () => {
  for (const slug of WAVE2C_ECON_IDS) {
    const fx = JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as {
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
  }
});

test('Wave 2C Cat K: #92 usda-nass-fdc injects ?key= on quickstats.nass.usda.gov and ?api_key= on api.nal.usda.gov', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const seenRequests: string[] = [];

  const fdcRes = await executeScrapeCall({
    payload: {
      url: 'https://api.nal.usda.gov/fdc/v1/food/171705',
      apiKeys: { 'usda-nass-fdc': 'secret_usda_fdc_12345' },
      discoverLlmsTxt: false,
    },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = String(input);
        seenRequests.push(u);
        if (u.endsWith('/robots.txt')) {
          return new Response('User-agent: *\nDisallow:\n', { status: 200 });
        }
        const parsed = new URL(u);
        assert.equal(parsed.searchParams.get('api_key'), 'secret_usda_fdc_12345', `FDC must inject ?api_key=, got ${u}`);
        assert.equal(parsed.searchParams.get('key'), null, `FDC must NOT inject ?key=, got ${u}`);
        return new Response(
          JSON.stringify({
            fdcId: 171705,
            description: 'Avocados, raw, all commercial varieties',
            dataType: 'SR Legacy',
            publicationDate: '4/1/2019',
            foodNutrients: [{ nutrient: { id: 1008, name: 'Energy', unitName: 'kcal' }, amount: 160 }],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    userId: 'user-usda-1',
    executeHubFetch: async () => {
      throw new Error('authenticated FDC twin must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(fdcRes.status, 200);
  assert.equal(fdcRes.body.visibility, 'private');
  assert.equal(JSON.stringify(fdcRes.body).includes('secret_usda_fdc_12345'), false);
  assert.ok(String(fdcRes.body.markdown).includes('Avocados'));

  const nassRes = await executeScrapeCall({
    payload: {
      url: 'https://quickstats.nass.usda.gov/api/api_GET/?commodity_desc=CORN&year=2023&state_alpha=IA',
      apiKeys: { 'usda-nass-fdc': 'secret_usda_nass_67890' },
      discoverLlmsTxt: false,
    },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = String(input);
        seenRequests.push(u);
        if (u.endsWith('/robots.txt')) {
          // Use Allow: / in mock to verify query parameter injection behavior cleanly
          return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        }
        const parsed = new URL(u);
        assert.equal(parsed.searchParams.get('key'), 'secret_usda_nass_67890', `QuickStats must inject ?key=, got ${u}`);
        assert.equal(parsed.searchParams.get('api_key'), null, `QuickStats must NOT inject ?api_key=, got ${u}`);
        return new Response(
          JSON.stringify({
            data: [{ commodity_desc: 'CORN', statisticcat_desc: 'PRODUCTION', state_alpha: 'IA', year: '2023', Value: '2,523,600,000', unit_desc: 'BU' }],
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }) as typeof fetch,
    } as never,
    userId: 'user-usda-2',
    executeHubFetch: async () => {
      throw new Error('authenticated QuickStats twin must use fetchWithOfficialApiKey');
    },
  });
  assert.equal(nassRes.status, 200);
  assert.equal(nassRes.body.visibility, 'private');
  assert.equal(JSON.stringify(nassRes.body).includes('secret_usda_nass_67890'), false);
  assert.ok(String(nassRes.body.markdown).includes('CORN'));
  assert.ok(seenRequests.some((u) => u.includes('api.nal.usda.gov')));
  assert.ok(seenRequests.some((u) => u.includes('quickstats.nass.usda.gov')));
});

test('Wave 2C Cat K: #89 BEA 0 B body, #90 Census 302 missing_key.html block, #93 College Scorecard X-Api-Key & #94 NCES strict robots', async () => {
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

test('Wave 2C Cat K: Unconfigured #87 fred, #92 usda-nass-fdc & #93 college-scorecard return 422 key_required with 0 executeHubFetch calls + RequestTracer spans', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // Verify origin+path parity helper distinguishes modified query params from distinct HTML->API paths
  assert.equal(
    isSameApiEndpointOriginAndPath(
      'https://api.stlouisfed.org/fred/series/observations?file_type=json&series_id=GDP',
      'https://api.stlouisfed.org/fred/series/observations?series_id=GDP&file_type=json',
    ),
    true,
  );
  assert.equal(
    isSameApiEndpointOriginAndPath(
      'https://api.stlouisfed.org/fred/series/observations?series_id=GDP&file_type=json&limit=25&sort_order=desc',
      'https://fred.stlouisfed.org/series/GDP',
    ),
    false,
  );

  const unconfiguredCases = [
    {
      url: 'https://api.stlouisfed.org/fred/series/observations?series_id=GDP&file_type=json',
      adapter: 'fred',
    },
    {
      url: 'https://quickstats.nass.usda.gov/api/api_GET/?commodity_desc=CORN&year=2023&state_alpha=IA',
      adapter: 'usda-nass-fdc',
    },
    {
      url: 'https://api.data.gov/ed/collegescorecard/v1/schools?id=166027',
      adapter: 'college-scorecard',
    },
  ];

  for (const tc of unconfiguredCases) {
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
      assert.equal(res.body.error, 'key_required', `${tc.adapter} scrape expected key_required`);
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
      assert.equal(res.body.error, 'key_required', `${tc.adapter} extract expected key_required`);
    });
    assert.equal(hubFetchCalls, 0);
    assert.equal(
      extractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      tc.adapter,
    );
  }

  // HTML -> API twin (fred.stlouisfed.org/series/GDP) still falls back cleanly to HTML when unconfigured
  const fredHtmlSeen: string[] = [];
  const fredHtmlFallback = await executeScrapeCall({
    payload: { url: 'https://fred.stlouisfed.org/series/GDP', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      fredHtmlSeen.push(req.url);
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
              body: '<!doctype html><html><head><title>Gross Domestic Product (GDP) | FRED</title></head><body><main><h1>Gross Domestic Product (GDP)</h1><p>Units: Billions of Dollars, Seasonally Adjusted Annual Rate</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(fredHtmlFallback.status, 200);
  assert.deepEqual(fredHtmlSeen, ['https://fred.stlouisfed.org/series/GDP']);
});

test('Wave 2C Cat K: executeExtractCall #93 college-scorecard & #92 quickstats resolve apiKeys, inject keys, emit edgefetch.adapter_id & leak zero secrets', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const bucket = createMemoryR2Bucket();
  const secretKey = 'CALLER_SECRET_DATAGOV_XYZ';
  let sawApiKeyHeader = false;
  const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let extractRes!: Awaited<ReturnType<typeof executeExtractCall>>;

  await tracer.withSpan('edgefetch.extract', async () => {
    extractRes = await executeExtractCall({
      payload: {
        urls: ['https://api.data.gov/ed/collegescorecard/v1/schools?id=166027'],
        apiKeys: { 'api-data-gov': secretKey },
        maxAgeMs: 60_000,
      },
      env: {
        ARTIFACTS: bucket,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const hdrs = new Headers(init?.headers);
          if (hdrs.get('x-api-key') === secretKey) sawApiKeyHeader = true;
          assert.equal(hdrs.get('x-api-key'), secretKey);
          return new Response(
            JSON.stringify({
              metadata: { page: 0, total: 1, per_page: 10 },
              results: [
                {
                  id: 166027,
                  'school.name': 'Harvard University',
                  'school.city': 'Cambridge',
                  'school.state': 'MA',
                  'latest.student.size': 7601,
                },
              ],
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      userId: 'user-econ-extract',
      tracer,
      executeHubFetch: async () => {
        throw new Error('keyed college-scorecard extract must use fetchWithOfficialApiKey');
      },
    });
  });

  assert.equal(extractRes.status, 200);
  assert.equal(extractRes.body.visibility, 'private');
  assert.equal(sawApiKeyHeader, true);
  assert.equal(JSON.stringify(extractRes.body).includes(secretKey), false);
  const results = extractRes.body.results as Array<{ chunks?: Array<{ text: string }> }>;
  assert.ok(results[0]?.chunks?.some((c) => c.text.includes('Harvard University')));

  const spans = tracer.getRecordedSpans();
  assert.equal(JSON.stringify(spans).includes(secretKey), false);
  assert.equal(spans.find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'], 'college-scorecard');

  // Verify #92 quickstats also works via executeExtractCall with ?key= injection & span attribute
  const nassSecret = 'NASS_EXTRACT_SECRET_456';
  const nassTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let nassRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await nassTracer.withSpan('edgefetch.extract', async () => {
    nassRes = await executeExtractCall({
      payload: {
        urls: ['https://quickstats.nass.usda.gov/api/api_GET/?commodity_desc=CORN&year=2023&state_alpha=IA'],
        apiKeys: { 'usda-nass-fdc': nassSecret },
      },
      env: {
        ARTIFACTS: bucket,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const parsed = new URL(u);
          assert.equal(parsed.searchParams.get('key'), nassSecret);
          return new Response(
            JSON.stringify({
              data: [{ commodity_desc: 'CORN', statisticcat_desc: 'PRODUCTION', state_alpha: 'IA', year: '2023', Value: '2,523,600,000', unit_desc: 'BU' }],
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      userId: 'user-econ-nass',
      tracer: nassTracer,
      executeHubFetch: async () => {
        throw new Error('keyed quickstats extract must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(nassRes.status, 200);
  assert.equal(JSON.stringify(nassRes.body).includes(nassSecret), false);
  assert.equal(JSON.stringify(nassTracer.getRecordedSpans()).includes(nassSecret), false);
  assert.equal(
    nassTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'usda-nass-fdc',
  );
});
