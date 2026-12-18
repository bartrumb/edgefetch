// Which extractor wins when several can read a page.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';

import { executeScrapeCall, extractHtmlDocument } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

test('page state embedded by a framework never replaces an adapter\'s records', async () => {
  resetIsolateBudgetForTests();
  // Trimmed live capture shared with the Go regression (internal/catalog/sweep_html_adapters_test.go).
  const spreeHtml = readFileSync(resolve('..', 'internal', 'catalog', 'testdata', 'spree_nextjs_product.html'), 'utf8');
  const pageUrl = 'https://demo.spreecommerce.org/us/en/products/espresso-barista-kit';
  const res = await executeScrapeCall({
    payload: { url: pageUrl, discoverLlmsTxt: false, renderMode: 'off' },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
      const req = parsed.requests[0]!;
      const isPage = req.url === pageUrl;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            isPage
              ? { id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: spreeHtml }
              : { id: req.id, url: req.url, finalUrl: req.url, status: 404, outcome: 'http_error', body: '' },
          ],
        }),
      };
    },
  });
  assert.equal(res.status, 200);
  const body = res.body as { extractorId?: string; markdown?: string; contentSource?: string; records?: unknown[] };
  assert.equal(body.extractorId, 'spree-solidus');
  assert.notEqual(body.contentSource, 'ssr-hydration');
  const md = String(body.markdown ?? '');
  assert.ok(md.includes('# Espresso Barista Kit'), md);
  assert.ok(md.includes('USD 59.99'), md);
  assert.ok(md.includes('58mm calibrated tamper'), md);
  for (const banned of ['next-error-h1', 'body{color:#000', 'inline-flex shrink-0', 'production-ready, open-source storefront']) {
    assert.ok(!md.includes(banned), `markdown leaked hydration chrome "${banned}":\n${md}`);
  }
});

test('Shopify data of a custom domain never replaces another adapter\'s result', async () => {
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

test('a page an adapter already read is not rendered again', async () => {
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

test('the meta description is not used for an app shell without content', async () => {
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

test('extract reports an empty app shell and does not return its raw body', async () => {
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
