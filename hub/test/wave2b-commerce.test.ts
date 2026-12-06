import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { VALID_CATALOG_PLATFORMS } from '../src/extractors/commerce-engine';
import { getDeclarativeSiteAdapters } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { discoverPlatformCompanionTwin } from '../src/extractors/twin-companions';
import { cloudflareOverflowFetch } from '../src/overflow';
import { executeScrapeCall } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { resolveAdapterFixturePath } from './helpers/adapter-layout';

const WAVE2B_COMMERCE_IDS = [
  'ecwid',
  'big-cartel',
  'wix-stores',
  'square-online',
  'spree-solidus',
  'medusa',
  'saleor',
  'prestashop',
  'legacy-cart',
  'headless-commerce',
];

test('Wave 2B M2A-1: All 10 commerce adapter IDs registered in manifests and getKnownTelemetryAdapterIds(); VALID_CATALOG_PLATFORMS unchanged', () => {
  const registered = new Set(getDeclarativeSiteAdapters().map((a) => a.id));
  for (const id of WAVE2B_COMMERCE_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2B commerce manifest: ${id}`);
    assert.ok(getKnownTelemetryAdapterIds().has(id), `Missing telemetry allowlist ID: ${id}`);
  }
  assert.deepEqual([...VALID_CATALOG_PLATFORMS].sort(), ['shopify', 'woocommerce']);
});

test('Wave 2B M2A-1: big-cartel /products.json never steals custom-domain Shopify routes', () => {
  assert.equal(resolveSiteExtractorTwin('https://allbirds.myshopify.com/products.json')?.id, 'shopify-catalog-page');
  assert.equal(resolveSiteExtractorTwin('https://customshop.example.com/products.json')?.id, 'shopify-catalog-page');
  assert.equal(resolveSiteExtractorTwin('https://customshop.example.com/products/tote.js')?.id, 'shopify');

  assert.equal(resolveSiteExtractorTwin('https://shop.bigcartel.com/products.json')?.id, 'big-cartel');
  assert.equal(resolveSiteExtractorTwin('https://heatherbenjamin.bigcartel.com/products.json')?.id, 'big-cartel');
  assert.equal(
    resolveSiteExtractorTwin('https://shop.bigcartel.com/product/buy-from-artists-tote-bag.js')?.id,
    'big-cartel',
  );
  assert.equal(resolveSiteExtractorTwin('https://customart.example.com/product/print-01.js')?.id, 'big-cartel');

  // Excluded / reserved Big Cartel non-store hosts must return null (neither big-cartel nor shopify-catalog-page)
  for (const excludedUrl of [
    'https://assets.bigcartel.com/product/pricing.js',
    'https://help.bigcartel.com/product/pricing.js',
    'https://www.bigcartel.com/products.json',
    'https://my.bigcartel.com/products.json',
    'https://api.bigcartel.com/products.json',
    'https://assets.bigcartel.com/products.json',
    'https://help.bigcartel.com/products.json',
  ]) {
    assert.equal(resolveSiteExtractorTwin(excludedUrl), null, `Expected ${excludedUrl} to resolve to null`);
  }

  // Non-commerce JSON with name + status on /product/*.js must NOT fabricate a Big Cartel product
  const genericJsTwin = resolveSiteExtractorTwin('https://customshop.example.com/product/status.js');
  assert.ok(genericJsTwin);
  assert.equal(
    genericJsTwin.formatTwin(
      '{"name":"api-gateway","status":"ok","uptime":12345}',
      'https://customshop.example.com/product/status.js',
      (h) => h,
    ),
    null,
  );
});

test('Wave 2B M2A-1: ecwid and medusa page-key gate (OFF=HTML/RSC fallback, ON=same-origin twin + x-publishable-api-key header, Rule 7 cross-origin blocked)', async () => {
  resetIsolateBudgetForTests();

  // 1. Ecwid third-party storefront MUST NOT emit cross-origin app.ecwid.com twin even when allowPageKeyTwins=true
  const ecwidThirdPartyHtml = `<!doctype html><html><head><title>Art Store</title>
    <script id="page-key-config" type="application/json">{"provider":"ecwid","appId":"1003","apiKey":"public_secret_tok","endpoint":"https://app.ecwid.com/api/v3/1003/products?token=public_secret_tok"}</script>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Stoneware Vase","sku":"EC-1","offers":{"@type":"Offer","price":"48.00","priceCurrency":"USD"}}</script>
  </head><body><h1>Stoneware Vase</h1></body></html>`;
  assert.equal(
    discoverPlatformCompanionTwin({
      rawHtml: ecwidThirdPartyHtml,
      pageUrl: 'https://merchant.example.com/store',
      allowPageKeyTwins: true,
    }).matched,
    false,
  );

  // Same-origin app.ecwid.com with allowPageKeyTwins=true resolves and scrubs token from metadata
  let ecwidTwinCalled = 0;
  const ecwidSameOriginUrl = 'https://app.ecwid.com/store/1003';
  const ecwidOn = await executeScrapeCall({
    payload: { url: ecwidSameOriginUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
      const req = parsed.requests[0]!;
      if (req.url.includes('/api/v3/1003/products')) {
        ecwidTwinCalled++;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                finalUrl: req.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify({
                  total: 1,
                  items: [{ id: 1, sku: 'ECW-1', name: 'Ecwid Twin Item', price: 29.5, inStock: true }],
                }),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: ecwidSameOriginUrl,
              finalUrl: ecwidSameOriginUrl,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: ecwidThirdPartyHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(ecwidOn.status, 200);
  assert.equal(ecwidTwinCalled, 1);
  assert.ok(String(ecwidOn.body.markdown).includes('Ecwid Twin Item'));
  assert.equal(JSON.stringify(ecwidOn.body).includes('public_secret_tok'), false);

  // 2. Medusa: OFF falls back to Next.js RSC HTML; ON forwards x-publishable-api-key header
  const medusaHtml = `<!doctype html><html><head><title>Medusa Hoodie</title></head><body>
    <h1 data-testid="product-title">Medusa Zip Hoodie</h1>
    <div data-testid="product-description">Warm organic cotton zip hoodie.</div>
    <script>window.__MEDUSA_ENV = {"_medusa_":true,"publishableKey":"pk_01JABCDEF1234567890ABCDEF"};</script>
    <script>self.__next_f.push([1,"{\\"handle\\":\\"hoodie\\",\\"sku\\":\\"MED-1\\",\\"currency_code\\":\\"eur\\",\\"amount\\":6230}"])</script>
  </body></html>`;

  let medusaTwinCallsOff = 0;
  const medOff = await executeScrapeCall({
    payload: { url: 'https://shop-med.example.com/dk/products/hoodie', allowPageKeyTwins: false, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
      const req = parsed.requests[0]!;
      if (req.url.includes('/store/products')) medusaTwinCallsOff++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: medusaHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(medOff.status, 200);
  assert.equal(medusaTwinCallsOff, 0);
  assert.equal(medOff.body.extractorId, 'medusa');
  assert.ok(String(medOff.body.markdown).includes('Medusa Zip Hoodie'));
  assert.ok(String(medOff.body.markdown).includes('EUR 62.30'));

  // Medusa default ON (omitted allowPageKeyTwins) discovers & fetches companion twin; EDGEFETCH_ALLOW_PAGE_KEY_TWINS="0" opts out
  assert.equal(
    discoverPlatformCompanionTwin({ rawHtml: medusaHtml, pageUrl: 'https://shop-med.example.com/dk/products/hoodie' }).adapterId,
    'medusa',
  );
  let medusaTwinCallsEnvOff = 0;
  const medEnvOff = await executeScrapeCall({
    payload: { url: 'https://shop-med.example.com/dk/products/hoodie', discoverLlmsTxt: false },
    env: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '0' },
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
      const req = parsed.requests[0]!;
      if (req.url.includes('/store/products')) medusaTwinCallsEnvOff++;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: medusaHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(medEnvOff.status, 200);
  assert.equal(medusaTwinCallsEnvOff, 0);

  let capturedMedusaKey: string | undefined;
  const medOn = await executeScrapeCall({
    payload: { url: 'https://shop-med.example.com/dk/products/hoodie', allowPageKeyTwins: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as {
        requests: Array<{ id: string; url: string; headers?: Record<string, string> }>;
      };
      const req = parsed.requests[0]!;
      if (req.url.includes('/store/products')) {
        capturedMedusaKey = req.headers?.['x-publishable-api-key'];
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [
              {
                id: req.id,
                url: req.url,
                finalUrl: req.url,
                status: 200,
                outcome: 'ok',
                contentType: 'application/json',
                body: JSON.stringify({
                  products: [
                    {
                      id: 'prod_01',
                      title: 'Medusa Twin Hoodie',
                      handle: 'hoodie',
                      variants: [
                        {
                          id: 'var_01',
                          title: 'L',
                          sku: 'MED-L',
                          calculated_price: { calculated_amount: 79.99, currency_code: 'USD' },
                        },
                      ],
                    },
                  ],
                  count: 1,
                }),
              },
            ],
          }),
        };
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html',
              body: medusaHtml,
            },
          ],
        }),
      };
    },
  });
  assert.equal(medOn.status, 200);
  assert.equal(capturedMedusaKey, 'pk_01JABCDEF1234567890ABCDEF');
  assert.ok(String(medOn.body.markdown).includes('Medusa Twin Hoodie'));
});

test('Wave 2B M2A-1: Saleor direct POST /graphql/ twin & overflow custom header allowlist', async () => {
  resetIsolateBudgetForTests();

  let sawMethod: string | undefined;
  let sawContentType: string | undefined;
  let sawBody: string | undefined;
  const saleorRes = await executeScrapeCall({
    payload: {
      url: 'https://storefront1.saleor.cloud/graphql/',
      formats: ['markdown', 'records'],
      discoverLlmsTxt: false,
    },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const parsed = JSON.parse(bodyJson) as {
        requests: Array<{ id: string; url: string; method?: string; contentType?: string; requestBody?: string }>;
      };
      const req = parsed.requests[0]!;
      sawMethod = req.method;
      sawContentType = req.contentType;
      sawBody = req.requestBody;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({
                data: {
                  products: {
                    pageInfo: { hasNextPage: false, endCursor: '' },
                    edges: [
                      {
                        node: {
                          id: 'P1',
                          slug: 'mighty-mug',
                          name: 'Mighty Mug',
                          description: '{"blocks":[{"type":"paragraph","data":{"text":"No-tip <b>mug</b>."}}]}',
                          pricing: { priceRange: { start: { gross: { amount: 11.99, currency: 'USD' } } } },
                          variants: [{ id: 'V1', name: 'Default', sku: 'MM-1', quantityAvailable: 5 }],
                        },
                      },
                    ],
                  },
                },
              }),
            },
          ],
        }),
      };
    },
  });
  assert.equal(saleorRes.status, 200);
  assert.equal(sawMethod, 'POST');
  assert.equal(sawContentType, 'application/json');
  assert.ok(sawBody && sawBody.includes('products(first: 25'));
  assert.ok(String(saleorRes.body.markdown).includes('Mighty Mug'));
  assert.ok(String(saleorRes.body.markdown).includes('MM-1'));
  const saleorRecs = saleorRes.body.records as Array<{ descriptionText?: string }>;
  assert.ok(Array.isArray(saleorRecs) && saleorRecs[0]?.descriptionText?.includes('No-tip mug.'));

  // Verify cloudflareOverflowFetch forwards safe x-publishable-api-key and strips forbidden headers
  let sentHeaders: Headers | undefined;
  const ovResp = await cloudflareOverflowFetch(
    JSON.stringify({
      options: { includeBody: true, respectRobots: false },
      requests: [
        {
          id: 'h1',
          url: 'https://shop.example.com/store/products',
          kind: 'json',
          headers: {
            'x-publishable-api-key': 'pk_safe_12345',
            authorization: 'Bearer leak',
            cookie: 'session=abc',
            'x-forwarded-for': '127.0.0.1',
            'cf-connecting-ip': '10.0.0.1',
          },
        },
      ],
    }),
    'EdgeFetch/2.7 (+https://github.com/bartrumb/edgefetch)',
    'edgefetch.example.com',
    {
      bypassAllowlist: ['shop.example.com'],
      fetchFn: async (_input, init) => {
        sentHeaders = new Headers(init?.headers);
        return new Response('{"products":[]}', {
          status: 200,
          headers: { 'content-type': 'application/json' },
        });
      },
    },
  );
  assert.equal(ovResp.status, 200);
  assert.equal(sentHeaders?.get('x-publishable-api-key'), 'pk_safe_12345');
  assert.equal(sentHeaders?.get('authorization'), null);
  assert.equal(sentHeaders?.get('cookie'), null);
  assert.equal(sentHeaders?.get('x-forwarded-for'), null);
  assert.equal(sentHeaders?.get('cf-connecting-ip'), null);

  // Verify DEL (0x7f) and control chars (<= 0x1f) are rejected on accept, acceptLanguage, ifNoneMatch, ifModifiedSince, contentType, and headers[]
  let sanitizedHeaders: Headers | undefined;
  const ctrlResp = await cloudflareOverflowFetch(
    JSON.stringify({
      options: { includeBody: true, respectRobots: false },
      requests: [
        {
          id: 'h-ctrl',
          url: 'https://shop.example.com/graphql',
          kind: 'json',
          method: 'POST',
          requestBody: '{}',
          accept: 'application/json\x7fX-Del:1',
          acceptLanguage: 'en-US\x7fX-Bad:1',
          ifNoneMatch: '"abc"\x7f',
          ifModifiedSince: 'Wed, 21 Oct 2015 07:28:00 GMT\x1b',
          contentType: 'application/json\x7f',
          headers: {
            Accept: 'text/plain\x7f',
            'Accept-Language': 'fr-FR\x07',
          },
        },
      ],
    }),
    'EdgeFetch/2.7 (+https://github.com/bartrumb/edgefetch)',
    'edgefetch.example.com',
    {
      bypassAllowlist: ['shop.example.com'],
      fetchFn: async (_input, init) => {
        sanitizedHeaders = new Headers(init?.headers);
        return new Response('{"data":{}}', {
          status: 200,
          headers: { 'content-type': 'application/json' },
        });
      },
    },
  );
  assert.equal(ctrlResp.status, 200);
  assert.equal(sanitizedHeaders?.get('accept'), 'application/json');
  assert.equal(sanitizedHeaders?.get('accept-language'), null);
  assert.equal(sanitizedHeaders?.get('if-none-match'), null);
  assert.equal(sanitizedHeaders?.get('if-modified-since'), null);
  assert.equal(sanitizedHeaders?.get('content-type'), 'application/json');
});

test('Wave 2B M2A-1: all 10 commerce adapters fail closed on 404, /error redirect, 503 maintenance, and empty SPA shell', async () => {
  resetIsolateBudgetForTests();
  for (const id of WAVE2B_COMMERCE_IDS) {
    const raw = readFileSync(resolveAdapterFixturePath(id), 'utf8');
    const fx = JSON.parse(raw) as {
      adapterId: string;
      inputUrl: string;
      expectedFetchUrl?: string;
      allowPageKeyTwins?: boolean;
      negativeCases: Array<{ name: string; status?: number; finalUrl?: string; payload: string }>;
    };
    assert.equal(fx.adapterId, id);
    assert.ok(Array.isArray(fx.negativeCases) && fx.negativeCases.length >= 4, `${id} missing 4 negativeCases`);

    for (const nc of fx.negativeCases) {
      const ncStatus = nc.status ?? 200;
      const ncFinal = nc.finalUrl || fx.expectedFetchUrl || fx.inputUrl;
      const res = await executeScrapeCall({
        payload: {
          url: fx.inputUrl,
          allowPageKeyTwins: Boolean(fx.allowPageKeyTwins),
          discoverLlmsTxt: false,
        },
        env: {},
        executeHubFetch: async (_target, reqBodyStr) => {
          const parsedReq = JSON.parse(reqBodyStr) as {
            url?: string;
            requests?: Array<{ id?: string; url?: string }>;
          };
          const firstReq = parsedReq.requests?.[0];
          const fetchedUrl = firstReq?.url || parsedReq.url || fx.inputUrl;
          const reqId = firstReq?.id || 'r1';
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [
                {
                  id: reqId,
                  url: fetchedUrl,
                  finalUrl: ncFinal,
                  status: ncStatus,
                  outcome: ncStatus >= 400 ? 'http_error' : 'ok',
                  contentType: 'text/html',
                  body: nc.payload,
                },
              ],
            }),
          };
        },
      });
      if (ncStatus >= 400) {
        assert.equal(res.status, 422, `[${id}] negativeCase "${nc.name}" expected 422, got ${res.status}`);
      } else {
        assert.equal(res.status, 200);
        const body = res.body as { contentState?: string; extractedBy?: string; extractorId?: string };
        assert.notEqual(body.contentState, 'active', `[${id}] negativeCase "${nc.name}" must not be active`);
        assert.notEqual(body.extractedBy, id, `[${id}] negativeCase "${nc.name}" must not claim extractedBy=${id}`);
        assert.notEqual(body.extractorId, id, `[${id}] negativeCase "${nc.name}" must not claim extractorId=${id}`);
      }
    }
  }
});

test('Wave 2B sweep: spree-solidus Next.js product keeps adapter output; SSR-hydration never replaces structured records', async () => {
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
