import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import test from 'node:test';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { discoverPlatformCompanionTwin, scrubTwinUrlSecrets } from '../src/extractors/twin-companions';
import { executeScrapeCall, isTrustedTwinRedirectUrl } from '../src/scrape';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2B_SRL_IDS = [
  'constructor-io',
  'bloomreach-discovery',
  'klevu',
  'coveo',
  'small-search',
  'okendo',
  'judge-me',
  'stamped-loox-junip',
  'trustpilot',
  'dealer-locator-pack',
  'google-my-maps-kml',
];

const PAGE_KEY_SRL_IDS = new Set([
  'constructor-io',
  'bloomreach-discovery',
  'klevu',
  'coveo',
  'small-search',
  'dealer-locator-pack',
]);

test('Wave 2B M2A-2: All 11 search, review & locator adapter IDs registered in manifests and telemetry allowlists', () => {
  const registered = new Set(DECLARATIVE_SITE_ADAPTERS.map((a) => a.id));
  for (const id of WAVE2B_SRL_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2B M2A-2 manifest: ${id}`);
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
  }
});

test('Wave 2B M2A-2: On-site search (#18-22) & dealer-locator-pack (#34) page-key gate, Rule 7 cross-domain blocks, Klevu POST & secret scrubbing', async () => {
  resetIsolateBudgetForTests();

  const pageKeyUrls: Record<string, string> = {
    'constructor-io': 'https://ac.cnstrc.com/search/shirt?key=secret_cio_key&num_results_per_page=10',
    'bloomreach-discovery': 'https://core.dxpapi.com/api/v1/core/?account_id=6276&auth_key=secret_br_key&q=shoes&fl=pid,title,price,url',
    klevu: 'https://eucs15v2.ksearchnet.com/cs/v2/search',
    coveo: 'https://platform.cloud.coveo.com/rest/search/v2?organizationId=org1&access_token=secret_cov_tok&q=coveo',
    'small-search': 'https://searchserverapi1.com/getresults?apiKey=secret_sa_key&q=brew&output=json',
    'dealer-locator-pack': 'https://ws.bullseyelocations.com/RestSearch.svc/DoSearch2?ClientId=1001&ApiKey=secret_be_key',
  };

  for (const id of PAGE_KEY_SRL_IDS) {
    const u = pageKeyUrls[id]!;
    assert.equal(resolveSiteExtractorTwin(u, { allowPageKeyTwins: false }), null, `${id} must stay OFF when allowPageKeyTwins=false`);
    const resolvedDefault = resolveSiteExtractorTwin(u);
    assert.ok(resolvedDefault, `${id} should resolve by default when opts omitted`);
    assert.equal(resolvedDefault.id, id);
    const resolved = resolveSiteExtractorTwin(u, { allowPageKeyTwins: true });
    assert.ok(resolved, `${id} should resolve when allowPageKeyTwins=true`);
    assert.equal(resolved.id, id);

    // Cross-domain companion discovery from a third-party storefront MUST always return matched=false (Rule 7)
    const crossHtml = `<!doctype html><html><head><script id="page-key-config" type="application/json">${JSON.stringify({ provider: id, apiKey: 'k1', endpoint: u })}</script></head><body></body></html>`;
    assert.equal(
      discoverPlatformCompanionTwin({ rawHtml: crossHtml, pageUrl: 'https://merchant.example.com/search', allowPageKeyTwins: true }).matched,
      false,
      `Rule 7 violation: ${id} emitted cross-origin companion twin`,
    );
  }

  // Klevu POST twin + secret scrubbing on Constructor.io
  let sawKlevuMethod: string | undefined;
  let sawKlevuBody: string | undefined;
  const klevuRes = await executeScrapeCall({
    payload: { url: 'https://eucs15v2.ksearchnet.com/cs/v2/search', allowPageKeyTwins: true, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string; method?: string; requestBody?: string }> }).requests[0]!;
      sawKlevuMethod = req.method;
      sawKlevuBody = req.requestBody;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({
              meta: { responseCode: 200 },
              queryResults: [{
                id: 'productList',
                meta: { totalResultsFound: 1, searchedTerm: 'bag' },
                records: [{ id: 'KV-1', sku: 'BAG-1', salePrice: '45.00', currency: 'USD', url: 'https://shopify-demo.klevu.com/products/canvas-duffel-bag' }],
              }],
            }),
          }],
        }),
      };
    },
  });
  assert.equal(klevuRes.status, 200);
  assert.equal(sawKlevuMethod, 'POST');
  assert.ok(sawKlevuBody && sawKlevuBody.includes('recordQueries'));
  assert.ok(String(klevuRes.body.markdown).includes('canvas duffel bag'));
  assert.ok(String(klevuRes.body.markdown).includes('USD 45.00'));

  const cioScrape = await executeScrapeCall({
    payload: { url: pageKeyUrls['constructor-io']!, allowPageKeyTwins: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({
              request: { term: 'shirt' },
              response: { total_num_results: 1, results: [{ value: 'Linen Camp Shirt', data: { id: 'S-1', price: 54 } }] },
            }),
          }],
        }),
      };
    },
  });
  assert.equal(cioScrape.status, 200);
  const altMd = String((cioScrape.body.metadata as { alternateMarkdownUrl?: string } | undefined)?.alternateMarkdownUrl ?? '');
  assert.equal(altMd.includes('secret_cio_key'), false, 'key query param must be scrubbed from alternateMarkdownUrl');

  const scrubbedW2gi = scrubTwinUrlSecrets('https://hosted.where2getit.com/demo/responsive/ajax?appkey=secret-w2gi-guid&x-key=secret-xk&q=bike');
  assert.equal(scrubbedW2gi.includes('secret-w2gi-guid'), false);
  assert.equal(scrubbedW2gi.includes('secret-xk'), false);
  assert.ok(scrubbedW2gi.includes('q=bike'));

  // Regression: Judge.me api_token must be scrubbed by scrubTwinUrlSecrets and executeScrapeCall alternateMarkdownUrl
  const scrubbedJdm = scrubTwinUrlSecrets('https://api.judge.me/api/v1/widgets/product_review?shop_domain=x.myshopify.com&api_token=JDM_SECRET_999&external_id=123');
  assert.equal(scrubbedJdm.includes('JDM_SECRET_999'), false);
  assert.equal(scrubbedJdm.includes('api_token'), false);
  assert.ok(scrubbedJdm.includes('shop_domain=x.myshopify.com'));

  const jdmScrape = await executeScrapeCall({
    payload: { url: 'https://api.judge.me/api/v1/widgets/product_review?shop_domain=x.myshopify.com&api_token=JDM_SECRET_999&external_id=123', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({ product: { title: 'Widget Pro', average_rating: 4.7, review_count: 12 }, reviews: [{ id: 1, rating: 5, title: 'Great', body: 'Works nicely.', reviewer_name: 'Lee' }] }),
          }],
        }),
      };
    },
  });
  assert.equal(jdmScrape.status, 200);
  const jdmAltMd = String((jdmScrape.body.metadata as { alternateMarkdownUrl?: string } | undefined)?.alternateMarkdownUrl ?? '');
  assert.equal(jdmAltMd.includes('JDM_SECRET_999'), false, 'api_token must be scrubbed from alternateMarkdownUrl');
});

test('Wave 2B M2A-2: Trustpilot robots.txt disallow vs respectRobots=false extraction, and Google My Maps KML /maps/d/ strictness & maxChars budget', async () => {
  resetIsolateBudgetForTests();

  // 1. Trustpilot respects robots.txt Disallow: / when respectRobots is true
  const tpBlocked = await executeScrapeCall({
    payload: { url: 'https://www.trustpilot.com/review/shopify.com', respectRobots: true, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, status: 0, outcome: 'robots_disallow', problem: 'Disallowed by robots.txt' }],
        }),
      };
    },
  });
  assert.equal(tpBlocked.status, 422);
  assert.equal(tpBlocked.body.outcome, 'robots_disallow');

  // Trustpilot extracts cleanly when respectRobots=false (or offline fixture)
  const tpHtml = JSON.parse(readFileSync(resolve('test', 'fixtures', 'adapters', 'trustpilot.json'), 'utf8')).mockPayload as string;
  const tpAllowed = await executeScrapeCall({
    payload: { url: 'https://www.trustpilot.com/review/shopify.com', respectRobots: false, formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'text/html', body: tpHtml }],
        }),
      };
    },
  });
  assert.equal(tpAllowed.status, 200);
  assert.equal(tpAllowed.body.extractorId, 'trustpilot');
  assert.ok(String(tpAllowed.body.markdown).includes('Reliable storefront hosting'));

  // 2. Google My Maps KML: general google.com URLs MUST NOT match; /maps/d/ matches & respects maxChars
  assert.equal(resolveSiteExtractorTwin('https://www.google.com/search?q=coffee'), null);
  assert.equal(resolveSiteExtractorTwin('https://www.google.com/maps/place/Boulder,+CO'), null);
  assert.equal(resolveSiteExtractorTwin('https://www.google.com/maps/d/viewer?mid=short'), null);

  const kmlTwin = resolveSiteExtractorTwin('https://www.google.com/maps/d/u/0/viewer?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E');
  assert.ok(kmlTwin);
  assert.equal(kmlTwin.id, 'google-my-maps-kml');
  assert.equal(kmlTwin.fetchUrl, 'https://www.google.com/maps/d/kml?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E&forcekml=1');
  assert.equal(kmlTwin.kind, 'text');
  assert.equal(kmlTwin.accept, 'application/xml');

  // Redirect to accounts.google.com MUST be rejected
  assert.equal(
    isTrustedTwinRedirectUrl('google-my-maps-kml', kmlTwin.fetchUrl, { finalUrl: 'https://accounts.google.com/ServiceLogin' }),
    false,
  );
  // Same-host redirect from /maps/d/u/0/kml -> /maps/d/kml is trusted
  assert.equal(
    isTrustedTwinRedirectUrl('google-my-maps-kml', kmlTwin.fetchUrl, { finalUrl: 'https://www.google.com/maps/d/kml?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E&forcekml=1' }),
    true,
  );

  // KML maxChars budget keeps records[] + markdown within budget
  const manyPlacemarks = Array.from({ length: 30 }, (_, i) =>
    `<Placemark><name>Hydrant ${i + 1}</name><description><![CDATA[Type 80 hydrant #${i + 1}]]></description><Point><coordinates>15.434675,53.152478,0</coordinates></Point></Placemark>`,
  ).join('');
  const kmlRes = await executeScrapeCall({
    payload: {
      url: 'https://www.google.com/maps/d/viewer?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E',
      formats: ['markdown', 'records'],
      maxChars: 900,
      discoverLlmsTxt: false,
    },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'text/xml; charset=utf-8',
            body: `<?xml version="1.0" encoding="UTF-8"?><kml><Document><name>Hydranty</name>${manyPlacemarks}</Document></kml>`,
          }],
        }),
      };
    },
  });
  assert.equal(kmlRes.status, 200);
  const kmlRecs = (kmlRes.body.records as Array<Record<string, unknown>>) ?? [];
  assert.ok(kmlRecs.length > 0 && kmlRecs.length < 25, `Expected maxChars=900 to bound records (<25), got ${kmlRecs.length}`);
  assert.equal(kmlRes.body.truncated, true);
  assert.ok(String(kmlRes.body.markdown).length + JSON.stringify(kmlRecs).length <= 900);

  // 3. Regression: /maps/d/u/0/edit matches google-my-maps-kml
  const kmlEditTwin = resolveSiteExtractorTwin('https://www.google.com/maps/d/u/0/edit?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E');
  assert.ok(kmlEditTwin);
  assert.equal(kmlEditTwin.id, 'google-my-maps-kml');
  assert.equal(kmlEditTwin.fetchUrl, 'https://www.google.com/maps/d/kml?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E&forcekml=1');

  // 4. Regression: KML with <html>...</html> inside <description><![CDATA[...]]></description> parses normally
  const kmlCdataRes = await executeScrapeCall({
    payload: { url: 'https://www.google.com/maps/d/viewer?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'text/xml; charset=utf-8',
            body: '<kml><Document><name>Map With HTML Description</name><Placemark><name>Marker One</name><description><![CDATA[<html><body><p>Store info here</p></body></html>]]></description><Point><coordinates>-105.27,40.015,0</coordinates></Point></Placemark></Document></kml>',
          }],
        }),
      };
    },
  });
  assert.equal(kmlCdataRes.status, 200);
  assert.equal(kmlCdataRes.body.extractorId, 'google-my-maps-kml');
  assert.equal((kmlCdataRes.body.records as Array<Record<string, unknown>>).length, 1);

  // 5. Regression: 25 valid + 5 empty <Placemark></Placemark> tags reports total=25, returned=25, truncated=undefined
  const mixedPlacemarks = Array.from({ length: 25 }, (_, i) =>
    `<Placemark><name>Spot ${i + 1}</name><Point><coordinates>-105.27,40.015,0</coordinates></Point></Placemark>`,
  ).join('') + '<Placemark></Placemark>'.repeat(5);
  const kmlMixedRes = await executeScrapeCall({
    payload: { url: 'https://www.google.com/maps/d/viewer?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'text/xml; charset=utf-8',
            body: `<?xml version="1.0" encoding="UTF-8"?><kml><Document><name>Mixed Map</name>${mixedPlacemarks}</Document></kml>`,
          }],
        }),
      };
    },
  });
  assert.equal(kmlMixedRes.status, 200);
  assert.equal(kmlMixedRes.body.extractorId, 'google-my-maps-kml');
  assert.equal(kmlMixedRes.body.total, 25);
  assert.equal(kmlMixedRes.body.returned, 25);
  assert.equal(kmlMixedRes.body.truncated, undefined);

  // 6. Regression: Junip display_settings?include=store extracts cleanly and rejects empty display_settings
  const junipDsRes = await executeScrapeCall({
    payload: { url: 'https://api.juniphq.com/v1/display_settings?include=store', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({
              display_settings: [{
                id: 3614,
                store_id: 3614,
                review_feed_layout: 'list',
                review_sort_order: 'mostRecent',
                review_page_size: 5,
                store: {
                  id: 3614,
                  key: 'JwMWuW8ruvr7WG8CANjadQj6',
                  name: 'Manduka',
                  primary_locale: 'en',
                  rating_average: 4.5497,
                  rating_count: 171,
                  recommended_percentage: 88.888,
                  recommended_count: 152,
                  slug: 'manduka',
                  url: 'www.manduka.com',
                },
              }],
            }),
          }],
        }),
      };
    },
  });
  assert.equal(junipDsRes.status, 200);
  assert.equal(junipDsRes.body.extractorId, 'stamped-loox-junip');
  assert.equal((junipDsRes.body.metadata as { title?: string } | undefined)?.title, 'Manduka');
  assert.equal((junipDsRes.body.records as Array<Record<string, unknown>>).length, 1);
  assert.ok(String(junipDsRes.body.markdown).includes('4.55'));
  assert.equal(String(junipDsRes.body.markdown).includes('JwMWuW8ruvr7WG8CANjadQj6'), false);

  const junipEmptyRes = await executeScrapeCall({
    payload: { url: 'https://api.juniphq.com/v1/display_settings?include=store', discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON.stringify({ display_settings: [] }),
          }],
        }),
      };
    },
  });
  assert.equal(junipEmptyRes.status, 200);
  assert.notEqual(junipEmptyRes.body.extractorId, 'stamped-loox-junip');

  // 7. Regression: Trustpilot pageProps.notFound=true and isError=true MUST NOT extract as trustpilot
  for (const flagKey of ['notFound', 'isError'] as const) {
    const tpFlagHtml = `<!doctype html><html><head><title>404 Not Found</title></head><body><h1>404 Not Found</h1><script id="__NEXT_DATA__" type="application/json">${JSON.stringify({ props: { pageProps: { [flagKey]: true, businessUnit: { displayName: 'Ghost', trustScore: 4.0 } } } })}</script></body></html>`;
    const tpFlagRes = await executeScrapeCall({
      payload: { url: 'https://www.trustpilot.com/review/ghost.example.com', respectRobots: false, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'text/html', body: tpFlagHtml }],
          }),
        };
      },
    });
    assert.equal(tpFlagRes.status, 200);
    assert.notEqual(tpFlagRes.body.extractorId, 'trustpilot');
    assert.equal(String(tpFlagRes.body.markdown ?? '').includes('Ghost'), false);
    assert.notEqual(tpFlagRes.body.contentState, 'active');
  }
});

test('Wave 2B M2A-2: Merchant HTML non-preemption & all 11 adapters fail closed on 44/44 negative cases', async () => {
  resetIsolateBudgetForTests();

  // Shopify storefront carrying search/reviews/locator markers must still extract as "shopify"
  const shopifyHtml = `<!doctype html><html><head><title>Trail Pack</title>
    <script>window.Shopify = {shop: "trail.myshopify.com"};</script>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trail Pack 25L","sku":"TP-25","offers":{"@type":"Offer","price":"145.00","priceCurrency":"USD"}}</script>
    <script src="https://cdn.judge.me/widget.js"></script>
    <script src="https://ac.cnstrc.com/js/client.js"></script>
  </head><body><h1>Trail Pack 25L</h1></body></html>`;
  const shopifyRes = await executeScrapeCall({
    payload: { url: 'https://trail.example.com/products/trail-pack', formats: ['markdown', 'records'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'text/html', body: shopifyHtml }],
        }),
      };
    },
  });
  assert.equal(shopifyRes.status, 200);
  assert.equal(shopifyRes.body.extractorId, 'shopify');

  const fixturesDir = resolve('test', 'fixtures', 'adapters');
  for (const id of WAVE2B_SRL_IDS) {
    const raw = readFileSync(join(fixturesDir, `${id}.json`), 'utf8');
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
          respectRobots: false,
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
