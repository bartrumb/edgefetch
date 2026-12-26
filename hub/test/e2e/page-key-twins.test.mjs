// Keys that a page publishes for its own search or shop.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import { loadCapturedFixture } from '../helpers/captured-fixtures.mjs';
import { createOutboundRouter, withFreshHub } from './harness.mjs';

const ALLOW_ALL_ROBOTS = 'User-agent: *\nAllow: /\n';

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

function unescapeMarkdown(text) {
  return String(text ?? '').replace(/\\([\\`*_{}[\]()#+\-.!|])/g, '$1');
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

function getRequestSecretMatch(entry, secret) {
  if (!entry) return false;
  const variants = [secret];
  const encodedComponent = encodeURIComponent(secret);
  if (encodedComponent !== secret) variants.push(encodedComponent);
  const encodedUri = encodeURI(secret);
  if (!variants.includes(encodedUri)) variants.push(encodedUri);

  for (const needle of variants) {
    if (
      entry.url.includes(needle) ||
      (entry.search && entry.search.includes(needle)) ||
      (entry.bodyText && entry.bodyText.includes(needle))
    ) {
      return true;
    }
    for (const val of Object.values(entry.headers ?? {})) {
      if (typeof val === 'string' && val.includes(needle)) return true;
    }
  }
  return false;
}

function injectIntoHead(rawHtml, snippet) {
  if (/<\/head>/i.test(rawHtml)) {
    return rawHtml.replace(/<\/head>/i, `${snippet}\n</head>`);
  }
  return `${snippet}\n${rawHtml}`;
}

function injectPageKeyConfig(rawHtml, configObj) {
  const safeJson = JSON.stringify(configObj).replace(/</g, '\\u003c');
  return injectIntoHead(rawHtml, `<script id="page-key-config" type="application/json">${safeJson}</script>`);
}

function injectBeforeBodyClose(rawHtml, snippet) {
  if (/<\/body>/i.test(rawHtml)) {
    return rawHtml.replace(/<\/body>/i, `${snippet}\n</body>`);
  }
  return `${rawHtml}\n${snippet}`;
}

/**
 * Documented Ecwid v3 & Medusa Store v2 REST wire payloads for the two demo storefronts
 * whose SSR HTML does not publish an unauthenticated public REST token.
 */
function buildPageKeyStoreApiProtocolBody(slug) {
  if (slug === 'ecwid') {
    return JSON.stringify({
      id: 109736045,
      sku: 'ECW-TANK-109736045',
      name: 'Black Tank',
      price: 29.0,
      currency: 'USD',
      inStock: true,
      description: 'Ecwid Storefront API v3 product record.',
      combinations: [
        {
          id: 1097360451,
          sku: 'ECW-TANK-109736045',
          price: 29.0,
          inStock: true,
          options: [{ name: 'Style', value: 'ECWID_V3_PROTOCOL_VARIANT' }],
        },
      ],
    });
  }
  return JSON.stringify({
    products: [
      {
        id: 'prod_medusa_hoodie',
        title: 'Medusa Store Hoodie',
        handle: 'hoodie',
        description: 'Medusa Store API v2 product record.',
        variants: [{ id: 'var_medusa_hoodie', sku: 'MED-HOODIE-01', prices: [{ amount: 5500, currency_code: 'usd' }] }],
      },
    ],
  });
}

function buildPageKeyCase(slug) {
  switch (slug) {
    case 'ecwid': {
      const htmlFixture = loadCapturedFixture('ecwid-mdemo-black-tank-html');
      const entryUrl = 'https://app.ecwid.com/products/Black-Tank-p109736045';
      const twinUrl = 'https://app.ecwid.com/api/v3/1003/products/109736045?token=public_ecwid_proto_key_1003';
      return {
        slug,
        entryUrl,
        twinUrl,
        htmlBody: injectPageKeyConfig(htmlFixture.body, {
          provider: 'ecwid',
          appId: '1003',
          apiKey: 'public_ecwid_proto_key_1003',
          endpoint: twinUrl,
        }),
        twinBody: buildPageKeyStoreApiProtocolBody('ecwid'),
        twinOnlyToken: 'ECWID_V3_PROTOCOL_VARIANT',
        fallbackTokens: ['Black Tank'],
      };
    }
    case 'medusa': {
      const htmlFixture = loadCapturedFixture('medusa-next-hoodie-html');
      const entryUrl = 'https://next.medusajs.com/dk/products/hoodie';
      const twinUrl = 'https://next.medusajs.com/store/products';
      return {
        slug,
        entryUrl,
        twinUrl,
        htmlBody: injectPageKeyConfig(htmlFixture.body, {
          provider: 'medusa',
          apiKey: 'pk_test_medusa_000000',
          endpoint: twinUrl,
        }),
        twinBody: buildPageKeyStoreApiProtocolBody('medusa'),
        twinOnlyToken: 'MED-HOODIE-01',
        fallbackTokens: ['Hoodie', 'Medusa Store'],
      };
    }
    case 'algolia': {
      const htmlFixture = loadCapturedFixture('docs-uv-index-html');
      const twinFixture = loadCapturedFixture('algolia-instant-search-apple-api');
      const entryUrl = 'https://latency-dsn.algolia.net/search?q=apple';
      const twinUrl = 'https://latency-dsn.algolia.net/1/indexes/instant_search/query';
      return {
        slug,
        entryUrl,
        twinUrl,
        htmlBody: injectPageKeyConfig(htmlFixture.body, {
          provider: 'algolia',
          appId: 'latency',
          apiKey: 'algolia_public_page_key',
          endpoint: twinUrl,
        }),
        twinBody: twinFixture.body,
        twinOnlyToken: 'MacBook Air',
        fallbackTokens: ['uv', 'Python package'],
      };
    }
    case 'bazaarvoice': {
      const htmlFixture = loadCapturedFixture('giant-defy-bike-html');
      const twinFixture = loadCapturedFixture('bazaarvoice-reviews-ywshts-api');
      const entryUrl = 'https://api.bazaarvoice.com/products/ywshts';
      const twinUrl = 'https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=bv_public_page_key_01&Filter=ProductId:YWSHTS';
      return {
        slug,
        entryUrl,
        twinUrl,
        htmlBody: injectPageKeyConfig(htmlFixture.body, {
          provider: 'bazaarvoice',
          appId: 'YWSHTS',
          apiKey: 'bv_public_page_key_01',
          endpoint: twinUrl,
        }),
        twinBody: twinFixture.body,
        twinOnlyToken: 'Wildly Stronger Handshake',
        fallbackTokens: ['Defy Advanced', 'Giant'],
      };
    }
    case 'yext-locator': {
      const htmlFixture = loadCapturedFixture('bicycleretailer-article-html');
      const twinFixture = loadCapturedFixture('yext-hitchhikers-answers-api');
      const entryUrl = 'https://cdn.yextapis.com/locations/locator';
      const twinUrl = 'https://cdn.yextapis.com/v2/accounts/me/answers/query?api_key=yext_public_page_key_01&v=20220511&experienceKey=yext-help-hitchhikers&input=locator';
      return {
        slug,
        entryUrl,
        twinUrl,
        htmlBody: injectPageKeyConfig(htmlFixture.body, {
          provider: 'yext-locator',
          apiKey: 'yext_public_page_key_01',
          endpoint: twinUrl,
        }),
        twinBody: twinFixture.body,
        twinOnlyToken: 'Create a Locator',
        fallbackTokens: ['Bicycle Retailer'],
      };
    }
    case 'headless-cms-delivery': {
      const htmlFixture = loadCapturedFixture('sanity-docs-content-lake-html');
      const twinFixture = loadCapturedFixture('builder-io-single-page-api');
      const entryUrl = 'https://cdn.builder.io/guides/content-lake';
      const twinUrl = 'https://cdn.builder.io/api/v3/content/page/42f1c11ede97484ebb7e5d2e5386dbad?apiKey=builder_public_page_key_01';
      return {
        slug,
        entryUrl,
        twinUrl,
        pageKeySecret: 'builder_public_page_key_01',
        htmlBody: injectPageKeyConfig(htmlFixture.body, {
          provider: 'builder-io',
          apiKey: 'builder_public_page_key_01',
          endpoint: twinUrl,
        }),
        twinBody: twinFixture.body,
        twinOnlyToken: 'Builder.io Marketecture',
        fallbackTokens: ['Sanity', 'structured content'],
      };
    }
    case 'brightcove': {
      const twinFixture = loadCapturedFixture('brightcove-video-4093643993001-api');
      const twinUrl = 'https://edge.api.brightcove.com/playback/v1/accounts/1752604059001/videos/4093643993001';
      return {
        slug,
        entryUrl: twinUrl,
        twinUrl,
        htmlBody: null,
        twinBody: twinFixture.body,
        twinOnlyToken: 'Tiger filmed in the wilds of India',
        fallbackTokens: ['Tiger filmed in the wilds of India'],
      };
    }
    default:
      throw new Error(`Unknown page-key case: ${slug}`);
  }
}

function mountPageKeyCase(router, spec, options = {}) {
  const entryObj = new URL(spec.entryUrl);
  const twinObj = new URL(spec.twinUrl);
  router.setRobots(entryObj.hostname, options.robotsTxt ?? ALLOW_ALL_ROBOTS);
  router.setRobots(twinObj.hostname, options.robotsTxt ?? ALLOW_ALL_ROBOTS);

  if (spec.htmlBody) {
    router.html(
      (u) => u.hostname.toLowerCase() === entryObj.hostname.toLowerCase() && u.pathname === entryObj.pathname,
      options.htmlBody ?? spec.htmlBody,
    );
  }
  router.route(
    (u) => u.hostname.toLowerCase() === twinObj.hostname.toLowerCase() && u.pathname === twinObj.pathname,
    (u, req) => {
      if (typeof options.onTwinRequest === 'function') {
        const override = options.onTwinRequest(u, req, spec);
        if (override) return override;
      }
      return {
        status: options.twinStatus ?? 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
        body: spec.twinBody,
      };
    },
  );
  return spec;
}

describe('page keys', () => {
  const PAGE_KEY_ADAPTERS = ['ecwid', 'medusa', 'algolia', 'bazaarvoice', 'yext-locator', 'headless-cms-delivery', 'brightcove'];

  test('off by default; opt-in via allowPageKeyTwins', async () => {
    const router = createOutboundRouter();
    const cases = PAGE_KEY_ADAPTERS.map((name) => mountPageKeyCase(router, buildPageKeyCase(name)));

    await withFreshHub({ router }, async (hub) => {
      assert.equal(hub.bindings.EDGEFETCH_ALLOW_PAGE_KEY_TWINS, undefined);

      for (const spec of cases) {
        const twinUrl = new URL(spec.twinUrl);
        const resOff = await hub.scrape({ url: spec.entryUrl, discoverLlmsTxt: false });
        assert.equal(resOff.status, 200, `${spec.slug} should fall back cleanly with 200`);
        assert.equal(resOff.body.ok, true, `${spec.slug} ok=true`);
        if (spec.entryUrl !== spec.twinUrl) {
          assert.equal(
            router.countRequests(twinUrl.hostname, twinUrl.pathname),
            0,
            `${spec.slug} MUST NOT call twinUrl by default when page-key gate is OFF`,
          );
        } else {
          assert.notEqual(
            resOff.body.extractorId,
            spec.slug,
            `${spec.slug} MUST NOT run page-key adapter by default when page-key gate is OFF`,
          );
        }

        const resOn = await hub.scrape({ url: spec.entryUrl, allowPageKeyTwins: true, discoverLlmsTxt: false, noCache: true });
        assert.equal(resOn.status, 200, `${spec.slug} should resolve twin with 200 when opted in`);
        assert.equal(resOn.body.ok, true, `${spec.slug} ok=true`);
        assert.ok(
          router.countRequests(twinUrl.hostname, twinUrl.pathname) >= 1,
          `${spec.slug} MUST call twinUrl when allowPageKeyTwins=true`,
        );

        const corpus = unescapeMarkdown(textCorpus(resOn.body));
        assert.ok(
          corpus.includes(spec.twinOnlyToken),
          `${spec.slug} must include twin-only token "${spec.twinOnlyToken}" when opted in`,
        );
      }
    });
  });

  test('a request can switch them off', async () => {
    const router = createOutboundRouter();
    const ecwid = mountPageKeyCase(router, buildPageKeyCase('ecwid'));
    const algolia = mountPageKeyCase(router, buildPageKeyCase('algolia'));

    await withFreshHub({ router, bindings: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'true' } }, async (hub) => {
      for (const spec of [ecwid, algolia]) {
        const twinObj = new URL(spec.twinUrl);
        const res = await hub.scrape({
          url: spec.entryUrl,
          allowPageKeyTwins: false,
          discoverLlmsTxt: false,
          noCache: true,
        });
        assert.equal(res.status, 200, `${spec.slug} should fall back cleanly when allowPageKeyTwins: false`);
        assert.equal(res.body.ok, true);
        assert.equal(
          router.countRequests(twinObj.hostname, twinObj.pathname),
          0,
          `${spec.slug} per-request allowPageKeyTwins: false must override env EDGEFETCH_ALLOW_PAGE_KEY_TWINS='true'`,
        );
        const corpus = textCorpus(res.body);
        assertContainsAnyTokens(corpus, spec.fallbackTokens, `${spec.slug} fallback`);
        assert.ok(!corpus.includes(spec.twinOnlyToken), `${spec.slug} must not expose ${spec.twinOnlyToken} when overridden false`);
      }
    });
  });

  test('a request can ask for them', async () => {
    const router = createOutboundRouter();
    const algolia = mountPageKeyCase(router, buildPageKeyCase('algolia'));
    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: algolia.entryUrl, allowPageKeyTwins: true, discoverLlmsTxt: false, noCache: true });
      assert.equal(res.status, 200);
      const api = new URL(algolia.twinUrl);
      assert.ok(router.countRequests(api.hostname, api.pathname) >= 1);
      assert.ok(textCorpus(res.body).includes(algolia.twinOnlyToken));
    });
  });

  test('robots.txt still applies', async () => {
    const router = createOutboundRouter();
    const bazaarvoice = mountPageKeyCase(router, buildPageKeyCase('bazaarvoice'));
    const cms = mountPageKeyCase(router, buildPageKeyCase('headless-cms-delivery'));
    const brightcove = mountPageKeyCase(router, buildPageKeyCase('brightcove'));

    const bvTwin = new URL(bazaarvoice.twinUrl);
    const cmsTwin = new URL(cms.twinUrl);
    const bcTwin = new URL(brightcove.twinUrl);
    router.setRobots(bvTwin.hostname, 'User-agent: *\nDisallow: /data/reviews.json\nAllow: /\n');
    router.setRobots(cmsTwin.hostname, 'User-agent: *\nDisallow: /api/v3/content/\nAllow: /\n');
    router.setRobots(bcTwin.hostname, 'User-agent: *\nDisallow: /playback/\n');

    await withFreshHub({ router, allowPageKeyTwins: true }, async (hub) => {
      for (const [spec, twinObj] of [
        [bazaarvoice, bvTwin],
        [cms, cmsTwin],
      ]) {
        const res = await hub.scrape({
          url: spec.entryUrl,
          allowPageKeyTwins: true,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `${spec.slug} must fall back cleanly when twin disallowed by robots.txt`);
        assert.equal(res.body.ok, true);
        assert.equal(
          router.countRequests(twinObj.hostname, twinObj.pathname),
          0,
          `${spec.slug} twin fetch MUST be blocked by robots.txt`,
        );
        const corpus = textCorpus(res.body);
        assertContainsAnyTokens(corpus, spec.fallbackTokens, `${spec.slug} robots fallback`);
        assert.ok(!corpus.includes(spec.twinOnlyToken));
      }

      const bcRes = await hub.scrape({
        url: brightcove.entryUrl,
        allowPageKeyTwins: true,
        discoverLlmsTxt: false,
      });
      assert.equal(bcRes.status, 422);
      assert.equal(bcRes.body.blocked?.reason, 'robots');
      assert.equal(router.countRequests(bcTwin.hostname, bcTwin.pathname), 0);
    });
  });

  test('403, 404 and 500 fall back to the page', async () => {
    const router = createOutboundRouter();
    const ecwid = mountPageKeyCase(router, buildPageKeyCase('ecwid'), { twinStatus: 403 });
    const medusa = mountPageKeyCase(router, buildPageKeyCase('medusa'), { twinStatus: 404 });
    const yext = mountPageKeyCase(router, buildPageKeyCase('yext-locator'), { twinStatus: 500 });

    await withFreshHub({ router, allowPageKeyTwins: true }, async (hub) => {
      for (const spec of [ecwid, medusa, yext]) {
        const res = await hub.scrape({
          url: spec.entryUrl,
          allowPageKeyTwins: true,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `${spec.slug} should return 200 via HTML fallback on twin error`);
        assert.equal(res.body.ok, true);
        assertContainsAnyTokens(textCorpus(res.body), spec.fallbackTokens, `${spec.slug} error fallback`);
      }
    });
  });

  test('bad JSON falls back to the page', async () => {
    const router = createOutboundRouter();
    const algolia = mountPageKeyCase(router, buildPageKeyCase('algolia'), {
      onTwinRequest: () => ({
        status: 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
        body: '{"hits":[{"objectID":"ALG-1601","truncated":',
      }),
    });

    await withFreshHub({ router, allowPageKeyTwins: true }, async (hub) => {
      const res = await hub.scrape({
        url: algolia.entryUrl,
        allowPageKeyTwins: true,
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      assertContainsAnyTokens(textCorpus(res.body), algolia.fallbackTokens, 'algolia malformed json fallback');
    });
  });

  test('a redirect to another host is not followed', async () => {
    const router = createOutboundRouter();
    const evilSinkHost = 'evil-redirect-pagekey.example.org';
    router.json(`https://${evilSinkHost}/steal`, { leaked: true });
    const cms = mountPageKeyCase(router, buildPageKeyCase('headless-cms-delivery'), {
      onTwinRequest: () => ({
        status: 302,
        headers: { location: `https://${evilSinkHost}/steal` },
        body: '',
      }),
    });

    await withFreshHub({ router, allowPageKeyTwins: true }, async (hub) => {
      const res = await hub.scrape({
        url: cms.entryUrl,
        allowPageKeyTwins: true,
        discoverLlmsTxt: false,
      });
      assert.equal(res.status, 200);
      assert.equal(res.body.ok, true);
      assert.equal(
        router.countRequests(evilSinkHost),
        0,
        'Cross-origin 302 redirect from page-key twin must NOT be followed',
      );
      assert.equal(res.rawText.includes(cms.pageKeySecret), false, 'Hub response must not leak page-key token');
      const twinHost = new URL(cms.twinUrl).hostname;
      for (const req of router.getRequests((e) => e.host !== twinHost)) {
        assert.equal(
          getRequestSecretMatch(req, cms.pageKeySecret),
          false,
          `Page-key token leaked to unrelated host ${req.host}`,
        );
      }
      const corpus = textCorpus(res.body);
      assertContainsAnyTokens(corpus, cms.fallbackTokens, 'cms redirect fallback');
      assert.ok(!corpus.includes(cms.twinOnlyToken));
    });
  });
});

describe('page keys with other options', () => {
  test('extract and redaction, with and without page keys', async () => {
    const router = createOutboundRouter();
    const algoliaSpec = buildPageKeyCase('algolia');
    const algoliaHtmlWithPii = injectBeforeBodyClose(
      algoliaSpec.htmlBody,
      '<p>Contact merch@algolia-t3.example.com or call 555-234-5678 for sizing. SSN 123-45-6789.</p>',
    );
    const algolia = mountPageKeyCase(router, algoliaSpec, { htmlBody: algoliaHtmlWithPii });

    const yotpoEntryUrl = 'https://api-cdn.yotpo.com/products/8158162911322';
    const yotpoTwinFixture = loadCapturedFixture('yotpo-widget-reviews-api');
    const yotpoAppKey = 'yotpoappkey00000000';
    const yotpoBaseHtml = loadCapturedFixture('shopify-xkcd-sudo-product-html').body;
    const yotpoHtmlWithPii = injectBeforeBodyClose(
      injectIntoHead(
        yotpoBaseHtml,
        `<script src="https://staticw2.yotpo.com/${yotpoAppKey}/widget.js"></script>`,
      ),
      `<div class="yotpo yotpo-main-widget" data-product-id="8158162911322" data-yotpo-product-id="8158162911322"></div><p>Reviewer email: rider@yotpo-t3.example.org phone 800-555-0199.</p>`,
    );
    router.setRobots('api-cdn.yotpo.com', ALLOW_ALL_ROBOTS);
    router.html(yotpoEntryUrl, yotpoHtmlWithPii);
    router.route(
      (u) => u.hostname.toLowerCase() === 'api-cdn.yotpo.com' && u.pathname.endsWith('/reviews.json'),
      () => ({
        status: yotpoTwinFixture.status,
        headers: yotpoTwinFixture.headers,
        body: yotpoTwinFixture.body,
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      assert.equal(hub.bindings.EDGEFETCH_ALLOW_PAGE_KEY_TWINS, undefined);

      // Explicit allowPageKeyTwins: false opts out cleanly to HTML/JSON-LD
      const resOff = await hub.extract({
        urls: [algolia.entryUrl, yotpoEntryUrl],
        query: 'Python package reviews',
        allowPageKeyTwins: false,
        redactPii: true,
        includeRawContent: true,
        chunksPerSource: 3,
      });

      assert.equal(resOff.status, 200);
      assert.equal(resOff.body.results?.length, 2);

      // Page-key twin endpoint MUST NOT be hit when allowPageKeyTwins is false
      const algoliaTwinUrl = new URL(algolia.twinUrl);
      assert.equal(router.countRequests(algoliaTwinUrl.hostname, algoliaTwinUrl.pathname), 0);

      const algoliaResult = resOff.body.results.find((r) => r.url === algolia.entryUrl);
      assert.ok(algoliaResult, 'Expected Algolia entryUrl in /v1/extract results');
      const algoliaSerialized = JSON.stringify(algoliaResult);
      assert.match(algoliaSerialized, /Python package|uv/i);
      assert.equal(algoliaSerialized.includes(algolia.twinOnlyToken), false);

      // PII scrubbed across all extract results
      const allSerialized = JSON.stringify(resOff.body.results);
      assert.equal(allSerialized.includes('merch@algolia-t3.example.com'), false);
      assert.equal(allSerialized.includes('555-234-5678'), false);
      assert.equal(allSerialized.includes('123-45-6789'), false);
      assert.equal(allSerialized.includes('rider@yotpo-t3.example.org'), false);
      assert.equal(allSerialized.includes('800-555-0199'), false);

      // Explicit opt-in (allowPageKeyTwins: true) upgrades to Algolia twin
      const resOn = await hub.extract({
        urls: [algolia.entryUrl],
        query: 'Apple MacBook Air',
        allowPageKeyTwins: true,
        redactPii: true,
        includeRawContent: true,
        chunksPerSource: 3,
        noCache: true,
      });
      assert.equal(resOn.status, 200);
      assert.ok(router.countRequests(algoliaTwinUrl.hostname, algoliaTwinUrl.pathname) >= 1);
      assert.match(JSON.stringify(resOn.body.results), /MacBook Air/);
    });
  });
});
