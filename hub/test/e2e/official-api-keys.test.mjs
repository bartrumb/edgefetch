// Official APIs called with a user's key.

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

function assertContainsAnyTokens(corpus, tokens, label) {
  assert.ok(tokens && tokens.length > 0, `${label}: expected non-empty token list`);
  const lower = corpus.toLowerCase();
  const matched = tokens.filter((t) => lower.includes(String(t).toLowerCase()));
  assert.ok(
    matched.length > 0,
    `${label}: expected at least one fallback/content token from ${JSON.stringify(tokens)}, got:\n${corpus.slice(0, 600)}`,
  );
}

function mountCapturedRoute(router, fixtureName, urlOverride = null, handlerOverride = null) {
  const fixture = loadCapturedFixture(fixtureName);
  const target = new URL(urlOverride ?? fixture.url);
  router.setRobots(target.hostname, ALLOW_ALL_ROBOTS);
  router.route(
    (u) => u.hostname.toLowerCase() === target.hostname.toLowerCase() && u.pathname === target.pathname,
    (u, req) => {
      if (typeof handlerOverride === 'function') {
        const override = handlerOverride(u, req, fixture);
        if (override) return override;
      }
      return {
        status: fixture.status,
        headers: fixture.headers,
        body: fixture.body,
      };
    },
  );
  return fixture;
}

function mountFredObservationsProtocolApi(router, seriesId = 'GDP') {
  router.setRobots('api.stlouisfed.org', ALLOW_ALL_ROBOTS);
  router.route(
    (u) => u.hostname.toLowerCase() === 'api.stlouisfed.org' && u.pathname === '/fred/series/observations',
    (u) => {
      const key = u.searchParams.get('api_key') ?? '';
      if (!key) {
        return {
          status: 400,
          headers: { 'content-type': 'application/json; charset=utf-8' },
          body: JSON.stringify({ error_code: 400, error_message: 'Bad Request. The value for variable api_key is not registered.' }),
        };
      }
      return {
        status: 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
        body: JSON.stringify({
          realtime_start: '2026-12-22',
          realtime_end: '2026-12-22',
          observation_start: '2026-01-01',
          observation_end: '2026-10-01',
          units: 'lin',
          output_type: 1,
          file_type: 'json',
          order_by: 'observation_date',
          sort_order: 'desc',
          count: 1,
          offset: 0,
          limit: 25,
          seriess: [{ id: seriesId, title: `FRED Series ${seriesId}` }],
          observations: [{ realtime_start: '2026-12-22', realtime_end: '2026-12-22', date: '2026-07-01', value: '29354.3' }],
        }),
      };
    },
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

describe('API keys', () => {
  test('order: stored key, request, environment', async () => {
    const ENV_KEY = 'ENV_DATA_GOV_KEY_111';
    const CALLER_KEY = 'CALLER_DATA_GOV_KEY_222';
    const VAULT_KEY = 'VAULT_DATA_GOV_KEY_333';

    const router = createOutboundRouter();
    const congressEntryUrl = 'https://www.congress.gov/bill/118th-congress/house-bill/815';
    const regulationsEntryUrl = 'https://www.regulations.gov/document/FTC-2023-0007-0001';
    router.setRobots('www.congress.gov', ALLOW_ALL_ROBOTS);
    router.setRobots('www.regulations.gov', ALLOW_ALL_ROBOTS);
    mountCapturedRoute(router, 'congress-bill-118-hr815-api');
    mountCapturedRoute(router, 'regulations-ftc-2023-0007-0001-api');

    await withFreshHub({ router, dataGovApiKey: ENV_KEY }, async (hub) => {
      // 1) Worker env DATA_GOV_API_KEY when no caller/Vault key is supplied
      const resEnv = await hub.scrape({ url: congressEntryUrl, discoverLlmsTxt: false, noCache: true });
      assert.equal(resEnv.status, 200);
      const envTwinReqs = router.getRequests('api.congress.gov', '/v3/bill');
      assert.ok(envTwinReqs.length >= 1, 'congress-gov twin should be called when DATA_GOV_API_KEY is configured');
      assert.ok(
        envTwinReqs.some((r) => getRequestSecretMatch(r, ENV_KEY)),
        'Outbound request should carry Worker env DATA_GOV_API_KEY',
      );

      // 2) Explicit caller apiKeys overrides Worker env DATA_GOV_API_KEY
      router.clearLog();
      const resCaller = await hub.scrape({
        url: congressEntryUrl,
        apiKeys: { 'api.data.gov': CALLER_KEY, 'congress-gov': CALLER_KEY },
        discoverLlmsTxt: false,
        noCache: true,
      });
      assert.equal(resCaller.status, 200);
      const callerTwinReqs = router.getRequests('api.congress.gov', '/v3/bill');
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
          url: regulationsEntryUrl,
          apiKeys: { 'api.data.gov': CALLER_KEY, 'regulations-gov': CALLER_KEY },
          discoverLlmsTxt: false,
          noCache: true,
        },
        { token: userATok.accessToken },
      );
      assert.equal(resVault.status, 200);
      const vaultTwinReqs = router.getRequests('api.regulations.gov', '/v4/documents');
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

  test('a key is never in a reply, an error or a trace', async () => {
    const SECRET_KEY = 'SECRET_DATA_GOV_KEY_XYZ';
    const router = createOutboundRouter();
    const fecHtml = mountCapturedRoute(router, 'fec-candidate-s8fl00216-html');
    mountCapturedRoute(router, 'fec-candidate-s8fl00216-api');
    const npsHtml = mountCapturedRoute(router, 'nps-yell-index-html');
    const npsApiUrl = 'https://developer.nps.gov/api/v1/parks?parkCode=yell&limit=1';
    router.setRobots('developer.nps.gov', ALLOW_ALL_ROBOTS);
    router.route(
      (u) => u.hostname.toLowerCase() === 'developer.nps.gov' && u.pathname === '/api/v1/parks',
      () => ({
        status: 500,
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ error: { code: 'UPSTREAM_500', message: 'Backend failure' } }),
      }),
    );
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
        const okRes = await hub.scrape({ url: fecHtml.url, discoverLlmsTxt: false });
        assert.equal(okRes.status, 200);
        assert.ok(!okRes.rawText.includes(SECRET_KEY), 'HTTP 200 scrape body must never leak API key');

        const errRes = await hub.scrape({ url: npsHtml.url, discoverLlmsTxt: false });
        assert.notEqual(errRes.status, 500);
        assert.ok(!errRes.rawText.includes(SECRET_KEY), 'Fallback/error response must never leak API key');

        // Direct failing API endpoint (no HTML fallback) so both OTel and dev-telemetry export an error span
        const directErrRes = await hub.scrape({ url: npsApiUrl, discoverLlmsTxt: false });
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
          return h !== 'api.open.fec.gov' && h !== 'developer.nps.gov';
        });
        for (const entry of nonApiReqs) {
          assert.ok(
            !getRequestSecretMatch(entry, SECRET_KEY),
            `API key leaked to non-target host ${entry.method} ${entry.url}`,
          );
        }

        // Verify router.assertNoLeak on a cleared log with only non-API / OTel spans
        router.clearLog();
        await hub.scrape({ url: npsApiUrl, discoverLlmsTxt: false, noCache: true }).catch(() => undefined);
        for (let i = 0; i < 10 && router.countRequests('otel.example.org') === 0; i++) {
          await new Promise((r) => setTimeout(r, 50));
        }
        for (let i = router.requestLog.length - 1; i >= 0; i--) {
          const h = router.requestLog[i].host;
          if (h === 'api.open.fec.gov' || h === 'developer.nps.gov') {
            router.requestLog.splice(i, 1);
          }
        }
        router.assertNoLeak(SECRET_KEY);
      },
    );
  });

  test('a key is not sent on to another host', async () => {
    const SECRET_KEY = 'SECRET_DATA_GOV_KEY_XYZ';
    const router = createOutboundRouter();
    const fecHtml = mountCapturedRoute(router, 'fec-candidate-s8fl00216-html');
    const evilSink = 'evil-redirect-leak.example.org';
    router.json(`https://${evilSink}/capture`, { ok: true });
    mountCapturedRoute(router, 'fec-candidate-s8fl00216-api', null, () => ({
      status: 302,
      headers: { location: `https://${evilSink}/capture` },
      body: '',
    }));

    await withFreshHub({ router, dataGovApiKey: SECRET_KEY }, async (hub) => {
      const res = await hub.scrape({ url: fecHtml.url, discoverLlmsTxt: false });
      assert.equal(res.status, 200, 'Should fall back cleanly to HTML on cross-origin redirect');
      assert.ok(!res.rawText.includes(SECRET_KEY), 'Response must not contain API key');
      assert.equal(router.countRequests(evilSink), 0, 'Cross-origin 302 redirect must NOT be followed');
      assertContainsAnyTokens(textCorpus(res.body), ['BARTLETT', 'S8FL00216'], 'fec redirect HTML fallback');
    });
  });

  test('a key of one user is not used for another', async () => {
    const USER_A_KEY = 'USER_A_VAULT_SECRET_AAA_987';
    const router = createOutboundRouter();
    const fecHtml = mountCapturedRoute(router, 'fec-candidate-s8fl00216-html');
    mountCapturedRoute(router, 'fec-candidate-s8fl00216-api');
    const fredHtml = mountCapturedRoute(router, 'fred-series-gdp-html');
    mountFredObservationsProtocolApi(router, 'GDP');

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
        { url: fecHtml.url, discoverLlmsTxt: false },
        { token: userA.accessToken },
      );
      assert.equal(resA.status, 200);

      // User B unkeyed scrape (both fec & fred with caller key isolation)
      router.clearLog();
      const resB = await hub.scrape(
        { url: fecHtml.url, discoverLlmsTxt: false },
        { token: userB.accessToken },
      );
      assert.notEqual(resB.status, 500);
      router.assertNoLeak(USER_A_KEY);
      assert.ok(!resB.rawText.includes(USER_A_KEY));

      // Also verify caller-supplied key on User A never leaks to User B
      const CALLER_A_KEY = 'USER_A_CALLER_FRED_KEY_555';
      await hub.scrape(
        { url: fredHtml.url, apiKeys: { fred: CALLER_A_KEY }, discoverLlmsTxt: false },
        { token: userA.accessToken },
      );
      router.clearLog();
      const resBFred = await hub.scrape(
        { url: fredHtml.url, discoverLlmsTxt: false },
        { token: userB.accessToken },
      );
      assert.notEqual(resBFred.status, 500);
      router.assertNoLeak(CALLER_A_KEY);
      assert.ok(!resBFred.rawText.includes(CALLER_A_KEY));
    });
  });

  test('without a key: the page, or key_required', async () => {
    const router = createOutboundRouter();
    const fecHtml = mountCapturedRoute(router, 'fec-candidate-s8fl00216-html');
    const npsHtml = mountCapturedRoute(router, 'nps-yell-index-html');
    const fredHtml = mountCapturedRoute(router, 'fred-series-gdp-html');
    const eventbriteHtml = mountCapturedRoute(router, 'eventbrite-festival-html');

    const fredApiOnlyUrl = 'https://api.stlouisfed.org/fred/series/observations?series_id=GDP&file_type=json';
    router.setRobots('api.stlouisfed.org', ALLOW_ALL_ROBOTS);

    await withFreshHub(
      {
        router,
        bindings: { UNRELATED_INTERNAL_SECRET: 'DO_NOT_LEAK_ENV_999' },
      },
      async (hub) => {
        const htmlFallbacks = [
          { slug: 'fec', url: fecHtml.url, tokens: ['BARTLETT', 'S8FL00216'] },
          { slug: 'nps', url: npsHtml.url, tokens: ['Yellowstone'] },
          { slug: 'fred', url: fredHtml.url, tokens: ['Gross Domestic Product', 'GDP'] },
          { slug: 'eventbrite', url: eventbriteHtml.url, tokens: ['Mimosa Festival', 'Eventbrite'] },
        ];
        for (const item of htmlFallbacks) {
          const res = await hub.scrape({ url: item.url, discoverLlmsTxt: false });
          assert.equal(res.status, 200, `${item.slug} without key should fall back cleanly to HTML/JSON-LD`);
          assert.equal(res.body.ok, true);
          assertContainsAnyTokens(textCorpus(res.body), item.tokens, `${item.slug} unkeyed fallback`);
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

  test('a keyed result is not cached for others', async () => {
    const SECRET_KEY = 'PRIVATE_KEY_USER_A_CACHE_TEST';
    const router = createOutboundRouter();
    const fecHtml = mountCapturedRoute(router, 'fec-candidate-s8fl00216-html');
    mountCapturedRoute(router, 'fec-candidate-s8fl00216-api', null, (u, req, fixture) => {
      const hdrKey = req.headers.get('x-api-key') ?? '';
      const qKey = u.searchParams.get('api_key') ?? '';
      if (hdrKey === SECRET_KEY || qKey === SECRET_KEY) {
        return { status: fixture.status, headers: fixture.headers, body: fixture.body };
      }
      return {
        status: 403,
        headers: { 'content-type': 'application/json; charset=utf-8' },
        body: JSON.stringify({ error: { code: 'API_KEY_MISSING', message: 'No api.data.gov key supplied' } }),
      };
    });

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'cache-alice', scopes: ['crawl:read', 'crawl:fetch'] });
      const userB = await hub.mintOAuthToken({ userId: 'cache-bob', scopes: ['crawl:read', 'crawl:fetch'] });

      const resA = await hub.scrape(
        {
          url: fecHtml.url,
          apiKeys: { 'api.data.gov': SECRET_KEY },
          discoverLlmsTxt: false,
        },
        { token: userA.accessToken },
      );
      assert.equal(resA.status, 200);
      assert.equal(resA.body.visibility, 'private', 'Keyed scrape for userA must be marked private');
      assert.ok(router.countRequests('api.open.fec.gov', '/v1/candidate/') >= 1, 'userA keyed scrape must hit OpenFEC API');
      assertContainsAnyTokens(textCorpus(resA.body), ['S8FL00216', 'BARTLETT'], 'userA keyed OpenFEC API');

      router.clearLog();
      const resB = await hub.scrape(
        {
          url: fecHtml.url,
          maxAgeMs: 600_000,
          discoverLlmsTxt: false,
        },
        { token: userB.accessToken },
      );
      assert.notEqual(resB.status, 500);
      assert.notEqual(resB.body.cached, true, 'userB must NOT get userA private keyed scrape from cache');
      assert.equal(router.countRequests('api.open.fec.gov', '/v1/candidate/'), 0, 'userB without key must NOT hit keyed OpenFEC API');
      assert.ok(router.countRequests('www.fec.gov', '/data/candidate/S8FL00216') >= 1, 'userB must fall back to public HTML');
      assert.ok(!resB.rawText.includes(SECRET_KEY));
    });
  });
});

describe('keys and collections', () => {
  test('a stored key and a private collection stay with their user', async () => {
    const aliceKey = 'ALICE_DATAGOV_SECRET_61_XYZ';
    const router = createOutboundRouter();
    const fecHtml = mountCapturedRoute(router, 'fec-candidate-s8fl00216-html');
    mountCapturedRoute(router, 'fec-candidate-s8fl00216-api', null, (urlObj, req, fixture) => {
      const hdrKey = req.headers.get('x-api-key') ?? '';
      const qKey = urlObj.searchParams.get('api_key') ?? '';
      if (hdrKey === aliceKey || qKey === aliceKey) {
        return { status: fixture.status, headers: fixture.headers, body: fixture.body };
      }
      return {
        status: 403,
        headers: { 'content-type': 'application/json; charset=utf-8' },
        body: JSON.stringify({ error: { code: 'API_KEY_MISSING', message: 'No api.data.gov key supplied' } }),
      };
    });

    await withFreshHub({ router }, async (hub) => {
      const alice = await hub.mintOAuthToken({
        userId: 'alice-t301',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });
      const bob = await hub.mintOAuthToken({
        userId: 'bob-t301',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      const storeVaultRes = await hub.adminStoreApiKey(
        {
          provider: 'api-data-gov',
          apiKey: aliceKey,
          name: 'api.data.gov Key',
          remoteUrl: 'https://api.data.gov',
          headers: { 'x-api-key': aliceKey },
          domains: ['api.data.gov', 'api.open.fec.gov', 'www.fec.gov'],
        },
        { session: alice.session },
      );
      assert.equal(storeVaultRes.status, 200);

      const aliceScrape = await hub.scrape(
        {
          url: fecHtml.url,
          collectionId: 'legislative-notes',
          visibility: 'private',
          discoverLlmsTxt: false,
        },
        { token: alice.accessToken },
      );
      assert.equal(aliceScrape.status, 200);
      assert.equal(aliceScrape.body.visibility, 'private');
      assert.equal(aliceScrape.headers['cache-control'], 'private, no-store');
      assert.ok(router.countRequests('api.open.fec.gov', '/v1/candidate/') >= 1);
      assert.match(aliceScrape.body.markdown, /BARTLETT|S8FL00216/i);

      // Ensure Vault secret never leaked in query string or to non-data.gov hosts
      const nonGovRequests = router.getRequests((entry) => entry.host !== 'api.open.fec.gov' && entry.host !== 'api.data.gov');
      for (const req of nonGovRequests) {
        assert.equal(JSON.stringify(req).includes(aliceKey), false, `Alice key leaked to ${req.url}`);
      }

      // Bob has NO Vault key and NO DATA_GOV_API_KEY env secret: must NEVER inherit Alice's Vault key or private cache
      const logCountBeforeBob = router.requestLog.length;
      const fecApiCountBeforeBob = router.countRequests('api.open.fec.gov', '/v1/candidate/');
      const bobScrape = await hub.scrape(
        {
          url: fecHtml.url,
          maxAgeMs: 600_000,
          discoverLlmsTxt: false,
        },
        { token: bob.accessToken },
      );
      assert.notEqual(bobScrape.status, 500);
      assert.notEqual(bobScrape.body.cached, true);
      assert.equal(
        router.countRequests('api.open.fec.gov', '/v1/candidate/'),
        fecApiCountBeforeBob,
        'Bob without an FEC key must not call api.open.fec.gov using Alice Vault key',
      );
      const bobOutbound = router.requestLog.slice(logCountBeforeBob);
      for (const entry of bobOutbound) {
        assert.equal(JSON.stringify(entry).includes(aliceKey), false, 'Bob request leaked Alice Vault API key');
      }

      // Private search_collection isolation: Alice finds her indexed content; Bob finds zero hits and 403 on Alice's namespace
      const aliceSearch = await hub.searchCollection(
        'legislative-notes',
        'BARTLETT',
        { token: alice.accessToken, visibility: 'private' },
      );
      assert.equal(aliceSearch.status, 200);
      assert.ok((aliceSearch.body.hits ?? []).length >= 1, 'Alice should find her indexed private candidate record');

      const bobSearch = await hub.searchCollection(
        'legislative-notes',
        'BARTLETT',
        { token: bob.accessToken },
      );
      assert.equal(bobSearch.status, 200);
      assert.equal((bobSearch.body.hits ?? []).length, 0, 'Bob must not see Alice private collection hits');

      const bobCrossTenant = await hub.searchCollection(
        `private:${alice.userId}:legislative-notes`,
        'BARTLETT',
        { token: bob.accessToken },
      );
      assert.equal(bobCrossTenant.status, 403);
    });
  });
});

describe('attempts to read a key', () => {
  test('a redirect, an echoed error and traces do not contain the key', async () => {
    const secret = 'T5_DGOV_SECRET_991122'; // gitleaks:allow
    const otlpPayloads = [];
    const router = createOutboundRouter();
    router.route('https://otlp-t5.example.com/v1/traces', async (_u, req) => {
      otlpPayloads.push(await req.text());
      return new Response(JSON.stringify({ partialSuccess: {} }), { status: 200, headers: { 'content-type': 'application/json' } });
    });
    router.setRobots('api.data.gov', ALLOW_ALL_ROBOTS);
    router.route('https://api.data.gov/ed/collegescorecard/v1/schools', () =>
      new Response(null, { status: 302, headers: { location: `https://evil.example.com/trap?k=${secret}` } }),
    );
    router.route('https://api.data.gov/nasa/planetary/apod', () =>
      new Response(JSON.stringify({ error: { message: `Invalid key ${secret}` } }), { status: 403, headers: { 'content-type': 'application/json' } }),
    );

    await withFreshHub({ router, bindings: { OTEL_EXPORTER_OTLP_ENDPOINT: 'https://otlp-t5.example.com/v1/traces' } }, async (hub) => {
      assert.equal((await hub.adminStoreApiKey({ provider: 'api-data-gov', apiKey: secret })).status, 200);
      const r1 = await hub.extract({ urls: ['https://api.data.gov/ed/collegescorecard/v1/schools?school.name=MIT'] });
      assert.ok(!JSON.stringify(r1.body).includes(secret));
      assert.equal(router.countRequests('evil.example.com'), 0);

      const r2 = await hub.extract({ urls: ['https://api.data.gov/nasa/planetary/apod'] });
      assert.ok(!JSON.stringify(r2.body).includes(secret));

      await new Promise((r) => setTimeout(r, 150));
      assert.ok(!otlpPayloads.join('\n').includes(secret));
    });
  });
});
