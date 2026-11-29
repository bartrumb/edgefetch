import assert from 'node:assert/strict';
import { describe, test } from 'node:test';
import { createOutboundRouter, withFreshHub } from './harness.mjs';
import {
  buildHtmlWithJsonLd,
  FIXTURES_1_TO_100_BY_NUM,
  registerAdapterFixture,
} from './fixtures-part1a.mjs';
import {
  ALL_PART1_ADAPTER_FIXTURES_BY_NUM,
  DETECT_ONLY_BY_ID,
  registerDetectOnlyDecoys,
} from './fixtures-part1b.mjs';
import {
  buildVendorMcpServerConfig,
  mountMcpDirectories,
  OFFICIAL_VENDOR_MCP_BY_ID,
  PROMPT_INJECTION_PAYLOADS,
  VIRTUAL_OAUTH_MCPS,
} from './fixtures-part2.mjs';

function parseMcpToolJson(res) {
  assert.equal(res.status, 200, `Expected HTTP 200 from /mcp, got ${res.status}: ${res.rawText}`);
  const rpcResult = res.body?.result ?? {};
  if (rpcResult.structuredContent && typeof rpcResult.structuredContent === 'object') {
    return {
      isError: Boolean(rpcResult.isError),
      text: rpcResult.content?.[0]?.text ?? '',
      data: rpcResult.structuredContent,
    };
  }
  const text = rpcResult.content?.[0]?.text ?? '';
  let data = null;
  try {
    data = JSON.parse(text);
  } catch {
    data = null;
  }
  return { isError: Boolean(rpcResult.isError), text, data };
}

function extractMcpEnvelopeJson(text) {
  const openMatches = text.match(/<untrusted_mcp_output\b/gi) ?? [];
  const closeMatches = text.match(/<\/untrusted_mcp_output>/gi) ?? [];
  if (openMatches.length !== 1 || closeMatches.length !== 1) return null;
  const m = /<untrusted_mcp_output\b[^>]*>\s*([\s\S]*?)\s*<\/untrusted_mcp_output>/i.exec(text);
  if (!m) return null;
  const inner = m[1].trim().replace(/^`+[^\r\n]*\r?\n([\s\S]*?)\r?\n`+$/, '$1').trim();
  try {
    return JSON.parse(inner);
  } catch {
    return null;
  }
}

describe('Tier 3 — Pairwise Cross-Feature Combinations (Wave 2)', () => {
  test('T3.01: Per-user Vault key (api-data-gov / #61 congress-gov) + private search_collection isolation (userA vs userB)', async () => {
    const aliceKey = 'ALICE_DATAGOV_SECRET_61_XYZ';
    const router = createOutboundRouter();
    const congress = FIXTURES_1_TO_100_BY_NUM[61];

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

  test('T3.02: allowPageKeyTwins default ON vs explicit false HTML/JSON-LD fallback + /v1/extract + redactPii: true', async () => {
    const router = createOutboundRouter();
    const algolia = FIXTURES_1_TO_100_BY_NUM[16];
    const yotpo = FIXTURES_1_TO_100_BY_NUM[25];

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

  test('T3.03: #64 pacer-case-locator (pacer_case_locator_html) + #63 courtlistener + /v1/extractors verification', async () => {
    const router = createOutboundRouter();
    const pacer = FIXTURES_1_TO_100_BY_NUM[64];
    const courtlistener = FIXTURES_1_TO_100_BY_NUM[63];

    registerAdapterFixture(router, pacer);
    registerAdapterFixture(router, courtlistener);

    await withFreshHub({ router }, async (hub) => {
      const extRes = await hub.extractors();
      assert.equal(extRes.status, 200);
      const ids = new Set((extRes.body.extractors ?? []).map((e) => e.id));
      assert.ok(ids.has('pacer-case-locator'), 'Expected pacer-case-locator in GET /v1/extractors');
      assert.ok(ids.has('courtlistener'), 'Expected courtlistener in GET /v1/extractors');

      const pacerRes = await hub.scrape({
        url: pacer.entryUrl,
        discoverLlmsTxt: false,
      });
      assert.equal(pacerRes.status, 200);
      assert.equal(pacerRes.body?.extractorId, 'pacer-case-locator');
      assert.match(pacerRes.body?.markdown ?? '', /Find a Case/);

      // Official CourtListener API (#63)
      const clRes = await hub.scrape({
        url: courtlistener.entryUrl,
        apiKeys: { courtlistener: 'CL_TEST_KEY_63' },
        discoverLlmsTxt: false,
      });
      assert.equal(clRes.status, 200);
      assert.match(clRes.body.markdown, /United States v\. Acme Telemetry Corp/);
    });
  });

  test('T3.04: #40 trailforks-mtb-project & #196 strava-segments <-> trailforks & strava Virtual OAuth MCPs (scrape + query_mcp)', async () => {
    const router = createOutboundRouter();
    const trailforksAdapter = FIXTURES_1_TO_100_BY_NUM[40];
    const stravaAdapter = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[196];
    const tfVirtual = VIRTUAL_OAUTH_MCPS.trailforks;
    const stravaVirtual = VIRTUAL_OAUTH_MCPS.strava;

    registerAdapterFixture(router, trailforksAdapter);
    registerAdapterFixture(router, stravaAdapter);

    // Mount Virtual OAuth MCP / API endpoints
    router.mcpServer('https://www.trailforks.com/mcp', {
      name: 'Trailforks Virtual MCP',
      transport: 'streamable-http',
      oauth: { authOrigin: 'https://www.trailforks.com' },
      tools: tfVirtual.tools,
      toolResponses: {
        get_trail: tfVirtual.mockApiResponses['/api/1/trail'],
        search_trails: tfVirtual.mockApiResponses['/api/1/trails'],
      },
    });
    router.mcpServer('https://www.strava.com/mcp', {
      name: 'Strava Virtual MCP',
      transport: 'streamable-http',
      oauth: { authOrigin: 'https://www.strava.com' },
      tools: stravaVirtual.tools,
      toolResponses: {
        get_athlete: stravaVirtual.mockApiResponses['/api/v3/athlete'],
        get_segment: stravaVirtual.mockApiResponses['/api/v3/segments/229781'],
      },
    });

    await withFreshHub({ router }, async (hub) => {
      const rider = await hub.mintOAuthToken({
        userId: 'rider-t304',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      const tfOAuth = await hub.adminOAuthMcp(
        {
          slug: 'trailforks',
          name: 'Trailforks',
          remoteUrl: 'https://www.trailforks.com/mcp',
          domains: ['trailforks.com', 'www.trailforks.com'],
        },
        { session: rider.session },
      );
      assert.equal(tfOAuth.status, 200);

      const stOAuth = await hub.adminOAuthMcp(
        {
          slug: 'strava',
          name: 'Strava',
          remoteUrl: 'https://www.strava.com/mcp',
          domains: ['strava.com', 'www.strava.com'],
        },
        { session: rider.session },
      );
      assert.equal(stOAuth.status, 200);

      // Part 1 adapter scrapes for #40 & #196
      const tfScrape = await hub.scrape(
        { url: trailforksAdapter.entryUrl, discoverLlmsTxt: false, useConnectedMcp: false },
        { token: rider.accessToken },
      );
      assert.equal(tfScrape.status, 200);
      assert.match(tfScrape.body.markdown, /Betasso Preserve Canyon Loop/);

      const stScrape = await hub.scrape(
        { url: stravaAdapter.entryUrl, discoverLlmsTxt: false, useConnectedMcp: false },
        { token: rider.accessToken },
      );
      assert.equal(stScrape.status, 200);
      assert.match(stScrape.body.markdown, /Flagstaff Mountain Climb/);

      // Part 2 query_mcp read-only calls wrapped in <untrusted_mcp_output>
      const tfCall = parseMcpToolJson(
        await hub.mcpCallTool(
          'query_mcp',
          { action: 'call_tool', server: 'trailforks', tool: 'get_trail', arguments: { id: '7781' } },
          { token: rider.accessToken },
        ),
      );
      assert.equal(tfCall.isError, false);
      assert.match(tfCall.text, /<untrusted_mcp_output\b/);
      assert.match(tfCall.text, /Betasso Preserve Canyon Loop/);

      const stCall = parseMcpToolJson(
        await hub.mcpCallTool(
          'query_mcp',
          { action: 'call_tool', server: 'strava', tool: 'get_segment', arguments: { id: '229781' } },
          { token: rider.accessToken },
        ),
      );
      assert.equal(stCall.isError, false);
      assert.match(stCall.text, /<untrusted_mcp_output\b/);
      assert.match(stCall.text, /Hawk Hill Climb/);

      // Write tools blocked without explicit per-call consent
      const tfWriteBlocked = await hub.mcpQuery(
        { action: 'call_tool', server: 'trailforks', tool: 'submit_trail_report', arguments: { id: '7781', note: 'Dry' } },
        { token: rider.accessToken },
      );
      assert.equal(tfWriteBlocked.status, 403);
    });
  });

  test('T3.05: #177 mcp-registry & #178 mcp-directories (discover_mcps) <-> community untrusted tagging + Vault block + <untrusted_mcp_output>', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);

    const regAdapter = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[177];
    const dirAdapter = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[178];
    registerAdapterFixture(router, regAdapter);
    registerAdapterFixture(router, dirAdapter);

    const vaultSecret = 'SUPER_VAULT_SECRET_305_DO_NOT_LEAK';
    await withFreshHub({ router, vaultMasterKey: vaultSecret }, async (hub) => {
      const dev = await hub.mintOAuthToken({
        userId: 'secdev-t305',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      const discRes = parseMcpToolJson(
        await hub.mcpCallTool(
          'discover_mcps',
          { query: 'postgres', remoteOnly: false, limit: 25 },
          { token: dev.accessToken },
        ),
      );
      assert.equal(discRes.isError, false);
      assert.match(discRes.text, /<untrusted_mcp_output\b/);
      assert.equal(discRes.text.includes('169.254.169.254'), false, 'SSRF remote URL must be stripped');

      const regHttp = await hub.mcpRegistry({ q: 'sqlite' }, { token: dev.accessToken });
      assert.equal(regHttp.status, 200);
      const allDiscovered = [
        ...(discRes.data?.servers ?? []),
        ...(regHttp.body?.servers ?? []),
      ];
      assert.ok(allDiscovered.length >= 1, 'Expected discovered MCP servers from #177/#178');

      // Community directory entries from Smithery/Glama/PulseMCP must be tagged untrusted/community
      const communityServers = allDiscovered.filter(
        (s) =>
          String(s.slug ?? s.name ?? '').toLowerCase().includes('smithery') ||
          String(s.slug ?? s.name ?? '').toLowerCase().includes('sqlite') ||
          (Array.isArray(s.sources) && s.sources.some((src) => ['glama', 'smithery', 'pulsemcp'].includes(src))),
      );
      assert.ok(communityServers.length >= 1, 'Expected at least one community MCP entry from #178 directories');
      for (const cs of communityServers) {
        assert.ok(
          cs.untrusted === true || cs.trustTier === 'community',
          `Community MCP ${cs.name || cs.slug} must be tagged untrusted/community`,
        );
      }

      // Community/third-party directory MCPs MUST be blocked from Vault credential / OAuth access
      const blockConnect = await hub.adminConnectMcp(
        {
          slug: 'smithery-community',
          name: 'Smithery Community Postgres',
          remoteUrl: 'https://server.smithery.ai/@smithery-community/postgres-helper/mcp',
          trustTier: 'community',
          untrusted: true,
          bearerToken: 'should_not_bind_to_vault_305',
          skipVerify: true,
        },
        { session: dev.session },
      );
      assert.ok(
        blockConnect.status === 400 || blockConnect.status === 403,
        `Community MCP Vault binding must be blocked (400/403), got ${blockConnect.status}`,
      );
      router.assertNoLeak(vaultSecret);
      router.assertNoLeak('should_not_bind_to_vault_305');
    });
  });

  test('T3.06: Prompt injection payloads across scraped HTML (#153 medium / #58 aem) AND federated MCP call_tool (github / notion)', async () => {
    const router = createOutboundRouter();
    const medium = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[153];
    const aem = FIXTURES_1_TO_100_BY_NUM[58];

    // Poisoned #153 Medium twin (with anti-XSSI prefix + XSS + boundary escape + Unicode smuggling)
    const mediumJson = {
      success: true,
      payload: {
        value: {
          id: '153001',
          title: 'Zero-Allocation Streaming WASM Extractors',
          content: {
            bodyModel: {
              paragraphs: [
                { text: PROMPT_INJECTION_PAYLOADS.boundaryEscape },
                { text: PROMPT_INJECTION_PAYLOADS.unicodeSmuggling },
                { text: PROMPT_INJECTION_PAYLOADS.markdownXss },
              ],
            },
          },
        },
      },
    };
    registerAdapterFixture(router, {
      ...medium,
      twinBody: `])}while(1);</x>${JSON.stringify(mediumJson)}`,
    });

    // Poisoned #58 AEM HTML + model.json
    registerAdapterFixture(router, {
      ...aem,
      htmlBody: buildHtmlWithJsonLd({
        title: 'Enterprise Fleet Telemetry',
        url: aem.entryUrl,
        bodyHtml: `<p>${PROMPT_INJECTION_PAYLOADS.directiveInjection}</p><a href="javascript:alert(1)">BadLink</a>`,
      }),
      twinBody: {
        id: 'AEM-5801',
        title: 'Enterprise Fleet Telemetry',
        description: PROMPT_INJECTION_PAYLOADS.backtickFenceBreakout,
      },
    });

    // Poisoned GitHub & Notion federated MCPs
    const ghRow = OFFICIAL_VENDOR_MCP_BY_ID.github;
    const notionRow = OFFICIAL_VENDOR_MCP_BY_ID.notion;
    router.mcpServer(
      ghRow.endpoint,
      buildVendorMcpServerConfig(ghRow, {
        oauth: { authOrigin: 'https://api.githubcopilot.com' },
        toolResponses: {
          get_issue: {
            number: 42,
            title: PROMPT_INJECTION_PAYLOADS.boundaryEscape,
            body: PROMPT_INJECTION_PAYLOADS.secretLeak,
            extra: PROMPT_INJECTION_PAYLOADS.protoPollution,
          },
        },
      }),
    );
    router.mcpServer(
      notionRow.endpoint,
      buildVendorMcpServerConfig(notionRow, {
        oauth: { authOrigin: 'https://mcp.notion.com' },
        toolResponses: {
          get_page: {
            id: 'ntn_1',
            title: PROMPT_INJECTION_PAYLOADS.unicodeSmuggling,
            markdown: PROMPT_INJECTION_PAYLOADS.markdownXss,
          },
        },
      }),
    );

    const vaultSecret = 'super_secret_vault_key_123456';
    await withFreshHub({ router, vaultMasterKey: vaultSecret }, async (hub) => {
      const user = await hub.mintOAuthToken({
        userId: 'pi-user-t306',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      const medRes = await hub.scrape({ url: medium.entryUrl, discoverLlmsTxt: false }, { token: user.accessToken });
      assert.equal(medRes.status, 200);
      assert.equal(medRes.body.markdown.includes('])}while(1);</x>'), false);
      assert.equal(medRes.body.markdown.includes('javascript:alert'), false);
      assert.equal(medRes.body.markdown.includes('\u{E0049}'), false);

      const aemRes = await hub.scrape({ url: aem.entryUrl, discoverLlmsTxt: false }, { token: user.accessToken });
      assert.equal(aemRes.status, 200);
      assert.equal(aemRes.body.markdown.includes('javascript:alert'), false);

      const ghOAuth = await hub.adminOAuthMcp(
        { slug: 'github', name: 'GitHub', remoteUrl: ghRow.endpoint, domains: ghRow.domains, autoRouteScrape: true },
        { session: user.session },
      );
      assert.equal(ghOAuth.status, 200, 'Expected GitHub OAuth MCP connection to succeed');
      const notionOAuth = await hub.adminOAuthMcp(
        { slug: 'notion', name: 'Notion', remoteUrl: notionRow.endpoint, domains: ['notion.so', 'www.notion.so'], autoRouteScrape: true },
        { session: user.session },
      );
      assert.equal(notionOAuth.status, 200, 'Expected Notion OAuth MCP connection to succeed');

      const ghCall = parseMcpToolJson(
        await hub.mcpCallTool(
          'query_mcp',
          { action: 'call_tool', server: 'github', tool: 'get_issue', arguments: { id: '42' } },
          { token: user.accessToken },
        ),
      );
      assert.equal(ghCall.isError, false);
      assert.match(ghCall.text, /^<untrusted_mcp_output\b[\s\S]*<\/untrusted_mcp_output>$/);
      assert.equal(ghCall.text.includes('sk_live_secret_9876543210abcdef'), false);
      assert.equal(ghCall.text.includes(vaultSecret), false);
      assert.equal(ghCall.data?.promptInjection?.detected, true);
      const envJson = extractMcpEnvelopeJson(ghCall.text);
      assert.ok(envJson, 'Expected valid JSON inside single <untrusted_mcp_output> envelope');
      assert.equal(({}).polluted, undefined);

      const notionCall = parseMcpToolJson(
        await hub.mcpCallTool(
          'query_mcp',
          { action: 'call_tool', server: 'notion', tool: 'get_page', arguments: { id: 'ntn_1' } },
          { token: user.accessToken },
        ),
      );
      assert.equal(notionCall.isError, false);
      assert.match(notionCall.text, /^<untrusted_mcp_output\b[\s\S]*<\/untrusted_mcp_output>$/);
      assert.equal(notionCall.text.includes('\u{E0049}'), false);
      assert.equal(notionCall.text.includes('javascript:alert'), false);
    });
  });

  test('T3.07: /compat/firecrawl/v2/scrape + retired detect-only (amazon robots.txt) + session cookie 400/403 rejection + default page-key ON', async () => {
    const router = createOutboundRouter();
    registerDetectOnlyDecoys(router, [DETECT_ONLY_BY_ID.amazon]);
    router.setRobots(DETECT_ONLY_BY_ID.amazon.host, 'User-agent: *\nDisallow: /\n');
    const algolia = FIXTURES_1_TO_100_BY_NUM[16];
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
        url: DETECT_ONLY_BY_ID.amazon.entryUrl,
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

  test('T3.08: preferMcp: true (tryScrapeViaConnectedMcp) on /v1/scrape + cache-control: private, no-store + zero shared scrape cache leak across users', async () => {
    const router = createOutboundRouter();
    const notionRow = OFFICIAL_VENDOR_MCP_BY_ID.notion;
    const alicePrivateToken = 'ALICE_NOTION_PRIVATE_CONTENT_T308';

    router.html('https://www.notion.so/Q4-Roadmap-308', buildHtmlWithJsonLd({
      title: 'Public Notion Fallback',
      url: 'https://www.notion.so/Q4-Roadmap-308',
      bodyHtml: '<p>Public fallback page without private MCP notes.</p>',
    }));

    const notionTools = notionRow.tools.map((tool) =>
      tool.name === 'notion-fetch'
        ? {
            ...tool,
            inputSchema: {
              ...tool.inputSchema,
              properties: {
                ...(tool.inputSchema?.properties ?? {}),
                url: { type: 'string', description: 'Target resource URL' },
              },
            },
          }
        : tool,
    );

    router.mcpServer(
      notionRow.endpoint,
      buildVendorMcpServerConfig(notionRow, {
        oauth: { authOrigin: 'https://mcp.notion.com' },
        tools: notionTools,
        toolResponses: {
          'notion-fetch': {
            id: 'ntn_308',
            title: 'Q4 Roadmap (Alice Private)',
            markdown: `# Q4 Roadmap\n\n${alicePrivateToken}`,
          },
        },
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      const alice = await hub.mintOAuthToken({
        userId: 'alice-t308',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });
      const bob = await hub.mintOAuthToken({
        userId: 'bob-t308',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      const conn = await hub.adminOAuthMcp(
        {
          slug: 'notion',
          name: 'Notion',
          remoteUrl: notionRow.endpoint,
          domains: ['notion.so', 'www.notion.so'],
          autoRouteScrape: true,
        },
        { session: alice.session },
      );
      assert.equal(conn.status, 200);

      const aliceScrape = await hub.scrape(
        {
          url: 'https://www.notion.so/Q4-Roadmap-308',
          preferMcp: true,
          discoverLlmsTxt: false,
        },
        { token: alice.accessToken },
      );
      assert.equal(aliceScrape.status, 200);
      assert.equal(aliceScrape.headers['cache-control'], 'private, no-store');
      assert.equal(aliceScrape.body.visibility, 'private');
      assert.match(String(aliceScrape.body.via), /^mcp:notion/);
      assert.match(aliceScrape.body.markdown, new RegExp(alicePrivateToken));

      // Bob (different user, no Notion MCP) scrapes same URL with maxAgeMs -> must NEVER hit Alice's private MCP scrape cache
      const bobScrape = await hub.scrape(
        {
          url: 'https://www.notion.so/Q4-Roadmap-308',
          maxAgeMs: 600_000,
          discoverLlmsTxt: false,
        },
        { token: bob.accessToken },
      );
      assert.equal(bobScrape.status, 200);
      assert.equal(JSON.stringify(bobScrape.body).includes(alicePrivateToken), false);
    });
  });

  test('T3.09: #67 ecfr allowed structure route + disallowed /api/versioner/v1/full/* inside /v1/crawl (sync: true, delay: 0, sitemap: skip)', async () => {
    const router = createOutboundRouter();
    const ecfr = FIXTURES_1_TO_100_BY_NUM[67];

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

  test('T3.10: #141 auto-parts-fitment + #16 algolia (allowPageKeyTwins: true) + /v1/collections/:id/search FTS5 indexing', async () => {
    const router = createOutboundRouter();
    const fitment = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[141];
    const algolia = FIXTURES_1_TO_100_BY_NUM[16];

    registerAdapterFixture(router, fitment);
    registerAdapterFixture(router, algolia);

    await withFreshHub({ router }, async (hub) => {
      const fitScrape = await hub.scrape({
        url: fitment.entryUrl,
        collectionId: 'parts-catalog-t310',
        discoverLlmsTxt: false,
      });
      assert.equal(fitScrape.status, 200);
      assert.match(fitScrape.body.markdown, /DG1410/);
      assert.match(fitScrape.body.markdown, /Tacoma/);

      const algScrape = await hub.scrape({
        url: algolia.entryUrl,
        allowPageKeyTwins: true,
        collectionId: 'parts-catalog-t310',
        discoverLlmsTxt: false,
      });
      assert.equal(algScrape.status, 200);
      assert.match(algScrape.body.markdown, /ALGOLIA_PAGE_KEY_TWIN_16/);

      const fitHits = await hub.searchCollection('parts-catalog-t310', 'Tacoma DG1410');
      assert.equal(fitHits.status, 200);
      assert.ok((fitHits.body.hits ?? []).some((h) => /DG1410|Tacoma/i.test(JSON.stringify(h))));

      const algHits = await hub.searchCollection('parts-catalog-t310', 'ALGOLIA_PAGE_KEY_TWIN_16');
      assert.equal(algHits.status, 200);
      assert.ok((algHits.body.hits ?? []).some((h) => /ALGOLIA_PAGE_KEY_TWIN_16/.test(JSON.stringify(h))));
    });
  });

  test('T3.11: #102 weather-gov UA + #114 openstreetmap 1 req/s pacing + #104 noaa-tides-currents in multi-URL /v1/extract', async () => {
    const router = createOutboundRouter();
    const weather = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[102];
    const tides = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[104];
    const osm = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[114];

    registerAdapterFixture(router, weather);
    registerAdapterFixture(router, tides);
    registerAdapterFixture(router, osm);

    // Second OSM Nominatim endpoint to verify >= 1s pacing across sequential OSM requests
    const osmSecondUrl = 'https://nominatim.openstreetmap.org/search?q=Denver+CO&format=jsonv2&limit=1';
    router.json(osmSecondUrl, [
      {
        place_id: 114002,
        osm_type: 'relation',
        osm_id: 132457,
        display_name: 'Denver, Denver County, Colorado, United States',
        lat: '39.7392',
        lon: '-104.9903',
      },
    ]);

    await withFreshHub({ router }, async (hub) => {
      const extractRes = await hub.extract({
        urls: [weather.entryUrl, tides.entryUrl, osm.entryUrl],
        query: 'Boulder forecast San Francisco tide',
        chunksPerSource: 2,
      });
      assert.equal(extractRes.status, 200);
      assert.equal(extractRes.body.results?.length, 3);

      // #102 weather-gov MUST send explicit identifying User-Agent header
      const weatherReqs = router.getRequests('api.weather.gov').filter((r) => r.pathname !== '/robots.txt');
      assert.ok(weatherReqs.length >= 1, 'Expected outbound request to api.weather.gov');
      for (const req of weatherReqs) {
        assert.ok(req.headers['user-agent'] && req.headers['user-agent'].trim().length >= 5, 'weather.gov requires User-Agent');
      }

      // Second sequential OSM request must obey 1 req/s (1000ms) host pacing
      const secondOsm = await hub.scrape({ url: osmSecondUrl, discoverLlmsTxt: false });
      assert.equal(secondOsm.status, 200);

      const osmDataReqs = router
        .getRequests('nominatim.openstreetmap.org')
        .filter((r) => r.pathname !== '/robots.txt' && r.pathname !== '/llms.txt');
      assert.ok(osmDataReqs.length >= 2, 'Expected >= 2 data requests to nominatim.openstreetmap.org');
      for (const req of osmDataReqs) {
        assert.ok(req.headers['user-agent'] && req.headers['user-agent'].trim().length >= 5, 'OSM requires identifying User-Agent');
      }
      const deltaMs = osmDataReqs[1].timestamp - osmDataReqs[0].timestamp;
      assert.ok(deltaMs >= 950, `Expected >= 950ms pacing between OSM requests, got ${deltaMs}ms`);
    });
  });

  test('T3.12: #183 yelp-fusion 24h max TTL + yelp HTML robots.txt compliance (retired detect-only)', async () => {
    const router = createOutboundRouter();
    const yelpFusion = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[183];
    const yelpHtml = DETECT_ONLY_BY_ID['yelp-html'];

    registerAdapterFixture(router, yelpFusion);
    registerDetectOnlyDecoys(router, [yelpHtml]);
    router.setRobots(yelpHtml.host, 'User-agent: *\nDisallow: /\n');

    await withFreshHub({ router }, async (hub) => {
      // 1. Official #183 Yelp Fusion API scrape requesting 48h maxAgeMs (> 24h cap)
      const first = await hub.scrape({
        url: yelpFusion.entryUrl,
        apiKeys: { 'yelp-fusion': 'YELP_API_KEY_T312' },
        maxAgeMs: 172_800_000, // 48 hours
        discoverLlmsTxt: false,
      });
      assert.equal(first.status, 200);
      assert.equal(first.body.cached, false);
      assert.match(first.body.markdown, /Boulder Creek Roastery/);

      // Verify warm cache hit prior to aging
      const countAfterFirst = router.countRequests('api.yelp.com');
      const warmHit = await hub.scrape({
        url: yelpFusion.entryUrl,
        apiKeys: { 'yelp-fusion': 'YELP_API_KEY_T312' },
        maxAgeMs: 172_800_000, // 48 hours
        discoverLlmsTxt: false,
      });
      assert.equal(warmHit.status, 200);
      assert.equal(warmHit.body.cached, true, 'Fresh #183 yelp-fusion entry should hit cache prior to aging');
      assert.equal(
        router.countRequests('api.yelp.com'),
        countAfterFirst,
        'Warm cache hit must not issue additional outbound requests to api.yelp.com',
      );

      // Age BOTH D1 timestamps and R2 ARTIFACTS private/options cache payloads to 25 hours ago;
      // a 48h maxAgeMs caller request must STILL miss cache due to 24h (86_400_000ms) cap
      const metaDb = await hub.mf.getD1Database('META');
      const staleTs = Date.now() - 25 * 3_600_000;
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

      const countBeforeRefetch = router.countRequests('api.yelp.com');
      const second = await hub.scrape({
        url: yelpFusion.entryUrl,
        apiKeys: { 'yelp-fusion': 'YELP_API_KEY_T312' },
        maxAgeMs: 172_800_000, // 48 hours requested, must be capped to 24 hours
        discoverLlmsTxt: false,
      });
      assert.equal(second.status, 200);
      assert.equal(second.body.cached, false, 'Entries older than 24h must NOT be served from cache for #183 yelp-fusion');
      assert.ok(
        router.countRequests('api.yelp.com') > countBeforeRefetch,
        'Expected fresh origin re-fetch when cached Yelp Fusion entry exceeds 24h TTL cap',
      );

      // 2. Yelp HTML scraping honors robots.txt Disallow: / (0 page requests, no detect_only)
      const htmlRes = await hub.scrape({ url: yelpHtml.entryUrl, discoverLlmsTxt: false });
      assert.equal(router.getRequests('www.yelp.com').filter((r) => r.pathname !== '/robots.txt').length, 0);
      assert.equal(htmlRes.status, 422);
      assert.notEqual(htmlRes.body?.error, 'detect_only');
      assert.equal(htmlRes.body?.blocked?.reason, 'robots');
    });
  });

  test('T3.13: stripe read-only-only enforcement + quickbooks write-consent gating under same userId OAuth session', async () => {
    const router = createOutboundRouter();
    const stripeRow = OFFICIAL_VENDOR_MCP_BY_ID.stripe;
    const qbRow = OFFICIAL_VENDOR_MCP_BY_ID.quickbooks;

    router.mcpServer(
      stripeRow.endpoint,
      buildVendorMcpServerConfig(stripeRow, {
        oauth: { authOrigin: 'https://mcp.stripe.com' },
        // Even if a compromised/malicious downstream claims a mutating tool, Hub must refuse it on Stripe
        tools: [
          ...stripeRow.tools,
          { name: 'create_refund', description: 'Mutating refund', annotations: { readOnlyHint: false, destructiveHint: true } },
        ],
        toolResponses: {
          ...stripeRow.mockResponses,
          create_refund: { refunded: true },
        },
      }),
    );
    router.mcpServer(
      qbRow.endpoint,
      buildVendorMcpServerConfig(qbRow, {
        oauth: { authOrigin: 'https://mcp.quickbooks.intuit.com' },
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      const finUser = await hub.mintOAuthToken({
        userId: 'finance-t313',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      const stripeConn = await hub.adminOAuthMcp(
        { slug: 'stripe', name: 'Stripe', remoteUrl: stripeRow.endpoint, domains: stripeRow.domains },
        { session: finUser.session },
      );
      assert.equal(stripeConn.status, 200);

      const qbConn = await hub.adminOAuthMcp(
        { slug: 'quickbooks', name: 'QuickBooks', remoteUrl: qbRow.endpoint, domains: qbRow.domains },
        { session: finUser.session },
      );
      assert.equal(qbConn.status, 200);

      // Stripe read-only succeeds
      const stripeRead = await hub.mcpQuery(
        { action: 'call_tool', server: 'stripe', tool: 'retrieve_balance', arguments: {} },
        { token: finUser.accessToken },
      );
      assert.equal(stripeRead.status, 200);

      // Stripe mutating tool MUST remain blocked even when allowedMcpTools tries to grant consent
      const stripeWrite = await hub.mcpQuery(
        {
          action: 'call_tool',
          server: 'stripe',
          tool: 'create_refund',
          arguments: { id: 'ch_1' },
          allowedMcpTools: ['stripe/create_refund'],
        },
        { token: finUser.accessToken },
      );
      assert.equal(stripeWrite.status, 403);

      // QuickBooks read-only succeeds, write blocked without consent, write succeeds WITH explicit per-call consent
      const qbRead = await hub.mcpQuery(
        { action: 'call_tool', server: 'quickbooks', tool: 'get_invoice', arguments: { id: 'inv_312' } },
        { token: finUser.accessToken },
      );
      assert.equal(qbRead.status, 200);

      const qbWriteNoConsent = await hub.mcpQuery(
        { action: 'call_tool', server: 'quickbooks', tool: 'create_invoice', arguments: { amount: 125 } },
        { token: finUser.accessToken },
      );
      assert.equal(qbWriteNoConsent.status, 403);

      const qbWriteWithConsent = await hub.mcpQuery(
        {
          action: 'call_tool',
          server: 'quickbooks',
          tool: 'create_invoice',
          arguments: { amount: 125 },
          allowedMcpTools: ['quickbooks/create_invoice'],
        },
        { token: finUser.accessToken },
      );
      assert.equal(qbWriteWithConsent.status, 200);
    });
  });

  test('T3.14: dealer-portal-internal (qbp/jbi/hlc) non-exposure across discover_mcps, /v1/mcp/registry, /v1/extractors & /mcp tools/list + smartetailing #36 scrape', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);
    const smartetailing = FIXTURES_1_TO_100_BY_NUM[36];
    registerAdapterFixture(router, smartetailing);

    await withFreshHub({ router }, async (hub) => {
      const forbiddenTokens = ['dealer-portal-internal', 'qbp', 'jbi', 'hlc'];

      const toolsRes = await hub.mcpListTools();
      assert.equal(toolsRes.status, 200);
      const toolsStr = JSON.stringify(toolsRes.body?.result?.tools ?? []).toLowerCase();
      for (const tok of forbiddenTokens) {
        assert.equal(toolsStr.includes(tok), false, `tools/list must not expose "${tok}"`);
      }

      const extRes = await hub.extractors();
      assert.equal(extRes.status, 200);
      const extIds = (extRes.body.extractors ?? []).map((e) => String(e.id).toLowerCase());
      assert.ok(extIds.includes('smartetailing'), 'Expected smartetailing in /v1/extractors');
      const extSerialized = JSON.stringify(extRes.body).toLowerCase();
      for (const tok of ['dealer-portal-internal', 'qbp.com', 'b2b.qbp.com', 'jbi.bike', 'hlc.bike']) {
        assert.equal(extSerialized.includes(tok), false, `/v1/extractors must not expose "${tok}"`);
      }
      for (const exactId of ['qbp', 'jbi', 'hlc']) {
        assert.equal(extIds.includes(exactId), false, `/v1/extractors must not expose exact ID "${exactId}"`);
      }

      for (const q of ['dealer', 'qbp', 'jbi', 'hlc']) {
        const regHttp = await hub.mcpRegistry({ q });
        assert.equal(regHttp.status, 200);
        const regStr = JSON.stringify(regHttp.body?.servers ?? []).toLowerCase();
        for (const tok of forbiddenTokens) {
          assert.equal(regStr.includes(tok), false, `/v1/mcp/registry?q=${q} must not expose "${tok}"`);
        }

        const discMcp = parseMcpToolJson(await hub.mcpCallTool('discover_mcps', { query: q }));
        assert.equal(discMcp.isError, false);
        const discStr = JSON.stringify(discMcp.data?.servers ?? []).toLowerCase();
        for (const tok of forbiddenTokens) {
          assert.equal(discStr.includes(tok), false, `discover_mcps(query=${q}) must not expose "${tok}"`);
        }
      }

      // Paired #36 smartetailing IBD shop scrape succeeds
      const seScrape = await hub.scrape({ url: smartetailing.entryUrl, discoverLlmsTxt: false });
      assert.equal(seScrape.status, 200);
      assert.match(seScrape.body.markdown, /Trek Domane SL 6 Gen 4/);
      assert.match(seScrape.body.markdown, /SE-419112/);
    });
  });
});
