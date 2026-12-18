// Official APIs called with a user's key.

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';

import { ADAPTER_FIXTURES, registerAdapterFixture } from './adapter-fixtures.mjs';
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
    const congress = ADAPTER_FIXTURES['congress-gov'];
    const regulations = ADAPTER_FIXTURES['regulations-gov'];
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

  test('a key is never in a reply, an error or a trace', async () => {
    const SECRET_KEY = 'SECRET_DATA_GOV_KEY_XYZ';
    const router = createOutboundRouter();
    const fec = ADAPTER_FIXTURES.fec;
    const nps = ADAPTER_FIXTURES.nps;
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

  test('a key is not sent on to another host', async () => {
    const SECRET_KEY = 'SECRET_DATA_GOV_KEY_XYZ';
    const router = createOutboundRouter();
    const congress = ADAPTER_FIXTURES['congress-gov'];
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

  test('a key of one user is not used for another', async () => {
    const USER_A_KEY = 'USER_A_VAULT_SECRET_AAA_987';
    const router = createOutboundRouter();
    const congress = ADAPTER_FIXTURES['congress-gov'];
    const fred = ADAPTER_FIXTURES.fred;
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

  test('without a key: the page, or key_required', async () => {
    const router = createOutboundRouter();
    const congress = ADAPTER_FIXTURES['congress-gov'];
    const fred = ADAPTER_FIXTURES.fred;
    const eventbrite = ADAPTER_FIXTURES.eventbrite;
    const bestbuy = ADAPTER_FIXTURES.bestbuy;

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

  test('a keyed result is not cached for others', async () => {
    const SECRET_KEY = 'PRIVATE_KEY_USER_A_CACHE_TEST';
    const router = createOutboundRouter();
    const congress = ADAPTER_FIXTURES['congress-gov'];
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

describe('keys and collections', () => {
  test('a stored key and a private collection stay with their user', async () => {
    const aliceKey = 'ALICE_DATAGOV_SECRET_61_XYZ';
    const router = createOutboundRouter();
    const congress = ADAPTER_FIXTURES['congress-gov'];

    registerAdapterFixture(router, congress, {
      onTwinRequest: (urlObj, req) => {
        const hdrKey = req.headers.get('x-api-key') ?? '';
        const qKey = urlObj.searchParams.get('api_key') ?? '';
        if (hdrKey === aliceKey || qKey === aliceKey) {
          return {
            status: 200,
            headers: { 'content-type': 'application/json; charset=utf-8' },
            body: JSON.stringify({
              bill: {
                congress: 119,
                type: 'HR',
                number: '100',
                title: 'Clean Energy Grid Modernization Act (Alice Private Brief)',
                latestAction: {
                  actionDate: '2026-10-12',
                  text: 'ALICE_PRIVATE_BILL_TOKEN_61 Referred to House Energy and Commerce.',
                },
              },
            }),
          };
        }
        return {
          status: 403,
          headers: { 'content-type': 'application/json; charset=utf-8' },
          body: JSON.stringify({ error: { code: 'API_KEY_MISSING', message: 'No api.data.gov key supplied' } }),
        };
      },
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

      const storeVaultRes =
        typeof hub.adminStoreApiKey === 'function'
          ? await hub.adminStoreApiKey(
              {
                provider: 'api-data-gov',
                apiKey: aliceKey,
                name: 'api.data.gov Key',
                remoteUrl: 'https://api.data.gov',
                headers: { 'x-api-key': aliceKey },
                domains: ['api.data.gov', 'api.congress.gov', 'congress.gov'],
              },
              { session: alice.session },
            )
          : await hub.adminConnectMcp(
              {
                slug: 'api-data-gov',
                name: 'api.data.gov Key',
                remoteUrl: 'https://api.data.gov',
                headers: { 'x-api-key': aliceKey },
                domains: ['api.data.gov', 'api.congress.gov', 'congress.gov'],
                skipVerify: true,
              },
              { session: alice.session },
            );
      assert.equal(storeVaultRes.status, 200);

      const aliceScrape = await hub.scrape(
        {
          url: congress.entryUrl,
          collectionId: 'legislative-notes',
          visibility: 'private',
          discoverLlmsTxt: false,
        },
        { token: alice.accessToken },
      );
      assert.equal(aliceScrape.status, 200);
      assert.equal(aliceScrape.body.visibility, 'private');
      assert.equal(aliceScrape.headers['cache-control'], 'private, no-store');
      assert.match(aliceScrape.body.markdown, /Clean Energy Grid Modernization Act/);

      // Ensure Vault secret never leaked in query string or to non-data.gov hosts
      const nonGovRequests = router.getRequests((entry) => entry.host !== 'api.congress.gov' && entry.host !== 'api.data.gov');
      for (const req of nonGovRequests) {
        assert.equal(JSON.stringify(req).includes(aliceKey), false, `Alice key leaked to ${req.url}`);
      }

      // Bob has NO Vault key and NO DATA_GOV_API_KEY env secret: must NEVER inherit Alice's Vault key
      const logCountBeforeBob = router.requestLog.length;
      const bobScrape = await hub.scrape(
        {
          url: congress.entryUrl,
          collectionId: 'legislative-notes',
          maxAgeMs: 600_000,
          discoverLlmsTxt: false,
        },
        { token: bob.accessToken },
      );
      assert.notEqual(bobScrape.status, 500);
      const bobOutbound = router.requestLog.slice(logCountBeforeBob);
      for (const entry of bobOutbound) {
        assert.equal(JSON.stringify(entry).includes(aliceKey), false, 'Bob request leaked Alice Vault API key');
      }
      assert.equal(JSON.stringify(bobScrape.body).includes('ALICE_PRIVATE_BILL_TOKEN_61'), false);

      // Private search_collection isolation: Alice finds her indexed content; Bob finds zero hits and 403 on Alice's namespace
      const aliceSearch = await hub.searchCollection(
        'legislative-notes',
        'Clean Energy Grid Modernization',
        { token: alice.accessToken, visibility: 'private' },
      );
      assert.equal(aliceSearch.status, 200);
      assert.ok((aliceSearch.body.hits ?? []).length >= 1, 'Alice should find her indexed private bill');

      const bobSearch = await hub.searchCollection(
        'legislative-notes',
        'ALICE_PRIVATE_BILL_TOKEN_61',
        { token: bob.accessToken },
      );
      assert.equal(bobSearch.status, 200);
      assert.equal((bobSearch.body.hits ?? []).length, 0, 'Bob must not see Alice private collection hits');

      const bobCrossTenant = await hub.searchCollection(
        `private:${alice.userId}:legislative-notes`,
        'Clean Energy',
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
    router.setRobots('api.data.gov', 'User-agent: *\nAllow: /\n');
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
