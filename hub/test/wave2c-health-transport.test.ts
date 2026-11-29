import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { resetOverflowRobotsCacheForTests } from '../src/overflow';
import { RequestTracer } from '../src/otel';
import { executeScrapeCall, isSameApiEndpointOriginAndPath, isTrustedTwinRedirectUrl, isTwinRedirectedToErrorPage } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2C_HEALTH_TRANSPORT_IDS = [
  'nppes-npi',
  'cms-data',
  'dailymed',
  'rxnorm-rxnav',
  'medlineplus',
  'cdc-wonder-healthdata',
  'hrsa-samhsa-locator',
  'fmcsa-safer',
  'faa-registry',
  'bts-transtats',
  'transitland-gtfs',
  'epa-fueleconomy',
  'auto-dealer-inventory',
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

test('Wave 2C Group A: All 13 Health & Transport adapter IDs registered in manifests and telemetry allowlists', () => {
  const registered = new Set(DECLARATIVE_SITE_ADAPTERS.map((a) => a.id));
  for (const id of WAVE2C_HEALTH_TRANSPORT_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2C Group A manifest: ${id}`);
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

test('Wave 2C Group A: Routing, Socrata coexistence, policies & DailyMed/FAA/Transitland guards', () => {
  // #96 cms-data: crawl-delay 10s & strictRobots
  const cmsPol = resolveAdapterPolicyForUrl('https://data.cms.gov/provider-data/api/1/metastore/schemas/dataset/items/mj5m-pzi6');
  assert.equal(cmsPol.strictRobots, true);
  assert.ok((cmsPol.minIntervalMs ?? 0) >= 10_000, 'cms-data must enforce >= 10000ms interval');

  // #97 dailymed: single SPL .json returns 415 so must NOT match; drugInfo.cfm upgrades to .xml
  assert.equal(
    resolveSiteExtractorTwin('https://dailymed.nlm.nih.gov/dailymed/services/v2/spls/0f3234b2-806e-4fab-99f5-b7d15177565b.json'),
    null,
    'dailymed must never route /spls/<setid>.json (returns 415)',
  );
  const dmTwin = resolveSiteExtractorTwin('https://dailymed.nlm.nih.gov/dailymed/drugInfo.cfm?setid=0f3234b2-806e-4fab-99f5-b7d15177565b');
  assert.equal(dmTwin?.id, 'dailymed');
  assert.equal(dmTwin?.kind, 'text');
  // DailyMed returns HTTP 406 on Accept: application/xml, text/xml, or text/plain, but HTTP 200 (application/xml) on Accept: text/html
  assert.equal(dmTwin?.accept, 'text/html');
  assert.equal(
    dmTwin?.fetchUrl,
    'https://dailymed.nlm.nih.gov/dailymed/services/v2/spls/0f3234b2-806e-4fab-99f5-b7d15177565b.xml',
  );

  // #100 cdc-wonder-healthdata coexists with socrata.yaml on data.cdc.gov
  const cdcViewsTwin = resolveSiteExtractorTwin('https://data.cdc.gov/api/views/9bhg-hcku.json');
  assert.equal(cdcViewsTwin?.id, 'cdc-wonder-healthdata');
  const cdcSocrataTwin = resolveSiteExtractorTwin('https://data.cdc.gov/d/9bhg-hcku');
  assert.equal(cdcSocrataTwin?.id, 'socrata');
  const hdTwin = resolveSiteExtractorTwin('https://healthdata.gov/d/j8mb-icvb');
  assert.equal(hdTwin?.id, 'cdc-wonder-healthdata');

  // #116 faa-registry: strictRobots + disallowed .asp ignored + MVC Search route extracted
  const faaPol = resolveAdapterPolicyForUrl('https://registry.faa.gov/aircraftinquiry/Search/NNumberResult?NNumberTxt=N101');
  assert.equal(faaPol.strictRobots, true);
  assert.equal(
    postExtractHtml(
      '<html><body><h1>Old ASP</h1><td data-label="Serial Number">123</td></body></html>',
      'https://registry.faa.gov/aircraftinquiry/NNum_results.asp?NNumbertxt=N101',
      '',
    ),
    null,
  );

  // #117 bts-transtats claims data.bts.gov cleanly
  const btsTwin = resolveSiteExtractorTwin('https://data.bts.gov/api/views/crem-w557.json');
  assert.equal(btsTwin?.id, 'bts-transtats');

  // #118 transitland-gtfs upgrades www.transit.land/data/feeds/{id} to apex transit.land
  const tlTwin = resolveSiteExtractorTwin('https://www.transit.land/data/feeds/f-9q9-bart');
  assert.equal(tlTwin?.id, 'transitland-gtfs');
  assert.equal(tlTwin?.authMode, 'key');
  assert.equal(tlTwin?.fetchUrl, 'https://transit.land/api/v2/rest/feeds/f-9q9-bart');

  // #120 auto-dealer-inventory does not false-positive on non-dealer /used/ pages
  assert.equal(
    postExtractHtml(
      '<html><head><title>Used Books</title></head><body><h1>Used Books</h1><p>Fiction and non-fiction.</p></body></html>',
      'https://example.com/used/books',
      '',
    ),
    null,
  );
});

test('Wave 2C Group A: All 13 adapter fixtures pass positive & >=4 negative checks', () => {
  for (const slug of WAVE2C_HEALTH_TRANSPORT_IDS) {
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
      assert.ok(out && out.extractorId === slug && out.markdown.trim().length > 0, `${slug}: positive HTML extraction failed`);
      if (fx.expectTitleIncludes) {
        assert.ok((out.title ?? '').includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      for (const nc of fx.negativeCases) {
        const negUrl = nc.finalUrl || fx.inputUrl;
        const neg = postExtractHtml(nc.payload, negUrl, '');
        assert.equal(Boolean(neg && neg.markdown.trim()), false, `${slug}:${nc.name} must return null/empty`);
      }
    }
  }
});

test('Wave 2C Group A: #115 fmcsa-safer & #118 transitland-gtfs 422 key_required vs HTML fallback, key injection, RequestTracer & zero secret leak', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  assert.equal(
    isSameApiEndpointOriginAndPath(
      'https://mobile.fmcsa.dot.gov/qc/services/carriers/44110',
      'https://safer.fmcsa.dot.gov/query.asp?query_param=USDOT&query_string=44110',
    ),
    false,
  );
  assert.equal(
    isSameApiEndpointOriginAndPath(
      'https://transit.land/api/v2/rest/feeds/f-9q9-bart',
      'https://www.transit.land/data/feeds/f-9q9-bart',
    ),
    false,
  );

  // 1. Direct API endpoints unconfigured -> 422 key_required + 0 executeHubFetch + edgefetch.adapter_id in both scrape & extract
  for (const tc of [
    { url: 'https://mobile.fmcsa.dot.gov/qc/services/carriers/44110', adapter: 'fmcsa-safer' },
    { url: 'https://transit.land/api/v2/rest/feeds?limit=1', adapter: 'transitland-gtfs' },
  ]) {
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
      assert.equal(res.status, 422);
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
      assert.equal(res.status, 422);
      assert.equal(res.body.error, 'key_required');
    });
    assert.equal(hubFetchCalls, 0);
    assert.equal(
      extractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      tc.adapter,
    );
  }

  // 2. HTML portals fall back cleanly to HTML when unconfigured
  const saferHtmlRes = await executeScrapeCall({
    payload: {
      url: 'https://safer.fmcsa.dot.gov/query.asp?searchtype=ANY&query_type=queryCarrierSnapshot&query_param=USDOT&query_string=44110',
      discoverLlmsTxt: false,
    },
    env: {},
    executeHubFetch: async (_target, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      assert.equal(
        req.url,
        'https://safer.fmcsa.dot.gov/query.asp?searchtype=ANY&query_type=queryCarrierSnapshot&query_param=USDOT&query_string=44110',
      );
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
              body: '<html><head><title>SAFER Web - Company Snapshot GREYHOUND LINES INC</title></head><body><table><tr><th>USDOT Number:</th><td>44110</td></tr><tr><th>Legal Name:</th><td>GREYHOUND LINES INC</td></tr></table></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(saferHtmlRes.status, 200);
  assert.equal(saferHtmlRes.body.extractorId, 'fmcsa-safer');
  assert.ok(String(saferHtmlRes.body.markdown).includes('GREYHOUND LINES INC'));

  const tlHtmlRes = await executeScrapeCall({
    payload: { url: 'https://www.transit.land/data/feeds/f-9q9-bart', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_target, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      assert.equal(req.url, 'https://www.transit.land/data/feeds/f-9q9-bart');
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
              body: '<!doctype html><html><head><title>Transitland • Bay Area Rapid Transit (BART) • GTFS feed</title></head><body><main><h1>Bay Area Rapid Transit (BART)</h1><p>GTFS feed f-9q9-bart serving the San Francisco Bay Area.</p></main></body></html>',
            },
          ],
        }),
      };
    },
  });
  assert.equal(tlHtmlRes.status, 200);
  assert.equal(tlHtmlRes.body.extractorId, 'transitland-gtfs');
  assert.ok(String(tlHtmlRes.body.markdown).includes('BART'));

  // 3. Configured keys inject ?webKey= (FMCSA) & apikey header (Transitland), emit edgefetch.adapter_id & leak zero secrets
  const bucket = createMemoryR2Bucket();
  const fmcsaSecret = 'FMCSA_WEBKEY_SECRET_12345';
  const fmcsaTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  let fmcsaRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
  await fmcsaTracer.withSpan('edgefetch.scrape', async () => {
    fmcsaRes = await executeScrapeCall({
      payload: {
        url: 'https://mobile.fmcsa.dot.gov/qc/services/carriers/44110',
        apiKeys: { 'fmcsa-safer': fmcsaSecret },
        discoverLlmsTxt: false,
      },
      env: {
        ARTIFACTS: bucket,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const parsed = new URL(u);
          assert.equal(parsed.searchParams.get('webKey'), fmcsaSecret);
          return new Response(
            JSON.stringify({
              content: { carrier: { dotNumber: 44110, legalName: 'GREYHOUND LINES INC', allowedToOperate: 'Y' } },
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      userId: 'user-fmcsa-1',
      tracer: fmcsaTracer,
      executeHubFetch: async () => {
        throw new Error('keyed fmcsa-safer must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(fmcsaRes.status, 200);
  assert.equal(fmcsaRes.body.visibility, 'private');
  assert.equal(JSON.stringify(fmcsaRes.body).includes(fmcsaSecret), false);
  assert.equal(JSON.stringify(fmcsaTracer.getRecordedSpans()).includes(fmcsaSecret), false);
  assert.equal(
    fmcsaTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
    'fmcsa-safer',
  );

  const tlSecret = 'TRANSITLAND_APIKEY_SECRET_67890';
  const tlExtractTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
  let tlExtractRes!: Awaited<ReturnType<typeof executeExtractCall>>;
  await tlExtractTracer.withSpan('edgefetch.extract', async () => {
    tlExtractRes = await executeExtractCall({
      payload: {
        urls: ['https://transit.land/api/v2/rest/feeds/f-9q9-bart'],
        apiKeys: { 'transitland-gtfs': tlSecret },
      },
      env: {
        ARTIFACTS: bucket,
        SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL, init?: RequestInit) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          const hdrs = new Headers(init?.headers);
          assert.equal(hdrs.get('apikey'), tlSecret);
          return new Response(
            JSON.stringify({
              feeds: [{ onestop_id: 'f-9q9-bart', name: 'Bay Area Rapid Transit (BART)', spec: 'gtfs' }],
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }) as typeof fetch,
      } as never,
      userId: 'user-tl-1',
      tracer: tlExtractTracer,
      executeHubFetch: async () => {
        throw new Error('keyed transitland-gtfs must use fetchWithOfficialApiKey');
      },
    });
  });
  assert.equal(tlExtractRes.status, 200);
  assert.equal(tlExtractRes.body.visibility, 'private');
  assert.equal(JSON.stringify(tlExtractRes.body).includes(tlSecret), false);
  assert.equal(JSON.stringify(tlExtractTracer.getRecordedSpans()).includes(tlSecret), false);
  assert.equal(
    tlExtractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
    'transitland-gtfs',
  );
});

test('Wave 2C Group A: RequestTracer emits edgefetch.adapter_id in executeScrapeCall & executeExtractCall for pub/html adapters', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  const traceCases = [
    { slug: 'nppes-npi', contentType: 'application/json' },
    { slug: 'cms-data', contentType: 'application/json' },
    { slug: 'dailymed', contentType: 'application/xml' },
    { slug: 'rxnorm-rxnav', contentType: 'application/json' },
    { slug: 'medlineplus', contentType: 'application/xml' },
    { slug: 'cdc-wonder-healthdata', contentType: 'application/json' },
    { slug: 'hrsa-samhsa-locator', contentType: 'application/json' },
    { slug: 'faa-registry', contentType: 'text/html' },
    { slug: 'bts-transtats', contentType: 'application/json' },
    { slug: 'epa-fueleconomy', contentType: 'application/json' },
    { slug: 'auto-dealer-inventory', contentType: 'text/html' },
  ] as const;

  for (const tc of traceCases) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${tc.slug}.json`), 'utf8')) as {
      inputUrl: string;
      expectedFetchUrl?: string;
      mockPayload: string;
    };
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
            results: [{ id: `${tc.slug}-s`, url: fetchUrl, outcome: 'ok', status: 200, contentType: tc.contentType, body: fx.mockPayload }],
          }),
        }),
      });
      assert.equal(res.status, 200, `${tc.slug} scrape failed`);
    });
    assert.equal(
      scrapeTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      tc.slug,
      `${tc.slug} scrape span missing edgefetch.adapter_id`,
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
      assert.equal(res.status, 200, `${tc.slug} extract failed`);
    });
    assert.equal(
      extractTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      tc.slug,
      `${tc.slug} extract span missing edgefetch.adapter_id`,
    );
  }
});

test('Wave 2C Group A Remediations: medlineplus empty XML, FMCSA Webkey error JSON, and bts-transtats /Homepage.asp redirect are non-active end-to-end', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. MedlinePlus empty <nlmSearchResult> -> empty_shell in both scrape & extract
  const emptyMedlineUrl = 'https://wsearch.nlm.nih.gov/ws/query?db=healthTopics&term=zzzznotfound999&retmax=2';
  const emptyMedlineXml = '<nlmSearchResult><term>zzzznotfound999</term><count>0</count><list num="0" start="0"/></nlmSearchResult>';
  const medScrape = await executeScrapeCall({
    payload: { url: emptyMedlineUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'med-neg-s', url: emptyMedlineUrl, outcome: 'ok', status: 200, contentType: 'application/xml', body: emptyMedlineXml }],
      }),
    }),
  });
  assert.equal(medScrape.status, 200);
  assert.equal(medScrape.body.contentState, 'empty_shell');

  const medExtract = await executeExtractCall({
    payload: { urls: [emptyMedlineUrl] },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: emptyMedlineUrl, outcome: 'ok', status: 200, contentType: 'application/xml', body: emptyMedlineXml }],
        }),
      };
    },
  });
  assert.equal(medExtract.status, 200);
  assert.equal((medExtract.body.results as Array<{ contentState?: string }>)[0]?.contentState, 'empty_shell');

  // 2. FMCSA HTTP 200 {"content":"Must provide Webkey"} -> non-active (soft_404) in both scrape & extract
  const bucket = createMemoryR2Bucket();
  const fmcsaUrl = 'https://mobile.fmcsa.dot.gov/qc/services/carriers/44110';
  const fmcsaErrBody = JSON.stringify({ content: 'Must provide Webkey' });
  const fmcsaScrape = await executeScrapeCall({
    payload: { url: fmcsaUrl, apiKeys: { 'fmcsa-safer': 'TEST_KEY_INVALID' }, discoverLlmsTxt: false },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        if (String(input).endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        return new Response(fmcsaErrBody, { status: 200, headers: { 'content-type': 'application/json' } });
      }) as typeof fetch,
    } as never,
    userId: 'user-fmcsa-err',
    executeHubFetch: async () => {
      throw new Error('keyed fmcsa-safer error check must not call executeHubFetch');
    },
  });
  assert.equal(fmcsaScrape.status, 200);
  assert.notEqual(fmcsaScrape.body.contentState, 'active');

  const fmcsaExtract = await executeExtractCall({
    payload: { urls: [fmcsaUrl], apiKeys: { 'fmcsa-safer': 'TEST_KEY_INVALID' } },
    env: {
      ARTIFACTS: bucket,
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        if (String(input).endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        return new Response(fmcsaErrBody, { status: 200, headers: { 'content-type': 'application/json' } });
      }) as typeof fetch,
    } as never,
    userId: 'user-fmcsa-err',
    executeHubFetch: async () => {
      throw new Error('keyed fmcsa-safer extract error check must not call executeHubFetch');
    },
  });
  assert.equal(fmcsaExtract.status, 200);
  assert.notEqual((fmcsaExtract.body.results as Array<{ contentState?: string }>)[0]?.contentState, 'active');

  // 3. BTS TranStats redirect to /Homepage.asp -> rejected & soft_404 in both scrape & extract
  const btsSubUrl = 'https://www.transtats.bts.gov/Tables.asp?QO_VQ=EFD&QO_anzr=Nv4';
  const btsHomepageUrl = 'https://www.transtats.bts.gov/Homepage.asp';
  const btsHomepageHtml = '<html><head><title>TranStats</title></head><body><h1>TranStats</h1><p>Welcome to the Bureau of Transportation Statistics database.</p></body></html>';
  assert.equal(isTrustedTwinRedirectUrl('bts-transtats', btsSubUrl, { finalUrl: btsHomepageUrl }), false);
  assert.equal(isTwinRedirectedToErrorPage(btsSubUrl, { finalUrl: btsHomepageUrl }), true);

  const btsScrape = await executeScrapeCall({
    payload: { url: btsSubUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async () => ({
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [{ id: 'bts-hp-s', url: btsSubUrl, finalUrl: btsHomepageUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: btsHomepageHtml }],
      }),
    }),
  });
  assert.equal(btsScrape.status, 200);
  assert.notEqual(btsScrape.body.contentState, 'active');

  const btsExtract = await executeExtractCall({
    payload: { urls: [btsSubUrl] },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: btsSubUrl, finalUrl: btsHomepageUrl, outcome: 'ok', status: 200, contentType: 'text/html', body: btsHomepageHtml }],
        }),
      };
    },
  });
  assert.equal(btsExtract.status, 200);
  assert.notEqual((btsExtract.body.results as Array<{ contentState?: string }>)[0]?.contentState, 'active');
});
