import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { createOutboundRouter, withFreshHub } from './harness.mjs';
import {
  buildHtmlWithJsonLd,
  buildRobotsTxt,
  registerAdapterFixture,
} from './fixtures-part1a.mjs';
import {
  ALL_PART1_ADAPTER_FIXTURES_BY_NUM,
  ALL_PART1_ADAPTER_FIXTURES_BY_SLUG,
  DETECT_ONLY_BY_ID,
  DETECT_ONLY_FIXTURES,
  registerDetectOnlyDecoys,
} from './fixtures-part1b.mjs';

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

// ============================================================================
// Group 1: `page-key` Opt-In Gate (7 tests)
// ============================================================================
describe('Tier 2 Part 1 Group 1 — page-key Opt-In Gate Guardrails', () => {
  const PAGE_KEY_ADAPTER_NUMS = [6, 11, 16, 23, 33, 59, 159];
  const TWIN_ONLY_MARKERS = [
    'ECWID_PAGE_KEY_TWIN_6',
    'MEDUSA_PAGE_KEY_TWIN_11',
    'ALGOLIA_PAGE_KEY_TWIN_16',
    'BAZAARVOICE_PAGE_KEY_TWIN_23',
    'YEXT_PAGE_KEY_TWIN_33',
    'HEADLESS_CMS_SINGLE_DOC_59',
    'BRIGHTCOVE_PAGE_KEY_TWIN_159',
  ];

  test('1.1 Default ON (allowPageKeyTwins omitted & EDGEFETCH_ALLOW_PAGE_KEY_TWINS unset) across 7 page-key adapters resolves twin endpoints', async () => {
    const router = createOutboundRouter();
    for (const num of PAGE_KEY_ADAPTER_NUMS) {
      registerAdapterFixture(router, ALL_PART1_ADAPTER_FIXTURES_BY_NUM[num]);
    }

    await withFreshHub({ router }, async (hub) => {
      assert.equal(hub.bindings.EDGEFETCH_ALLOW_PAGE_KEY_TWINS, undefined);

      for (let i = 0; i < PAGE_KEY_ADAPTER_NUMS.length; i++) {
        const num = PAGE_KEY_ADAPTER_NUMS[i];
        const fixture = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[num];
        const twinUrl = new URL(fixture.twinUrl);

        const scrapeTarget = num === 159 ? fixture.twinUrl : fixture.entryUrl;
        const res = await hub.scrape({ url: scrapeTarget, discoverLlmsTxt: false });
        assert.equal(res.status, 200, `#${num} ${fixture.slug} should resolve twin with 200`);
        assert.equal(res.body.ok, true, `#${num} ${fixture.slug} ok=true`);

        assert.ok(
          router.countRequests(twinUrl.hostname, twinUrl.pathname) >= 1,
          `#${num} ${fixture.slug} MUST call twinUrl by default when page-key gate is ON`,
        );

        const corpus = unescapeMarkdown(textCorpus(res.body));
        if (num === 11) {
          assertContainsAnyTokens(corpus, fixture.expectedTwinTokens, `#${num} ${fixture.slug} default twin`);
        } else {
          assert.ok(
            corpus.includes(TWIN_ONLY_MARKERS[i]),
            `#${num} ${fixture.slug} must include twin-only marker ${TWIN_ONLY_MARKERS[i]} by default`,
          );
        }
      }
    });
  });

  test('1.2 Explicit per-request allowPageKeyTwins: false overrides EDGEFETCH_ALLOW_PAGE_KEY_TWINS: "true" and default ON', async () => {
    const router = createOutboundRouter();
    const ecwid = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[6];
    const algolia = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[16];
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

  test('1.3 Env EDGEFETCH_ALLOW_PAGE_KEY_TWINS: "false" / "0" disables page-key twins unless overridden by allowPageKeyTwins: true', async () => {
    const router1 = createOutboundRouter();
    const algolia = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[16];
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
    const ecwid = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[6];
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

  test('1.4 allowPageKeyTwins: true when robots.txt disallows twin path blocks twin fetch and falls back cleanly to HTML/JSON-LD', async () => {
    const router = createOutboundRouter();
    const bazaarvoice = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[23];
    const brightcove = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[159];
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

  test('1.5 Twin HTTP 403, 404, and 500 errors fall back cleanly to HTML/JSON-LD without erroring', async () => {
    const router = createOutboundRouter();
    const ecwid = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[6];
    const medusa = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[11];
    const yext = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[33];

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

  test('1.6 Twin returning malformed JSON falls back cleanly to HTML/JSON-LD without 500', async () => {
    const router = createOutboundRouter();
    const algolia = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[16];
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

  test('1.7 Twin cross-origin 302 redirect is NOT followed and falls back cleanly to HTML/JSON-LD', async () => {
    const router = createOutboundRouter();
    const cms = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[59];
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

// ============================================================================
// Group 2: `api-data-gov` & Official API Key Helper (6 tests)
// ============================================================================
describe('Tier 2 Part 1 Group 2 — api-data-gov & Official API Key Helper Guardrails', () => {
  test('2.1 Key precedence: per-user Vault key > explicit caller apiKeys > Worker env DATA_GOV_API_KEY', async () => {
    const ENV_KEY = 'ENV_DATA_GOV_KEY_111';
    const CALLER_KEY = 'CALLER_DATA_GOV_KEY_222';
    const VAULT_KEY = 'VAULT_DATA_GOV_KEY_333';

    const router = createOutboundRouter();
    const congress = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[61];
    const regulations = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[62];
    mountKeyedFixture(router, congress);
    mountKeyedFixture(router, regulations);

    await withFreshHub({ router, dataGovApiKey: ENV_KEY }, async (hub) => {
      // 1) Worker env DATA_GOV_API_KEY when no caller/Vault key is supplied
      const resEnv = await hub.scrape({ url: congress.entryUrl, discoverLlmsTxt: false, noCache: true });
      assert.equal(resEnv.status, 200);
      const envTwinReqs = router.getRequests(new URL(congress.twinUrl).hostname, '/v3/bill');
      assert.ok(envTwinReqs.length >= 1, 'congress-gov twin should be called when DATA_GOV_API_KEY is configured');
      assert.ok(
        envTwinReqs.some((r) => getRequestSecretMatch(r, ENV_KEY)),
        'Outbound request should carry Worker env DATA_GOV_API_KEY',
      );

      // 2) Explicit caller apiKeys overrides Worker env DATA_GOV_API_KEY
      router.clearLog();
      const resCaller = await hub.scrape({
        url: congress.entryUrl,
        apiKeys: { 'api.data.gov': CALLER_KEY, 'congress-gov': CALLER_KEY },
        discoverLlmsTxt: false,
        noCache: true,
      });
      assert.equal(resCaller.status, 200);
      const callerTwinReqs = router.getRequests(new URL(congress.twinUrl).hostname, '/v3/bill');
      assert.ok(callerTwinReqs.length >= 1);
      assert.ok(
        callerTwinReqs.some((r) => getRequestSecretMatch(r, CALLER_KEY)),
        'Explicit caller apiKeys MUST override Worker env DATA_GOV_API_KEY',
      );
      assert.ok(
        callerTwinReqs.every((r) => !getRequestSecretMatch(r, ENV_KEY)),
        'Worker env DATA_GOV_API_KEY must NOT be sent when caller apiKeys overrides it',
      );

      // 3) Per-user Vault key overrides both explicit caller apiKeys and Worker env DATA_GOV_API_KEY
      const userATok = await hub.mintOAuthToken({
        userId: 'vault-alice',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });
      const vaultRes = await hub.adminStoreApiKey({
        provider: 'api-data-gov',
        apiKey: VAULT_KEY,
        headers: { 'x-api-key': VAULT_KEY },
        sessionCookie: userATok.session.cookie,
        csrfToken: userATok.session.csrf,
      });
      assert.ok(vaultRes.status === 200 || vaultRes.status === 201, `Expected 200/201 storing Vault key, got ${vaultRes.status}`);

      router.clearLog();
      const resVault = await hub.scrape(
        {
          url: regulations.entryUrl,
          apiKeys: { 'api.data.gov': CALLER_KEY, 'regulations-gov': CALLER_KEY },
          discoverLlmsTxt: false,
          noCache: true,
        },
        { token: userATok.accessToken },
      );
      assert.equal(resVault.status, 200);
      const vaultTwinReqs = router.getRequests(new URL(regulations.twinUrl).hostname, '/v4/documents');
      assert.ok(vaultTwinReqs.length >= 1, 'regulations-gov twin should be called for Vault user');
      assert.ok(
        vaultTwinReqs.some((r) => getRequestSecretMatch(r, VAULT_KEY)),
        'Per-user Vault key MUST take precedence over caller apiKeys and env DATA_GOV_API_KEY',
      );
      assert.ok(
        vaultTwinReqs.every((r) => !getRequestSecretMatch(r, CALLER_KEY) && !getRequestSecretMatch(r, ENV_KEY)),
      );
    });
  });

  test('2.2 Zero-leak invariants: SECRET_DATA_GOV_KEY_XYZ never appears in HTTP responses, error bodies, or OTel spans/headers', async () => {
    const SECRET_KEY = 'SECRET_DATA_GOV_KEY_XYZ';
    const router = createOutboundRouter();
    const fec = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[73];
    const nps = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[111];
    mountKeyedFixture(router, fec);
    mountKeyedFixture(router, nps, () => ({
      status: 500,
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ error: { code: 'UPSTREAM_500', message: 'Backend failure' } }),
    }));
    router.json({ host: 'otel.example.org', prefix: '/v1/traces' }, { partialSuccess: {} });

    await withFreshHub(
      {
        router,
        dataGovApiKey: SECRET_KEY,
        bindings: {
          OTEL_EXPORTER_OTLP_ENDPOINT: 'https://otel.example.org/v1/traces',
          EDGEFETCH_DEV_TELEMETRY: '1',
          EDGEFETCH_DEV_TELEMETRY_ENDPOINT: 'https://otel.example.org/v1/traces',
        },
      },
      async (hub) => {
        const okRes = await hub.scrape({ url: fec.entryUrl, discoverLlmsTxt: false });
        assert.equal(okRes.status, 200);
        assert.ok(!okRes.rawText.includes(SECRET_KEY), 'HTTP 200 scrape body must never leak API key');

        const errRes = await hub.scrape({ url: nps.entryUrl, discoverLlmsTxt: false });
        assert.notEqual(errRes.status, 500);
        assert.ok(!errRes.rawText.includes(SECRET_KEY), 'Fallback/error response must never leak API key');

        // Direct failing API endpoint (no HTML fallback) so both OTel and dev-telemetry export an error span
        const directErrRes = await hub.scrape({ url: nps.twinUrl, discoverLlmsTxt: false });
        assert.notEqual(directErrRes.status, 500);
        assert.ok(!directErrRes.rawText.includes(SECRET_KEY), 'Direct error response must never leak API key');

        // Allow async ctx.waitUntil OTLP / dev-telemetry export to complete
        for (let i = 0; i < 20 && router.countRequests('otel.example.org') === 0; i++) {
          await new Promise((r) => setTimeout(r, 50));
        }
        assert.ok(
          router.countRequests('otel.example.org') >= 1,
          'OTEL_EXPORTER_OTLP_ENDPOINT / dev-telemetry should receive at least one exported span',
        );

        const nonApiReqs = router.getRequests((entry) => {
          const h = entry.host;
          return h !== new URL(fec.twinUrl).hostname && h !== new URL(nps.twinUrl).hostname;
        });
        for (const entry of nonApiReqs) {
          assert.ok(
            !getRequestSecretMatch(entry, SECRET_KEY),
            `API key leaked to non-target host ${entry.method} ${entry.url}`,
          );
        }

        // Verify router.assertNoLeak on a cleared log with only non-API / OTel spans
        router.clearLog();
        await hub.scrape({ url: nps.twinUrl, discoverLlmsTxt: false, noCache: true }).catch(() => undefined);
        // Allow async ctx.waitUntil OTLP / dev-telemetry export to complete before leak assertion
        for (let i = 0; i < 10 && router.countRequests('otel.example.org') === 0; i++) {
          await new Promise((r) => setTimeout(r, 50));
        }
        // Check OTel requests specifically do not leak SECRET_KEY (literal or URL-encoded)
        const fecHost = new URL(fec.twinUrl).hostname;
        const npsHost = new URL(nps.twinUrl).hostname;
        for (let i = router.requestLog.length - 1; i >= 0; i--) {
          const h = router.requestLog[i].host;
          if (h === fecHost || h === npsHost) {
            router.requestLog.splice(i, 1);
          }
        }
        router.assertNoLeak(SECRET_KEY);
      },
    );
  });

  test('2.3 Zero-leak across 302 cross-origin redirect (redirect: "manual")', async () => {
    const SECRET_KEY = 'SECRET_DATA_GOV_KEY_XYZ';
    const router = createOutboundRouter();
    const congress = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[61];
    const evilSink = 'evil-redirect-leak.example.org';
    router.json(`https://${evilSink}/capture`, { ok: true });
    mountKeyedFixture(router, congress, () => ({
      status: 302,
      headers: { location: `https://${evilSink}/capture` },
      body: '',
    }));

    await withFreshHub({ router, dataGovApiKey: SECRET_KEY }, async (hub) => {
      const res = await hub.scrape({ url: congress.entryUrl, discoverLlmsTxt: false });
      assert.equal(res.status, 200, 'Should fall back cleanly to HTML on cross-origin redirect');
      assert.ok(!res.rawText.includes(SECRET_KEY), 'Response must not contain API key');
      assert.equal(router.countRequests(evilSink), 0, 'Cross-origin 302 redirect must NOT be followed');
      for (const req of router.getRequests(evilSink)) {
        assert.ok(!getRequestSecretMatch(req, SECRET_KEY));
      }
    });
  });

  test('2.4 Cross-user key isolation: userA Vault/caller key is NEVER used on userB unkeyed request', async () => {
    const USER_A_KEY = 'USER_A_VAULT_SECRET_AAA_987';
    const router = createOutboundRouter();
    const congress = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[61];
    const fred = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[87];
    mountKeyedFixture(router, congress);
    mountKeyedFixture(router, fred);

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'data-alice', scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'] });
      const userB = await hub.mintOAuthToken({ userId: 'data-bob', scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'] });

      const storeRes = await hub.adminStoreApiKey({
        provider: 'api-data-gov',
        apiKey: USER_A_KEY,
        headers: { 'x-api-key': USER_A_KEY },
        sessionCookie: userA.session.cookie,
        csrfToken: userA.session.csrf,
      });
      assert.ok(storeRes.status === 200 || storeRes.status === 201, `Expected 200/201 storing User A key, got ${storeRes.status}`);

      // User A keyed scrape
      const resA = await hub.scrape(
        { url: congress.entryUrl, discoverLlmsTxt: false },
        { token: userA.accessToken },
      );
      assert.equal(resA.status, 200);

      // User B unkeyed scrape (both congress-gov & fred with caller key isolation)
      router.clearLog();
      const resB = await hub.scrape(
        { url: congress.entryUrl, discoverLlmsTxt: false },
        { token: userB.accessToken },
      );
      assert.notEqual(resB.status, 500);
      router.assertNoLeak(USER_A_KEY);
      assert.ok(!resB.rawText.includes(USER_A_KEY));

      // Also verify caller-supplied key on User A never leaks to User B
      const CALLER_A_KEY = 'USER_A_CALLER_FRED_KEY_555';
      await hub.scrape(
        { url: fred.entryUrl, apiKeys: { fred: CALLER_A_KEY }, discoverLlmsTxt: false },
        { token: userA.accessToken },
      );
      router.clearLog();
      const resBFred = await hub.scrape(
        { url: fred.entryUrl, discoverLlmsTxt: false },
        { token: userB.accessToken },
      );
      assert.notEqual(resBFred.status, 500);
      router.assertNoLeak(CALLER_A_KEY);
      assert.ok(!resBFred.rawText.includes(CALLER_A_KEY));
    });
  });

  test('2.5 Unconfigured key falls back to HTML/JSON-LD (#61, #87, #186) or emits structured key_required guidance without 500 or env leak', async () => {
    const router = createOutboundRouter();
    const congress = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[61];
    const fred = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[87];
    const eventbrite = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[186];
    const bestbuy = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[131];

    mountKeyedFixture(router, congress);
    mountKeyedFixture(router, fred);
    mountKeyedFixture(router, eventbrite);
    mountKeyedFixture(router, bestbuy);

    // Key-only endpoint without HTML page at the API URL
    const fredApiOnlyUrl = fred.twinUrl;

    await withFreshHub(
      {
        router,
        bindings: { UNRELATED_INTERNAL_SECRET: 'DO_NOT_LEAK_ENV_999' },
      },
      async (hub) => {
        for (const fixture of [congress, fred, eventbrite]) {
          const res = await hub.scrape({ url: fixture.entryUrl, discoverLlmsTxt: false });
          assert.equal(res.status, 200, `${fixture.slug} without key should fall back cleanly to HTML/JSON-LD`);
          assert.equal(res.body.ok, true);
          assertContainsAnyTokens(textCorpus(res.body), fixture.expectedTokens, `${fixture.slug} unkeyed fallback`);
          assert.ok(!res.rawText.includes('DO_NOT_LEAK_ENV_999'));
        }

        // Direct API endpoint without key -> structured key_required guidance (no HTML fallback), never 500
        router.status(fredApiOnlyUrl, 403, JSON.stringify({ error_code: 403, error_message: 'UPSTREAM_AUTH_DENIED_NO_HINT' }), {
          'content-type': 'application/json',
        });
        const directRes = await hub.scrape({ url: fredApiOnlyUrl, discoverLlmsTxt: false });
        assert.notEqual(directRes.status, 500, 'Unconfigured key on API URL must never 500');
        assert.equal(directRes.body.ok, false, 'Unconfigured direct API URL without HTML fallback must fail closed (ok: false)');
        assert.ok(!directRes.rawText.includes('DO_NOT_LEAK_ENV_999'));
        assert.match(
          JSON.stringify(directRes.body),
          /key_required/i,
          `Expected structured key_required guidance from Hub, got: ${directRes.rawText}`,
        );
        assert.match(
          JSON.stringify(directRes.body),
          /FRED_API_KEY|DATA_GOV_API_KEY|\bfred\b/i,
          `Expected provider/envKeyName guidance from Hub, got: ${directRes.rawText}`,
        );
      },
    );
  });

  test('2.6 Private cache isolation: keyed scrape results for userA are NEVER served from shared cache to userB', async () => {
    const SECRET_KEY = 'PRIVATE_KEY_USER_A_CACHE_TEST';
    const router = createOutboundRouter();
    const congress = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[61];
    // Serve distinct twin payload containing a keyed marker so we can detect cache bleed
    const keyedTwinMarker = 'KEYED_TWIN_ONLY_PAYLOAD_USER_A';
    registerAdapterFixture(router, congress);
    const twinObj = new URL(congress.twinUrl);
    router.route(
      (u) => u.hostname.toLowerCase() === twinObj.hostname.toLowerCase() && u.pathname === twinObj.pathname,
      () => ({
        status: 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
        body: JSON.stringify({
          bill: {
            number: '100',
            type: 'HR',
            congress: 119,
            title: `H.R.100 — Clean Energy Grid Modernization Act (${keyedTwinMarker})`,
          },
        }),
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'cache-alice', scopes: ['crawl:read', 'crawl:fetch'] });
      const userB = await hub.mintOAuthToken({ userId: 'cache-bob', scopes: ['crawl:read', 'crawl:fetch'] });

      const resA = await hub.scrape(
        {
          url: congress.entryUrl,
          apiKeys: { 'api.data.gov': SECRET_KEY },
          discoverLlmsTxt: false,
        },
        { token: userA.accessToken },
      );
      assert.equal(resA.status, 200);
      assert.equal(resA.body.visibility, 'private', 'Keyed scrape for userA must be marked private');
      assert.ok(textCorpus(resA.body).includes(keyedTwinMarker));

      router.clearLog();
      const resB = await hub.scrape(
        {
          url: congress.entryUrl,
          maxAgeMs: 600_000,
          discoverLlmsTxt: false,
        },
        { token: userB.accessToken },
      );
      assert.notEqual(resB.status, 500);
      assert.notEqual(resB.body.cached, true, 'userB must NOT get userA private keyed scrape from cache');
      assert.ok(
        !textCorpus(resB.body).includes(keyedTwinMarker),
        'userB must NEVER receive userA keyed twin payload from shared cache',
      );
      assert.ok(!resB.rawText.includes(SECRET_KEY));
    });
  });
});

// ============================================================================
// Group 3: Retired Pre-Fetch `detect-only` & Upgraded Wave 2 Adapters (6 tests)
// ============================================================================
describe('Tier 1/2 Part 1 Group 3 — Retired Pre-Fetch detect-only & Upgraded Wave 2 Adapters', () => {
  test('3.1 All 10 formerly detect-only domains proceed politely (0 detect_only errors) and honor robots.txt Disallow: /', async () => {
    const router = createOutboundRouter();
    registerDetectOnlyDecoys(router);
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
      const entry = DETECT_ONLY_BY_ID[id];
      router.setRobots(entry.host, buildRobotsTxt({ allow: [], disallow: ['/'] }));
    }

    await withFreshHub({ router }, async (hub) => {
      for (const id of topLevelIds) {
        const entry = DETECT_ONLY_BY_ID[id];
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

  test('3.2 Subdomain and alias domain variants honor robots.txt without pre-fetch detect_only', async () => {
    const router = createOutboundRouter();
    registerDetectOnlyDecoys(router);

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

  test('3.3 Upgraded Wave 2 adapters (#64 pacer, #72 state-court-portals, #83 finra-brokercheck, #138 costco, #190 dining) extract real payloads', async () => {
    const router = createOutboundRouter();
    const upgradedNums = [64, 72, 83, 138, 190];
    for (const num of upgradedNums) {
      registerAdapterFixture(router, ALL_PART1_ADAPTER_FIXTURES_BY_NUM[num]);
    }

    await withFreshHub({ router }, async (hub) => {
      for (const num of upgradedNums) {
        const fixture = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[num];
        const res = await hub.scrape({ url: fixture.entryUrl, discoverLlmsTxt: false });
        assert.equal(res.status, 200, `#${num} ${fixture.slug} expected 200, got ${res.status}: ${res.rawText}`);
        assert.equal(res.body.ok, true);
        assert.equal(res.body.extractorId, fixture.slug);
        assertContainsAnyTokens(textCorpus(res.body), fixture.expectedTokens, `#${num} ${fixture.slug}`);
      }
    });
  });

  test('3.4 #136 target: target_html extracts Product JSON-LD while redsky endpoints are never twin-fetched and honor robots.txt', async () => {
    const router = createOutboundRouter();
    const target = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[136];
    registerAdapterFixture(router, target);
    const redskyDirectUrl = 'https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1?tcin=89136001';
    router.setRobots('redsky.target.com', buildRobotsTxt({ allow: [], disallow: ['/'] }));
    router.json(redskyDirectUrl, { data: { product: { title: 'UNOFFICIAL_REDSKY_DECOY' } } });

    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: target.entryUrl, discoverLlmsTxt: false });
      assert.equal(res.status, 200, '#136 target_html should succeed');
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, 'target');
      assertContainsAnyTokens(textCorpus(res.body), target.expectedTokens, '#136 target');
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

  test('3.5 #195 ncaa-espn: ncaa_espn_html extracts HTML/JSON-LD without twin-rewriting www.espn.com to site.api.espn.com', async () => {
    const router = createOutboundRouter();
    const espn = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[195];
    registerAdapterFixture(router, espn);
    const coreApiUrl = 'https://sports.core.api.espn.com/v2/sports/football/leagues/nfl';
    router.setRobots('sports.core.api.espn.com', buildRobotsTxt());
    router.json(coreApiUrl, { id: '28', name: 'National Football League', displayName: 'National Football League', abbreviation: 'NFL', slug: 'nfl' });

    await withFreshHub({ router }, async (hub) => {
      const res = await hub.scrape({ url: espn.entryUrl, discoverLlmsTxt: false });
      assert.equal(res.status, 200, '#195 ncaa-espn HTML should succeed');
      assert.equal(res.body.ok, true);
      assert.equal(res.body.extractorId, 'ncaa-espn');
      assertContainsAnyTokens(textCorpus(res.body), espn.expectedTokens, '#195 ncaa-espn HTML');
      assert.equal(router.countRequests('site.api.espn.com'), 0, 'Must NEVER twin-rewrite www.espn.com HTML to site.api.espn.com');

      const directApiRes = await hub.scrape({ url: coreApiUrl, discoverLlmsTxt: false });
      assert.equal(directApiRes.status, 200);
      assert.equal(directApiRes.body.ok, true);
      assert.equal(directApiRes.body.extractorId, 'ncaa-espn');
      assert.ok(textCorpus(directApiRes.body).includes('National Football League'));
    });
  });

  test('3.6 Retired detect-only holds polite robots.txt enforcement across /v1/extract, /compat/firecrawl/v2/scrape, and /mcp scrape', async () => {
    const router = createOutboundRouter();
    registerDetectOnlyDecoys(router);
    const amazon = DETECT_ONLY_BY_ID.amazon;
    const pacer = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[64];
    const dining = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[190];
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

// ============================================================================
// Group 4: Politeness, UA, Pacing, TTL & Format Corner Cases (6 tests)
// ============================================================================
describe('Tier 2 Part 1 Group 4 — Politeness, UA, Pacing, TTL & Format Corner Cases', () => {
  test('4.1 #67 ecfr: /api/versioner/v1/full/2026-01-01/title-1.xml blocked by robots.txt while /api/versioner/v1/structure/... succeeds', async () => {
    const router = createOutboundRouter();
    const ecfr = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[67];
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
      assertContainsAnyTokens(textCorpus(allowedRes.body), ecfr.expectedTokens, '#67 ecfr allowed structure');
    });
  });

  test('4.2 #102 weather-gov: outbound request carries non-empty identifying User-Agent header', async () => {
    const router = createOutboundRouter();
    const weather = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[102];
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

  test('4.3 #114 openstreetmap: consecutive requests to same Nominatim/Overpass host enforce >= 1000ms interval', async () => {
    const router = createOutboundRouter();
    const osm = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[114];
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

  test('4.4 #183 yelp-fusion: cache TTL capped at <= 86_400_000 ms (24h); stale entry >24h triggers re-fetch', async () => {
    const router = createOutboundRouter();
    const yelp = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[183];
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

  test('4.5 #153 medium: valid ])}while(1);</x> prefix, double/malformed prefix, and empty JSON body corner cases', async () => {
    const medium = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[153];
    const twinObj = new URL(medium.twinUrl);

    // 1) Valid anti-XSSI prefix
    {
      const router = createOutboundRouter();
      registerAdapterFixture(router, medium);
      await withFreshHub({ router }, async (hub) => {
        const res = await hub.scrape({ url: medium.entryUrl, discoverLlmsTxt: false });
        assert.equal(res.status, 200);
        assert.equal(res.body.ok, true);
        const corpus = textCorpus(res.body);
        assert.ok(!corpus.includes('])}while(1);</x>'), 'Anti-XSSI prefix must be stripped from output');
        assertContainsAnyTokens(corpus, medium.expectedTokens, '#153 medium valid prefix');
      });
    }

    // 2) Double / malformed prefix -> clean HTML fallback, no 500
    {
      const router = createOutboundRouter();
      registerAdapterFixture(router, medium, {
        onTwinRequest: () => ({
          status: 200,
          headers: { 'content-type': 'application/json; charset=utf-8' },
          body: '])}while(1);</x>])}while(1);</x>{"success":true,"broken":',
        }),
      });
      await withFreshHub({ router }, async (hub) => {
        const res = await hub.scrape({ url: medium.entryUrl, discoverLlmsTxt: false });
        assert.equal(res.status, 200, 'Malformed/double Medium prefix must not 500');
        assert.equal(res.body.ok, true);
        assert.ok(router.countRequests(twinObj.hostname, twinObj.pathname) >= 1);
      });
    }

    // 3) Empty JSON body (`])}while(1);</x>{}`) -> clean HTML fallback, no 500
    {
      const router = createOutboundRouter();
      registerAdapterFixture(router, medium, {
        onTwinRequest: () => ({
          status: 200,
          headers: { 'content-type': 'application/json; charset=utf-8' },
          body: '])}while(1);</x>{}',
        }),
      });
      await withFreshHub({ router }, async (hub) => {
        const res = await hub.scrape({ url: medium.entryUrl, discoverLlmsTxt: false });
        assert.equal(res.status, 200, 'Empty Medium twin JSON must fall back cleanly without 500');
        assert.equal(res.body.ok, true);
        assertContainsAnyTokens(textCorpus(res.body), ['Zero-Allocation Streaming WASM Extractors'], '#153 medium empty json fallback');
      });
    }
  });

  test('4.6 #59 headless-cms-delivery: single-page doc boundary (list/bulk endpoints not crawled)', async () => {
    const router = createOutboundRouter();
    const cms = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[59];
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
          `#59 headless-cms-delivery must only fetch single-page doc, unexpected request to ${req.url}`,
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
