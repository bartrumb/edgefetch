import assert from 'node:assert/strict';
import test from 'node:test';

import { compileDeclarativeAdapter } from '../src/extractors/declarative';
import {
  GO_KIND_TEXT_ACCEPT_ALLOWLIST,
  registerTemporarySiteAdapterForTests,
  resolveSiteExtractorTwin,
} from '../src/extractors/registry';
import { RequestTracer } from '../src/otel';
import {
  cloudflareOverflowFetch,
  encodeBodyForWire,
  resetOverflowRobotsCacheForTests,
} from '../src/overflow';
import {
  executeScrapeCall,
  extractHtmlDocument,
  isTrustedTwinRedirectUrl,
} from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { classifyWafAndChallenge } from '../src/waf';
import { assertFastUnscaledSync } from './perf-budget';
import { postExtractHtml } from './post-fetch-wasm';

test('M7 Task 3: encodeBodyForWire and Hub scrape/extract decode ISO-8859-1 HTML while still rejecting real binary payloads', async () => {
  // Windows-1252 / ISO-8859-1 bytes: 0x97 em-dash, 0xae registered, 0xe9 e-acute
  const latinHtmlBytes = Uint8Array.from(
    [
      ...'<!doctype html><html><head><title>Caf',
      0xe9,
      ...' Converter ',
      0x97,
      ...' Pro',
      0xae,
      ...'</title></head><body><main><h1>HDMI to USB',
      0xae,
      ...' Converter</h1><p>High fidelity video capture device for legacy hardware with clean specifications and clear technical documentation.</p></main></body></html>',
    ].map((c) => (typeof c === 'string' ? c.charCodeAt(0) : c)),
  );

  // Without contentType, invalid UTF-8 bytes keep base64 wire encoding.
  const untyped = encodeBodyForWire(new Uint8Array([0xff, 0xfe]));
  assert.equal(untyped.bodyEncoding, 'base64');

  // With text/html; charset=ISO-8859-1 and zero binary control bytes, decode cleanly to UTF-8.
  const encoded = encodeBodyForWire(latinHtmlBytes, 'text/html; charset=ISO-8859-1');
  assert.equal(encoded.bodyEncoding, 'utf-8');
  assert.match(encoded.body, /Café Converter — Pro®/);

  // Real binary bytes (PNG magic + NUL) mislabeled as text/html MUST remain base64 and be rejected as 422.
  const binaryMislabeled = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe]);
  const binWire = encodeBodyForWire(binaryMislabeled, 'text/html');
  assert.equal(binWire.bodyEncoding, 'base64');

  resetOverflowRobotsCacheForTests();
  const makeFetch = (payloadBytes: Uint8Array, ct: string): typeof fetch => async (input) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    if (u.endsWith('/robots.txt')) {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    return new Response(payloadBytes, {
      status: 200,
      headers: { 'content-type': ct },
    });
  };

  const makeHubFetch = (fetchFn: typeof fetch) => async (_t: string, body: string) => {
    const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
      fetchFn,
      useSharedRobotsCache: false,
    });
    return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
  };

  const scrapeOk = await executeScrapeCall({
    payload: { url: 'https://shop.example.com/p/hdmi-u3.htm', noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: makeHubFetch(makeFetch(latinHtmlBytes, 'text/html; charset=ISO-8859-1')),
    selfHost: 'hub.test.local',
  });
  assert.equal(scrapeOk.status, 200);
  assert.equal(scrapeOk.body.ok, true);
  assert.match(String(scrapeOk.body.markdown ?? ''), /HDMI to USB® Converter/);

  const scrapeBin = await executeScrapeCall({
    payload: { url: 'https://shop.example.com/p/broken-binary.htm', noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: makeHubFetch(makeFetch(binaryMislabeled, 'text/html')),
    selfHost: 'hub.test.local',
  });
  assert.equal(scrapeBin.status, 422);
  assert.equal(scrapeBin.body.outcome, 'skip');
  assert.match(String(scrapeBin.body.problem ?? ''), /Unsupported binary payload/);

  // Node returning base64-encoded ISO-8859-1 HTML also decodes cleanly in executeScrapeCall & executeExtractCall.
  const b64Latin = Buffer.from(latinHtmlBytes).toString('base64');
  const nodeMockHub = async (_t: string, body: string) => {
    const reqs = (JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> }).requests ?? [];
    return {
      status: 200,
      via: 'agent',
      bodyText: JSON.stringify({
        results: reqs.map((r) => ({
          id: r.id,
          url: r.url,
          status: 200,
          outcome: 'ok',
          contentType: 'text/html; charset=ISO-8859-1',
          body: b64Latin,
          bodyEncoding: 'base64',
        })),
      }),
    };
  };
  const extractLatin = await executeExtractCall({
    payload: { urls: ['https://shop.example.com/p/hdmi-u3.htm'], noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: nodeMockHub,
    selfHost: 'hub.test.local',
  });
  assert.equal(extractLatin.status, 200);
  const extRes = (extractLatin.body.results as Array<Record<string, unknown>>) ?? [];
  assert.equal(extRes.length, 1);
  assert.match(String(extRes[0]?.title ?? ''), /Café Converter — Pro®/);
});

test('M7 Task 4: executeExtractCall preserves Crawl-delay / minIntervalMs parity after executeScrapeCall', async () => {
  resetOverflowRobotsCacheForTests();
  const realDateNow = Date.now;
  let fakeNow = 1_700_000_000_000;
  Date.now = () => fakeNow;
  const sleeps: number[] = [];
  const trailHtml =
    '<html><head><title>Buffehr Creek Trail</title></head><body><main><h1>Buffehr Creek Trail</h1><p>' +
    'Singletrack trail details with elevation gain and difficulty rating. '.repeat(20) +
    '</p></main></body></html>';

  try {
    const mockFetch: typeof fetch = async (input) => {
      const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (u.endsWith('/robots.txt')) {
        return new Response('User-agent: *\nCrawl-delay: 60\nDisallow: /data*\n', { status: 200 });
      }
      return new Response(trailHtml, {
        status: 200,
        headers: { 'content-type': 'text/html; charset=UTF-8' },
      });
    };

    const hubFetch = async (_t: string, body: string) => {
      const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
        fetchFn: mockFetch,
        useSharedRobotsCache: true,
        sleepFn: async (ms) => {
          sleeps.push(ms);
          fakeNow += ms;
        },
      });
      return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
    };

    const scrapeRes = await executeScrapeCall({
      payload: { url: 'https://www.mtbproject.com/trail/12376/buffehr-creek-trail', noCache: true },
      env: {},
      executeHubFetch: hubFetch,
      selfHost: 'hub.test.local',
    });
    assert.equal(scrapeRes.status, 200);
    assert.equal(scrapeRes.body.ok, true);

    fakeNow += 25;
    const extractRes = await executeExtractCall({
      payload: { urls: ['https://www.mtbproject.com/trail/12376/buffehr-creek-trail'], noCache: true },
      env: {},
      executeHubFetch: hubFetch,
      selfHost: 'hub.test.local',
    });
    assert.equal(extractRes.status, 200);
    assert.equal(extractRes.body.ok, true);
    assert.equal((extractRes.body.failedResults as unknown[])?.length ?? 0, 0);
    const extResults = (extractRes.body.results as Array<Record<string, unknown>>) ?? [];
    assert.equal(extResults.length, 1);
    assert.ok(sleeps.some((ms) => ms >= 59_000), `expected politeness sleep >= 59s, got ${JSON.stringify(sleeps)}`);
  } finally {
    Date.now = realDateNow;
    resetOverflowRobotsCacheForTests();
  }
});

test('M7 Task 5: oversized Greenhouse board retries ?content=false and preserves greenhouse-board adapter attribution', async () => {
  const liteBoardJson = JSON.stringify({
    jobs: [
      {
        id: 7001,
        title: 'Systems Engineer',
        absolute_url: 'https://job-boards.greenhouse.io/cloudflare/jobs/7001',
        location: { name: 'Austin, TX' },
        company_name: 'Cloudflare',
        updated_at: '2026-11-24T12:00:00Z',
      },
    ],
    meta: { total: 1 },
  });

  const fetchedUrls: string[] = [];
  const hubFetch = async (_t: string, body: string) => {
    const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
    const results = (parsed.requests ?? []).map((r) => {
      fetchedUrls.push(r.url ?? '');
      if (r.url === 'https://boards-api.greenhouse.io/v1/boards/cloudflare/jobs?content=true') {
        return {
          id: r.id,
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'error',
          truncated: true,
          problem: 'response exceeded 4194304 bytes limit',
        };
      }
      if (r.url === 'https://boards-api.greenhouse.io/v1/boards/cloudflare/jobs') {
        return {
          id: r.id,
          url: r.url,
          finalUrl: r.url,
          status: 200,
          outcome: 'ok',
          contentType: 'application/json',
          body: liteBoardJson,
        };
      }
      return {
        id: r.id,
        url: r.url,
        status: 500,
        outcome: 'error',
        problem: `unexpected fallback URL ${r.url}`,
      };
    });
    return { status: 200, via: 'hub:overflow', bodyText: JSON.stringify({ results }) };
  };

  const tracer = RequestTracer.fromRequest(new Request('https://hub.test.local/v1/scrape'), {
    authenticated: true,
  });
  const scrapeRes = await tracer.withSpan('edgefetch.scrape', { kind: 1 }, async (_sp, ct) =>
    executeScrapeCall({
      payload: { url: 'https://job-boards.greenhouse.io/cloudflare', noCache: true, ephemeral: true },
      env: {},
      executeHubFetch: hubFetch,
      selfHost: 'hub.test.local',
      tracer: ct,
    }),
  );
  assert.equal(scrapeRes.status, 200);
  assert.equal(scrapeRes.body.ok, true);
  assert.equal(scrapeRes.body.extractorId, 'greenhouse-board');
  assert.match(String(scrapeRes.body.markdown ?? ''), /Systems Engineer/);
  const adapterSpan = tracer
    .getRecordedSpans()
    .find((s) => s.attributes?.['edgefetch.adapter_id'] === 'greenhouse-board');
  assert.ok(adapterSpan, 'expected edgefetch.adapter_id=greenhouse-board on scrape span');
  assert.ok(
    fetchedUrls.includes('https://boards-api.greenhouse.io/v1/boards/cloudflare/jobs'),
    'expected fallback to /jobs (?content=false)',
  );
  assert.ok(
    !fetchedUrls.includes('https://job-boards.greenhouse.io/cloudflare'),
    'must not drop to generic HTML scrape when lite board succeeds',
  );

  // Verify executeExtractCall also performs the lite board fallback and emits greenhouse-board.
  const extractTracer = RequestTracer.fromRequest(new Request('https://hub.test.local/v1/extract'), {
    authenticated: true,
  });
  const extractRes = await extractTracer.withSpan('edgefetch.extract', { kind: 1 }, async (_sp, ct) =>
    executeExtractCall({
      payload: { urls: ['https://job-boards.greenhouse.io/cloudflare'], noCache: true, ephemeral: true },
      env: {},
      executeHubFetch: hubFetch,
      selfHost: 'hub.test.local',
      tracer: ct,
    }),
  );
  assert.equal(extractRes.status, 200);
  const extResults = (extractRes.body.results as Array<Record<string, unknown>>) ?? [];
  assert.equal(extResults.length, 1);
  assert.ok(
    extractTracer
      .getRecordedSpans()
      .some((s) => s.attributes?.['edgefetch.adapter_id'] === 'greenhouse-board'),
    'expected edgefetch.adapter_id=greenhouse-board on extract span',
  );
});

test('M7 Triage 3: executeExtractCall returns empty_shell without rawBodyStr leak on unhydrated energystar SPA shells', async () => {
  const emptyShellHtml =
    '<!doctype html><html><head><title>ENERGY STAR Product Finder</title></head><body>' +
    '<header><nav><a href="/products">Products</a><a href="/about">About ENERGY STAR</a>' +
    '<a href="/rebates">Rebate Finder</a><a href="/partners">Partners</a>' +
    '<a href="/resources">Resources</a><a href="/contact">Contact Support</a></nav></header>' +
    '<div id="main" data-basepath="/productfinder/productfinder/api" data-environment="PRODUCTION"></div>' +
    '</body></html>';
  const hydratedHtml =
    '<!doctype html><html><head><title>ENERGY STAR Certified Refrigerators - LG LRYXC2606S</title></head><body>' +
    '<header><nav><a href="/products">Products</a><a href="/about">About</a></nav></header>' +
    '<main><h1>LG LRYXC2606S ENERGY STAR Certified Refrigerator</h1>' +
    '<p>Model Number LRYXC2606S by LG Electronics achieves 589 kWh per year annual energy consumption and meets ENERGY STAR Most Efficient residential refrigerator criteria.</p>' +
    '<ul><li>Brand: LG</li><li>Model Number: LRYXC2606S</li><li>Annual Energy Use: 589 kWh/yr</li></ul></main>' +
    '</body></html>';

  const shellUrl = 'https://www.energystar.gov/productfinder/product/certified-residential-refrigerators/details/2406498';
  const activeUrl = 'https://www.energystar.gov/productfinder/product/certified-residential-refrigerators/details/2406498?hydrated=1';

  const makeMockHub = (html: string, legacyMarkdown = '') => async (_t: string, body: string) => {
    const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
    const req = parsed.requests?.[0];
    return {
      status: 200,
      via: 'agent',
      bodyText: JSON.stringify({
        results: [
          {
            id: req?.id ?? 'es-1',
            url: req?.url,
            finalUrl: req?.url,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html; charset=UTF-8',
            body: html,
            ...(legacyMarkdown ? { markdown: legacyMarkdown } : {}),
          },
        ],
      }),
    };
  };

  const shellRes = await executeExtractCall({
    payload: { urls: [shellUrl], includeRawContent: true, noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: makeMockHub(emptyShellHtml, 'Products About ENERGY STAR Rebate Finder Partners Resources'),
    selfHost: 'hub.test.local',
  });
  assert.equal(shellRes.status, 200);
  const shellItems = (shellRes.body.results as Array<Record<string, unknown>>) ?? [];
  assert.equal(shellItems.length, 1);
  assert.equal(shellItems[0]?.contentState, 'empty_shell');
  assert.deepEqual(shellItems[0]?.chunks, []);
  assert.equal(shellItems[0]?.rawContent, '');

  const activeRes = await executeExtractCall({
    payload: { urls: [activeUrl], includeRawContent: true, noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: makeMockHub(hydratedHtml),
    selfHost: 'hub.test.local',
  });
  assert.equal(activeRes.status, 200);
  const activeItems = (activeRes.body.results as Array<Record<string, unknown>>) ?? [];
  assert.equal(activeItems.length, 1);
  assert.equal(activeItems[0]?.contentState, 'active');
  assert.ok(Array.isArray(activeItems[0]?.chunks) && (activeItems[0]?.chunks as unknown[]).length >= 1);
  assert.match(String(activeItems[0]?.rawContent ?? ''), /LRYXC2606S/);
});

test('M7 Triage 4: company-newsrooms /feed scope does not hijack arbitrary or Beehiiv feeds', () => {
  assert.notEqual(resolveSiteExtractorTwin('https://example.com/feed')?.id, 'company-newsrooms');
  assert.equal(resolveSiteExtractorTwin('https://example.com/rss'), null);
  assert.equal(resolveSiteExtractorTwin('https://example.com/feed.xml'), null);
  assert.equal(resolveSiteExtractorTwin('https://milkroad.beehiiv.com/feed')?.id, 'newsletter-archives');
  assert.equal(resolveSiteExtractorTwin('https://residence.prowly.com/rss')?.id, 'company-newsrooms');
  assert.equal(resolveSiteExtractorTwin('https://press.brusselsairlines.com/feed')?.id, 'company-newsrooms');
});

test('M7 Fix 1: custom-domain Shopify enrichment never overwrites domain-specific extracted adapters', async () => {
  const plainDoc = extractHtmlDocument('<!doctype html><html><body><main><h1>Plain</h1><p>Content</p></main></body></html>', 'https://example.com/');
  assert.equal(Boolean(plainDoc.skipOverlayEnrichment), false);

  const schemaDatasetDoc = extractHtmlDocument(
    '<!doctype html><html><head><title>Dataset</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Dataset","name":"Sample Dataset","description":"Public measurements dataset across stations."}</script></head><body><h1>Sample Dataset</h1></body></html>',
    'https://example.com/datasets/sample',
  );
  assert.equal(schemaDatasetDoc.extractorId, 'schema-dataset');
  assert.equal(Boolean(schemaDatasetDoc.skipOverlayEnrichment), false);

  // Domain-specific adapter hosted on Shopify (`yubabikes.com` / `cargo-ebike-oems`) must set `skipOverlayEnrichment: true` and NOT fetch `.json` or overwrite `extractorId`
  const yubaUrl = 'https://www.yubabikes.com/products/spicy-curry';
  const yubaShopifyHtml =
    '<!doctype html><html><head><title>Spicy Curry Cargo Bike | Yuba</title>' +
    '<script>Shopify.shop = "yubabikes.myshopify.com";</script>' +
    '<script src="https://cdn.shopify.com/s/files/1/yuba.js"></script>' +
    '<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Yuba Spicy Curry","brand":{"@type":"Brand","name":"Yuba"},"offers":{"@type":"Offer","price":"5299.00","priceCurrency":"USD","availability":"https://schema.org/InStock"}}</script>' +
    '</head><body><main><h1>Yuba Spicy Curry</h1><p>Bosch Cargo Line motor, 440 lb payload capacity, 20 inch rear cargo wheel.</p>' +
    '<table><thead><tr><th>Spec</th><th>Value</th></tr></thead><tbody><tr><td>Motor</td><td>Bosch Cargo Line</td></tr><tr><td>Payload</td><td>440 lb</td></tr></tbody></table></main></body></html>';
  const yubaDoc = extractHtmlDocument(yubaShopifyHtml, yubaUrl);
  assert.equal(yubaDoc.extractorId, 'cargo-ebike-oems');
  assert.equal(yubaDoc.skipOverlayEnrichment, true);

  const fetchedUrls: string[] = [];
  const yubaRes = await executeScrapeCall({
    payload: { url: yubaUrl, formats: ['markdown', 'records'], discoverLlmsTxt: false, noCache: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      fetchedUrls.push(req.url);
      return {
        status: 200,
        via: 'hub:overflow',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html; charset=utf-8',
              headers: { 'x-shopid': '998877' },
              body: yubaShopifyHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(yubaRes.status, 200);
  assert.equal(yubaRes.body.extractorId, 'cargo-ebike-oems');
  assert.ok(!fetchedUrls.some((u) => u.endsWith('.json') || u.endsWith('.js')), `must not fetch custom Shopify twin: ${JSON.stringify(fetchedUrls)}`);
});

test('M7 Fix 2: browser-auto render fallback is skipped when extracted.extractorId is already matched', async () => {
  const thinMatchedUrl = 'https://www.ternbicycles.com/en/bikes/473/gsd';
  // < 80 words + <script> tag, yet `cargo-ebike-oems` already matched in Go extractHtmlDocument
  const thinMatchedHtml =
    '<!doctype html><html><head><title>Tern GSD S10</title>' +
    '<script src="/app.js"></script><script>window.__APP__ = 1;</script>' +
    '<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Tern GSD S10","brand":{"@type":"Brand","name":"Tern"},"offers":{"@type":"Offer","price":"5499","priceCurrency":"USD"}}</script>' +
    '</head><body><main><h1>Tern GSD S10</h1><p>Bosch Cargo Line motor, 200 kg GVWR.</p></main></body></html>';

  const sources: string[] = [];
  const makeHub = (srcTracker: string[]) => async (_t: string, body: string, _s?: string, src?: string) => {
    srcTracker.push(src ?? '');
    if (src?.endsWith(':browser-auto')) {
      throw new Error('browser-auto must not be invoked when extractorId is already set');
    }
    const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
    return {
      status: 200,
      via: 'hub:overflow',
      bodyText: JSON.stringify({
        results: [
          {
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html; charset=utf-8',
            body: thinMatchedHtml,
          },
        ],
      }),
    };
  };

  const scrapeRes = await executeScrapeCall({
    payload: { url: thinMatchedUrl, discoverLlmsTxt: false, noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: makeHub(sources),
  });
  assert.equal(scrapeRes.status, 200);
  assert.equal(scrapeRes.body.extractorId, 'cargo-ebike-oems');
  assert.equal(scrapeRes.body.renderedVia, undefined);
  assert.ok(!sources.some((s) => s.endsWith(':browser-auto')));

  const extSources: string[] = [];
  const extractRes = await executeExtractCall({
    payload: { urls: [thinMatchedUrl], noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: makeHub(extSources),
  });
  assert.equal(extractRes.status, 200);
  const extItem = (extractRes.body.results as Array<Record<string, unknown>>)[0]!;
  assert.equal(extItem.extractorId, 'cargo-ebike-oems');
  assert.equal(extItem.renderedVia, undefined);
  assert.ok(!extSources.some((s) => s.endsWith(':browser-auto')));
});

test('M7 Fix 3: P1 meta-description rescue does not fire on obvious unhydrated CSR shells', async () => {
  const longMeta =
    'USA Trade Online provides official United States merchandise export and import statistics collected by the Census Bureau across commodities and partner countries.';
  const csrShellCases = [
    {
      name: 'vue-vite-app',
      url: 'https://usatradeonline.census.gov/',
      html: `<!doctype html><html><head><title>USA Trade Online</title><meta name="description" content="${longMeta}"></head><body><div id="app"></div><script type="module" src="/assets/index.js"></script></body></html>`,
    },
    {
      name: 'angular-app-root',
      url: 'https://rulings.cbp.gov/search',
      html: `<!doctype html><html><head><title>CROSS Search</title><meta name="description" content="${longMeta}"></head><body><app-root></app-root><script src="/main.js"></script></body></html>`,
    },
    {
      name: 'react-root',
      url: 'https://spa.example.com/',
      html: `<!doctype html><html><head><title>App</title><meta name="description" content="${longMeta}"></head><body><div id="root"></div><script src="/bundle.js"></script></body></html>`,
    },
    {
      name: 'canvas-application-div',
      url: 'https://lor.instructure.com/',
      html: `<!doctype html><html><head><title>Commons</title><meta name="description" content="${longMeta}"></head><body><div id="application"></div><script src="/app.js"></script></body></html>`,
    },
    {
      name: 'egain-loading-container',
      url: 'https://support.example.com/kb/home',
      html: `<!doctype html><html><head><title></title><meta name="description" content="${longMeta}"></head><body><div class="loading_container"></div><script src="/egain.js"></script></body></html>`,
    },
    {
      name: 'angularjs-data-ng-app',
      url: 'https://energov.example.gov/selfservice',
      html: `<!doctype html><html data-ng-app="app.main"><head><title>Self Service</title><meta name="description" content="${longMeta}"></head><body><div data-ng-view=""></div><script src="/angular.js"></script></body></html>`,
    },
  ];

  for (const tc of csrShellCases) {
    assert.equal(Boolean(extractHtmlDocument(tc.html, tc.url).unhydratedCsrShell), true, `expected CSR shell detection for ${tc.name}`);
    const res = await executeScrapeCall({
      payload: { url: tc.url, renderMode: 'off', discoverLlmsTxt: false, noCache: true },
      env: {},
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
                finalUrl: req.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                body: tc.html,
              },
            ],
          }),
        };
      },
    });
    assert.equal(res.status, 200);
    assert.notEqual(res.body.contentSource, 'meta-description', `${tc.name} must not trigger meta-description rescue`);
    assert.equal(String(res.body.markdown ?? '').trim(), '', `${tc.name} must not promote meta description into markdown`);
    if (tc.name !== 'egain-loading-container' && tc.name !== 'angularjs-data-ng-app') {
      assert.equal(res.body.contentState, 'empty_shell', `${tc.name} must remain empty_shell, not active`);
    }
  }

  // SSR content present (<main>...) must still allow P1 meta-description rescue
  const ssrThinHtml = `<!doctype html><html><head><title>Role</title><meta name="description" content="${longMeta}"></head><body><main><p>Apply now</p></main></body></html>`;
  assert.equal(Boolean(extractHtmlDocument(ssrThinHtml, 'https://example.com/role').unhydratedCsrShell), false);
});

test('M7 Fix 4: musicbrainz-coverart allows coverartarchive.org -> archive.org / *.archive.org redirects only', async () => {
  const caaUrl = 'https://coverartarchive.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd';
  const mbUrl = 'https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json';

  assert.equal(resolveSiteExtractorTwin(caaUrl)?.allowCrossOriginRedirects, true);
  assert.notEqual(resolveSiteExtractorTwin(mbUrl)?.allowCrossOriginRedirects, true);

  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', caaUrl, {
      finalUrl: 'https://archive.org/download/mbid-76df3287-6cda-33eb-8e9a-044b5e15ffdd/index.json',
    }),
    true,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', caaUrl, {
      finalUrl: 'https://ia801234.us.archive.org/12/items/mbid-76df3287-6cda-33eb-8e9a-044b5e15ffdd/index.json',
    }),
    true,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', caaUrl, {
      finalUrl: 'https://evil.example.org/index.json',
    }),
    false,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', caaUrl, {
      finalUrl: 'https://archive.org/error',
    }),
    false,
  );
  assert.equal(
    isTrustedTwinRedirectUrl('musicbrainz-coverart', mbUrl, {
      finalUrl: 'https://archive.org/download/other.json',
    }),
    false,
  );

  resetOverflowRobotsCacheForTests();
  const caaRes = await executeScrapeCall({
    payload: { url: caaUrl, noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
        useSharedRobotsCache: false,
        fetchFn: async (input) => {
          const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
          if (u.endsWith('/robots.txt')) {
            return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          }
          if (u === caaUrl) {
            return new Response(null, {
              status: 307,
              headers: { location: 'https://archive.org/download/mbid-76df3287-6cda-33eb-8e9a-044b5e15ffdd/index.json' },
            });
          }
          return new Response(
            JSON.stringify({
              release: 'https://musicbrainz.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd',
              images: [
                {
                  id: 1,
                  front: true,
                  types: ['Front'],
                  image: 'https://coverartarchive.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd/1.jpg',
                },
              ],
            }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        },
      });
      return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
    },
  });
  assert.equal(caaRes.status, 200);
  assert.equal(caaRes.body.extractorId, 'musicbrainz-coverart');
  assert.match(String(caaRes.body.markdown ?? ''), /Front/);
});

test('M7 Fix 5: overflow preserves Range on redirects and supports opt-in allowTruncatedStream', async () => {
  resetOverflowRobotsCacheForTests();
  const seenReqHeaders: Array<{ url: string; range: string | null; custom: string | null; auth: string | null }> = [];
  const redirectFetch: typeof fetch = async (input, init) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    if (u.endsWith('/robots.txt')) {
      return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    }
    const hdrs = new Headers(init?.headers);
    seenReqHeaders.push({
      url: u,
      range: hdrs.get('range'),
      custom: hdrs.get('x-custom-token'),
      auth: hdrs.get('authorization'),
    });
    if (u.startsWith('https://sanctionslistservice.ofac.treas.gov/')) {
      return new Response(null, {
        status: 302,
        headers: { location: 'https://s3-mirror.example.com/Published/Current/SDN.XML' },
      });
    }
    return new Response('<sdnList><sdnEntry><uid>1</uid></sdnEntry></sdnList>', {
      status: 206,
      headers: { 'content-type': 'application/xml' },
    });
  };

  const rangeRes = await cloudflareOverflowFetch(
    JSON.stringify({
      options: { includeBody: true, respectRobots: true },
      requests: [
        {
          id: 'ofac-1',
          url: 'https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML',
          kind: 'text',
          accept: 'application/xml',
          headers: {
            Range: 'bytes=0-1023',
            'X-Custom-Token': 'must-not-forward',
            Authorization: 'Bearer forbidden',
          },
        },
      ],
    }),
    'EdgeFetch/1.0',
    'hub.test.local',
    { fetchFn: redirectFetch, useSharedRobotsCache: false, sleepFn: async () => undefined },
  );
  assert.equal(rangeRes.status, 200);
  const rangeBody = (await rangeRes.json()) as { results: Array<Record<string, unknown>> };
  assert.equal(rangeBody.results[0]?.outcome, 'ok');
  assert.equal(rangeBody.results[0]?.status, 206);
  assert.equal(seenReqHeaders.length, 2);
  assert.equal(seenReqHeaders[0]?.range, 'bytes=0-1023');
  assert.equal(seenReqHeaders[0]?.custom, 'must-not-forward');
  assert.equal(seenReqHeaders[0]?.auth, null);
  assert.equal(seenReqHeaders[1]?.range, 'bytes=0-1023', 'Range must be forwarded across redirect hop');
  assert.equal(seenReqHeaders[1]?.custom, null, 'custom headers must NEVER be forwarded across redirect hop');
  assert.equal(seenReqHeaders[1]?.auth, null, 'auth headers must NEVER be forwarded across redirect hop');

  // allowTruncatedStream: opt-in returns ok + truncated:true + valid UTF-8 prefix; default still returns error
  const utf8Multi = 'A'.repeat(1022) + '€€€€' + 'B'.repeat(2000);
  const bigStreamFetch: typeof fetch = async (input) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
    return new Response(utf8Multi, { status: 200, headers: { 'content-type': 'application/json' } });
  };

  const defaultTruncRes = await cloudflareOverflowFetch(
    JSON.stringify({
      options: { includeBody: true, respectRobots: true },
      requests: [{ id: 't-off', url: 'https://stream.example.com/big.json', kind: 'json', maxBytes: 1024 }],
    }),
    'EdgeFetch/1.0',
    'hub.test.local',
    { fetchFn: bigStreamFetch, useSharedRobotsCache: false },
  );
  const defaultTruncJson = (await defaultTruncRes.json()) as { results: Array<Record<string, unknown>> };
  assert.equal(defaultTruncJson.results[0]?.outcome, 'error');
  assert.equal(defaultTruncJson.results[0]?.truncated, true);
  assert.equal(defaultTruncJson.results[0]?.body, undefined);

  const optInTruncRes = await cloudflareOverflowFetch(
    JSON.stringify({
      options: { includeBody: true, respectRobots: true },
      requests: [
        {
          id: 't-on',
          url: 'https://stream.example.com/big.json',
          kind: 'json',
          maxBytes: 1024,
          allowTruncatedStream: true,
        },
      ],
    }),
    'EdgeFetch/1.0',
    'hub.test.local',
    { fetchFn: bigStreamFetch, useSharedRobotsCache: false },
  );
  const optInTruncJson = (await optInTruncRes.json()) as { results: Array<Record<string, unknown>> };
  assert.equal(optInTruncJson.results[0]?.outcome, 'ok');
  assert.equal(optInTruncJson.results[0]?.truncated, true);
  assert.equal(optInTruncJson.results[0]?.bodyEncoding, 'utf-8');
  assert.equal(optInTruncJson.results[0]?.body, 'A'.repeat(1022));

  // Verify Go WASM allowTruncatedStream gating and end-to-end UHC cms-price-transparency bounded stream
  assert.equal(resolveSiteExtractorTwin('https://transparency-in-coverage.uhc.com/api/v1/uhc/blobs/')?.allowTruncatedStream, true);
  assert.equal(resolveSiteExtractorTwin('https://cdn.jsdelivr.net/npm/web-features/data.json')?.allowTruncatedStream, true);
  assert.notEqual(resolveSiteExtractorTwin('https://www.govinfo.gov/app/details/CFR-2023-title16-vol2')?.allowTruncatedStream, true);
  assert.notEqual(
    resolveSiteExtractorTwin('https://data.sec.gov/api/xbrl/companyconcept/CIK0000320193/us-gaap/AccountsPayableCurrent.json')
      ?.allowTruncatedStream,
    true,
  );

  const uhcUrl = 'https://transparency-in-coverage.uhc.com/api/v1/uhc/blobs/';
  const uhcPrefix =
    '{"blobs":[{"name":"2026-11-01_uhc_index.json","downloadUrl":"https://transparency-in-coverage.uhc.com/api/v1/uhc/blobs/download/1"}],"padding":"' +
    'x'.repeat(2_200_000) +
    '"}';
  const uhcReqFlags: Array<boolean | undefined> = [];
  const uhcHubFetch = async (_t: string, body: string) => {
    const parsed = JSON.parse(body) as { requests?: Array<{ allowTruncatedStream?: boolean }> };
    for (const r of parsed.requests ?? []) uhcReqFlags.push(r.allowTruncatedStream);
    const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
      useSharedRobotsCache: false,
      fetchFn: async (input) => {
        const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
        if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        return new Response(uhcPrefix, { status: 200, headers: { 'content-type': 'application/json' } });
      },
    });
    return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
  };

  const uhcScrape = await executeScrapeCall({
    payload: { url: uhcUrl, noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: uhcHubFetch,
  });
  assert.equal(uhcScrape.status, 200);
  assert.equal(uhcScrape.body.extractorId, 'cms-price-transparency');
  assert.equal(uhcReqFlags[0], true);
});

test('M7 Fix 6: Go declarative twin accept normalization handles multi-MIME Accept lists and text/xml', () => {
  const customAdapter = compileDeclarativeAdapter({
    id: 'temp-accept-test',
    name: 'Temp Accept Test',
    category: 'developer',
    description: 'Temp accept test',
    domains: ['accept-test.example.com'],
    exampleUrls: ['https://accept-test.example.com/multi'],
    routes: [
      {
        match: { pathEquals: ['/multi'] },
        twin: { fetchUrl: '{requestUrl}', kind: 'text', accept: 'application/rss+xml, application/xml, text/xml, */*;q=0.8' },
        extract: { textMode: 'rss_xml' },
      },
      {
        match: { pathEquals: ['/xml'] },
        twin: { fetchUrl: '{requestUrl}', kind: 'text', accept: 'text/xml' },
        extract: { textMode: 'rss_xml' },
      },
      {
        match: { pathEquals: ['/unknown'] },
        twin: { fetchUrl: '{requestUrl}', kind: 'text', accept: 'application/x-unknown' },
        extract: { textMode: 'plain' },
      },
      {
        match: { pathEquals: ['/jsonapi'] },
        twin: { fetchUrl: '{requestUrl}', kind: 'json', accept: 'application/vnd.api+json' },
        extract: { titleTemplate: 'JSON:API' },
      },
    ],
  });
  const unreg = registerTemporarySiteAdapterForTests(customAdapter);
  try {
    const multiTwin = resolveSiteExtractorTwin('https://accept-test.example.com/multi');
    assert.ok(multiTwin && GO_KIND_TEXT_ACCEPT_ALLOWLIST.has(multiTwin.accept));
    assert.equal(multiTwin.accept, 'application/rss+xml');
    assert.equal(resolveSiteExtractorTwin('https://accept-test.example.com/xml')?.accept, 'text/xml');
    assert.equal(resolveSiteExtractorTwin('https://accept-test.example.com/unknown')?.accept, 'text/plain');
    assert.equal(resolveSiteExtractorTwin('https://accept-test.example.com/jsonapi')?.accept, 'application/vnd.api+json');
  } finally {
    unreg();
  }
});

test('M7 Fix 7: Azure Front Door / App Gateway 406 WAF block is honestly classified without false positives', async () => {
  const azureHtml406 =
    '<!doctype html><html><head><title>406 Not Acceptable</title></head>' +
    '<body><h1>406</h1><p>Bad request. Reference: 0.abc123.1732800000.1234abcd</p></body></html>';
  const wafHtml = classifyWafAndChallenge({ status: 406, rawBody: azureHtml406 });
  assert.ok(wafHtml);
  assert.equal(wafHtml.vendor, 'generic');
  assert.equal(wafHtml.category, 'waf_block');

  const wafText = classifyWafAndChallenge({
    status: 406,
    rawBody: 'Bad request. Reference: 12345abcde',
  });
  assert.ok(wafText);
  assert.equal(wafText.category, 'waf_block');

  // Plain 406 MIME negotiation error without Azure Reference or header must NOT false-positive
  assert.equal(
    classifyWafAndChallenge({
      status: 406,
      rawBody: '<!doctype html><html><head><title>Not Acceptable</title></head><body><h1>406</h1></body></html>',
    }),
    null,
  );
  // HTTP 200 docs discussing Azure 406 reference string must NOT false-positive
  assert.equal(classifyWafAndChallenge({ status: 200, rawBody: azureHtml406 }), null);

  resetOverflowRobotsCacheForTests();
  const oversightRes = await executeScrapeCall({
    payload: { url: 'https://www.oversight.gov/reports', noCache: true, ephemeral: true },
    env: {},
    executeHubFetch: async (_t, body) => {
      const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
        useSharedRobotsCache: false,
        fetchFn: async (input) => {
          const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          return new Response(azureHtml406, { status: 406, headers: { 'content-type': 'text/html' } });
        },
      });
      return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
    },
  });
  assert.equal(oversightRes.status, 403);
  assert.equal(oversightRes.body.ok, false);
  assert.equal(oversightRes.body.outcome, 'challenge');
  assert.equal((oversightRes.body.waf as { category?: string } | undefined)?.category, 'waf_block');
});

test('M7 Final Fix 2: postExtractHtml runs single-call universal HTML extraction under budget', () => {
  const bigScript = '<script>window.__VENDOR_BUNDLE__ = "' + 'a'.repeat(145_000) + '";</script>';
  const paradoxHtml =
    '<!doctype html><html lang="en"><head><title>Account Manager II | FedEx Careers</title>' +
    '<script src="https://cdn.sites.fedex.paradox.ai/olivia.js"></script>' +
    bigScript +
    '<script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Account Manager II","hiringOrganization":{"@type":"Organization","name":"FedEx"},"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":"Memphis","addressRegion":"TN","addressCountry":"US"}},"employmentType":"FULL_TIME","datePosted":"2026-11-22","description":"<p>Manage enterprise freight accounts and logistics solutions across North America.</p>"}</script>' +
    '</head><body><h1>Account Manager II</h1><p>Powered by Paradox Olivia</p></body></html>';

  const paradoxUrl = 'https://careers.fedex.com/account-manager-ii/job/P25-397759-1';
  // Warm up reactor once, then measure best-of-5
  const warm = postExtractHtml(paradoxHtml, paradoxUrl, '');
  assert.ok(warm, 'expected paradox-olivia universal HTML extraction to match');
  assert.equal(warm.extractorId, 'paradox-olivia');
  assert.match(String(warm.title ?? ''), /Account Manager II/);
  assert.match(warm.markdown, /FedEx/);
  assert.match(warm.markdown, /Memphis, TN, US/);
  assert.match(warm.markdown, /enterprise freight accounts/);

  let bestMs = Infinity;
  for (let i = 0; i < 5; i++) {
    const t0 = performance.now();
    const res = postExtractHtml(paradoxHtml, paradoxUrl, '');
    const dt = performance.now() - t0;
    if (dt < bestMs) bestMs = dt;
    assert.equal(res?.extractorId, 'paradox-olivia');
  }
  assert.ok(bestMs < 25, `expected single-call universal extraction < 25ms, got ${bestMs.toFixed(2)}ms`);

  // Unhydrated CSR shell guard still short-circuits before universal scan
  const emptyNextShell =
    '<!doctype html><html><head><title>Loading</title><script src="https://cdn.sites.paradox.ai/olivia.js"></script></head><body><div id="__next"></div></body></html>';
  assert.equal(Boolean(extractHtmlDocument(emptyNextShell, paradoxUrl).unhydratedCsrShell), true);
  assert.equal(postExtractHtml(emptyNextShell, paradoxUrl, ''), null);

  // Non-matching arbitrary HTML returns null in a single call
  assert.equal(
    postExtractHtml(
      '<!doctype html><html><head><title>Plain</title></head><body><main><h1>Hello</h1><p>World</p></main></body></html>',
      'https://plain-unknown.example.com/article',
      '',
    ),
    null,
  );

  // Temporary test adapters still resolve via registerTemporarySiteAdapterForTests
  const unregister = registerTemporarySiteAdapterForTests({
    id: 'temp-universal-test',
    name: 'Temp Universal Test',
    category: 'developer',
    description: 'Temp test adapter',
    domains: [],
    universalEngine: true,
    exampleUrls: ['https://temp.example.com/'],
    resolveTwin: (ctx) =>
      ctx.path === '/temp-feed'
        ? {
            id: 'temp-universal-test',
            fetchUrl: ctx.url.toString(),
            kind: 'json',
            accept: 'application/json',
            formatTwin: () => ({ title: 'Temp', markdown: '# Temp Universal' }),
          }
        : null,
  });
  try {
    const tempTwin = resolveSiteExtractorTwin('https://any-custom-host.example.com/temp-feed');
    assert.equal(tempTwin?.id, 'temp-universal-test');
    assert.equal(tempTwin?.formatTwin('{}', 'https://any-custom-host.example.com/temp-feed', () => ({ markdown: '', links: [] }))?.markdown, '# Temp Universal');
  } finally {
    unregister();
  }
});

test('M7 Final Fix 11/12: polite single transient GET retry in overflow.ts and scrape.ts (and never on DNS/SSRF/robots/403/WAF/POST)', async () => {
  resetOverflowRobotsCacheForTests();
  const realDateNow = Date.now;
  let fakeNow = 1_700_000_000_000;
  Date.now = () => fakeNow;

  try {
    // 1. overflow.ts: GET retries once politely (>= 1000ms) on `fetch failed` and `TimeoutError`, never >1 retry, never POST/DNS/SSRF/403/WAF
    const sleeps: number[] = [];
    const attemptsByPath = new Map<string, number>();
    const mockFetch: typeof fetch = async (input) => {
      const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (u.endsWith('/robots.txt')) {
        return new Response('User-agent: *\nAllow: /\nDisallow: /private-blocked\n', { status: 200 });
      }
      const path = new URL(u).pathname;
      const n = (attemptsByPath.get(path) ?? 0) + 1;
      attemptsByPath.set(path, n);

      if (path === '/flaky-socket') {
        if (n === 1) throw new Error('fetch failed');
        return new Response('<p>recovered socket</p>', { status: 200, headers: { 'content-type': 'text/html' } });
      }
      if (path === '/flaky-timeout') {
        if (n === 1) throw new DOMException('The operation was aborted due to timeout', 'TimeoutError');
        return new Response('<p>recovered timeout</p>', { status: 200, headers: { 'content-type': 'text/html' } });
      }
      if (path === '/always-econnreset') {
        throw new Error('read ECONNRESET');
      }
      if (path === '/post-flaky') {
        throw new Error('fetch failed');
      }
      if (path === '/dns-wrapped') {
        const cause = Object.assign(new Error('getaddrinfo ENOTFOUND nope.example.com'), { code: 'ENOTFOUND' });
        throw Object.assign(new Error('fetch failed'), { cause });
      }
      if (path === '/ssrf-err') {
        throw new Error('Target resolved to a non-public IP address');
      }
      if (path === '/forbidden-403') {
        return new Response('Forbidden', { status: 403, headers: { 'content-type': 'text/plain' } });
      }
      if (path === '/waf-403') {
        return new Response('<title>Attention Required! | Cloudflare</title>', {
          status: 403,
          headers: { 'cf-mitigated': 'challenge', 'content-type': 'text/html' },
        });
      }
      return new Response('ok', { status: 200 });
    };

    const ovRes = await cloudflareOverflowFetch(
      JSON.stringify({
        maxSeconds: 60,
        options: { includeBody: true, pauseMs: 0, respectRobots: true },
        requests: [
          { id: 'sock', url: 'https://retry.example.com/flaky-socket', kind: 'page' },
          { id: 'tout', url: 'https://retry.example.com/flaky-timeout', kind: 'page' },
          { id: 'perm', url: 'https://retry.example.com/always-econnreset', kind: 'page' },
          { id: 'post', url: 'https://retry.example.com/post-flaky', method: 'POST', requestBody: '{}', kind: 'json' },
          { id: 'dns', url: 'https://retry.example.com/dns-wrapped', kind: 'page' },
          { id: 'ssrf', url: 'https://retry.example.com/ssrf-err', kind: 'page' },
          { id: 'rob', url: 'https://retry.example.com/private-blocked', kind: 'page' },
          { id: 'f403', url: 'https://retry.example.com/forbidden-403', kind: 'page' },
          { id: 'waf', url: 'https://retry.example.com/waf-403', kind: 'page' },
        ],
      }),
      'EdgeFetch/1.0',
      'hub.test.local',
      {
        fetchFn: mockFetch,
        useSharedRobotsCache: false,
        sleepFn: async (ms) => {
          sleeps.push(ms);
          fakeNow += ms;
        },
      },
    );
    assert.equal(ovRes.status, 200);
    const ovJson = (await ovRes.json()) as { results: Array<Record<string, unknown>> };
    const byId = Object.fromEntries(ovJson.results.map((r) => [String(r.id), r]));

    assert.equal(byId.sock?.outcome, 'ok');
    assert.equal(attemptsByPath.get('/flaky-socket'), 2);
    assert.equal(byId.tout?.outcome, 'ok');
    assert.equal(attemptsByPath.get('/flaky-timeout'), 2);
    assert.equal(byId.perm?.outcome, 'error');
    assert.equal(byId.perm?.transientRetried, true);
    assert.equal(attemptsByPath.get('/always-econnreset'), 2, 'must retry strictly once');
    assert.equal(byId.post?.outcome, 'error');
    assert.equal(attemptsByPath.get('/post-flaky'), 1, 'must NEVER retry POST');
    assert.equal(byId.dns?.outcome, 'error');
    assert.equal(attemptsByPath.get('/dns-wrapped'), 1, 'must NEVER retry DNS NXDOMAIN');
    assert.equal(byId.ssrf?.outcome, 'blocked');
    assert.equal(attemptsByPath.get('/ssrf-err'), 1, 'must NEVER retry SSRF');
    assert.equal(byId.rob?.outcome, 'skip');
    assert.equal(attemptsByPath.get('/private-blocked'), undefined, 'must NEVER fetch or retry robots-disallowed');
    assert.equal(byId.f403?.outcome, 'stop');
    assert.equal(attemptsByPath.get('/forbidden-403'), 1, 'must NEVER retry 403');
    assert.equal(byId.waf?.outcome, 'challenge');
    assert.equal(attemptsByPath.get('/waf-403'), 1, 'must NEVER retry WAF');
    assert.ok(sleeps.length === 3 && sleeps.every((ms) => ms >= 1_000), `expected >= 1000ms sleeps, got ${JSON.stringify(sleeps)}`);

    // Budget exhaustion: maxSeconds=1 must NOT retry when remaining budget < 1500ms
    const tightAttempts = { count: 0 };
    const tightRes = await cloudflareOverflowFetch(
      JSON.stringify({
        maxSeconds: 1,
        options: { pauseMs: 0, respectRobots: true },
        requests: [{ id: 'tight', url: 'https://tight.example.com/flaky', kind: 'page' }],
      }),
      'EdgeFetch/1.0',
      'hub.test.local',
      {
        useSharedRobotsCache: false,
        sleepFn: async (ms) => {
          fakeNow += ms;
        },
        fetchFn: async (input) => {
          const u = String(input);
          if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
          tightAttempts.count++;
          throw new Error('fetch failed');
        },
      },
    );
    const tightJson = (await tightRes.json()) as { results: Array<Record<string, unknown>> };
    assert.equal(tightJson.results[0]?.outcome, 'error');
    assert.equal(tightAttempts.count, 1, 'must NOT retry when remaining budget cannot fit >= 1000ms delay');

    // 2. End-to-end gao-reports & sec-xbrl-frames through executeScrapeCall + cloudflareOverflowFetch
    const gaoXml =
      '<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>GAO Reports</title>' +
      '<item><title>GAO-27-108423 Federal IT</title><link>https://www.gao.gov/products/gao-27-108423</link>' +
      '<pubDate>Mon, 24 Nov 2026 12:00:00 GMT</pubDate><description>Report summary text.</description></item></channel></rss>';
    let gaoAttempts = 0;
    const gaoSleeps: number[] = [];
    const gaoScrape = await executeScrapeCall({
      payload: { url: 'https://www.gao.gov/rss/reports.xml', noCache: true, ephemeral: true },
      env: {},
      now: fakeNow,
      executeHubFetch: async (_t, body) => {
        const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
          useSharedRobotsCache: false,
          sleepFn: async (ms) => {
            gaoSleeps.push(ms);
            fakeNow += ms;
          },
          fetchFn: async (input) => {
            const u = String(input);
            if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
            gaoAttempts++;
            if (gaoAttempts === 1) throw new DOMException('The operation was aborted due to timeout', 'TimeoutError');
            return new Response(gaoXml, { status: 200, headers: { 'content-type': 'application/rss+xml' } });
          },
        });
        return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
      },
    });
    assert.equal(gaoScrape.status, 200);
    assert.equal(gaoScrape.body.extractorId, 'gao-reports');
    assert.equal(gaoAttempts, 2);
    assert.ok(gaoSleeps.some((ms) => ms >= 1_000));

    const secJson = JSON.stringify({
      cik: 320193,
      entityName: 'Apple Inc.',
      taxonomy: 'us-gaap',
      tag: 'AccountsPayableCurrent',
      units: {
        USD: [{ end: '2026-09-26', val: 68960000000, form: '10-K', fy: 2026, fp: 'FY', filed: '2026-10-30' }],
      },
    });
    let secAttempts = 0;
    const secSleeps: number[] = [];
    const secScrape = await executeScrapeCall({
      payload: {
        url: 'https://data.sec.gov/api/xbrl/companyconcept/CIK0000320193/us-gaap/AccountsPayableCurrent.json',
        noCache: true,
        ephemeral: true,
      },
      env: {},
      now: fakeNow,
      executeHubFetch: async (_t, body) => {
        const res = await cloudflareOverflowFetch(body, 'EdgeFetch/1.0', 'hub.test.local', {
          useSharedRobotsCache: false,
          sleepFn: async (ms) => {
            secSleeps.push(ms);
            fakeNow += ms;
          },
          fetchFn: async (input) => {
            const u = String(input);
            if (u.endsWith('/robots.txt')) return new Response('User-agent: *\nAllow: /\n', { status: 200 });
            secAttempts++;
            if (secAttempts === 1) throw new Error('fetch failed');
            return new Response(secJson, { status: 200, headers: { 'content-type': 'application/json' } });
          },
        });
        return { status: res.status, via: 'hub:overflow', bodyText: await res.text() };
      },
    });
    assert.equal(secScrape.status, 200);
    assert.equal(secScrape.body.extractorId, 'sec-xbrl-frames');
    assert.equal(secAttempts, 2);
    assert.ok(secSleeps.some((ms) => ms >= 1_000));

    // 3. scrape.ts: non-overflow agent/mock transient `outcome: 'error', status: 0` retries once with >= 1000ms sleep
    const scrapeSources: string[] = [];
    const scrapeSleeps: number[] = [];
    const scrapeRetryRes = await executeScrapeCall({
      payload: { url: 'https://agent-flaky.example.com/report', noCache: true, ephemeral: true },
      env: {},
      now: fakeNow,
      sleepFn: async (ms) => {
        scrapeSleeps.push(ms);
      },
      executeHubFetch: async (_t, body, _s, src) => {
        scrapeSources.push(src ?? '');
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        if (scrapeSources.length === 1) {
          return {
            status: 200,
            via: 'agent:node-1',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, status: 0, outcome: 'error', problem: 'fetch failed' }],
            }),
          };
        }
        return {
          status: 200,
          via: 'agent:node-1',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                finalUrl: req.url,
                status: 200,
                outcome: 'ok',
                contentType: 'text/html; charset=utf-8',
                body: '<html><head><title>Recovered</title></head><body><main><h1>Recovered Report</h1><p>Full report content after polite single transient retry.</p></main></body></html>',
              },
            ],
          }),
        };
      },
    });
    assert.equal(scrapeRetryRes.status, 200);
    assert.equal(scrapeSources.length, 2);
    assert.ok(scrapeSources[1]?.endsWith(':retry-transient'));
    assert.ok(scrapeSleeps.some((ms) => ms >= 1_000));

    // When overflow already retried (`transientRetried: true`), scrape.ts must NOT retry a second time
    const alreadyRetriedSources: string[] = [];
    const alreadyRetriedRes = await executeScrapeCall({
      payload: { url: 'https://already-retried.example.com/report', noCache: true, ephemeral: true },
      env: {},
      now: fakeNow,
      sleepFn: async () => undefined,
      executeHubFetch: async (_t, body, _s, src) => {
        alreadyRetriedSources.push(src ?? '');
        const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'hub:overflow',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                status: 0,
                outcome: 'error',
                problem: 'fetch failed',
                transientRetried: true,
              },
            ],
          }),
        };
      },
    });
    assert.equal(alreadyRetriedRes.status, 422);
    assert.equal(alreadyRetriedSources.length, 1);
  } finally {
    Date.now = realDateNow;
    resetOverflowRobotsCacheForTests();
  }
});

test('M7 Challenger Iteration 2: linear ReDoS immunity in unhydratedCsrShell, postExtractHtml, and classifyWafAndChallenge (< 5ms)', () => {
  const hostileAngles = '<'.repeat(50_000);
  const hostileDivs = '<div '.repeat(20_000);
  const hostileDivsClosed = `${hostileDivs}>`;
  const bomJsonHostile = `\ufeff  \n\t{"title":"${hostileAngles}","summary":"${'<img src=x onerror=alert(1)>'.repeat(2_000)}"}`;
  const hostileStyles20k = '<style>'.repeat(20_000);
  const hostileStylesBounded = `</style>${'<style>'.repeat(2_000)}`;

  // Warm up WASM/WAF once outside measurement
  assert.equal(classifyWafAndChallenge({ status: 406, rawBody: '<style>'.repeat(1_000) }), null);
  assert.equal(postExtractHtml(hostileAngles, 'https://example.com/', ''), null);

  for (const [label, payload] of [
    ['50k <', hostileAngles],
    ['20k <div ', hostileDivs],
    ['20k <div >', hostileDivsClosed],
    ['BOM JSON + 50k <', bomJsonHostile],
  ] as const) {
    // Same 5ms budget (unscaled); best of up to 5 samples, like the WAF checks below, so one sample delayed by the
    // other test files sharing the runner's CPUs does not fail it, while a super-linear scan fails every sample.
    const out = assertFastUnscaledSync(`postExtractHtml(${label})`, 5, () =>
      postExtractHtml(payload, 'https://example.com/', ''),
    );
    assert.equal(out, null, `expected null for ${label}`);
  }

  const sramJsonOut = assertFastUnscaledSync('postExtractHtml(BOM JSON)', 5, () =>
    postExtractHtml(bomJsonHostile, 'https://docs.sram.com/en-US/publications/7E6x3h', ''),
  );
  assert.equal(sramJsonOut, null);

  for (const [label, body] of [
    ['20k <style>', hostileStyles20k],
    ['bounded </style> + 2k <style>', hostileStylesBounded],
  ] as const) {
    let bestWafMs = Infinity;
    for (let i = 0; i < 5; i++) {
      const tWaf0 = performance.now();
      const wafOut = classifyWafAndChallenge({ status: 406, rawBody: body });
      const dtWaf = performance.now() - tWaf0;
      assert.equal(wafOut, null, `expected null for ${label}`);
      if (dtWaf < bestWafMs) bestWafMs = dtWaf;
    }
    assert.ok(bestWafMs < 5, `classifyWafAndChallenge 406 (${label}) best-of-5 took ${bestWafMs.toFixed(2)}ms (>= 5ms)`);
  }
});

test('M7 Challenger Iteration 2: ir-portal-pack /rss route is scoped and does not hijack Beehiiv or arbitrary feeds', () => {
  assert.equal(resolveSiteExtractorTwin('https://milkroad.beehiiv.com/rss')?.id, 'newsletter-archives');
  assert.equal(resolveSiteExtractorTwin('https://example.com/rss'), null);
  assert.equal(resolveSiteExtractorTwin('https://example.com/news.rss'), null);
  assert.equal(resolveSiteExtractorTwin('https://example.com/rss/press-releases'), null);
  assert.equal(
    resolveSiteExtractorTwin('https://ir.bowheadspecialty.com/news-events/press-releases/rss')?.id,
    'ir-portal-pack',
  );
  assert.equal(resolveSiteExtractorTwin('https://investor.iridium.com/rss')?.id, 'ir-portal-pack');
});
