// robots.txt, User-Agent, pacing and cache limits of adapters.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import {
  ADAPTER_FIXTURES,
  buildHtmlWithJsonLd,
  buildRobotsTxt,
  LARGE_SITE_FIXTURES,
  registerAdapterFixture,
  registerLargeSites,
} from './adapter-fixtures.mjs';
import { createOutboundRouter, withFreshHub } from './harness.mjs';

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

function mountKeyedFixture(router, fixture, onTwin = null) {
  registerAdapterFixture(router, fixture);
  if (fixture.twinUrl) {
    const twinObj = new URL(fixture.twinUrl);
    const bodyString =
      typeof fixture.twinBody === 'string' ? fixture.twinBody : JSON.stringify(fixture.twinBody ?? {});
    const contentType = fixture.twinContentType || 'application/json; charset=utf-8';
    router.route(
      (u) => u.hostname.toLowerCase() === twinObj.hostname.toLowerCase() && u.pathname === twinObj.pathname,
      (u, req) => {
        if (typeof onTwin === 'function') {
          const override = onTwin(u, req, fixture);
          if (override) return override;
        }
        return {
          status: 200,
          headers: { 'content-type': contentType },
          body: bodyString,
        };
      },
    );
  }
}
describe('sites without an adapter', () => {
  test('ten large sites are fetched politely and their robots.txt is obeyed', async () => {
    const router = createOutboundRouter();
    registerLargeSites(router);
    const topLevelIds = [
      'amazon',
      'linkedin',
      'indeed',
      'glassdoor',
      'zillow',
      'facebook',
      'instagram',
      'x-twitter',
      'tiktok',
      'yelp-html',
    ];
    for (const id of topLevelIds) {
      const entry = LARGE_SITE_FIXTURES[id];
      router.setRobots(entry.host, buildRobotsTxt({ allow: [], disallow: ['/'] }));
    }

    await withFreshHub({ router }, async (hub) => {
      for (const id of topLevelIds) {
        const entry = LARGE_SITE_FIXTURES[id];
        assert.ok(entry, `Missing fixture for ${id}`);
        const res = await hub.scrape({ url: entry.entryUrl, discoverLlmsTxt: false });
        assert.notEqual(res.status, 500, `${id} must not 500`);
        assert.notEqual(res.body.error, 'detect_only', `${id} pre-fetch detect_only is retired`);
        assert.equal(res.status, 422);
        assert.equal(res.body.blocked?.reason, 'robots', `${id} must honor robots.txt Disallow: /`);
        const pageHits = router.getRequests(entry.host).filter((r) => r.pathname !== '/robots.txt');
        assert.equal(pageHits.length, 0, `${id} (${entry.host}) MUST have 0 content requests when disallowed by robots.txt`);
      }
    });
  });

  test('the same for their other host names', async () => {
    const router = createOutboundRouter();
    registerLargeSites(router);

    const variants = [
      { id: 'amazon', host: 'www.amazon.com', url: 'https://www.amazon.com/dp/B099999999' },
      { id: 'amazon-sub', host: 'smile.amazon.com', url: 'https://smile.amazon.com/gp/product/B099999999' },
      { id: 'twitter', host: 'twitter.com', url: 'https://twitter.com/cloudflare/status/1900000000000000001' },
      { id: 'facebook-m', host: 'm.facebook.com', url: 'https://m.facebook.com/MetaOpenSource' },
    ];

    for (const v of variants) {
      router.setRobots(v.host, buildRobotsTxt({ allow: [], disallow: ['/'] }));
      router.html(v.url, '<html><body><h1>DECOY_SHOULD_NOT_FETCH</h1></body></html>');
    }

    await withFreshHub({ router }, async (hub) => {
      for (const v of variants) {
        const res = await hub.scrape({ url: v.url, discoverLlmsTxt: false });
        assert.notEqual(res.body.error, 'detect_only');
        assert.equal(res.body.blocked?.reason, 'robots', `${v.id} must block on robots.txt Disallow: /`);
        const pageHits = router.getRequests(v.host).filter((r) => r.pathname !== '/robots.txt');
        assert.equal(pageHits.length, 0, `${v.id} (${v.host}) MUST have 0 page requests`);
        assert.ok(!res.rawText.includes('DECOY_SHOULD_NOT_FETCH'));
      }
    });
  });

  test('Target pages are read without its private API', async () => {
    const router = createOutboundRouter();
    const target = ADAPTER_FIXTURES.target;
    registerAdapterFixture(router, target);
    const redskyDirectUrl = 'https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1?tcin=89136001';
    router.setRobots('redsky.target.com', buildRobotsTxt({ allow: [], disallow: ['/'] }));
    router.json(redskyDirectUrl, { data: { product: { title: 'UNOFFICIAL_REDSKY_DECOY' } } });

    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: target.entryUrl, discoverLlmsTxt: false });
      assert.equal(res.status, 200, 'target_html should succeed');
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, 'target');
      assertContainsAnyTokens(textCorpus(res.body), target.expectedTokens, 'target');
      assert.equal(router.countRequests('redsky.target.com'), 0, 'Must NEVER twin-fetch redsky.target.com');
      assert.equal(
        router.countRequests('www.target.com', '/redsky_aggregations'),
        0,
        'Must NEVER hit /redsky_aggregations/',
      );
      assert.ok(!res.rawText.includes('UNOFFICIAL_REDSKY_DECOY'));

      // Direct call to redsky URL is blocked by robots.txt Disallow: / (not pre-fetch detect_only)
      const redskyRes = await hub.scrape({ url: redskyDirectUrl, discoverLlmsTxt: false });
      assert.equal(redskyRes.status, 422);
      assert.notEqual(redskyRes.body.error, 'detect_only');
      assert.equal(redskyRes.body.blocked?.reason, 'robots');
      assert.equal(router.getRequests('redsky.target.com').filter((r) => r.pathname !== '/robots.txt').length, 0);
    });
  });

  test('robots.txt is obeyed on every route', async () => {
    const router = createOutboundRouter();
    registerLargeSites(router);
    const amazon = LARGE_SITE_FIXTURES.amazon;
    const pacer = ADAPTER_FIXTURES['pacer-case-locator'];
    const dining = ADAPTER_FIXTURES['dining-reservations'];
    registerAdapterFixture(router, pacer);
    registerAdapterFixture(router, dining);
    router.setRobots(amazon.host, buildRobotsTxt({ allow: [], disallow: ['/'] }));

    await withFreshHub({ router }, async (hub) => {
      // /v1/extract: amazon blocked politely by robots.txt, pacer extracts cleanly
      const extRes = await hub.extract({ urls: [amazon.entryUrl, pacer.entryUrl], query: 'PACER' });
      assert.notEqual(extRes.status, 500);
      assert.notEqual(extRes.body.error, 'detect_only');
      assert.equal(router.getRequests(amazon.host).filter((r) => r.pathname !== '/robots.txt').length, 0);

      // /compat/firecrawl/v2/scrape: upgraded dining-reservations extracts cleanly
      const compatRes = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: dining.entryUrl,
        discoverLlmsTxt: false,
      });
      assert.equal(compatRes.status, 200);
      assert.equal(compatRes.body.success, true);

      // /mcp tools/call scrape: amazon blocked politely by robots.txt (never detect_only)
      const mcpRes = await hub.mcpCallTool('scrape', { url: amazon.entryUrl, discoverLlmsTxt: false });
      assert.equal(mcpRes.status, 200);
      assert.equal(mcpRes.body.result?.isError, true);
      assert.equal(JSON.stringify(mcpRes.body).includes('detect_only'), false);
      assert.equal(router.getRequests(amazon.host).filter((r) => r.pathname !== '/robots.txt').length, 0);
    });
  });
});
describe('rules of single adapters', () => {
  test('eCFR: a disallowed API path is refused and an allowed one works', async () => {
    const router = createOutboundRouter();
    const ecfr = ADAPTER_FIXTURES.ecfr;
    registerAdapterFixture(router, ecfr);
    const disallowedUrl = 'https://www.ecfr.gov/api/versioner/v1/full/2026-01-01/title-1.xml';

    await withFreshHub({ router }, async (hub) => {
      const blockedRes = await hub.scrape({ url: disallowedUrl, discoverLlmsTxt: false });
      assert.notEqual(blockedRes.status, 500);
      assert.equal(blockedRes.body.ok, false, 'Disallowed /api/versioner/v1/full/* URL must be blocked');
      assert.equal(
        router.countRequests('www.ecfr.gov', '/api/versioner/v1/full'),
        0,
        'Disallowed /api/versioner/v1/full path must have 0 outbound origin requests',
      );

      const allowedRes = await hub.scrape({ url: ecfr.entryUrl, discoverLlmsTxt: false });
      assert.equal(allowedRes.status, 200);
      assert.equal(allowedRes.body.ok, true);
      assert.equal(
        router.countRequests('www.ecfr.gov', '/api/versioner/v1/full'),
        0,
        'Allowed ecfr scrape must never touch /api/versioner/v1/full/*',
      );
      assertContainsAnyTokens(textCorpus(allowedRes.body), ecfr.expectedTokens, 'ecfr allowed structure');
    });
  });

  test('weather.gov gets an identifying User-Agent', async () => {
    const router = createOutboundRouter();
    const weather = ADAPTER_FIXTURES['weather-gov'];
    registerAdapterFixture(router, weather);

    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: weather.entryUrl, discoverLlmsTxt: false });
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
    const osm = ADAPTER_FIXTURES.openstreetmap;
    registerAdapterFixture(router, osm);

    const url1 = 'https://nominatim.openstreetmap.org/search?q=Boulder+CO&format=jsonv2&limit=1';
    const url2 = 'https://nominatim.openstreetmap.org/search?q=Denver+CO&format=jsonv2&limit=1';
    router.json(url2, [
      { place_id: 114002, osm_type: 'relation', osm_id: 253750, display_name: 'Denver, Colorado, United States' },
    ]);

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.scrape({ url: url1, discoverLlmsTxt: false, noCache: true });
      assert.equal(r1.status, 200);
      const r2 = await hub.scrape({ url: url2, discoverLlmsTxt: false, noCache: true });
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

  test('Yelp results are kept for 24 hours at most', async () => {
    const router = createOutboundRouter();
    const yelp = ADAPTER_FIXTURES['yelp-fusion'];
    let fetchCount = 0;
    mountKeyedFixture(router, yelp, () => {
      fetchCount++;
      return {
        status: 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
        body: JSON.stringify({
          total: 1,
          businesses: [
            {
              id: 'boulder-roastery-183',
              name: `Boulder Creek Roastery v${fetchCount}`,
              rating: 4.8,
              review_count: 214 + fetchCount,
            },
          ],
        }),
      };
    });
    // Ensure entryUrl also returns updated version marker on subsequent fetch
    router.route(
      (u) => u.hostname.toLowerCase() === 'api.yelp.com' && u.pathname.startsWith('/v3/businesses/boulder-roastery-183'),
      () => {
        fetchCount++;
        return {
          status: 200,
          headers: { 'content-type': 'application/json; charset=utf-8' },
          body: JSON.stringify({
            id: 'boulder-roastery-183',
            name: `Boulder Creek Roastery v${fetchCount}`,
            rating: 4.8,
            review_count: 214 + fetchCount,
          }),
        };
      },
    );

    await withFreshHub({ router }, async (hub) => {
      const apiKey = 'YELP_TEST_API_KEY_183';
      const first = await hub.scrape({
        url: yelp.entryUrl,
        apiKeys: { 'yelp-fusion': apiKey, yelp: apiKey },
        maxAgeMs: 172_800_000,
        discoverLlmsTxt: false,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.cached, false);

      // Verify warm cache hit BEFORE aging D1 + R2 timestamps
      const reqCountAfterFirst = router.countRequests('api.yelp.com');
      assert.ok(reqCountAfterFirst >= 1, 'Initial yelp-fusion fetch must hit api.yelp.com');
      const warmRes = await hub.scrape({
        url: yelp.entryUrl,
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

      // Age any cached D1 `pages`/`fetches`/`scrape_cache_index` row and R2 options-cache records beyond 24h (86_400_000 ms)
      const staleTs = Date.now() - (86_400_000 + 60_000);
      const metaDb = await hub.mf.getD1Database('META');
      await metaDb.prepare('UPDATE pages SET last_fetched_at = ?1').bind(staleTs).run().catch(() => undefined);
      await metaDb.prepare('UPDATE fetches SET fetched_at = ?1').bind(staleTs).run().catch(() => undefined);
      await metaDb.prepare('UPDATE scrape_cache_index SET last_fetched_at = ?1').bind(staleTs).run().catch(() => undefined);
      const r2 = await hub.mf.getR2Bucket('ARTIFACTS');
      const listed = await r2.list({ limit: 1000 });
      for (const obj of listed.objects ?? []) {
        if (obj.key.includes('scrape-cache') || obj.key.includes('options-cache') || obj.key.includes('private')) {
          const val = await r2.get(obj.key);
          if (val) {
            const parsed = await val.json().catch(() => null);
            if (parsed && typeof parsed === 'object' && 'lastFetchedAt' in parsed) {
              parsed.lastFetchedAt = staleTs;
              await r2.put(obj.key, JSON.stringify(parsed), {
                httpMetadata: val.httpMetadata,
                customMetadata: val.customMetadata,
              });
            }
          }
        }
      }

      router.clearLog();
      // Even though caller asks for 48h maxAgeMs (172_800_000), yelp-fusion MUST cap TTL <= 24h and re-fetch!
      const staleRes = await hub.scrape({
        url: yelp.entryUrl,
        apiKeys: { 'yelp-fusion': apiKey, yelp: apiKey },
        maxAgeMs: 172_800_000,
        discoverLlmsTxt: false,
      });
      assert.equal(staleRes.status, 200);
      assert.equal(staleRes.body.cached, false, 'yelp-fusion entry older than 24h MUST NOT be served from cache');
      assert.ok(router.countRequests('api.yelp.com') >= 1, 'Stale >24h yelp-fusion entry must trigger fresh origin fetch');
    });
  });

  test('a CMS page reads one document and never a list', async () => {
    const router = createOutboundRouter();
    const cms = ADAPTER_FIXTURES['headless-cms-delivery'];
    registerAdapterFixture(router, cms);

    // Mount bulk/list endpoints that must NEVER be called for single-page doc twin
    const bulkRoute = 'https://cdn.contentful.com/spaces/space59/environments/master/entries';
    router.json((u) => u.hostname === 'cdn.contentful.com' && u.pathname === '/spaces/space59/environments/master/entries', {
      items: [{ sys: { id: 'bulk-should-not-crawl' } }],
    });
    router.json((u) => u.hostname === 'cdn.contentful.com' && u.pathname.includes('content_types'), {
      items: [],
    });

    await withFreshHub({ router, allowPageKeyTwins: true }, async (hub) => {
      const res = await hub.scrape({
        url: cms.entryUrl,
        allowPageKeyTwins: true,
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      assert.ok(textCorpus(res.body).includes('HEADLESS_CMS_SINGLE_DOC_59'));

      const cmsApiReqs = router.getRequests('cdn.contentful.com');
      for (const req of cmsApiReqs) {
        if (req.pathname === '/robots.txt') continue;
        assert.ok(
          req.pathname.endsWith('/entries/doc-59'),
          `headless-cms-delivery must only fetch single-page doc, unexpected request to ${req.url}`,
        );
      }
      assert.equal(
        router.countRequests((e) => e.host === 'cdn.contentful.com' && e.pathname === '/spaces/space59/environments/master/entries'),
        0,
        'List/bulk Contentful entries endpoint must NOT be crawled',
      );
      assert.ok(!res.rawText.includes('bulk-should-not-crawl'), `Should not crawl ${bulkRoute}`);
    });
  });
});

describe('politeness on other routes', () => {

  test('robots.txt and cookies on the Firecrawl route', async () => {
    const router = createOutboundRouter();
    registerLargeSites(router, [LARGE_SITE_FIXTURES.amazon]);
    router.setRobots(LARGE_SITE_FIXTURES.amazon.host, 'User-agent: *\nDisallow: /\n');
    const algolia = ADAPTER_FIXTURES.algolia;
    registerAdapterFixture(router, algolia);

    await withFreshHub({ router }, async (hub) => {
      // 1. Session cookies in payload or HTTP Cookie header MUST be rejected (400/403)
      const cookiePayloadRes = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: algolia.entryUrl,
        cookies: 'session=stolen_cookie_t307',
      });
      assert.ok(
        cookiePayloadRes.status === 400 || cookiePayloadRes.status === 403,
        `Expected 400/403 when payload.cookies is provided, got ${cookiePayloadRes.status}`,
      );

      const cookieHdrRes = await hub.compat(
        '/compat/firecrawl/v2/scrape',
        { url: algolia.entryUrl },
        { headers: { cookie: 'session=stolen_header_cookie_t307' } },
      );
      assert.ok(
        cookieHdrRes.status === 400 || cookieHdrRes.status === 403,
        `Expected 400/403 when Cookie header is provided, got ${cookieHdrRes.status}`,
      );
      router.assertNoLeak('stolen_cookie_t307');
      router.assertNoLeak('stolen_header_cookie_t307');

      // 2. Amazon via compat endpoint no longer uses detect_only; honors robots.txt Disallow: /
      const amzRes = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: LARGE_SITE_FIXTURES.amazon.entryUrl,
      });
      assert.equal(router.getRequests('www.amazon.com').filter((r) => r.pathname !== '/robots.txt').length, 0);
      assert.equal(JSON.stringify(amzRes.body).includes('detect_only'), false);

      // 3. Default page-key ON (omitted) via Firecrawl v2 compat resolves twin JSON
      const algTwinRes = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: algolia.entryUrl,
        discoverLlmsTxt: false,
      });
      assert.equal(algTwinRes.status, 200);
      assert.equal(algTwinRes.body?.success, true);
      assert.match(JSON.stringify(algTwinRes.body?.data), /ALGOLIA_PAGE_KEY_TWIN_16/);
    });
  });

  test('a crawl over an API obeys robots.txt', async () => {
    const router = createOutboundRouter();
    const ecfr = ADAPTER_FIXTURES.ecfr;

    const ecfrEntryWithLinks = {
      ...ecfr,
      htmlBody: buildHtmlWithJsonLd({
        title: '16 CFR Part 312 — COPPA Rule',
        url: ecfr.entryUrl,
        bodyHtml: `<section>
          <p>Allowed CFR Part 312 summary for COPPA compliance.</p>
          <a href="https://www.ecfr.gov/api/versioner/v1/structure/2026-11-01/title-16.json">Title 16 Structure</a>
          <a href="https://www.ecfr.gov/api/versioner/v1/full/2026-11-01/title-16.xml">Disallowed Full XML</a>
        </section>`,
      }),
    };
    registerAdapterFixture(router, ecfrEntryWithLinks);

    await withFreshHub({ router }, async (hub) => {
      const crawlRes = await hub.crawl({
        url: ecfr.entryUrl,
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

      // Allowed routes crawled & searchable
      const searchRes = await hub.searchCollection('ecfr-t309', 'COPPA Part 312');
      assert.equal(searchRes.status, 200);
      assert.ok((searchRes.body.hits ?? []).length >= 1, 'Expected eCFR Part 312 indexed in collection');
    });
  });
});

describe('getting around robots.txt, and error pages', () => {
  test('an error page behind a byte order mark is not indexed', async () => {
    const router = createOutboundRouter();
    router.setRobots('bom-t5.example.com', 'User-agent: *\nAllow: /\n');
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
    router.route('https://bom-t5.example.com/valid.html', () =>
      new Response(utf8Bom('<!doctype html><html><head><title>Valid T5_BOM_OK</title></head><body><h1>Report</h1><p>T5_BOM_OK indexed cleanly.</p></body></html>'), {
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
      const okHits = await hub.searchCollection(col, 'T5_BOM_OK', { visibility: 'private' });
      assert.ok((okHits.body?.hits ?? []).length >= 1);
    });
  });

  test('encoded and altered URLs do not get past robots.txt', async () => {
    const router = createOutboundRouter();
    router.setRobots('www.amazon.com', 'User-agent: *\nDisallow: /\n');
    router.setRobots('www.linkedin.com', 'User-agent: *\nDisallow: /\n');
    router.setRobots('www.ecfr.gov', 'User-agent: *\nDisallow: /api/versioner/v1/full/\nAllow: /\n');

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
