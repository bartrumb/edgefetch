import assert from 'node:assert/strict';
import test from 'node:test';
import { KNOWN_TELEMETRY_ADAPTER_IDS } from '../src/dev-telemetry';
import { DECLARATIVE_SITE_ADAPTERS } from '../src/extractors/declarative';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { discoverPlatformCompanionTwin, scrubTwinUrlSecrets } from '../src/extractors/twin-companions';
import { executeScrapeCall } from '../src/scrape';
import { executeExtractCall } from '../src/search-index';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';

const WAVE2A_IDS = [
  'vtex',
  'sap-commerce-occ',
  'oracle-commerce',
  'hcl-websphere-commerce',
  'lightspeed-ecom',
  'algolia',
  'searchspring',
  'bazaarvoice',
  'powerreviews',
  'yotpo',
  'stockist',
  'storemapper',
  'storerocket',
  'yext-locator',
  'smartetailing',
  'khoros-lithium',
  'atlassian-statuspage',
  'aem',
  'arc-xp',
  'townnews-blox',
];

const PAGE_KEY_IDS = new Set(['algolia', 'bazaarvoice', 'powerreviews', 'yext-locator']);

test('Wave 2A M1B: All 20 platform multiplier adapter IDs registered in manifests and KNOWN_TELEMETRY_ADAPTER_IDS', () => {
  const registered = new Set(DECLARATIVE_SITE_ADAPTERS.map((a) => a.id));
  for (const id of WAVE2A_IDS) {
    assert.ok(registered.has(id), `Missing Wave 2A declarative manifest: ${id}`);
    assert.ok(KNOWN_TELEMETRY_ADAPTER_IDS.has(id), `Missing telemetry allowlist ID: ${id}`);
  }
});

test('Wave 2A M1B: page-key opt-in gate (OFF=0 twin calls + HTML/JSON-LD fallback; ON=twin upgrade + secret scrubbing + robots.txt fallback)', async () => {
  resetIsolateBudgetForTests();

  const cases = [
    {
      id: 'algolia',
      pageUrl: 'https://shop-alg.example.com/search?q=gravel+tires',
      twinHost: 'algdemo16-dsn.algolia.net',
      twinUrl: 'https://algdemo16-dsn.algolia.net/1/indexes/products/query?x-algolia-application-id=ALGDEMO16&x-algolia-api-key=secret_alg_key_16',
      secret: 'secret_alg_key_16',
      html: `<!doctype html><html><head><title>Search: gravel tires</title>
        <script id="page-key-config" type="application/json">{"provider":"algolia","appId":"ALGDEMO16","apiKey":"secret_alg_key_16","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query"}</script>
        <script type="application/ld+json">{"@context":"https://schema.org","@type":"SearchResultsPage","name":"Gravel Tires Fallback"}</script>
      </head><body><main><h1>Gravel Tires Fallback</h1><p>Fallback search hit Pathfinder Pro.</p></main></body></html>`,
      twinBody: JSON.stringify({
        query: 'gravel tires',
        nbHits: 1,
        hits: [{ objectID: 'ALG-1601', title: 'Pathfinder Pro 700x42', sku: 'ALG-1601', price: 55 }],
      }),
      expectFallback: 'Gravel Tires Fallback',
      expectTwin: 'ALG-1601',
    },
    {
      id: 'bazaarvoice',
      pageUrl: 'https://shop-bv.example.com/p/cooler',
      twinHost: 'api.bazaarvoice.com',
      twinUrl: 'https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=bv_secret_pass_23&Filter=ProductId:BV-2301',
      secret: 'bv_secret_pass_23',
      html: `<!doctype html><html><head><title>Cooler Reviews</title>
        <script id="page-key-config" type="application/json">{"provider":"bazaarvoice","appId":"BV-2301","apiKey":"bv_secret_pass_23","endpoint":"https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=bv_secret_pass_23&Filter=ProductId:BV-2301"}</script>
        <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Expedition Cooler 45QT","aggregateRating":{"@type":"AggregateRating","ratingValue":"4.9","reviewCount":"1"}}</script>
      </head><body><main><h1>Expedition Cooler 45QT</h1><p>Held ice five days.</p></main></body></html>`,
      twinBody: JSON.stringify({
        TotalResults: 1,
        Includes: { Products: { 'BV-2301': { Name: 'Expedition Cooler 45QT', ReviewStatistics: { AverageOverallRating: 4.9 } } } },
        Results: [{ Id: 'r1', Title: 'Awesome', ReviewText: 'BV_TWIN_REVIEW_TEXT', Rating: 5, UserNickname: 'Maya' }],
      }),
      expectFallback: 'Expedition Cooler 45QT',
      expectTwin: 'BV_TWIN_REVIEW_TEXT',
    },
    {
      id: 'powerreviews',
      pageUrl: 'https://shop-pr.example.com/p/poles',
      twinHost: 'readservices-b2c.powerreviews.com',
      twinUrl: 'https://readservices-b2c.powerreviews.com/m/2424/l/en_US/product/PR-2401/reviews?apikey=pr_secret_24',
      secret: 'pr_secret_24',
      html: `<!doctype html><html><head><title>Trekking Poles</title>
        <script id="page-key-config" type="application/json">{"provider":"powerreviews","appId":"2424","pageId":"PR-2401","apiKey":"pr_secret_24","endpoint":"https://readservices-b2c.powerreviews.com/m/2424/l/en_US/product/PR-2401/reviews?apikey=pr_secret_24"}</script>
      </head><body><main><h1>Carbon Lock Poles</h1><p>Fallback HTML review text.</p></main></body></html>`,
      twinBody: JSON.stringify({
        productName: 'Carbon Lock Poles',
        results: [{ rollup: { average_rating: 4.8, review_count: 2 }, reviews: [{ ugc_id: 'u1', details: { headline: 'PR_TWIN_HEADLINE', comments: 'Zero rattle', nickname: 'Devon' }, metrics: { rating: 5 } }] }],
      }),
      expectFallback: 'Carbon Lock Poles',
      expectTwin: 'PR_TWIN_HEADLINE',
    },
    {
      id: 'yext-locator',
      pageUrl: 'https://shop-yext.example.com/locations',
      twinHost: 'liveapi.yext.com',
      twinUrl: 'https://liveapi.yext.com/v2/accounts/me/entities?api_key=yext_secret_33&v=20261101',
      secret: 'yext_secret_33',
      html: `<!doctype html><html><head><title>Store Locator</title>
        <script id="page-key-config" type="application/json">{"provider":"yext-locator","apiKey":"yext_secret_33","endpoint":"https://liveapi.yext.com/v2/accounts/me/entities?api_key=yext_secret_33&v=20261101"}</script>
      </head><body><main><h1>Denver Store</h1><p>Fallback HTML locator.</p></main></body></html>`,
      twinBody: JSON.stringify({
        response: { count: 1, entities: [{ meta: { id: 'y1' }, name: 'YEXT_TWIN_STORE', address: { line1: '1600 Blake', city: 'Denver', region: 'CO', postalCode: '80202' } }] },
      }),
      expectFallback: 'Denver Store',
      expectTwin: 'YEXT_TWIN_STORE',
    },
  ];

  for (const c of cases) {
    const sameOriginPageUrl = `https://${c.twinHost}/store-page`;

    // Direct discovery check: third-party storefronts MUST return matched=false even with allowPageKeyTwins=true (Rule 7)
    assert.equal(discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: c.pageUrl, allowPageKeyTwins: false }).matched, false);
    assert.equal(
      discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: c.pageUrl, allowPageKeyTwins: true }).matched,
      false,
      `${c.id} must not emit cross-domain companion egress from ${c.pageUrl}`,
    );

    // Same-origin page-key gate check (omitted defaults ON, explicit false opts out)
    assert.equal(discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: sameOriginPageUrl, allowPageKeyTwins: false }).matched, false);
    assert.equal(discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: sameOriginPageUrl }).adapterId, c.id);
    assert.equal(discoverPlatformCompanionTwin({ rawHtml: c.html, pageUrl: sameOriginPageUrl, allowPageKeyTwins: true }).adapterId, c.id);

    // 1. Explicit allowPageKeyTwins=false opt-out: 0 requests to twinHost, clean HTML fallback
    let twinCallsOff = 0;
    const offRes = await executeScrapeCall({
      payload: { url: sameOriginPageUrl, allowPageKeyTwins: false, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        for (const r of parsed.requests) {
          if (r.url === c.twinUrl) twinCallsOff++;
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: parsed.requests[0]!.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(offRes.status, 200);
    assert.equal(twinCallsOff, 0, `${c.id} MUST NOT call twin when allowPageKeyTwins is OFF`);
    assert.ok(String(offRes.body.markdown).includes(c.expectFallback));

    // 1a. Env-level EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false" / "0" opt-out: 0 requests to twinHost, clean HTML fallback
    for (const envVal of ['false', '0']) {
      let twinCallsEnvOff = 0;
      const envOffRes = await executeScrapeCall({
        payload: { url: sameOriginPageUrl, discoverLlmsTxt: false },
        env: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: envVal },
        executeHubFetch: async (_t, bodyJson) => {
          const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
          for (const r of parsed.requests) {
            if (r.url === c.twinUrl) twinCallsEnvOff++;
          }
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [{ id: parsed.requests[0]!.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
            }),
          };
        },
      });
      assert.equal(envOffRes.status, 200);
      assert.equal(twinCallsEnvOff, 0, `${c.id} MUST NOT call twin when EDGEFETCH_ALLOW_PAGE_KEY_TWINS=${envVal}`);
      assert.ok(String(envOffRes.body.markdown).includes(c.expectFallback));
    }

    // 1b. Cross-domain storefront with allowPageKeyTwins=true MUST ALSO make 0 requests to c.twinHost
    let crossCalls = 0;
    const crossRes = await executeScrapeCall({
      payload: { url: c.pageUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        for (const r of parsed.requests) {
          if (new URL(r.url).hostname === c.twinHost) crossCalls++;
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: parsed.requests[0]!.id, url: c.pageUrl, finalUrl: c.pageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(crossRes.status, 200);
    assert.equal(crossCalls, 0, `${c.id} MUST NOT call cross-domain twin from storefront`);
    assert.ok(String(crossRes.body.markdown).includes(c.expectFallback));

    // 2. Same-origin default ON (omitted allowPageKeyTwins): calls twin, formats twin payload, scrubs query secret
    let twinCallsDefaultOn = 0;
    const defaultOnRes = await executeScrapeCall({
      payload: { url: sameOriginPageUrl, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        const req = parsed.requests[0]!;
        if (req.url === c.twinUrl || req.url.includes(c.secret)) {
          twinCallsDefaultOn++;
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'application/json', body: c.twinBody }],
            }),
          };
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(defaultOnRes.status, 200);
    assert.equal(twinCallsDefaultOn, 1, `${c.id} expected 1 same-origin twin call by default when allowPageKeyTwins is omitted`);
    assert.equal(defaultOnRes.body.extractorId, c.id);
    assert.ok(String(defaultOnRes.body.markdown).includes(c.expectTwin));
    assert.equal(JSON.stringify(defaultOnRes.body).includes(c.secret), false, `${c.id} secret leaked on default ON!`);

    // 2b. Same-origin explicit opt-in ON: calls twin, formats twin payload, scrubs query secret from metadata/alternateMarkdownUrl
    let twinCallsOn = 0;
    const onRes = await executeScrapeCall({
      payload: { url: sameOriginPageUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        const req = parsed.requests[0]!;
        if (req.url === c.twinUrl || req.url.includes(c.secret)) {
          twinCallsOn++;
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'application/json', body: c.twinBody }],
            }),
          };
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(onRes.status, 200);
    assert.equal(twinCallsOn, 1, `${c.id} expected 1 same-origin twin call when allowPageKeyTwins=true`);
    assert.equal(onRes.body.extractorId, c.id);
    assert.ok(String(onRes.body.markdown).includes(c.expectTwin));
    const rawOut = JSON.stringify(onRes.body);
    assert.equal(rawOut.includes(c.secret), false, `${c.id} secret leaked in response metadata/alternateMarkdownUrl!`);

    // 3. robots.txt disallow on same-origin twin endpoint -> clean HTML fallback
    const robDisallowed = await executeScrapeCall({
      payload: { url: sameOriginPageUrl, allowPageKeyTwins: true, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const parsed = JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> };
        const req = parsed.requests[0]!;
        if (req.url === c.twinUrl || req.url.includes(c.secret)) {
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [{ id: req.id, url: req.url, status: 0, outcome: 'robots_disallow', problem: 'Disallowed by robots.txt' }],
            }),
          };
        }
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: sameOriginPageUrl, finalUrl: sameOriginPageUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: c.html }],
          }),
        };
      },
    });
    assert.equal(robDisallowed.status, 200);
    assert.ok(String(robDisallowed.body.markdown).includes(c.expectFallback));
  }

  // Verify pre-fetch page-key gating on all 4 page-key adapters via resolveSiteExtractorTwin on canonical API URLs
  const canonicalPageKeyUrls: Record<string, string> = {
    algolia: 'https://latency-dsn.algolia.net/1/indexes/instant_search?query=apple',
    bazaarvoice: 'https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4',
    powerreviews: 'https://readservices-b2c.powerreviews.com/m/8162/l/en_US/product/177197/reviews',
    'yext-locator': 'https://liveapi.yext.com/v2/accounts/me/entities',
  };
  for (const id of PAGE_KEY_IDS) {
    const apiUrl = canonicalPageKeyUrls[id]!;
    assert.equal(resolveSiteExtractorTwin(apiUrl, { allowPageKeyTwins: false }), null);
    assert.ok(resolveSiteExtractorTwin(apiUrl), `${id} should resolve by default when opts omitted`);
    assert.ok(resolveSiteExtractorTwin(apiUrl, { allowPageKeyTwins: true }));
  }

  // Verify scrubTwinUrlSecrets removes all secret query params while keeping safe params
  const scrubbed = scrubTwinUrlSecrets('https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=sec123&Filter=ProductId:1');
  assert.equal(scrubbed.includes('sec123'), false);
  assert.ok(scrubbed.includes('apiversion=5.4'));
});

test('Wave 2A M1B: AEM .model.json -> .infinity.json fallback, HTML fallback on 404/non-AEM JSON & govinfo.gov non-collision', async () => {
  resetIsolateBudgetForTests();

  // 1. govinfo.gov /content/pkg/ non-collision
  const govTwin = resolveSiteExtractorTwin('https://www.govinfo.gov/app/details/CFR-2023-title16-vol2/CFR-2023-title16-vol2-part1500');
  assert.equal(govTwin?.id, 'us-cfr-govinfo');

  // 2. AEM .model.json 404 -> .infinity.json fallback succeeds
  const aemUrl = 'https://aem-brand.example.com/content/site/en/solutions.html';
  const aemInfRes = await executeScrapeCall({
    payload: { url: aemUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      if (req.url.endsWith('.model.json')) {
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({ results: [{ id: req.id, url: req.url, status: 404, outcome: 'http_error' }] }),
        };
      }
      if (req.url.endsWith('.infinity.json')) {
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
              body: JSON.stringify({ 'jcr:primaryType': 'cq:Page', 'jcr:content': { 'jcr:title': 'Infinity AEM Page', hero: { text: 'Loaded via .infinity.json fallback.' } } }),
            }],
          }),
        };
      }
      throw new Error(`Unexpected fallback fetch ${req.url}`);
    },
  });
  assert.equal(aemInfRes.status, 200);
  assert.equal(aemInfRes.body.extractorId, 'aem');
  assert.ok(String(aemInfRes.body.markdown).includes('Loaded via .infinity.json fallback.'));

  // 3. AEM both .model.json & .infinity.json 404 -> clean HTML fallback
  const aemHtmlFallback = await executeScrapeCall({
    payload: { url: aemUrl, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      if (req.url.endsWith('.model.json') || req.url.endsWith('.infinity.json')) {
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({ results: [{ id: req.id, url: req.url, status: 404, outcome: 'http_error' }] }),
        };
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: aemUrl,
            finalUrl: aemUrl,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html; charset=utf-8',
            body: '<!doctype html><html><head><link rel="stylesheet" href="/etc.clientlibs/site.css"/></head><body><main><h1>AEM HTML Fallback</h1><p>Content rendered in HTML.</p></main></body></html>',
          }],
        }),
      };
    },
  });
  assert.equal(aemHtmlFallback.status, 200);
  assert.ok(String(aemHtmlFallback.body.markdown).includes('AEM HTML Fallback'));
});

test('Wave 2A M1B: SmartEtailing HTML, custom-domain companions & /v2/extract integration', async () => {
  resetIsolateBudgetForTests();

  // 1. SmartEtailing pure HTML via executeScrapeCall
  const seUrl = 'https://ibd-shop.example.com/product/domane-sl6-1.htm';
  const seHtml = `<!doctype html><html><head><title>Trek Domane SL 6</title>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trek Domane SL 6","sku":"SE-419112","brand":{"@type":"Brand","name":"Trek"},"offers":{"@type":"Offer","price":"4699.99","priceCurrency":"USD"}}</script>
  </head><body><section class="seProductDetail"><div class="seDealerInfo">Metro Bike Works</div><table class="seSpecTable"><tr><th>Drivetrain</th><td>Shimano 105 Di2</td></tr></table></section></body></html>`;

  const seRes = await executeScrapeCall({
    payload: { url: seUrl, formats: ['markdown', 'product'], discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{ id: req.id, url: seUrl, finalUrl: seUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: seHtml }],
        }),
      };
    },
  });
  assert.equal(seRes.status, 200);
  assert.equal(seRes.body.extractorId, 'smartetailing');
  assert.ok(String(seRes.body.markdown).includes('Metro Bike Works'));
  assert.ok(String(seRes.body.markdown).includes('Shimano 105 Di2'));

  // 2. Custom-domain VTEX companion twin via /v2/extract (`executeExtractCall`)
  const vtexPageUrl = 'https://vtex-merchant.example.com/gravel-bike/p';
  const extRes = await executeExtractCall({
    payload: { urls: [vtexPageUrl], includeRawContent: true },
    env: {},
    executeHubFetch: async (_t, bodyJson) => {
      const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      if (req.url.includes('/api/catalog_system/pub/products/search')) {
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
              body: JSON.stringify([{ productId: '1001', productName: 'VTEX Gravel Pro', brand: 'AlpineWorks', items: [{ itemId: 'VT-1', sellers: [{ commertialOffer: { Price: 1999, AvailableQuantity: 3 } }] }] }]),
            }],
          }),
        };
      }
      return {
        status: 200,
        via: 'container',
        bodyText: JSON.stringify({
          results: [{
            id: req.id,
            url: vtexPageUrl,
            finalUrl: vtexPageUrl,
            status: 200,
            outcome: 'ok',
            contentType: 'text/html; charset=utf-8',
            body: '<!doctype html><html><body><script>__RUNTIME__={"productId":"1001","account":"vtexmerchant","workspace":"master"};</script><p>Thin shell</p></body></html>',
          }],
        }),
      };
    },
  });
  assert.equal(extRes.status, 200);
  const results = extRes.body.results as Array<{ rawContent?: string }>;
  assert.ok(results[0]?.rawContent?.includes('VTEX Gravel Pro'));
});

test('Wave 2A M1B Remediation: negative false-positive guards and platform_twins edge cases', async () => {
  resetIsolateBudgetForTests();

  const fpCases = [
    {
      name: 'hcl_wcs_html WC_NO_BEST_FIT_CHARS',
      url: 'https://devdocs.example.com/win32/wc',
      html: '<!doctype html><html><body><main><h1>Win32 WideCharToMultiByte Flags</h1><p>Use <code>WC_NO_BEST_FIT_CHARS</code> when converting legacy code pages.</p></main></body></html>',
      forbiddenExtractor: 'hcl-websphere-commerce',
      mustContain: 'WC_NO_BEST_FIT_CHARS',
    },
    {
      name: 'hcl_wcs_html WooCommerce WC_Cart',
      url: 'https://wpblog.example.com/wc-cart',
      html: '<!doctype html><html><body><main><h1>WooCommerce Hooks</h1><p>Customize <code>WC_Cart</code> filters carefully.</p></main></body></html>',
      forbiddenExtractor: 'hcl-websphere-commerce',
      mustContain: 'WC_Cart',
    },
    {
      name: 'statuspage_html blog mentioning statuspage.io',
      url: 'https://engblog.example.com/postmortem',
      html: '<!doctype html><html><body><main><h1>Incident Postmortem</h1><p>We migrated our public dashboard away from statuspage.io last quarter. Here is the full postmortem.</p></main></body></html>',
      forbiddenExtractor: 'atlassian-statuspage',
      mustContain: 'Here is the full postmortem.',
    },
    {
      name: 'khoros_html blog linking https://khoros.com',
      url: 'https://techblog.example.com/review',
      html: '<!doctype html><html><body><h1>Community Platforms Review</h1><p>We evaluated Discourse, Khoros, and Vanilla at https://khoros.com.</p><div class="entry-content"><p>Important 100-word analysis of moderation.</p></div></body></html>',
      forbiddenExtractor: 'khoros-lithium',
      mustContain: 'Important 100-word analysis of moderation.',
    },
    {
      name: 'smartetailing_html blog linking https://www.smartetailing.com',
      url: 'https://bikeblog.example.com/platforms',
      html: '<!doctype html><html><body><main><h1>Bike Shop Platforms</h1><p>Comparison of Shopify and <a href="https://www.smartetailing.com">SmartEtailing</a> for IBDs.</p><div class="post-body"><p>Detailed catalog feed comparison.</p></div></main></body></html>',
      forbiddenExtractor: 'smartetailing',
      mustContain: 'Detailed catalog feed comparison.',
    },
    {
      name: 'sap_occ_html prose mentioning Spartacus',
      url: 'https://history.example.com/p/spartacus',
      html: '<!doctype html><html><body><main><h1>Spartacus</h1><p>Led the Third Servile War against the Roman Republic.</p></main></body></html>',
      forbiddenExtractor: 'sap-commerce-occ',
      mustContain: 'Roman Republic',
    },
  ];

  for (const fc of fpCases) {
    const res = await executeScrapeCall({
      payload: { url: fc.url, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: fc.url, finalUrl: fc.url, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: fc.html }],
          }),
        };
      },
    });
    assert.equal(res.status, 200, fc.name);
    assert.notEqual(res.body.extractorId, fc.forbiddenExtractor, `${fc.name} misclassified extractorId`);
    assert.ok(String(res.body.markdown).includes(fc.mustContain), `${fc.name} wiped page prose`);
  }

  // Single-quoted id='page-key-config' (Rule 7: blocked cross-domain, allowed same-origin)
  const sqCross = discoverPlatformCompanionTwin({
    rawHtml: `<html><head><script id='page-key-config' type='application/json'>{"provider":"algolia","appId":"ALGDEMO16","apiKey":"sq_secret_1","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query"}</script></head></html>`,
    pageUrl: 'https://shop.example.com/search?q=bikes',
    allowPageKeyTwins: true,
  });
  assert.equal(sqCross.matched, false);
  const sqCand = discoverPlatformCompanionTwin({
    rawHtml: `<html><head><script id='page-key-config' type='application/json'>{"provider":"algolia","appId":"ALGDEMO16","apiKey":"sq_secret_1","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query"}</script></head></html>`,
    pageUrl: 'https://algdemo16-dsn.algolia.net/search?q=bikes',
    allowPageKeyTwins: true,
  });
  assert.equal(sqCand.matched, true);
  assert.equal(sqCand.adapterId, 'algolia');
  assert.ok(sqCand.fetchUrl?.includes('sq_secret_1'));

  // Lowercase Algolia appId (Rule 7: blocked cross-domain, allowed same-origin)
  const lcCross = discoverPlatformCompanionTwin({
    rawHtml: `<script>algoliasearch('latency', '6be0576ff61c053d5f9a3225e2a90f76');</script>`,
    pageUrl: 'https://shop.example.com/search?q=gravel',
    allowPageKeyTwins: true,
  });
  assert.equal(lcCross.matched, false);
  const lcCand = discoverPlatformCompanionTwin({
    rawHtml: `<script>algoliasearch('latency', '6be0576ff61c053d5f9a3225e2a90f76');</script>`,
    pageUrl: 'https://latency-dsn.algolia.net/search?q=gravel',
    allowPageKeyTwins: true,
  });
  assert.equal(lcCand.matched, true);
  assert.equal(lcCand.adapterId, 'algolia');
  assert.ok(lcCand.fetchUrl?.startsWith('https://latency-dsn.algolia.net/'));

  // Uppercase .HTML AEM URL
  const aemUpperCand = discoverPlatformCompanionTwin({
    rawHtml: `<html><head><link rel="stylesheet" href="/etc.clientlibs/site.css"/></head></html>`,
    pageUrl: 'https://brand.example.com/content/site/en/Page.HTML?q=1#top',
  });
  assert.equal(aemUpperCand.matched, true);
  assert.equal(aemUpperCand.adapterId, 'aem');
  assert.equal(aemUpperCand.fetchUrl, 'https://brand.example.com/content/site/en/Page.model.json');
  assert.equal(aemUpperCand.fallbackFetchUrl, 'https://brand.example.com/content/site/en/Page.infinity.json');

  // Non-VTEX __RUNTIME__ SPA must NOT match vtex companion discovery
  const nonVtexCand = discoverPlatformCompanionTwin({
    rawHtml: `<html><body><script>window.__RUNTIME__={"productId":"42","route":"docs"};</script></body></html>`,
    pageUrl: 'https://spa.example.com/docs/intro',
  });
  assert.equal(nonVtexCand.matched, false);
});

test('Wave 2A M1B R3: no preemption by widget *_html modes, FAQPage UniversalSchemaOrg hydration, and SmartEtailing /about prose preservation', async () => {
  resetIsolateBudgetForTests();

  const mockHtmlScrape = async (targetUrl: string, html: string) =>
    executeScrapeCall({
      payload: { url: targetUrl, formats: ['markdown', 'product'], discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async (_t, bodyJson) => {
        const req = (JSON.parse(bodyJson) as { requests: Array<{ id: string }> }).requests[0]!;
        return {
          status: 200,
          via: 'container',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: targetUrl, finalUrl: targetUrl, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: html }],
          }),
        };
      },
    });

  // 1. Shopify product page + Bazaarvoice script -> extractorId: "shopify" with records.length >= 1
  const shopifyBV = await mockHtmlScrape(
    'https://gear.example.com/products/gravel-tire',
    `<!doctype html><html><head><title>Gravel Tire 42mm</title>
      <script>window.Shopify = {shop: "gear.myshopify.com"};</script>
      <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Gravel Tire 42mm","sku":"GT-42","offers":{"@type":"Offer","price":"55.00","priceCurrency":"USD"}}</script>
      <script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script>
    </head><body><main><h1>Gravel Tire 42mm</h1><p>$55.00</p></main></body></html>`,
  );
  assert.equal(shopifyBV.status, 200);
  assert.equal(shopifyBV.body.extractorId, 'shopify');
  assert.ok(Array.isArray(shopifyBV.body.records) && shopifyBV.body.records.length >= 1);

  // 2. Shopify product page + AEM /etc.clientlibs/ -> extractorId: "shopify" with records.length >= 1
  const shopifyAEM = await mockHtmlScrape(
    'https://gear.example.com/products/gravel-tire',
    `<!doctype html><html><head><title>Gravel Tire 42mm</title>
      <link rel="stylesheet" href="/etc.clientlibs/site.css"/>
      <script>window.Shopify = {shop: "gear.myshopify.com"};</script>
      <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Gravel Tire 42mm","sku":"GT-42","offers":{"@type":"Offer","price":"55.00","priceCurrency":"USD"}}</script>
    </head><body><main><h1>Gravel Tire 42mm</h1><p>$55.00</p></main></body></html>`,
  );
  assert.equal(shopifyAEM.status, 200);
  assert.equal(shopifyAEM.body.extractorId, 'shopify');
  assert.ok(Array.isArray(shopifyAEM.body.records) && shopifyAEM.body.records.length >= 1);

  // 3. WooCommerce product page + Bazaarvoice script -> extractorId: "woocommerce" with records.length >= 1
  const wooBV = await mockHtmlScrape(
    'https://wooshop.example.com/product/trail-helmet/',
    `<!doctype html><html><head><title>Trail Helmet</title>
      <link rel="stylesheet" href="/wp-content/plugins/woocommerce/assets/css/woocommerce.css"/>
      <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trail Helmet","sku":"TH-1","offers":{"@type":"Offer","price":"129.00","priceCurrency":"USD"}}</script>
      <script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script>
    </head><body class="single-product woocommerce-page"><main><h1 class="product_title">Trail Helmet</h1></main></body></html>`,
  );
  assert.equal(wooBV.status, 200);
  assert.equal(wooBV.body.extractorId, 'woocommerce');
  assert.ok(Array.isArray(wooBV.body.records) && wooBV.body.records.length >= 1);

  // 4. VTEX product page + Bazaarvoice script -> extractorId: "vtex" with records.length >= 1
  const vtexBV = await mockHtmlScrape(
    'https://vtexshop.example.com/bike/p',
    `<!doctype html><html><head><title>Alpine Bike</title>
      <script>window.__RUNTIME__ = {"vtex":true};</script>
      <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Alpine Bike","sku":"VT-9","offers":{"@type":"Offer","price":"1999.00","priceCurrency":"USD"}}</script>
      <script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script>
    </head><body><main><h1>Alpine Bike</h1></main></body></html>`,
  );
  assert.equal(vtexBV.status, 200);
  assert.equal(vtexBV.body.extractorId, 'vtex');
  assert.ok(Array.isArray(vtexBV.body.records) && vtexBV.body.records.length >= 1);

  // 5. Thin SPA FAQPage JSON-LD + <div id="root">Loading...</div> + algoliasearch(...) -> UniversalSchemaOrg hydrates FAQ
  const faqSpa = await mockHtmlScrape(
    'https://docs.example.com/faq',
    `<!doctype html><html><head><title>FAQ</title>
      <script type="application/ld+json">{"@context":"https://schema.org","@type":"FAQPage","mainEntity":[{"@type":"Question","name":"How do I install?","acceptedAnswer":{"@type":"Answer","text":"Run npm install edgefetch."}},{"@type":"Question","name":"Is it fast?","acceptedAnswer":{"@type":"Answer","text":"Yes, under 10ms."}}]}</script>
    </head><body><div id="root">Loading...</div><script>algoliasearch('ALGDEMO16','6be0576ff61c053d5f9a3225e2a90f76');</script></body></html>`,
  );
  assert.equal(faqSpa.status, 200);
  assert.notEqual(faqSpa.body.extractorId, 'algolia');
  assert.ok(String(faqSpa.body.markdown).includes('How do I install?'));
  assert.ok(String(faqSpa.body.markdown).includes('Run npm install edgefetch.'));

  // 6. SmartEtailing /about page with header .seDealerInfo and <article> prose -> preserves <article> prose
  const seAbout = await mockHtmlScrape(
    'https://ibd-shop.example.com/about',
    `<!doctype html><html><body><header><div class="seDealerInfo">Metro Bike Works — 456 Oak Ave</div></header><main><article><h1>About Our Bike Shop</h1><p>We have been serving Front Range cyclists since 1998.</p></article></main></body></html>`,
  );
  assert.equal(seAbout.status, 200);
  assert.notEqual(seAbout.body.extractorId, 'smartetailing');
  assert.ok(String(seAbout.body.markdown).includes('We have been serving Front Range cyclists since 1998.'));

  // 7. Empty-body SPA shell (<div id="root"></div> + <title>) + FAQPage JSON-LD + algoliasearch(...) -> UniversalSchemaOrg hydrates FAQ
  const emptyFaqSpa = await mockHtmlScrape(
    'https://docs.example.com/faq',
    `<!doctype html><html><head><title>FAQ</title>
      <script type="application/ld+json">{"@context":"https://schema.org","@type":"FAQPage","mainEntity":[{"@type":"Question","name":"How do I install?","acceptedAnswer":{"@type":"Answer","text":"Run npm install edgefetch."}},{"@type":"Question","name":"Is it fast?","acceptedAnswer":{"@type":"Answer","text":"Yes, under 10ms."}}]}</script>
    </head><body><div id="root"></div><script>algoliasearch('ALGDEMO16','6be0576ff61c053d5f9a3225e2a90f76');</script></body></html>`,
  );
  assert.equal(emptyFaqSpa.status, 200);
  assert.notEqual(emptyFaqSpa.body.extractorId, 'algolia');
  assert.ok(String(emptyFaqSpa.body.markdown).includes('How do I install?'));
  assert.ok(String(emptyFaqSpa.body.markdown).includes('Run npm install edgefetch.'));

  // 8. Empty-body SPA shell (<div id="root"></div> + <title>) + Shopify + Product JSON-LD + bvapi.js -> extractorId: "shopify", records.length >= 1
  const emptyShopifyBV = await mockHtmlScrape(
    'https://gear.example.com/products/gravel-tire',
    `<!doctype html><html><head><title>Gravel Tire 42mm</title>
      <script>window.Shopify = {shop: "gear.myshopify.com"};</script>
      <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Gravel Tire 42mm","sku":"GT-42","offers":{"@type":"Offer","price":"55.00","priceCurrency":"USD"}}</script>
      <script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script>
    </head><body><div id="root"></div></body></html>`,
  );
  assert.equal(emptyShopifyBV.status, 200);
  assert.equal(emptyShopifyBV.body.extractorId, 'shopify');
  assert.ok(Array.isArray(emptyShopifyBV.body.records) && emptyShopifyBV.body.records.length >= 1);

  // 9. Empty-body SPA shell (<div id="root"></div> + <title>) + VTEX + Product JSON-LD + bvapi.js -> extractorId: "vtex", records.length >= 1
  const emptyVtexBV = await mockHtmlScrape(
    'https://vtexshop.example.com/bike/p',
    `<!doctype html><html><head><title>Alpine Bike</title>
      <script>window.__RUNTIME__ = {"vtex":true};</script>
      <script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Alpine Bike","sku":"VT-9","offers":{"@type":"Offer","price":"1999.00","priceCurrency":"USD"}}</script>
      <script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script>
    </head><body><div id="root"></div></body></html>`,
  );
  assert.equal(emptyVtexBV.status, 200);
  assert.equal(emptyVtexBV.body.extractorId, 'vtex');
  assert.ok(Array.isArray(emptyVtexBV.body.records) && emptyVtexBV.body.records.length >= 1);
});

test('Wave 2A all 20 M1B adapters fail closed on 404, /error redirect, 503 maintenance, and empty SPA shell', async () => {
  const { readFileSync } = await import('node:fs');
  const { join, resolve } = await import('node:path');
  const { executeScrapeCall } = await import('../src/scrape.ts');

  const wave2aIds = [
    'vtex',
    'sap-commerce-occ',
    'oracle-commerce',
    'hcl-websphere-commerce',
    'lightspeed-ecom',
    'algolia',
    'searchspring',
    'bazaarvoice',
    'powerreviews',
    'yotpo',
    'stockist',
    'storemapper',
    'storerocket',
    'yext-locator',
    'smartetailing',
    'khoros-lithium',
    'atlassian-statuspage',
    'aem',
    'arc-xp',
    'townnews-blox',
  ];

  const fixturesDir = resolve('test', 'fixtures', 'adapters');
  for (const id of wave2aIds) {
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
          const outStatus = ncStatus;
          return {
            status: 200,
            via: 'container',
            bodyText: JSON.stringify({
              results: [
                {
                  id: reqId,
                  url: fetchedUrl,
                  finalUrl: ncFinal,
                  status: outStatus,
                  outcome: outStatus >= 400 ? 'http_error' : 'ok',
                  contentType: 'text/html',
                  body: nc.payload,
                },
              ],
            }),
          };
        },
      });
      if (ncStatus >= 400) {
        assert.equal(
          res.status,
          422,
          `[${id}] negativeCase "${nc.name}" expected Hub 422 wrapping upstream HTTP ${ncStatus}, got ${res.status}`,
        );
        const errBody = res.body as { ok?: boolean; status?: number };
        assert.equal(errBody.ok, false, `[${id}] negativeCase "${nc.name}" must report ok=false`);
        assert.equal(
          errBody.status,
          ncStatus,
          `[${id}] negativeCase "${nc.name}" expected upstream status=${ncStatus}, got ${errBody.status}`,
        );
      } else {
        assert.equal(res.status, 200);
        const body = res.body as { contentState?: string; extractedBy?: string; extractorId?: string };
        assert.notEqual(
          body.contentState,
          'active',
          `[${id}] negativeCase "${nc.name}" must never report contentState='active'`,
        );
        assert.notEqual(
          body.extractedBy,
          id,
          `[${id}] negativeCase "${nc.name}" must never claim extractedBy=${id}`,
        );
        assert.notEqual(
          body.extractorId,
          id,
          `[${id}] negativeCase "${nc.name}" must never claim extractorId=${id}`,
        );
      }
    }
  }
});
