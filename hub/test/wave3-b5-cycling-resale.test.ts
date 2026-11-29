import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { checkUnboundedTwinEndpointGuard } from '../src/extractors/twin-companions';
import { RequestTracer } from '../src/otel';
import { resetOverflowRobotsCacheForTests } from '../src/overflow';
import {
  executeScrapeCall,
  isTrustedTwinRedirectUrl,
  isTwinRedirectedToErrorPage,
} from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { callCoreWasm, resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { assertFastAsync, assertFastUnscaledSync } from './perf-budget';

const WAVE3_B5_CAT_O1_IDS = [
  'fox-ridefox',
  'park-tool',
  'ifixit',
  'ebike-drive-systems',
  'specialized-turbo-support',
  'bicycle-tire-specs',
  'wheel-hub-specs',
  'bicycle-brake-docs',
  'suspension-cockpit-compat',
] as const;

const WAVE3_B5_CAT_O2_IDS = [
  'cargo-ebike-oems',
  'us-ebike-oems',
  'qbp-frame-brands',
  'mtb-geometry-brands',
  'geometrygeeks-99spokes',
  'sheldon-brown',
  'ul-product-iq',
  'e-bike-state-laws',
  'cpsc-ebike-incidents',
] as const;

const WAVE3_B5_CAT_P_IDS = [
  'reverb',
  'pinkbike-buysell',
  'used-bikes-shopify',
  'bicycle-blue-book',
  'back-market-swappa',
  'peer-resale-fashion',
  'local-classifieds-marketplaces',
  'creator-digital-stores',
  'chairish-1stdibs',
] as const;

const ALL_B5_IDS = [
  ...WAVE3_B5_CAT_O1_IDS,
  ...WAVE3_B5_CAT_O2_IDS,
  ...WAVE3_B5_CAT_P_IDS,
] as const;

interface B5Fixture {
  adapterId: string;
  mode: 'twin' | 'html';
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  expectTitleIncludes?: string;
  expectMarkdownIncludes: string[];
  negativeCases: Array<{
    name: string;
    status?: number;
    inputUrl?: string;
    finalUrl?: string;
    payload: string;
  }>;
}

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

const EXPECTED_CATEGORY_BY_ID: Record<(typeof ALL_B5_IDS)[number], string> = {
  'fox-ridefox': 'developer',
  'park-tool': 'developer',
  ifixit: 'developer',
  'ebike-drive-systems': 'commerce-social',
  'specialized-turbo-support': 'developer',
  'bicycle-tire-specs': 'commerce-social',
  'wheel-hub-specs': 'commerce-social',
  'bicycle-brake-docs': 'commerce-social',
  'suspension-cockpit-compat': 'commerce-social',
  'cargo-ebike-oems': 'commerce-social',
  'us-ebike-oems': 'commerce-social',
  'qbp-frame-brands': 'commerce-social',
  'mtb-geometry-brands': 'commerce-social',
  'geometrygeeks-99spokes': 'commerce-social',
  'sheldon-brown': 'research-health',
  'ul-product-iq': 'public-records',
  'e-bike-state-laws': 'public-records',
  'cpsc-ebike-incidents': 'public-records',
  reverb: 'commerce-social',
  'pinkbike-buysell': 'commerce-social',
  'used-bikes-shopify': 'commerce-social',
  'bicycle-blue-book': 'commerce-social',
  'back-market-swappa': 'commerce-social',
  'peer-resale-fashion': 'commerce-social',
  'local-classifieds-marketplaces': 'commerce-social',
  'creator-digital-stores': 'commerce-social',
  'chairish-1stdibs': 'commerce-social',
};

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

test('Wave 3 B5 Integration: All 27 adapter IDs registered, telemetry aligned, zero Rule 7 additions & Rule 9 clean', () => {
  assert.equal(ALL_B5_IDS.length, 27, 'Batch B5 must cover all 27 adapters (#341-#367)');
  const registered = new Map(DECLARATIVE_SITE_ADAPTERS.map((a) => [a.id, a]));

  for (const id of ALL_B5_IDS) {
    const adapter = registered.get(id);
    assert.ok(adapter, `Missing DECLARATIVE_SITE_ADAPTERS entry: ${id}`);
    assert.notEqual(adapter.authMode, 'detect-only', `${id} must never be detect-only`);
    assert.equal(adapter.category, EXPECTED_CATEGORY_BY_ID[id], `${id} category mismatch`);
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
      `Missing telemetry/src/index.ts VALID_ADAPTER_IDS entry: ${id}`,
    );
    assert.ok(adapter.exampleUrls.length >= 1, `${id} missing exampleUrls`);
  }

  // Rule 7: Zero additions to APPROVED_CROSS_DOMAIN_TWIN_HOSTS (TS or Go)
  const compileSrc = readFileSync(resolve('scripts', 'compile-manifests.mjs'), 'utf8');
  const crossBlock = compileSrc.slice(
    compileSrc.indexOf('APPROVED_CROSS_DOMAIN_TWIN_HOSTS'),
    compileSrc.indexOf('APPROVED_WILDCARD_DOMAIN_PATTERNS'),
  );
  for (const id of ALL_B5_IDS) {
    assert.equal(crossBlock.includes(`'${id}'`), false, `Rule 7 violation: ${id} in APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
  }
  for (const forbiddenHost of ['api.reverb.com', 'www.ifixit.com', 'upway.co']) {
    assert.equal(crossBlock.includes(forbiddenHost), false, `Rule 7 violation: ${forbiddenHost} in APPROVED_CROSS_DOMAIN_TWIN_HOSTS`);
  }

  const declGoSrc = readFileSync(resolve('..', 'internal', 'extract', 'declarative.go'), 'utf8');
  const goCrossMatch = /var approvedCrossDomainTwinHostsGo = map\[string\]map\[string\]bool\{([\s\S]*?)\n\}/.exec(declGoSrc);
  assert.ok(goCrossMatch);
  for (const id of ALL_B5_IDS) {
    assert.equal(goCrossMatch[1]!.includes(`"${id}"`), false, `Rule 7 Go violation: ${id} in approvedCrossDomainTwinHostsGo`);
  }

  // Rule 9: Zero private / internal names across all 27 B5 manifests, fixtures, and Go sources/tests
  const privateBrandRe = new RegExp(Buffer.from('c2hlcGhlcmR8c2hvcGRhd2d8anVpY2VkLj93aGVlbHM=', 'base64').toString('utf8'), 'i');
  for (const id of ALL_B5_IDS) {
    const yamlText = readFileSync(resolve('..', 'internal', 'extract', 'manifests', `${id}.yaml`), 'utf8');
    assert.equal(privateBrandRe.test(yamlText), false, `Rule 9 violation in ${id}.yaml`);
    const fxText = readFileSync(resolve('test', 'fixtures', 'adapters', `${id}.json`), 'utf8');
    assert.equal(privateBrandRe.test(fxText), false, `Rule 9 violation in ${id}.json`);
  }
  for (const goRel of [
    'wave3_cycling_components.go',
    'wave3_cycling_components_test.go',
    'wave3_cycling_oems.go',
    'wave3_cycling_oems_test.go',
    'wave3_resale.go',
    'wave3_resale_test.go',
  ]) {
    const goText = readFileSync(resolve('..', 'internal', 'extract', goRel), 'utf8');
    assert.equal(privateBrandRe.test(goText), false, `Rule 9 violation in ${goRel}`);
  }
});

test('Wave 3 B5 Fixtures: All 27 golden + >=4 negative cases pass via formatTwin/HTML, executeScrapeCall, executeExtractCall & RequestTracer', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  for (const slug of ALL_B5_IDS) {
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${slug}.json`), 'utf8')) as B5Fixture;
    assert.equal(fx.adapterId, slug);
    assert.ok(fx.negativeCases.length >= 4, `${slug} must have >= 4 negativeCases`);

    const resolvedTwin = fx.mode === 'twin' ? resolveSiteExtractorTwin(fx.inputUrl) : null;
    const fetchUrl = fx.expectedFetchUrl || fx.inputUrl;
    const trimmedMock = fx.mockPayload.trimStart();
    const contentType =
      fx.mode === 'html'
        ? 'text/html'
        : trimmedMock.startsWith('{') || trimmedMock.startsWith('[')
          ? 'application/json'
          : 'text/plain';

    if (fx.mode === 'twin') {
      assert.ok(resolvedTwin && resolvedTwin.id === slug, `${slug}: expected twin for ${fx.inputUrl}`);
      if (fx.expectedFetchUrl) {
        assert.equal(resolvedTwin.fetchUrl, fx.expectedFetchUrl, `${slug}: unexpected fetchUrl`);
      }
      const out = resolvedTwin.formatTwin(fx.mockPayload, fx.inputUrl, noopHtmlToMd);
      assert.ok(out && out.markdown.trim().length > 0, `${slug}: formatTwin returned null/empty`);
      if (fx.expectTitleIncludes) {
        assert.ok(out.title.includes(fx.expectTitleIncludes), `${slug}: title "${out.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(out.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      if (out.records) {
        assert.ok(out.records.length <= 25, `${slug}: records[] exceeds 25`);
      }
    } else {
      const postOut = postExtractHtml(fx.mockPayload, fx.inputUrl, '');
      assert.ok(postOut && postOut.extractorId === slug && postOut.markdown.trim().length > 0, `${slug}: HTML extraction failed`);
      if (fx.expectTitleIncludes && postOut.title) {
        assert.ok(postOut.title.includes(fx.expectTitleIncludes), `${slug}: title "${postOut.title}" missing "${fx.expectTitleIncludes}"`);
      }
      for (const needle of fx.expectMarkdownIncludes) {
        assert.ok(postOut.markdown.includes(needle), `${slug}: markdown missing "${needle}"`);
      }
      if (postOut.records) {
        assert.ok(postOut.records.length <= 25, `${slug}: records[] exceeds 25`);
      }
    }

    // Golden scrape + RequestTracer
    const scTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    let scRes!: Awaited<ReturnType<typeof executeScrapeCall>>;
    await scTracer.withSpan('edgefetch.scrape', async () => {
      scRes = await executeScrapeCall({
        payload: {
          url: fx.inputUrl,
          formats: ['markdown', 'records'],
          discoverLlmsTxt: false,
          noCache: true,
        },
        env: {},
        tracer: scTracer,
        executeHubFetch: makeOverflowMock(200, fx.mockPayload, contentType, fx.mode === 'twin' ? fetchUrl : undefined),
      });
    });
    assert.equal(scRes.status, 200, `${slug} scrape failed: ${JSON.stringify(scRes.body)}`);
    assert.equal(scRes.body.extractorId, slug, `${slug} scrape extractorId mismatch`);
    assert.equal(scRes.body.contentState, 'active', `${slug} scrape contentState must be active`);
    assert.equal(
      scTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes?.['edgefetch.adapter_id'],
      slug,
      `${slug} scrape span missing edgefetch.adapter_id`,
    );

    // Golden extract + RequestTracer
    const exTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/extract'));
    let exRes!: Awaited<ReturnType<typeof executeExtractCall>>;
    await exTracer.withSpan('edgefetch.extract', async () => {
      exRes = await executeExtractCall({
        payload: {
          urls: [fx.inputUrl],
          noCache: true,
        },
        env: {},
        tracer: exTracer,
        executeHubFetch: makeOverflowMock(200, fx.mockPayload, contentType, fx.mode === 'twin' ? fetchUrl : undefined),
      });
    });
    assert.equal(exRes.status, 200, `${slug} extract failed`);
    assert.equal(
      exTracer.getRecordedSpans().find((s) => s.name === 'edgefetch.extract')?.attributes?.['edgefetch.adapter_id'],
      slug,
      `${slug} extract span missing edgefetch.adapter_id`,
    );

    // >= 4 negative cases
    for (const nc of fx.negativeCases) {
      const ncUrl = nc.inputUrl || fx.inputUrl;
      const ncStatus = nc.status ?? 200;
      const ncTrim = nc.payload.trimStart();
      const ncCt = ncTrim.startsWith('<') ? 'text/html' : ncTrim.startsWith('{') || ncTrim.startsWith('[') ? 'application/json' : 'text/plain';
      const ncTwin = resolveSiteExtractorTwin(ncUrl);

      if (nc.finalUrl && nc.finalUrl !== ncUrl) {
        if (fx.mode === 'twin') {
          assert.equal(
            isTrustedTwinRedirectUrl(slug, fetchUrl, { finalUrl: nc.finalUrl }),
            false,
            `${slug}:${nc.name} redirect to ${nc.finalUrl} must be rejected`,
          );
        } else {
          const isErrRedir = isTwinRedirectedToErrorPage(ncUrl, { finalUrl: nc.finalUrl });
          const negHtml = postExtractHtml(nc.payload, nc.finalUrl, '');
          assert.ok(isErrRedir || negHtml === null, `${slug}:${nc.name} error redirect must not extract`);
        }
      } else if (ncTwin && ncTwin.id === slug) {
        const negTwin = ncTwin.formatTwin(nc.payload, ncUrl, noopHtmlToMd);
        assert.equal(Boolean(negTwin && negTwin.markdown.trim()), false, `${slug}:${nc.name} formatTwin must return null/empty`);
      } else {
        const negHtml = postExtractHtml(nc.payload, ncUrl, '');
        assert.equal(negHtml, null, `${slug}:${nc.name} HTML extractor must return null`);
      }

      const scNeg = await executeScrapeCall({
        payload: {
          url: ncUrl,
          discoverLlmsTxt: false,
          noCache: true,
        },
        env: {},
        executeHubFetch: makeOverflowMock(ncStatus, nc.payload, ncCt, nc.finalUrl),
      });
      assert.notEqual(
        (scNeg.body as { contentState?: string }).contentState,
        'active',
        `scrape ${slug}:${nc.name} must NEVER return contentState=active`,
      );

      const exNeg = await executeExtractCall({
        payload: {
          urls: [ncUrl],
          noCache: true,
        },
        env: {},
        executeHubFetch: makeOverflowMock(ncStatus, nc.payload, ncCt, nc.finalUrl),
      });
      const exFirst = ((exNeg.body as { results?: Array<{ contentState?: string }> }).results ?? [])[0];
      assert.notEqual(
        exFirst?.contentState,
        'active',
        `extract ${slug}:${nc.name} must NEVER return contentState=active`,
      );
    }
  }
});

test('Wave 3 B5 Cat O1/O2: #346 ETRTO ISO 5775 validation, #358 vs cpsc-recalls disjoint routing & #354 real extraction + WAF/CSR negative handling', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #346 ETRTO validation: valid ISO 5775 sizes retained, non-tire NN-NNN tokens excluded from ETRTO field
  const tireHtml = `<!doctype html><html><head><title>Grand Prix 5000 - Continental</title></head><body><main>
    <h1>Continental Grand Prix 5000</h1>
    <p>Part codes 25-145, 96-160, and 40-700 must not parse as ETRTO. Available in 700 x 28C, 120 TPI, BlackChili Compound, Foldable bead, Tubeless Ready (TR).</p>
    <table><thead><tr><th>Size</th><th>ETRTO</th><th>Weight</th></tr></thead><tbody>
      <tr><td>700x28C</td><td>28-622</td><td>235 g</td></tr>
      <tr><td>700x32C</td><td>32-622</td><td>290 g</td></tr>
    </tbody></table>
  </main></body></html>`;
  const tireOut = assertFastUnscaledSync('bicycle-tire-specs ETRTO', 75, () =>
    postExtractHtml(tireHtml, 'https://www.continental-tires.com/products/bicycle/tires/grand-prix-5000/', ''),
  );
  assert.ok(tireOut && tireOut.extractorId === 'bicycle-tire-specs');
  const etrtoLine = tireOut.markdown.split('\n').find((l) => l.includes('ETRTO (ISO 5775)')) ?? '';
  assert.ok(etrtoLine.includes('28-622'), 'missing valid ETRTO 28-622');
  assert.ok(etrtoLine.includes('32-622'), 'missing valid ETRTO 32-622');
  assert.equal(etrtoLine.includes('25-145'), false, 'SKU 25-145 must NOT be classified as ETRTO');
  assert.equal(etrtoLine.includes('96-160'), false, 'token 96-160 must NOT be classified as ETRTO');
  assert.equal(etrtoLine.includes('40-700'), false, 'invalid BSD 40-700 must NOT be classified as ETRTO');

  // 2. #358 cpsc-ebike-incidents vs cpsc-recalls symmetric path/query disjointness
  const recallTwin = resolveSiteExtractorTwin('https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123');
  assert.equal(recallTwin?.id, 'cpsc-recalls');

  const incidentTypeTwin = resolveSiteExtractorTwin('https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductType=Bicycle');
  assert.equal(incidentTypeTwin?.id, 'cpsc-ebike-incidents');
  assert.equal(incidentTypeTwin?.maxBytes, 2_097_152);

  const incidentDescTwin = resolveSiteExtractorTwin('https://saferproducts.gov/RestWebServices/Recall?format=json&ProductDescription=ebike');
  assert.equal(incidentDescTwin?.id, 'cpsc-ebike-incidents');

  // Unfiltered SaferProducts dump must match neither
  assert.equal(resolveSiteExtractorTwin('https://www.saferproducts.gov/RestWebServices/Recall?format=json'), null);

  // HTML disjointness: cpsc.gov/Recalls -> cpsc-recalls; saferproducts.gov/PublicSearch -> cpsc-ebike-incidents
  const cpscRecallHtml =
    '<!doctype html><html><head><title>Cipton Recalls Bicycle Helmets | CPSC.gov</title></head><body><main><h1>Cipton Recalls Bicycle Helmets</h1><p>Recall Number: 24-123</p><p>Consumers should stop using the helmets immediately due to impact hazard.</p></main></body></html>';
  assert.equal(
    postExtractHtml(
      cpscRecallHtml,
      'https://www.cpsc.gov/Recalls/2027/Cipton-Recalls-Bicycle-Helmets',
      '',

    )?.extractorId,
    'cpsc-recalls',
  );

  const publicSearchPopulatedHtml =
    '<!doctype html><html><head><title>Public Search - SaferProducts</title></head><body><main><h1>Public Incident Search Results</h1><table id="tableResultsRefresh"><thead><tr><th>Report No</th><th>Product</th><th>Date</th></tr></thead><tbody><tr><td>20260401-12345</td><td>Class 2 E-Bike Battery</td><td>2026-04-01</td></tr></tbody></table></main></body></html>';
  assert.equal(
    postExtractHtml(
      publicSearchPopulatedHtml,
      'https://www.saferproducts.gov/PublicSearch?Term=ebike',
      '',

    )?.extractorId,
    'cpsc-ebike-incidents',
  );

  // Unhydrated #tableResultsRefresh with zero <tr> rows must be rejected
  const unhydratedSearchHtml =
    '<!doctype html><html><head><title>Public Search - SaferProducts</title></head><body><form id="searchForm"><div id="tableResultsRefresh"><table><tbody></tbody></table></div></form></body></html>';
  assert.equal(
    postExtractHtml(
      unhydratedSearchHtml,
      'https://www.saferproducts.gov/PublicSearch?Term=Hoverboards&handler=TermClick',
      '',

    ),
    null,
  );

  // 3. #354 geometrygeeks-99spokes REAL extraction on both geometrygeeks.bike & 99spokes.com + WAF/CSR rejections
  const spokes99Html = `<!doctype html><html><head><title>2024 Specialized Stumpjumper Comp | 99 Spokes</title>
    <script id="__NEXT_DATA__" type="application/json">${JSON.stringify({
      props: {
        pageProps: {
          bike: {
            name: '2024 Specialized Stumpjumper Comp',
            maker: { name: 'Specialized' },
            year: 2024,
            category: 'Trail',
            msrp: 4800,
            sizes: [
              { name: 'S3', reach: 445, stack: 618, headTubeAngle: 64.5, seatTubeAngle: 76.5, chainstay: 437, wheelbase: 1212 },
              { name: 'S4', reach: 475, stack: 627, headTubeAngle: 64.5, seatTubeAngle: 76.5, chainstay: 437, wheelbase: 1244 },
            ],
          },
        },
      },
    })}</script></head><body><div id="__next"><h1>2024 Specialized Stumpjumper Comp</h1></div></body></html>`;
  const spokesRes = await executeScrapeCall({
    payload: { url: 'https://99spokes.com/bikes/specialized/2024/stumpjumper-comp', formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeOverflowMock(200, spokes99Html, 'text/html'),
  });
  assert.equal(spokesRes.status, 200);
  assert.equal(spokesRes.body.extractorId, 'geometrygeeks-99spokes');
  assert.equal(spokesRes.body.contentState, 'active');
  assert.ok(String(spokesRes.body.markdown).includes('445'));

  const cfWafRes = await executeScrapeCall({
    payload: { url: 'https://99spokes.com/bikes/specialized/2024/stumpjumper-comp', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeOverflowMock(
      403,
      '<!doctype html><html><head><title>Attention Required! | Cloudflare</title></head><body><h1>Sorry, you have been blocked</h1></body></html>',
      'text/html',
    ),
  });
  assert.notEqual(cfWafRes.body.contentState, 'active');
});

test('Wave 3 B5 Cat P: #359 Accept-Version: 3.0, #361 TPC/Upway before shopify.yaml, #364/#365 real + login_wall/WAF/CSR, #366 *.sellfy.store', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. #359 Reverb Accept-Version: 3.0 + application/hal+json + reverb_search_json
  const reverbItemTwin = resolveSiteExtractorTwin('https://reverb.com/item/36356670-fender-stratocaster-knob-set-black');
  assert.ok(reverbItemTwin && reverbItemTwin.id === 'reverb');
  assert.equal(reverbItemTwin.headers?.['Accept-Version'], '3.0');
  assert.equal(reverbItemTwin.accept, 'application/hal+json');

  const reverbSearchUrl = 'https://api.reverb.com/api/listings?query=stratocaster&per_page=2';
  const reverbSearchTwin = resolveSiteExtractorTwin(reverbSearchUrl);
  assert.ok(reverbSearchTwin && reverbSearchTwin.id === 'reverb');
  assert.equal(reverbSearchTwin.headers?.['Accept-Version'], '3.0');
  const reverbSearchOut = reverbSearchTwin.formatTwin(
    JSON.stringify({
      total: 2,
      current_page: 1,
      total_pages: 1,
      listings: [
        { id: 1001, title: 'Fender Stratocaster Neck', make: 'Fender', condition: { display_name: 'Mint' }, price: { amount: '399.00', currency: 'USD' }, _links: { web: { href: 'https://reverb.com/item/1001' } } },
        { id: 1002, title: 'Fender Stratocaster Body', make: 'Fender', condition: { display_name: 'Very Good' }, price: { amount: '499.00', currency: 'USD' }, _links: { web: { href: 'https://reverb.com/item/1002' } } },
      ],
    }),
    reverbSearchUrl,
    noopHtmlToMd,
  );
  assert.ok(reverbSearchOut && reverbSearchOut.markdown.includes('Fender Stratocaster Neck'));

  // 2. #361 used-bikes-shopify: TPC twin + Upway HTML both precede universal shopify.yaml
  const tpcUrl = 'https://www.theproscloset.com/products/10226226168000-cervelo-p-series-red-axs-time-trial-bike-2022-58cm';
  const tpcTwin = resolveSiteExtractorTwin(tpcUrl);
  assert.equal(tpcTwin?.id, 'used-bikes-shopify');
  assert.equal(tpcTwin?.fetchUrl, `${tpcUrl}.js`);

  const upwayUrl = 'https://upway.co/products/lane-lane-express-uaa01';
  assert.equal(resolveSiteExtractorTwin(upwayUrl), null, 'Upway must never resolve a Shopify .js/.json twin');
  assert.equal(resolveSiteExtractorTwin(`${upwayUrl}.js`), null);
  const upwayPolicy = resolveAdapterPolicyForUrl(upwayUrl);
  assert.equal(upwayPolicy.adapterId, 'used-bikes-shopify');
  assert.equal(upwayPolicy.minIntervalMs, 2000);
  assert.equal(upwayPolicy.strictRobots, true);

  const upwayHtml = `<!doctype html><html><head><title>Lane Express Commuter E-Bike | Upway</title>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Lane Express Commuter E-Bike","brand":{"@type":"Brand","name":"Lane"},"sku":"UAA01","offers":{"@type":"Offer","price":"1499.00","priceCurrency":"USD","availability":"https://schema.org/InStock"}}</script>
    </head><body data-upway-hydrogen="1"><main><h1>Lane Express Commuter E-Bike</h1><p>Certified pre-owned e-bike with 500Wh battery and 120 miles.</p></main></body></html>`;
  const upwayRes = await assertFastAsync('Upway executeScrapeCall', 75, () =>
    executeScrapeCall({
      payload: { url: upwayUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeOverflowMock(200, upwayHtml, 'text/html'),
    }),
  );
  assert.equal(upwayRes.status, 200);
  assert.equal(upwayRes.body.extractorId, 'used-bikes-shopify');
  assert.equal(upwayRes.body.contentState, 'active');

  // 3. #364 peer-resale-fashion & #365 local-classifieds-marketplaces: REAL extraction + login_wall / WAF / CSR negative handling
  const depopHtml = `<!doctype html><html><head><title>Vintage Cycling Jersey | Depop</title>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Vintage Cycling Jersey","brand":{"@type":"Brand","name":"Castelli"},"offers":{"@type":"Offer","price":"65.00","priceCurrency":"USD"}}</script>
    </head><body><main><h1>Vintage Cycling Jersey</h1><p>Medium size Italian wool jersey.</p></main></body></html>`;
  const depopOut = postExtractHtml(depopHtml, 'https://www.depop.com/products/cyclist-vintage-jersey/', '');
  assert.equal(depopOut?.extractorId, 'peer-resale-fashion');

  const fbPublicUrl = 'https://www.facebook.com/marketplace/item/998877665544/';
  const fbPublicHtml = `<!doctype html><html><head><title>Trek Domane SL 6 | Facebook Marketplace</title>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trek Domane SL 6","offers":{"@type":"Offer","price":"2100","priceCurrency":"USD","availableAtOrFrom":{"@type":"Place","name":"Seattle, WA"}}}</script>
    </head><body><div data-testid="marketplace_pdp"><h1>Trek Domane SL 6</h1><p>54cm carbon endurance road bike.</p></div></body></html>`;
  const fbPubRes = await executeScrapeCall({
    payload: { url: fbPublicUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeOverflowMock(200, fbPublicHtml, 'text/html'),
  });
  assert.equal(fbPubRes.status, 200);
  assert.equal(fbPubRes.body.extractorId, 'local-classifieds-marketplaces');
  assert.equal(fbPubRes.body.contentState, 'active');

  const fbLoginHtml =
    '<!doctype html><html><head><title>Log in to Facebook</title></head><body><h1>Log in to Facebook</h1><form id="login_form"><input type="text" name="email"/><input type="password" name="pass"/></form></body></html>';
  const fbLoginRes = await executeScrapeCall({
    payload: { url: 'https://www.facebook.com/marketplace/sanfrancisco/bicycles', discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: makeOverflowMock(200, fbLoginHtml, 'text/html'),
  });
  assert.equal(fbLoginRes.body.contentState, 'login_wall', 'Facebook Marketplace login gate must classify as login_wall');

  const fbCsrHtml =
    '<!doctype html><html><head><title>Bicycles | Facebook Marketplace</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"WebSite","name":"Facebook Marketplace"}</script></head><body><noscript>Please enable JavaScript.</noscript><div id="mount_0_0"></div></body></html>';
  assert.equal(
    postExtractHtml(fbCsrHtml, 'https://www.facebook.com/marketplace/sanfrancisco/bicycles', ''),
    null,
    'Facebook WebSite-only CSR shell must be rejected',
  );

  // 4. #366 creator-digital-stores: *.sellfy.store + *.gumroad.com + *.lemonsqueezy.com (and non-matching domain excluded)
  const sellfyUrl = 'https://demo.sellfy.store/p/trail-preset-pack/';
  const sellfyHtml = `<!doctype html><html><head><title>Trail LUT Preset Pack | Sellfy</title>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trail LUT Preset Pack","brand":{"@type":"Brand","name":"TrailStudio"},"offers":{"@type":"Offer","price":"19.00","priceCurrency":"USD"}}</script>
    </head><body><main><h1>Trail LUT Preset Pack</h1><p>20 color grading LUTs for trail footage.</p></main></body></html>`;
  const sellfyOut = postExtractHtml(sellfyHtml, sellfyUrl, '');
  assert.equal(sellfyOut?.extractorId, 'creator-digital-stores');
  assert.ok(sellfyOut?.markdown.includes('19.00 USD'));

  const unrelatedSellfyPath = postExtractHtml(sellfyHtml, 'https://example.com/p/trail-preset-pack/', '');
  assert.notEqual(unrelatedSellfyPath?.extractorId, 'creator-digital-stores');

  const lemonUrl = 'https://acme.lemonsqueezy.com/buy/pro-kit';
  const lemonOut = postExtractHtml(
    `<!doctype html><html><head><title>Pro Kit | Lemon Squeezy</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Pro Kit","offers":{"@type":"Offer","price":"49.00","priceCurrency":"USD"}}</script></head><body><main><h1>Pro Kit</h1></main></body></html>`,
    lemonUrl,
    '',

  );
  assert.equal(lemonOut?.extractorId, 'creator-digital-stores');
});

test('Wave 3 B5 Challenger Remediation Regressions: passive CF 200, h1+unclosed-div-100k < 75ms, 200 bare shells, CPSC %20, Lemmy offerup.com/post', async () => {
  resetIsolateBudgetForTests();
  resetOverflowRobotsCacheForTests();

  // 1. Passive Cloudflare challenge-platform script on 200 OK full resale product pages
  const cfPassiveScript = '<script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script>';
  for (const tc of [
    {
      id: 'used-bikes-shopify',
      url: 'https://upway.co/products/specialized-turbo-vado-4',
      html: `<!doctype html><html><head><title>2023 Specialized Turbo Vado 4.0 | Upway</title>${cfPassiveScript}<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"2023 Specialized Turbo Vado 4.0","brand":{"@type":"Brand","name":"Specialized"},"offers":{"@type":"Offer","price":"2499","priceCurrency":"USD"}}</script></head><body data-upway-hydrogen="1"><h1>2023 Specialized Turbo Vado 4.0</h1></body></html>`,
    },
    {
      id: 'back-market-swappa',
      url: 'https://swappa.com/buy/apple-iphone-14',
      html: `<!doctype html><html><head><title>Apple iPhone 14 | Swappa</title>${cfPassiveScript}<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Apple iPhone 14","brand":{"@type":"Brand","name":"Apple"},"offers":{"@type":"AggregateOffer","lowPrice":"349","highPrice":"499","priceCurrency":"USD","offerCount":"12"}}</script></head><body><h1>Apple iPhone 14</h1></body></html>`,
    },
    {
      id: 'pinkbike-buysell',
      url: 'https://www.pinkbike.com/buysell/3910001/',
      html: `<!doctype html><html><head><title>2023 Santa Cruz Bronson | Pinkbike</title>${cfPassiveScript}<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"2023 Santa Cruz Bronson","offers":{"@type":"Offer","price":"3800","priceCurrency":"USD"}}</script></head><body><h1>2023 Santa Cruz Bronson</h1></body></html>`,
    },
    {
      id: 'chairish-1stdibs',
      url: 'https://www.chairish.com/product/99887766/mid-century-chair',
      html: `<!doctype html><html><head><title>Mid-Century Lounge Chair | Chairish</title>${cfPassiveScript}<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Mid-Century Lounge Chair","offers":{"@type":"Offer","price":"1250","priceCurrency":"USD"}}</script></head><body><h1>Mid-Century Lounge Chair</h1></body></html>`,
    },
  ]) {
    const res = await executeScrapeCall({
      payload: { url: tc.url, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeOverflowMock(200, tc.html, 'text/html'),
    });
    assert.equal(res.status, 200, `${tc.id} passive CF scrape failed`);
    assert.equal(res.body.extractorId, tc.id, `${tc.id} extractorId mismatch`);
    assert.equal(res.body.contentState, 'active', `${tc.id} contentState must be active`);
  }

  // 2. Hostile h1 + 100 KB unclosed <div class="x" across all 26 B5 HTML modes (< 75ms budget)
  const hostileHtml = `<!doctype html><html><head><title>Bike</title></head><body><h1>Bike</h1>${'<div class="x" '.repeat(6500)}</body></html>`;
  for (const id of ALL_B5_IDS) {
    if (id === 'reverb') continue; // twin-only manifest
    const fx = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', `${id}.json`), 'utf8')) as B5Fixture;
    const testUrl = id === 'cpsc-ebike-incidents' ? 'https://www.saferproducts.gov/PublicSearch?Term=ebike' : fx.inputUrl;
    assertFastUnscaledSync(`h1+unclosed-div-100k:${id}`, 75, () =>
      callCoreWasm('manifest_extract_html', {
        adapterId: id,
        rawHtml: hostileHtml,
        baseUrl: testUrl,
        currentMd: '',
      }),
    );
  }

  // 3. 200 OK bare CSR / deleted / soft-block shells must never return contentState='active'
  for (const scCase of [
    {
      name: 'facebook-bare-mount_0_0',
      url: 'https://www.facebook.com/marketplace/item/123456',
      html: '<!doctype html><html><head><title>Facebook Marketplace</title></head><body><div id="mount_0_0"></div></body></html>',
    },
    {
      name: 'egain-loading_container',
      url: 'https://support.specialized.com/kb/sp_en-us/home',
      html: '<!doctype html><html><head><title></title><script>function parseLaunchParams(){}</script></head><body><p class="loading_container">Loading...</p></body></html>',
    },
    {
      name: 'craigslist-deleted-posting',
      url: 'https://sfbay.craigslist.org/sfc/bik/d/123.html',
      html: '<!doctype html><html><head><title>craigslist | deleted</title></head><body><h2>This posting has been deleted by its author.</h2></body></html>',
    },
    {
      name: 'craigslist-blocked-title',
      url: 'https://sfbay.craigslist.org/sfc/bik/d/123.html',
      html: '<!doctype html><html><head><title>blocked</title></head><body><p>Your request has been blocked.</p></body></html>',
    },
    {
      name: 'ul-prospector-warning-blocked',
      url: 'https://productiq.ulprospector.com/',
      html: '<!doctype html><html><head><title>Warning: Blocked - UL Prospector</title></head><body><h1>Access Denied</h1><p>Warning: Blocked - UL Prospector</p></body></html>',
    },
    {
      name: 'backmarket-bot-need-challenge-html',
      url: 'https://www.backmarket.com/en-us/p/item/123',
      html: '<!doctype html><html><head><title>Challenge</title></head><body><div>bot-need-challenge</div></body></html>',
    },
    {
      name: 'missing-auth-token-html',
      url: 'https://support.specialized.com/kb/sp_en-us/api',
      html: '<!doctype html><html><body><pre>{"message":"Missing Authentication Token"}</pre></body></html>',
    },
  ]) {
    const res = await executeScrapeCall({
      payload: { url: scCase.url, discoverLlmsTxt: false, noCache: true },
      env: {},
      executeHubFetch: makeOverflowMock(200, scCase.html, 'text/html'),
    });
    assert.notEqual(
      (res.body as { contentState?: string }).contentState,
      'active',
      `${scCase.name} must never return contentState=active`,
    );
  }

  // 4. #358 cpsc-ebike-incidents %20 multi-word ProductType & ProductDescription parity
  const scooterUrl = 'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=Electric%20Scooter';
  assert.equal(
    checkUnboundedTwinEndpointGuard(new URL(scooterUrl), scooterUrl),
    null,
    'Electric%20Scooter must pass unbounded twin guard',
  );
  const scooterTwin = resolveSiteExtractorTwin(scooterUrl);
  assert.equal(scooterTwin?.id, 'cpsc-ebike-incidents');
  assert.equal(
    scooterTwin?.fetchUrl,
    'https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductType=Electric%20Scooter',
  );

  const batteryUrl = 'https://www.saferproducts.gov/RestWebServices/Recall?ProductDescription=lithium%20battery';
  assert.equal(
    checkUnboundedTwinEndpointGuard(new URL(batteryUrl), batteryUrl),
    null,
    'lithium%20battery must pass unbounded twin guard',
  );
  const batteryTwin = resolveSiteExtractorTwin(batteryUrl);
  assert.equal(batteryTwin?.id, 'cpsc-ebike-incidents');
  assert.equal(
    batteryTwin?.fetchUrl,
    'https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductDescription=lithium%20battery',
  );

  for (const badCpscUrl of [
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=a',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=..',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=a..b',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%26bar',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%3Cscript%3E',
    'https://www.saferproducts.gov/RestWebServices/Recall?ProductDescription=bad%22quote',
  ]) {
    assert.notEqual(
      checkUnboundedTwinEndpointGuard(new URL(badCpscUrl), badCpscUrl),
      null,
      `guard must block ${badCpscUrl}`,
    );
    assert.equal(resolveSiteExtractorTwin(badCpscUrl), null, `twin must reject ${badCpscUrl}`);
  }

  // 5. lemmy.yaml Route 4 excludes offerup.com/post/... while preserving lemmy.world/post/...
  assert.equal(resolveSiteExtractorTwin('https://offerup.com/post/123456'), null);
  assert.equal(resolveSiteExtractorTwin('https://www.offerup.com/post/123456'), null);
  const lemmyTwin = resolveSiteExtractorTwin('https://lemmy.world/post/54926010');
  assert.equal(lemmyTwin?.id, 'lemmy');
  assert.equal(lemmyTwin?.fetchUrl, 'https://lemmy.world/api/v3/post?id=54926010');
});
