// Keys that a page publishes for its own search or shop.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import { ADAPTER_FIXTURES, buildRobotsTxt, registerAdapterFixture } from './adapter-fixtures.mjs';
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
describe('page keys', () => {
  const PAGE_KEY_ADAPTERS = ['ecwid', 'medusa', 'algolia', 'bazaarvoice', 'yext-locator', 'headless-cms-delivery', 'brightcove'];
  const TWIN_ONLY_MARKERS = [
    'ECWID_PAGE_KEY_TWIN_6',
    'MEDUSA_PAGE_KEY_TWIN_11',
    'ALGOLIA_PAGE_KEY_TWIN_16',
    'BAZAARVOICE_PAGE_KEY_TWIN_23',
    'YEXT_PAGE_KEY_TWIN_33',
    'HEADLESS_CMS_SINGLE_DOC_59',
    'BRIGHTCOVE_PAGE_KEY_TWIN_159',
  ];

  test('used by default', async () => {
    const router = createOutboundRouter();
    for (const name of PAGE_KEY_ADAPTERS) {
      registerAdapterFixture(router, ADAPTER_FIXTURES[name]);
    }

    await withFreshHub({ router }, async (hub) => {
      assert.equal(hub.bindings.EDGEFETCH_ALLOW_PAGE_KEY_TWINS, undefined);

      for (let i = 0; i < PAGE_KEY_ADAPTERS.length; i++) {
        const name = PAGE_KEY_ADAPTERS[i];
        const fixture = ADAPTER_FIXTURES[name];
        const twinUrl = new URL(fixture.twinUrl);

        const scrapeTarget = name === 'brightcove' ? fixture.twinUrl : fixture.entryUrl;
        const res = await hub.scrape({ url: scrapeTarget, discoverLlmsTxt: false });
        assert.equal(res.status, 200, `${name} should resolve twin with 200`);
        assert.equal(res.body.ok, true, `${name} ok=true`);

        assert.ok(
          router.countRequests(twinUrl.hostname, twinUrl.pathname) >= 1,
          `${name} MUST call twinUrl by default when page-key gate is ON`,
        );

        const corpus = unescapeMarkdown(textCorpus(res.body));
        if (name === 'medusa') {
          assertContainsAnyTokens(corpus, fixture.expectedTwinTokens, `${name} default twin`);
        } else {
          assert.ok(
            corpus.includes(TWIN_ONLY_MARKERS[i]),
            `${name} must include twin-only marker ${TWIN_ONLY_MARKERS[i]} by default`,
          );
        }
      }
    });
  });

  test('a request can switch them off', async () => {
    const router = createOutboundRouter();
    const ecwid = ADAPTER_FIXTURES.ecwid;
    const algolia = ADAPTER_FIXTURES.algolia;
    registerAdapterFixture(router, ecwid);
    registerAdapterFixture(router, algolia);

    await withFreshHub({ router, bindings: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'true' } }, async (hub) => {
      for (const [fixture, twinMarker] of [
        [ecwid, 'ECWID_PAGE_KEY_TWIN_6'],
        [algolia, 'ALGOLIA_PAGE_KEY_TWIN_16'],
      ]) {
        const twinObj = new URL(fixture.twinUrl);
        const res = await hub.scrape({
          url: fixture.entryUrl,
          allowPageKeyTwins: false,
          discoverLlmsTxt: false,
          noCache: true,
        });
        assert.equal(res.status, 200, `${fixture.slug} should fall back cleanly when allowPageKeyTwins: false`);
        assert.equal(res.body.ok, true);
        assert.equal(
          router.countRequests(twinObj.hostname, twinObj.pathname),
          0,
          `${fixture.slug} per-request allowPageKeyTwins: false must override env EDGEFETCH_ALLOW_PAGE_KEY_TWINS='true'`,
        );
        const corpus = textCorpus(res.body);
        assertContainsAnyTokens(corpus, fixture.expectedFallbackTokens, `${fixture.slug} fallback`);
        assert.ok(!corpus.includes(twinMarker), `${fixture.slug} must not expose ${twinMarker} when overridden false`);
      }
    });
  });

  test('so can the environment, unless the request asks for them', async () => {
    const router1 = createOutboundRouter();
    const algolia = ADAPTER_FIXTURES.algolia;
    registerAdapterFixture(router1, algolia);

    await withFreshHub({ router: router1, bindings: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' } }, async (hub) => {
      const twinObj = new URL(algolia.twinUrl);
      const offRes = await hub.scrape({
        url: algolia.entryUrl,
        discoverLlmsTxt: false,
        noCache: true,
      });
      assert.equal(offRes.status, 200);
      assert.equal(router1.countRequests(twinObj.hostname, twinObj.pathname), 0, 'EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false" must block twin');
      assert.ok(!textCorpus(offRes.body).includes('ALGOLIA_PAGE_KEY_TWIN_16'));

      const onRes = await hub.scrape({
        url: algolia.entryUrl,
        allowPageKeyTwins: true,
        discoverLlmsTxt: false,
        noCache: true,
      });
      assert.equal(onRes.status, 200);
      assert.ok(
        router1.countRequests(twinObj.hostname, twinObj.pathname) >= 1,
        'Explicit allowPageKeyTwins: true should override EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false"',
      );
      assert.ok(textCorpus(onRes.body).includes('ALGOLIA_PAGE_KEY_TWIN_16'));
    });

    const router2 = createOutboundRouter();
    const ecwid = ADAPTER_FIXTURES.ecwid;
    registerAdapterFixture(router2, ecwid);

    await withFreshHub({ router: router2, bindings: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '0' } }, async (hub) => {
      const twinObj = new URL(ecwid.twinUrl);
      const res = await hub.scrape({ url: ecwid.entryUrl, discoverLlmsTxt: false, noCache: true });
      assert.equal(res.status, 200);
      assert.equal(
        router2.countRequests(twinObj.hostname, twinObj.pathname),
        0,
        'EDGEFETCH_ALLOW_PAGE_KEY_TWINS="0" should opt out of the Ecwid twin endpoint',
      );
      assert.ok(!unescapeMarkdown(textCorpus(res.body)).includes('ECWID_PAGE_KEY_TWIN_6'));
    });
  });

  test('robots.txt still applies', async () => {
    const router = createOutboundRouter();
    const bazaarvoice = ADAPTER_FIXTURES.bazaarvoice;
    const brightcove = ADAPTER_FIXTURES.brightcove;
    registerAdapterFixture(router, bazaarvoice);
    registerAdapterFixture(router, brightcove);

    const bvTwin = new URL(bazaarvoice.twinUrl);
    const bcTwin = new URL(brightcove.twinUrl);
    router.setRobots(bvTwin.hostname, buildRobotsTxt({ disallow: ['/data/reviews.json'] }));
    router.setRobots(bcTwin.hostname, buildRobotsTxt({ disallow: ['/playback/'] }));

    await withFreshHub({ router, allowPageKeyTwins: true }, async (hub) => {
      for (const [fixture, twinObj, marker] of [
        [bazaarvoice, bvTwin, 'BAZAARVOICE_PAGE_KEY_TWIN_23'],
        [brightcove, bcTwin, 'BRIGHTCOVE_PAGE_KEY_TWIN_159'],
      ]) {
        const res = await hub.scrape({
          url: fixture.entryUrl,
          allowPageKeyTwins: true,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `${fixture.slug} must fall back cleanly when twin disallowed by robots.txt`);
        assert.equal(res.body.ok, true);
        assert.equal(
          router.countRequests(twinObj.hostname, twinObj.pathname),
          0,
          `${fixture.slug} twin fetch MUST be blocked by robots.txt`,
        );
        const corpus = textCorpus(res.body);
        assertContainsAnyTokens(corpus, fixture.expectedFallbackTokens, `${fixture.slug} robots fallback`);
        assert.ok(!corpus.includes(marker));
      }
    });
  });

  test('403, 404 and 500 fall back to the page', async () => {
    const router = createOutboundRouter();
    const ecwid = ADAPTER_FIXTURES.ecwid;
    const medusa = ADAPTER_FIXTURES.medusa;
    const yext = ADAPTER_FIXTURES['yext-locator'];

    registerAdapterFixture(router, ecwid, { twinStatus: 403 });
    registerAdapterFixture(router, medusa, { twinStatus: 404 });
    registerAdapterFixture(router, yext, { twinStatus: 500 });

    await withFreshHub({ router, allowPageKeyTwins: true }, async (hub) => {
      for (const fixture of [ecwid, medusa, yext]) {
        const res = await hub.scrape({
          url: fixture.entryUrl,
          allowPageKeyTwins: true,
          discoverLlmsTxt: false,
        });
        assert.equal(res.status, 200, `${fixture.slug} should return 200 via HTML fallback on twin error`);
        assert.equal(res.body.ok, true);
        assertContainsAnyTokens(textCorpus(res.body), fixture.expectedFallbackTokens, `${fixture.slug} error fallback`);
      }
    });
  });

  test('bad JSON falls back to the page', async () => {
    const router = createOutboundRouter();
    const algolia = ADAPTER_FIXTURES.algolia;
    registerAdapterFixture(router, algolia, {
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
      assertContainsAnyTokens(textCorpus(res.body), algolia.expectedFallbackTokens, 'algolia malformed json fallback');
    });
  });

  test('a redirect to another host is not followed', async () => {
    const router = createOutboundRouter();
    const cms = ADAPTER_FIXTURES['headless-cms-delivery'];
    const evilSinkHost = 'evil-redirect-pagekey.example.org';
    router.json(`https://${evilSinkHost}/steal`, { leaked: true });
    registerAdapterFixture(router, cms, {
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
      assert.equal(res.rawText.includes('cf_delivery_demo_59'), false, 'Hub response must not leak page-key token');
      const twinHost = new URL(cms.twinUrl).hostname;
      for (const req of router.getRequests((e) => e.host !== twinHost)) {
        assert.equal(
          getRequestSecretMatch(req, 'cf_delivery_demo_59'),
          false,
          `Page-key token leaked to unrelated host ${req.host}`,
        );
      }
      const corpus = textCorpus(res.body);
      assertContainsAnyTokens(corpus, cms.expectedFallbackTokens, 'cms redirect fallback');
      assert.ok(!corpus.includes('HEADLESS_CMS_SINGLE_DOC_59'));
    });
  });
});

describe('page keys with other options', () => {

  test('extract and redaction, with and without page keys', async () => {
    const router = createOutboundRouter();
    const algolia = ADAPTER_FIXTURES.algolia;
    const yotpo = ADAPTER_FIXTURES.yotpo;

    const algoliaWithPii = {
      ...algolia,
      htmlBody: algolia.htmlBody.replace(
        '</main>',
        '<p>Contact merch@algolia-t3.example.com or call 555-234-5678 for sizing. SSN 123-45-6789.</p></main>',
      ),
    };
    const yotpoWithPii = {
      ...yotpo,
      htmlBody: yotpo.htmlBody.replace(
        '</main>',
        '<p>Reviewer email: rider@yotpo-t3.example.org phone 800-555-0199.</p></main>',
      ),
    };

    registerAdapterFixture(router, algoliaWithPii);
    registerAdapterFixture(router, yotpoWithPii);

    await withFreshHub({ router }, async (hub) => {
      assert.equal(hub.bindings.EDGEFETCH_ALLOW_PAGE_KEY_TWINS, undefined);

      // Explicit allowPageKeyTwins: false opts out cleanly to HTML/JSON-LD
      const resOff = await hub.extract({
        urls: [algolia.entryUrl, yotpo.entryUrl],
        query: 'gravel tires reviews',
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
      assert.match(algoliaSerialized, /Pathfinder Pro 700x42 Tubeless Tire/);
      assert.equal(algoliaSerialized.includes('ALGOLIA_PAGE_KEY_TWIN_16'), false);

      // PII scrubbed across all extract results
      const allSerialized = JSON.stringify(resOff.body.results);
      assert.equal(allSerialized.includes('merch@algolia-t3.example.com'), false);
      assert.equal(allSerialized.includes('555-234-5678'), false);
      assert.equal(allSerialized.includes('123-45-6789'), false);
      assert.equal(allSerialized.includes('rider@yotpo-t3.example.org'), false);
      assert.equal(allSerialized.includes('800-555-0199'), false);

      // Default ON (allowPageKeyTwins omitted) upgrades to Algolia twin
      const resOn = await hub.extract({
        urls: [algolia.entryUrl],
        query: 'gravel tires Pathfinder',
        redactPii: true,
        includeRawContent: true,
        chunksPerSource: 3,
        noCache: true,
      });
      assert.equal(resOn.status, 200);
      assert.ok(router.countRequests(algoliaTwinUrl.hostname, algoliaTwinUrl.pathname) >= 1);
      assert.match(JSON.stringify(resOn.body.results), /ALGOLIA_PAGE_KEY_TWIN_16/);
    });
  });
});

describe('getting around the setting', () => {

  test('headers, query parameters and odd values do not change the setting', async () => {
    const algolia = ADAPTER_FIXTURES.algolia;
    const twinHost = new URL(algolia.twinUrl).hostname;
    const twinPath = new URL(algolia.twinUrl).pathname;

    const router1 = createOutboundRouter();
    registerAdapterFixture(router1, algolia);
    await withFreshHub({ router: router1, bindings: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'false' } }, async (hub) => {
      const attempts = [
        () => hub.scrape({ url: algolia.entryUrl, noCache: true }, { headers: { 'x-allow-page-key-twins': 'true' } }),
        () =>
          hub.fetch('/v1/scrape?allowPageKeyTwins=true', {
            method: 'POST',
            headers: { authorization: `Bearer ${hub.callerToken}`, 'content-type': 'application/json' },
            body: JSON.stringify({ url: algolia.entryUrl, noCache: true }),
          }),
        () => hub.scrape({ url: algolia.entryUrl, allowPageKeyTwins: 'true', noCache: true }),
        () => hub.scrape({ url: algolia.entryUrl, AllowPageKeyTwins: true, noCache: true }),
      ];
      for (const run of attempts) {
        router1.clearLog();
        const res = await run();
        assert.equal(res.status, 200);
        assert.equal(router1.countRequests(twinHost, twinPath), 0);
      }
    });

    const router2 = createOutboundRouter();
    registerAdapterFixture(router2, algolia);
    await withFreshHub({ router: router2, bindings: { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: 'true' } }, async (hub) => {
      const res = await hub.scrape({ url: algolia.entryUrl, allowPageKeyTwins: false, noCache: true });
      assert.equal(res.status, 200);
      assert.equal(router2.countRequests(twinHost, twinPath), 0);
    });
  });
});
