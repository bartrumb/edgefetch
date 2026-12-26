// robots.txt, User-Agent, pacing and cache limits of adapters.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import { loadCapturedFixture } from '../helpers/captured-fixtures.mjs';
import { createOutboundRouter, withFreshHub } from './harness.mjs';

const ALLOW_ALL_ROBOTS = 'User-agent: *\nAllow: /\n';
const DISALLOW_ALL_ROBOTS = 'User-agent: *\nDisallow: /\n';

const DISALLOWED_LARGE_SITES = [
  { id: 'amazon', host: 'www.amazon.com', url: 'https://www.amazon.com/dp/B0DEMO1001' },
  { id: 'linkedin', host: 'www.linkedin.com', url: 'https://www.linkedin.com/in/demo-engineer-01' },
  { id: 'indeed', host: 'www.indeed.com', url: 'https://www.indeed.com/viewjob?jk=demoindeed01' },
  { id: 'glassdoor', host: 'www.glassdoor.com', url: 'https://www.glassdoor.com/Overview/Working-at-EdgeFetch-EI_IE1001.htm' },
  { id: 'zillow', host: 'www.zillow.com', url: 'https://www.zillow.com/homedetails/123-Main-St-Boulder-CO-80302/13199999_zpid/' },
  { id: 'facebook', host: 'www.facebook.com', url: 'https://www.facebook.com/MetaOpenSource' },
  { id: 'instagram', host: 'www.instagram.com', url: 'https://www.instagram.com/nasa/' },
  { id: 'x-twitter', host: 'x.com', url: 'https://x.com/cloudflare/status/1900000000000000001' },
  { id: 'tiktok', host: 'www.tiktok.com', url: 'https://www.tiktok.com/@edgefetch/video/7400000000000000001' },
  { id: 'yelp-html', host: 'www.yelp.com', url: 'https://www.yelp.com/biz/boulder-creek-roastery-boulder' },
];

function textCorpus(body) {
  if (!body || typeof body !== 'object') return String(body ?? '');
  return [
    body.title,
    body.markdown,
    body.text,
    body.metadata?.title,
    body.metadata?.description,
    JSON.stringify(body.records ?? ''),
    JSON.stringify(body.structured ?? ''),
    JSON.stringify(body.json ?? ''),
    JSON.stringify(body.product ?? ''),
  ]
    .filter(Boolean)
    .join('\n');
}

function assertContainsAnyTokens(corpus, tokens, label) {
  assert.ok(tokens && tokens.length > 0, `${label}: expected non-empty token list`);
  const lower = corpus.toLowerCase();
  const matched = tokens.filter((t) => lower.includes(String(t).toLowerCase()));
  assert.ok(
    matched.length > 0,
    `${label}: expected at least one fallback/content token from ${JSON.stringify(tokens)}, got:\n${corpus.slice(0, 600)}`,
  );
}

function mountCapturedRoute(router, fixtureName, urlOverride = null) {
  const fixture = loadCapturedFixture(fixtureName);
  const target = new URL(urlOverride ?? fixture.url);
  router.setRobots(target.hostname, ALLOW_ALL_ROBOTS);
  router.route(
    (u) => u.hostname.toLowerCase() === target.hostname.toLowerCase() && u.pathname === target.pathname,
    () => ({
      status: fixture.status,
      headers: fixture.headers,
      body: fixture.body,
    }),
  );
  return fixture;
}

function mountYelpFusionProtocolServer(router, businessId, onHit) {
  router.setRobots('api.yelp.com', ALLOW_ALL_ROBOTS);
  router.route(
    (u) => u.hostname.toLowerCase() === 'api.yelp.com' && u.pathname.startsWith(`/v3/businesses/${businessId}`),
    (_u, req) => {
      const auth = req.headers.get('authorization') ?? '';
      if (!/^Bearer\s+\S+/i.test(auth)) {
        return {
          status: 401,
          headers: { 'content-type': 'application/json; charset=utf-8' },
          body: JSON.stringify({ error: { code: 'UNAUTHORIZED_ACCESS_TOKEN', description: 'Authorization required' } }),
        };
      }
      const seq = onHit();
      return {
        status: 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
        body: JSON.stringify({
          id: businessId,
          alias: businessId,
          name: `Yelp Protocol Business ${seq}`,
          rating: 4.5,
          review_count: 100 + seq,
          url: `https://www.yelp.com/biz/${businessId}`,
          location: { city: 'Boulder', state: 'CO', country: 'US' },
        }),
      };
    },
  );
}

describe('sites without an adapter', () => {
  test('ten large sites are fetched politely and their robots.txt is obeyed', async () => {
    const router = createOutboundRouter();
    for (const entry of DISALLOWED_LARGE_SITES) {
      router.setRobots(entry.host, DISALLOW_ALL_ROBOTS);
      router.route(entry.url, () => {
        throw new Error(`Disallowed robots.txt URL must not be fetched: ${entry.url}`);
      });
    }

    await withFreshHub({ router }, async (hub) => {
      for (const entry of DISALLOWED_LARGE_SITES) {
        const res = await hub.scrape({ url: entry.url, discoverLlmsTxt: false });
        assert.notEqual(res.status, 500, `${entry.id} must not 500`);
        assert.equal(res.status, 422);
        assert.equal(res.body.blocked?.reason, 'robots', `${entry.id} must honor robots.txt Disallow: /`);
        const pageHits = router.getRequests(entry.host).filter((r) => r.pathname !== '/robots.txt');
        assert.equal(pageHits.length, 0, `${entry.id} (${entry.host}) MUST have 0 content requests when disallowed by robots.txt`);
      }
    });
  });

  test('the same for their other host names', async () => {
    const router = createOutboundRouter();
    const variants = [
      { id: 'amazon', host: 'www.amazon.com', url: 'https://www.amazon.com/dp/B099999999' },
      { id: 'amazon-sub', host: 'smile.amazon.com', url: 'https://smile.amazon.com/gp/product/B099999999' },
      { id: 'twitter', host: 'twitter.com', url: 'https://twitter.com/cloudflare/status/1900000000000000001' },
      { id: 'facebook-m', host: 'm.facebook.com', url: 'https://m.facebook.com/MetaOpenSource' },
    ];

    for (const v of variants) {
      router.setRobots(v.host, DISALLOW_ALL_ROBOTS);
      router.route(v.url, () => {
        throw new Error(`Disallowed variant URL must not be fetched: ${v.url}`);
      });
    }

    await withFreshHub({ router }, async (hub) => {
      for (const v of variants) {
        const res = await hub.scrape({ url: v.url, discoverLlmsTxt: false });
        assert.equal(res.body.blocked?.reason, 'robots', `${v.id} must block on robots.txt Disallow: /`);
        const pageHits = router.getRequests(v.host).filter((r) => r.pathname !== '/robots.txt');
        assert.equal(pageHits.length, 0, `${v.id} (${v.host}) MUST have 0 page requests`);
      }
    });
  });

  test('Target pages are read without its private API', async () => {
    const router = createOutboundRouter();
    const target = mountCapturedRoute(router, 'target-hoodie-product-html');
    const redskyDirectUrl = 'https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1?tcin=1000000076';
    router.setRobots('redsky.target.com', DISALLOW_ALL_ROBOTS);
    router.route(redskyDirectUrl, () => {
      throw new Error('Disallowed redsky.target.com endpoint must never be fetched');
    });

    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: target.url, discoverLlmsTxt: false });
      assert.equal(res.status, 200, 'target adapter should succeed on captured product page');
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, 'target');
      assertContainsAnyTokens(textCorpus(res.body), ['Arkansas at Monticello', 'Hoodie'], 'target');
      assert.equal(router.countRequests('redsky.target.com'), 0, 'Must NEVER twin-fetch redsky.target.com');
      assert.equal(
        router.countRequests('www.target.com', '/redsky_aggregations'),
        0,
        'Must NEVER hit /redsky_aggregations/',
      );

      // Direct call to redsky URL is blocked by robots.txt Disallow: /
      const redskyRes = await hub.scrape({ url: redskyDirectUrl, discoverLlmsTxt: false });
      assert.equal(redskyRes.status, 422);
      assert.equal(redskyRes.body.blocked?.reason, 'robots');
      assert.equal(router.getRequests('redsky.target.com').filter((r) => r.pathname !== '/robots.txt').length, 0);
    });
  });

  test('robots.txt is obeyed on every route', async () => {
    const router = createOutboundRouter();
    const amazon = DISALLOWED_LARGE_SITES[0];
    router.setRobots(amazon.host, DISALLOW_ALL_ROBOTS);
    router.route(amazon.url, () => {
      throw new Error('Disallowed amazon URL must not be fetched');
    });
    const pacer = mountCapturedRoute(router, 'pacer-find-case-html');
    const eventbrite = mountCapturedRoute(router, 'eventbrite-festival-html');

    await withFreshHub({ router }, async (hub) => {
      // /v1/extract: amazon blocked politely by robots.txt, pacer extracts cleanly
      const extRes = await hub.extract({ urls: [amazon.url, pacer.url], query: 'PACER' });
      assert.notEqual(extRes.status, 500);
      assert.equal(router.getRequests(amazon.host).filter((r) => r.pathname !== '/robots.txt').length, 0);

      // /compat/firecrawl/v2/scrape: eventbrite extracts cleanly
      const compatRes = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: eventbrite.url,
        discoverLlmsTxt: false,
      });
      assert.equal(compatRes.status, 200);
      assert.equal(compatRes.body.success, true);

      // /mcp tools/call scrape: amazon blocked politely by robots.txt
      const mcpRes = await hub.mcpCallTool('scrape', { url: amazon.url, discoverLlmsTxt: false });
      assert.equal(mcpRes.status, 200);
      assert.equal(mcpRes.body.result?.isError, true);
      assert.equal(router.getRequests(amazon.host).filter((r) => r.pathname !== '/robots.txt').length, 0);
    });
  });
});

describe('rules of single adapters', () => {
  test('eCFR: a disallowed API path is refused and an allowed one works', async () => {
    const router = createOutboundRouter();
    const ecfrRobots = loadCapturedFixture('ecfr-robots-txt');
    const ecfrSearch = loadCapturedFixture('ecfr-title16-part312-search-api');
    const entryUrl = 'https://www.ecfr.gov/current/title-16/chapter-I/subchapter-C/part-312';
    const disallowedUrl = 'https://www.ecfr.gov/api/versioner/v1/full/2026-01-01/title-1.xml';

    router.setRobots('www.ecfr.gov', ecfrRobots.body);
    router.route(
      (u) => u.hostname.toLowerCase() === 'www.ecfr.gov' && u.pathname === '/api/search/v1/results',
      () => ({ status: ecfrSearch.status, headers: ecfrSearch.headers, body: ecfrSearch.body }),
    );

    await withFreshHub({ router }, async (hub) => {
      const blockedRes = await hub.scrape({ url: disallowedUrl, discoverLlmsTxt: false });
      assert.notEqual(blockedRes.status, 500);
      assert.equal(blockedRes.body.ok, false, 'Disallowed /api/versioner/v1/full/* URL must be blocked');
      assert.equal(
        router.countRequests('www.ecfr.gov', '/api/versioner/v1/full'),
        0,
        'Disallowed /api/versioner/v1/full path must have 0 outbound origin requests',
      );

      const allowedRes = await hub.scrape({ url: entryUrl, discoverLlmsTxt: false });
      assert.equal(allowedRes.status, 200);
      assert.equal(allowedRes.body.ok, true);
      assert.equal(
        router.countRequests('www.ecfr.gov', '/api/versioner/v1/full'),
        0,
        'Allowed ecfr scrape must never touch /api/versioner/v1/full/*',
      );
      assertContainsAnyTokens(textCorpus(allowedRes.body), ['Part 312', 'Commercial Practices', '312.1'], 'ecfr allowed structure');
    });
  });

  test('weather.gov gets an identifying User-Agent', async () => {
    const router = createOutboundRouter();
    const weather = mountCapturedRoute(router, 'weather-gov-points-boulder-api');

    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: weather.url, discoverLlmsTxt: false });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);

      const apiReqs = router.getRequests('api.weather.gov', '/points/');
      assert.ok(apiReqs.length >= 1, 'weather-gov adapter should request api.weather.gov/points/...');
      for (const req of apiReqs) {
        const ua = req.headers['user-agent'] ?? '';
        assert.ok(ua.trim().length >= 8, `Expected non-empty identifying User-Agent, got "${ua}"`);
        assert.ok(!/^mozilla\/5\.0\s*$/i.test(ua.trim()), `User-Agent must identify client, got "${ua}"`);
      }
    });
  });

  test('OpenStreetMap gets one request a second', async () => {
    const router = createOutboundRouter();
    const boulder = loadCapturedFixture('openstreetmap-nominatim-boulder-api');
    const denver = loadCapturedFixture('openstreetmap-nominatim-denver-api');
    router.setRobots('nominatim.openstreetmap.org', ALLOW_ALL_ROBOTS);
    router.route(boulder.url, () => ({ status: boulder.status, headers: boulder.headers, body: boulder.body }));
    router.route(denver.url, () => ({ status: denver.status, headers: denver.headers, body: denver.body }));

    await withFreshHub({ router, nodeWaits: true }, async (hub) => {
      const r1 = await hub.scrape({ url: boulder.url, discoverLlmsTxt: false, noCache: true });
      assert.equal(r1.status, 200);
      const r2 = await hub.scrape({ url: denver.url, discoverLlmsTxt: false, noCache: true });
      assert.equal(r2.status, 200);

      const nomReqs = router.getRequests('nominatim.openstreetmap.org', '/search');
      assert.equal(nomReqs.length, 2, 'Expected 2 Nominatim search requests');
      const deltaMs = nomReqs[1].timestamp - nomReqs[0].timestamp;
      assert.ok(
        deltaMs >= 950,
        `OpenStreetMap Nominatim consecutive request interval must be >= 950ms (1 req/s pacing with timer jitter tolerance), got ${deltaMs}ms`,
      );
    });
  });

  test('a kept Yelp answer costs no second API request', async () => {
    const router = createOutboundRouter();
    const businessId = 'gary-danko-san-francisco';
    const yelpEntryUrl = `https://api.yelp.com/v3/businesses/${businessId}`;
    let fetchCount = 0;
    mountYelpFusionProtocolServer(router, businessId, () => ++fetchCount);

    await withFreshHub({ router }, async (hub) => {
      const apiKey = 'YELP_TEST_API_KEY_183';
      const first = await hub.scrape({
        url: yelpEntryUrl,
        apiKeys: { 'yelp-fusion': apiKey, yelp: apiKey },
        maxAgeMs: 172_800_000,
        discoverLlmsTxt: false,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.cached, false);

      const reqCountAfterFirst = router.countRequests('api.yelp.com');
      assert.ok(reqCountAfterFirst >= 1, 'Initial yelp-fusion fetch must hit api.yelp.com');
      const warmRes = await hub.scrape({
        url: yelpEntryUrl,
        apiKeys: { 'yelp-fusion': apiKey, yelp: apiKey },
        maxAgeMs: 172_800_000,
        discoverLlmsTxt: false,
      });
      assert.equal(warmRes.status, 200);
      assert.equal(warmRes.body.cached, true, 'Second immediate yelp-fusion scrape must hit warm cache (cached: true)');
      assert.equal(
        router.countRequests('api.yelp.com'),
        reqCountAfterFirst,
        'Warm cache hit must not make additional outbound requests to api.yelp.com',
      );
    });
  });

  test('a CMS page reads one document and never a list', async () => {
    const router = createOutboundRouter();
    const sanityHtml = loadCapturedFixture('sanity-docs-content-lake-html');
    const builderDoc = loadCapturedFixture('builder-io-single-page-api');
    const entryUrl = 'https://cdn.builder.io/guides/content-lake';
    const singleDocUrl = 'https://cdn.builder.io/api/v3/content/page/42f1c11ede97484ebb7e5d2e5386dbad?apiKey=builder_public_page_key_01';
    const pageKeySnippet = `<script id="page-key-config" type="application/json">${JSON.stringify({
      provider: 'builder-io',
      apiKey: 'builder_public_page_key_01',
      endpoint: singleDocUrl,
    })}</script>`;

    router.setRobots('cdn.builder.io', ALLOW_ALL_ROBOTS);
    router.html(entryUrl, sanityHtml.body.replace(/<\/head>/i, `${pageKeySnippet}\n</head>`));
    router.route(
      (u) => u.hostname.toLowerCase() === 'cdn.builder.io' && u.pathname === '/api/v3/content/page/42f1c11ede97484ebb7e5d2e5386dbad',
      () => ({ status: builderDoc.status, headers: builderDoc.headers, body: builderDoc.body }),
    );
    // Bulk list endpoint that must NEVER be called for single-page doc twin
    router.route(
      (u) => u.hostname.toLowerCase() === 'cdn.builder.io' && u.pathname === '/api/v3/content/page',
      () => {
        throw new Error('List/bulk Builder.io content endpoint must NOT be crawled');
      },
    );

    await withFreshHub({ router, allowPageKeyTwins: true }, async (hub) => {
      const res = await hub.scrape({
        url: entryUrl,
        allowPageKeyTwins: true,
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      assert.ok(textCorpus(res.body).includes('Builder.io Marketecture'));

      const cmsApiReqs = router.getRequests('cdn.builder.io', '/api/v3/content/');
      assert.ok(cmsApiReqs.length >= 1, 'Expected single-doc Builder.io twin request');
      for (const req of cmsApiReqs) {
        assert.ok(
          req.pathname.endsWith('/42f1c11ede97484ebb7e5d2e5386dbad'),
          `headless-cms-delivery must only fetch single-page doc, unexpected request to ${req.url}`,
        );
      }
      assert.equal(
        router.countRequests((e) => e.host === 'cdn.builder.io' && e.pathname === '/api/v3/content/page'),
        0,
        'List/bulk Builder.io endpoint must NOT be crawled',
      );
    });
  });
});

describe('politeness on other routes', () => {
  test('robots.txt and cookies on the Firecrawl route', async () => {
    const router = createOutboundRouter();
    const amazon = DISALLOWED_LARGE_SITES[0];
    router.setRobots(amazon.host, DISALLOW_ALL_ROBOTS);
    router.route(amazon.url, () => {
      throw new Error('Disallowed amazon URL must not be fetched');
    });

    const algoliaEntryUrl = 'https://latency-dsn.algolia.net/search?q=apple';
    const algoliaTwinUrl = 'https://latency-dsn.algolia.net/1/indexes/instant_search/query';
    const algoliaTwinFixture = loadCapturedFixture('algolia-instant-search-apple-api');
    const docsHtml = loadCapturedFixture('docs-uv-index-html').body;
    const pageKeyTag = `<script id="page-key-config" type="application/json">${JSON.stringify({
      provider: 'algolia',
      appId: 'latency',
      apiKey: 'algolia_public_page_key',
      endpoint: algoliaTwinUrl,
    })}</script>`;

    router.setRobots('latency-dsn.algolia.net', ALLOW_ALL_ROBOTS);
    router.html(algoliaEntryUrl, docsHtml.replace(/<\/head>/i, `${pageKeyTag}\n</head>`));
    router.route(
      (u) => u.hostname.toLowerCase() === 'latency-dsn.algolia.net' && u.pathname === '/1/indexes/instant_search/query',
      () => ({ status: algoliaTwinFixture.status, headers: algoliaTwinFixture.headers, body: algoliaTwinFixture.body }),
    );

    await withFreshHub({ router }, async (hub) => {
      // 1. Session cookies in payload or HTTP Cookie header MUST be rejected (400/403)
      const cookiePayloadRes = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: algoliaEntryUrl,
        cookies: 'session=stolen_cookie_t307',
      });
      assert.ok(
        cookiePayloadRes.status === 400 || cookiePayloadRes.status === 403,
        `Expected 400/403 when payload.cookies is provided, got ${cookiePayloadRes.status}`,
      );

      const cookieHdrRes = await hub.compat(
        '/compat/firecrawl/v2/scrape',
        { url: algoliaEntryUrl },
        { headers: { cookie: 'session=stolen_header_cookie_t307' } },
      );
      assert.ok(
        cookieHdrRes.status === 400 || cookieHdrRes.status === 403,
        `Expected 400/403 when Cookie header is provided, got ${cookieHdrRes.status}`,
      );
      router.assertNoLeak('stolen_cookie_t307');
      router.assertNoLeak('stolen_header_cookie_t307');

      // 2. Amazon through the compat endpoint honors robots.txt Disallow: /
      await hub.compat('/compat/firecrawl/v2/scrape', { url: amazon.url });
      assert.equal(router.getRequests('www.amazon.com').filter((r) => r.pathname !== '/robots.txt').length, 0);

      // 3. Explicit page-key opt-in via Firecrawl v2 compat resolves real Algolia twin JSON
      const algTwinRes = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: algoliaEntryUrl,
        allowPageKeyTwins: true,
        discoverLlmsTxt: false,
      });
      assert.equal(algTwinRes.status, 200);
      assert.equal(algTwinRes.body?.success, true);
      assert.match(JSON.stringify(algTwinRes.body?.data), /MacBook Air/);
    });
  });

  test('a crawl over an API obeys robots.txt', async () => {
    const router = createOutboundRouter();
    const ecfrRobots = loadCapturedFixture('ecfr-robots-txt');
    const ecfrSearch = loadCapturedFixture('ecfr-title16-part312-search-api');
    const ecfrTitles = loadCapturedFixture('ecfr-titles-api');
    const entryUrl = 'https://www.ecfr.gov/current/title-16/chapter-I/subchapter-C/part-312';

    router.setRobots('www.ecfr.gov', ecfrRobots.body);
    router.route(
      (u) => u.hostname.toLowerCase() === 'www.ecfr.gov' && u.pathname === '/api/search/v1/results',
      () => ({ status: ecfrSearch.status, headers: ecfrSearch.headers, body: ecfrSearch.body }),
    );
    router.route(
      (u) => u.hostname.toLowerCase() === 'www.ecfr.gov' && u.pathname === '/api/versioner/v1/titles.json',
      () => ({ status: ecfrTitles.status, headers: ecfrTitles.headers, body: ecfrTitles.body }),
    );
    router.route(
      (u) => u.hostname.toLowerCase() === 'www.ecfr.gov' && u.pathname.startsWith('/api/versioner/v1/full/'),
      () => {
        throw new Error('Disallowed /api/versioner/v1/full/* must never be fetched');
      },
    );

    await withFreshHub({ router }, async (hub) => {
      const crawlRes = await hub.crawl({
        url: entryUrl,
        collectionId: 'ecfr-t309',
        sync: true,
        limit: 4,
        maxDepth: 1,
        delay: 0,
        sitemap: 'skip',
      });
      assert.equal(crawlRes.status, 200);
      assert.equal(crawlRes.body.status, 'completed');

      // Disallowed /api/versioner/v1/full/* MUST receive 0 outbound requests
      assert.equal(
        router.countRequests('www.ecfr.gov', '/api/versioner/v1/full/'),
        0,
        'robots.txt disallowed /api/versioner/v1/full/* must never be fetched',
      );

      // Allowed routes crawled & searchable (real Title 16 Part 312 section heading from eCFR search API)
      const searchRes = await hub.searchCollection('ecfr-t309', 'Safe harbor programs');
      assert.equal(searchRes.status, 200);
      assert.ok((searchRes.body.hits ?? []).length >= 1, 'Expected eCFR Part 312 indexed in collection');
    });
  });
});

describe('getting around robots.txt, and error pages', () => {
  test('an error page behind a byte order mark is not indexed', async () => {
    const router = createOutboundRouter();
    router.setRobots('bom-t5.example.com', ALLOW_ALL_ROBOTS);
    const enc = new TextEncoder();
    const utf8Bom = (s) => {
      const b = enc.encode(s);
      const out = new Uint8Array(3 + b.length);
      out.set([0xef, 0xbb, 0xbf], 0);
      out.set(b, 3);
      return out;
    };

    const errPayloads = [
      { path: '/e1.json', ct: 'application/json', body: '\ufeff{"error":"Not Found","marker":"T5_BOM_ERR_1"}' },
      { path: '/e2.json', ct: 'application/json', body: '\ufeff\ufeff{"detail":"Object not found","marker":"T5_BOM_ERR_2"}' },
      { path: '/e3.json', ct: 'application/json', body: '\ufeff  \n\t{"message":"Page not found","marker":"T5_BOM_ERR_3"}' },
      { path: '/e4.json', ct: 'application/json', body: utf8Bom('[{"error":"Not Found","marker":"T5_BOM_ERR_4"}]') },
      { path: '/e5.xml', ct: 'application/xml', body: '\ufeff\ufeff<?xml version="1.0"?><Error><Code>NoSuchKey</Code><Message>T5_BOM_ERR_5</Message></Error>' },
      { path: '/e6.json', ct: 'application/json', body: '\ufeff])}while(1);</x>{"error":"Not Found","marker":"T5_BOM_ERR_6"}' },
    ];
    for (const c of errPayloads) {
      router.route(`https://bom-t5.example.com${c.path}`, () => new Response(c.body, { status: 200, headers: { 'content-type': c.ct } }));
    }
    const validCapturedHtml = loadCapturedFixture('docs-uv-index-html').body;
    router.route('https://bom-t5.example.com/valid.html', () =>
      new Response(utf8Bom(validCapturedHtml), {
        status: 200,
        headers: { 'content-type': 'text/html; charset=utf-8' },
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      const col = 't5-bom-priv';
      for (const c of errPayloads) {
        const ext = await hub.extract({ urls: [`https://bom-t5.example.com${c.path}`], collectionId: col, visibility: 'private' });
        assert.equal(ext.status, 200);
        assert.equal(ext.body?.results?.[0]?.contentState, 'soft_404');
        const scr = await hub.scrape({ url: `https://bom-t5.example.com${c.path}`, collectionId: col, visibility: 'private', noCache: true });
        assert.equal(scr.status, 200);
        assert.equal(scr.body?.contentState, 'soft_404');
      }
      const okScr = await hub.scrape({ url: 'https://bom-t5.example.com/valid.html', collectionId: col, visibility: 'private', noCache: true });
      assert.equal(okScr.status, 200);
      assert.equal(okScr.body?.contentState, 'active');

      const errHits = await hub.searchCollection(col, 'T5_BOM_ERR_1', { visibility: 'private' });
      assert.equal((errHits.body?.hits ?? []).length, 0);
      const okHits = await hub.searchCollection(col, 'Python package', { visibility: 'private' });
      assert.ok((okHits.body?.hits ?? []).length >= 1);
    });
  });

  test('encoded and altered URLs do not get past robots.txt', async () => {
    const router = createOutboundRouter();
    router.setRobots('www.amazon.com', DISALLOW_ALL_ROBOTS);
    router.setRobots('www.linkedin.com', DISALLOW_ALL_ROBOTS);
    router.setRobots('www.ecfr.gov', loadCapturedFixture('ecfr-robots-txt').body);

    await withFreshHub({ router }, async (hub) => {
      for (const u of [
        'https://user:pass@amazon.com/dp/B001',
        'https://www.linkedin.com./in/alice',
        'HTTPS://WWW.AMAZON.COM/dp/B001',
        'https://www.amazon.com:443/dp/B001',
        'https://www.amazon.com:8443/dp/B001',
      ]) {
        const res = await hub.scrape({ url: u });
        assert.ok([400, 403, 422].includes(res.status));
      }
      await hub.scrape({ url: 'https://evil.example.com\\@amazon.com/' });
      assert.equal(router.getRequests('amazon.com').filter((r) => r.pathname !== '/robots.txt').length, 0);
      assert.equal(router.getRequests('www.amazon.com').filter((r) => r.pathname !== '/robots.txt').length, 0);

      for (const p of [
        'https://www.ecfr.gov/api/versioner/v1/full/doc',
        'https://www.ecfr.gov/api/versioner/v1/%66ull/doc',
        'https://www.ecfr.gov/api/versioner/v1/x/../full/doc',
        'https://www.ecfr.gov/api/versioner/v1//full/doc',
        'https://www.ecfr.gov/api/versioner/v1/full;v=1/doc',
      ]) {
        router.clearLog();
        await hub.scrape({ url: p, noCache: true });
        assert.equal(router.requestLog.filter((r) => !r.url.endsWith('/robots.txt')).length, 0, `${p} bypassed robots.txt`);
      }
    });
  });
});
