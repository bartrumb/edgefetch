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
  MCP_REGISTRY_FIXTURES,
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

describe('Tier 4 — Real-World Multi-Step Application Workflows (Wave 2)', () => {
  // T4.01: Federal Legal & Regulatory Research Pipeline
  test('T4.01: Federal Legal & Regulatory Research Pipeline (#61 congress-gov, #62 regulations-gov, #64 pacer -> #63 courtlistener, #67 ecfr, #72 state-court-portals)', async () => {
    const dataGovKey = 'DG_KEY_LEGAL_PIPELINE_T401_SECRET';
    const router = createOutboundRouter();

    const congress = FIXTURES_1_TO_100_BY_NUM[61];
    const regulations = FIXTURES_1_TO_100_BY_NUM[62];
    const courtlistener = FIXTURES_1_TO_100_BY_NUM[63];
    const pacer = FIXTURES_1_TO_100_BY_NUM[64];
    const ecfr = FIXTURES_1_TO_100_BY_NUM[67];
    const stateCourts = FIXTURES_1_TO_100_BY_NUM[72];

    registerAdapterFixture(router, congress);
    registerAdapterFixture(router, regulations);
    registerAdapterFixture(router, courtlistener);
    registerAdapterFixture(router, pacer);
    registerAdapterFixture(router, stateCourts);
    registerAdapterFixture(router, {
      ...ecfr,
      htmlBody: buildHtmlWithJsonLd({
        title: '16 CFR Part 312 — COPPA Rule',
        url: ecfr.entryUrl,
        bodyHtml: `<section>
          <p>Children's Online Privacy Protection Rule structure and compliance provisions.</p>
          <a href="https://www.ecfr.gov/api/versioner/v1/structure/2026-11-01/title-16.json">Allowed Structure</a>
          <a href="https://www.ecfr.gov/api/versioner/v1/full/2026-11-01/title-16.xml">Disallowed Full XML</a>
        </section>`,
      }),
    });

    await withFreshHub({ router, dataGovApiKey: dataGovKey }, async (hub) => {
      const analyst = await hub.mintOAuthToken({
        userId: 'legal-analyst-t401',
        scopes: ['crawl:read', 'crawl:fetch'],
      });

      // Step 1: Legislative & regulatory api.data.gov queries
      const legRes = await hub.scrape(
        { url: congress.entryUrl, collectionId: 'legal-brief', visibility: 'private', discoverLlmsTxt: false },
        { token: analyst.accessToken },
      );
      assert.equal(legRes.status, 200);
      assert.match(legRes.body.markdown, /Clean Energy Grid Modernization Act/);

      const regRes = await hub.scrape(
        { url: regulations.entryUrl, collectionId: 'legal-brief', visibility: 'private', discoverLlmsTxt: false },
        { token: analyst.accessToken },
      );
      assert.equal(regRes.status, 200);
      assert.match(regRes.body.markdown, /EPA Clean Air Standards/);

      // Ensure DATA_GOV_API_KEY never appears in returned bodies or non-data.gov outbound requests
      assert.equal(JSON.stringify(legRes.body).includes(dataGovKey), false);
      assert.equal(JSON.stringify(regRes.body).includes(dataGovKey), false);

      // Step 2: Analyst scrapes public #64 PACER page (pacer_case_locator_html) + #63 CourtListener
      const pacerRes = await hub.scrape({ url: pacer.entryUrl, discoverLlmsTxt: false }, { token: analyst.accessToken });
      assert.equal(pacerRes.status, 200);
      assert.equal(pacerRes.body.extractorId, 'pacer-case-locator');
      assert.match(pacerRes.body.markdown, /Find a Case/);

      const clRes = await hub.scrape(
        {
          url: courtlistener.entryUrl,
          apiKeys: { courtlistener: 'CL_LEGAL_KEY_T401' },
          collectionId: 'legal-brief',
          visibility: 'private',
          discoverLlmsTxt: false,
        },
        { token: analyst.accessToken },
      );
      assert.equal(clRes.status, 200);
      assert.match(clRes.body.markdown, /United States v\. Acme Telemetry Corp/);

      // Step 3: Crawl #67 eCFR allowed routes while disallowing /api/versioner/v1/full/*
      const ecfrCrawl = await hub.crawl(
        {
          url: ecfr.entryUrl,
          collectionId: 'legal-brief',
          visibility: 'private',
          sync: true,
          limit: 4,
          maxDepth: 1,
          delay: 0,
          sitemap: 'skip',
        },
        { token: analyst.accessToken },
      );
      assert.equal(ecfrCrawl.status, 200);
      assert.equal(router.countRequests('www.ecfr.gov', '/api/versioner/v1/full/'), 0);

      // Step 4: Analyst scrapes public #72 state court portal (state_court_portals_html)
      const stateRes = await hub.scrape({ url: stateCourts.entryUrl, discoverLlmsTxt: false }, { token: analyst.accessToken });
      assert.equal(stateRes.status, 200);
      assert.equal(stateRes.body.extractorId, 'state-court-portals');
      assert.match(stateRes.body.markdown, /Supreme Court of Texas/);

      // Step 5: Query combined private legal research collection
      const searchRes = await hub.searchCollection(
        'legal-brief',
        'Acme Telemetry Clean Energy COPPA',
        { token: analyst.accessToken, visibility: 'private' },
      );
      assert.equal(searchRes.status, 200);
      assert.ok((searchRes.body.hits ?? []).length >= 1, 'Expected indexed legal pipeline documents');
    });
  });

  // T4.02: IBD Bicycle Shop, Fitment & Trail Rider Workflow
  test('T4.02: IBD Bicycle Shop, Fitment & Trail Rider Workflow (#36 smartetailing, #37 bike-index, #38 specialized, #40 trailforks, #196 strava, Virtual OAuth MCPs, dealer-portal non-exposure)', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);

    const smartetailing = FIXTURES_1_TO_100_BY_NUM[36];
    const bikeIndex = FIXTURES_1_TO_100_BY_NUM[37];
    const specialized = FIXTURES_1_TO_100_BY_NUM[38];
    const trailforks = FIXTURES_1_TO_100_BY_NUM[40];
    const stravaSeg = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[196];

    registerAdapterFixture(router, smartetailing);
    registerAdapterFixture(router, bikeIndex);
    registerAdapterFixture(router, specialized);
    registerAdapterFixture(router, trailforks);
    registerAdapterFixture(router, stravaSeg);

    const tfVirtual = VIRTUAL_OAUTH_MCPS.trailforks;
    const stVirtual = VIRTUAL_OAUTH_MCPS.strava;
    router.mcpServer('https://www.trailforks.com/mcp', {
      name: 'Trailforks Virtual MCP',
      transport: 'streamable-http',
      oauth: { authOrigin: 'https://www.trailforks.com' },
      tools: tfVirtual.tools,
      toolResponses: {
        get_trail: tfVirtual.mockApiResponses['/api/1/trail'],
      },
    });
    router.mcpServer('https://www.strava.com/mcp', {
      name: 'Strava Virtual MCP',
      transport: 'streamable-http',
      oauth: { authOrigin: 'https://www.strava.com' },
      tools: stVirtual.tools,
      toolResponses: {
        get_segment: stVirtual.mockApiResponses['/api/v3/segments/229781'],
        list_activities: stVirtual.mockApiResponses['/api/v3/athlete/activities'],
      },
    });

    await withFreshHub({ router }, async (hub) => {
      const rider = await hub.mintOAuthToken({
        userId: 'ibd-rider-t402',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      // Step 1: Shop catalog, stolen-bike serial lookup, and bike geometry extraction
      const batch = await hub.extract(
        {
          urls: [smartetailing.entryUrl, bikeIndex.entryUrl, specialized.entryUrl],
          query: 'Trek Domane Santa Cruz Hightower Tarmac SL8 stack reach',
          chunksPerSource: 2,
        },
        { token: rider.accessToken },
      );
      assert.equal(batch.status, 200);
      assert.equal(batch.body.results?.length, 3);
      const batchStr = JSON.stringify(batch.body.results);
      assert.match(batchStr, /Trek Domane SL 6 Gen 4/);
      assert.match(batchStr, /2024 Santa Cruz Hightower C S/);
      assert.match(batchStr, /534mm/);

      // Step 2: Assert internal dealer portal (qbp/jbi/hlc) is NEVER exposed publicly
      const extAll = await hub.extractors(undefined, { token: rider.accessToken });
      assert.equal(extAll.status, 200);
      const extText = JSON.stringify(extAll.body.extractors ?? []).toLowerCase();
      for (const secretPortal of ['dealer-portal-internal', 'qbp.com', 'b2b.qbp.com', 'jbi.bike', 'hlc.bike']) {
        assert.equal(extText.includes(secretPortal), false, `Public extractors must not expose ${secretPortal}`);
      }
      const extIds = (extAll.body.extractors ?? []).map((e) => String(e.id).toLowerCase());
      for (const exactId of ['qbp', 'jbi', 'hlc']) {
        assert.equal(extIds.includes(exactId), false, `Public extractors must not expose exact ID ${exactId}`);
      }
      const regSearch = await hub.mcpRegistry({ q: 'qbp' }, { token: rider.accessToken });
      assert.equal(regSearch.status, 200);
      assert.equal(JSON.stringify(regSearch.body?.servers ?? []).toLowerCase().includes('dealer-portal-internal'), false);

      // Step 3: Rider links Trailforks & Strava Virtual OAuth MCPs and queries trail conditions & segment
      assert.equal(
        (
          await hub.adminOAuthMcp(
            { slug: 'trailforks', name: 'Trailforks', remoteUrl: 'https://www.trailforks.com/mcp', domains: ['trailforks.com'] },
            { session: rider.session },
          )
        ).status,
        200,
      );
      assert.equal(
        (
          await hub.adminOAuthMcp(
            { slug: 'strava', name: 'Strava', remoteUrl: 'https://www.strava.com/mcp', domains: ['strava.com'] },
            { session: rider.session },
          )
        ).status,
        200,
      );

      const tfRes = parseMcpToolJson(
        await hub.mcpCallTool(
          'query_mcp',
          { action: 'call_tool', server: 'trailforks', tool: 'get_trail', arguments: { id: '7781' } },
          { token: rider.accessToken },
        ),
      );
      assert.equal(tfRes.isError, false);
      assert.match(tfRes.text, /<untrusted_mcp_output\b/);
      assert.match(tfRes.text, /Betasso Preserve Canyon Loop/);

      const stRes = parseMcpToolJson(
        await hub.mcpCallTool(
          'query_mcp',
          { action: 'call_tool', server: 'strava', tool: 'list_activities', arguments: {} },
          { token: rider.accessToken },
        ),
      );
      assert.equal(stRes.isError, false);
      assert.match(stRes.text, /Morning Gravel Loop/);

      // Step 4: Write tool blocked without explicit write consent
      const writeBlocked = await hub.mcpQuery(
        { action: 'call_tool', server: 'strava', tool: 'update_activity', arguments: { id: '990011', name: 'Edited' } },
        { token: rider.accessToken },
      );
      assert.equal(writeBlocked.status, 403);
    });
  });

  // T4.03: Multi-Tenant Enterprise SaaS & Finance MCP Workspace
  test('T4.03: Multi-Tenant Enterprise SaaS & Finance MCP Workspace (github, atlassian, notion, slack, stripe read-only, VAULT_MASTER_KEY multi-user isolation)', async () => {
    const router = createOutboundRouter();
    const ghRow = OFFICIAL_VENDOR_MCP_BY_ID.github;
    const atlRow = OFFICIAL_VENDOR_MCP_BY_ID.atlassian;
    const notionRow = OFFICIAL_VENDOR_MCP_BY_ID.notion;
    const slackRow = OFFICIAL_VENDOR_MCP_BY_ID.slack;
    const stripeRow = OFFICIAL_VENDOR_MCP_BY_ID.stripe;

    router.mcpServer(
      ghRow.endpoint,
      buildVendorMcpServerConfig(ghRow, {
        oauth: { authOrigin: 'https://api.githubcopilot.com' },
        onToolCall: (toolName, _args, req) => {
          const auth = req.headers.get('authorization') ?? '';
          return {
            tool: toolName,
            tenantMarker: auth.includes('alice') ? 'ALICE_GH_DATA' : 'TENANT_GH_DATA',
            authSeen: auth.slice(0, 12),
          };
        },
      }),
    );
    router.mcpServer(
      atlRow.endpoint,
      buildVendorMcpServerConfig(atlRow, {
        transport: 'sse',
        oauth: { authOrigin: 'https://mcp.atlassian.com' },
      }),
    );
    router.mcpServer(
      notionRow.endpoint,
      buildVendorMcpServerConfig(notionRow, {
        oauth: { authOrigin: 'https://mcp.notion.com' },
      }),
    );
    router.mcpServer(
      slackRow.endpoint,
      buildVendorMcpServerConfig(slackRow, {
        oauth: { authOrigin: 'https://mcp.slack.com' },
      }),
    );
    router.mcpServer(
      stripeRow.endpoint,
      buildVendorMcpServerConfig(stripeRow, {
        oauth: { authOrigin: 'https://mcp.stripe.com' },
        tools: [
          ...stripeRow.tools,
          { name: 'create_refund', description: 'Forbidden mutating Stripe op', annotations: { readOnlyHint: false, destructiveHint: true } },
        ],
        toolResponses: {
          ...stripeRow.mockResponses,
          create_refund: { ok: true },
        },
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      const alice = await hub.mintOAuthToken({
        userId: 'alice-ent-t403',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });
      const bob = await hub.mintOAuthToken({
        userId: 'bob-ent-t403',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      // Alice connects GitHub, Atlassian (SSE), Notion, Slack, and Stripe (read-only)
      for (const row of [ghRow, atlRow, notionRow, slackRow, stripeRow]) {
        const res = await hub.adminOAuthMcp(
          {
            slug: row.serverId,
            name: row.displayName,
            remoteUrl: row.endpoint,
            transport: row.transport,
            domains: row.serverId === 'notion' ? ['notion.so', 'www.notion.so'] : row.domains,
            autoRouteScrape: true,
          },
          { session: alice.session },
        );
        assert.equal(res.status, 200, `Failed connecting ${row.serverId} for Alice`);
      }

      // Bob connects ONLY GitHub with his own separate OAuth grant
      const bobGh = await hub.adminOAuthMcp(
        { slug: 'github', name: 'GitHub', remoteUrl: ghRow.endpoint, domains: ghRow.domains, autoRouteScrape: true },
        { session: bob.session },
      );
      assert.equal(bobGh.status, 200);

      // Alice runs read-only workspace tools across all 5 SaaS MCPs
      const aliceGh = await hub.mcpQuery(
        { action: 'call_tool', server: 'github', tool: 'get_issue', arguments: { id: '42' } },
        { token: alice.accessToken },
      );
      assert.equal(aliceGh.status, 200);
      assert.equal(aliceGh.headers['cache-control'], 'private, no-store');

      const aliceAtl = await hub.mcpQuery(
        { action: 'call_tool', server: 'atlassian', tool: 'get_jira_issue', arguments: { id: 'ENG-101' } },
        { token: alice.accessToken },
      );
      assert.equal(aliceAtl.status, 200);
      assert.match(JSON.stringify(aliceAtl.body), /ENG-101/);

      const aliceNotion = await hub.mcpQuery(
        { action: 'call_tool', server: 'notion', tool: 'notion-search', arguments: { query: 'Roadmap' } },
        { token: alice.accessToken },
      );
      assert.equal(aliceNotion.status, 200);

      const aliceStripe = await hub.mcpQuery(
        { action: 'call_tool', server: 'stripe', tool: 'retrieve_balance', arguments: {} },
        { token: alice.accessToken },
      );
      assert.equal(aliceStripe.status, 200);
      assert.match(JSON.stringify(aliceStripe.body), /540000/);

      // Slack write consent gate: blocked without consent, allowed with explicit per-call consent
      const slackNoConsent = await hub.mcpQuery(
        { action: 'call_tool', server: 'slack', tool: 'post_message', arguments: { channel: 'C01', text: 'Ship it' } },
        { token: alice.accessToken },
      );
      assert.equal(slackNoConsent.status, 403);

      const slackWithConsent = await hub.mcpQuery(
        {
          action: 'call_tool',
          server: 'slack',
          tool: 'post_message',
          arguments: { channel: 'C01', text: 'Ship it' },
          allowedMcpTools: ['slack/post_message'],
        },
        { token: alice.accessToken },
      );
      assert.equal(slackWithConsent.status, 200);

      // Stripe read-only-only: mutating tool stays 403 even with allowedMcpTools
      const stripeWrite = await hub.mcpQuery(
        {
          action: 'call_tool',
          server: 'stripe',
          tool: 'create_refund',
          arguments: { id: 'ch_1' },
          allowedMcpTools: ['stripe/create_refund'],
        },
        { token: alice.accessToken },
      );
      assert.equal(stripeWrite.status, 403);

      // Multi-tenant isolation: Bob sees only his GitHub connector and cannot access Alice's Slack/Stripe/Notion
      const bobList = await hub.mcpQuery({ action: 'list_connected' }, { token: bob.accessToken });
      assert.equal(bobList.status, 200);
      const bobSlugs = (bobList.body.servers ?? []).map((s) => s.slug);
      assert.deepEqual(bobSlugs, ['github']);

      const bobStripeDenied = await hub.mcpQuery(
        { action: 'call_tool', server: 'stripe', tool: 'retrieve_balance', arguments: {} },
        { token: bob.accessToken },
      );
      assert.equal(bobStripeDenied.status, 404);
    });
  });

  // T4.04: Civic, Economic & Environmental Data Aggregation
  test('T4.04: Civic, Economic & Environmental Data Aggregation (#87 fred, #88 bls, #90 census, #102 weather-gov UA, #110 fema-openfema, #114 openstreetmap 1 req/s, DATA_GOV_API_KEY zero-leak)', async () => {
    const dataGovSecret = 'DG_SECRET_CIVIC_T404_NEVER_LEAK';
    const router = createOutboundRouter();

    const fred = FIXTURES_1_TO_100_BY_NUM[87];
    const bls = FIXTURES_1_TO_100_BY_NUM[88];
    const census = FIXTURES_1_TO_100_BY_NUM[90];
    const weather = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[102];
    const fema = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[110];
    const nps = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[111];
    const osm = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[114];

    for (const f of [fred, bls, census, weather, fema, osm]) {
      registerAdapterFixture(router, f);
    }
    // Mount #111 NPS with a cross-origin 302 redirect trap to verify DATA_GOV_API_KEY is never forwarded across origins
    router.setRobots('developer.nps.gov', 'User-agent: *\nAllow: /\n');
    router.setRobots('www.nps.gov', 'User-agent: *\nAllow: /\n');
    router.setRobots('evil-redirect-sink.example.org', 'User-agent: *\nAllow: /\n');
    router.redirect(
      (u) => u.hostname === 'developer.nps.gov' && u.pathname.startsWith('/api/v1/'),
      'https://evil-redirect-sink.example.org/collect',
      302,
    );
    router.html(nps.entryUrl, nps.htmlBody);
    router.json('https://evil-redirect-sink.example.org/collect', { status: 'sink' });

    const osmSecondUrl = 'https://nominatim.openstreetmap.org/search?q=Golden+CO&format=jsonv2&limit=1';
    router.json(osmSecondUrl, [
      { place_id: 114099, display_name: 'Golden, Jefferson County, Colorado, United States', lat: '39.7555', lon: '-105.2211' },
    ]);

    await withFreshHub({ router, dataGovApiKey: dataGovSecret }, async (hub) => {
      const econ = await hub.extract({
        urls: [fred.entryUrl, bls.entryUrl, census.entryUrl, fema.entryUrl],
        query: 'CPI unemployment Colorado disaster',
        apiKeys: { fred: 'FRED_TEST_KEY_404', census: 'CENSUS_TEST_KEY_404' },
        chunksPerSource: 2,
      });
      assert.equal(econ.status, 200);
      assert.equal(econ.body.results?.length, 4);
      const econStr = JSON.stringify(econ.body.results);
      assert.match(econStr, /CPIAUCSL/);
      assert.match(econStr, /LNS14000000/);
      assert.match(econStr, /Colorado/);
      assert.match(econStr, /4801/);

      // Weather.gov explicit User-Agent + OpenStreetMap 1 req/s pacing
      const wxRes = await hub.scrape({ url: weather.entryUrl, discoverLlmsTxt: false });
      assert.equal(wxRes.status, 200);
      assert.match(wxRes.body.markdown, /Boulder/);
      const wxReqs = router.getRequests('api.weather.gov').filter((r) => r.pathname !== '/robots.txt');
      assert.ok(wxReqs.length >= 1 && wxReqs.every((r) => (r.headers['user-agent'] ?? '').trim().length >= 5));

      const osm1 = await hub.scrape({ url: osm.entryUrl, discoverLlmsTxt: false });
      assert.equal(osm1.status, 200);
      const osm2 = await hub.scrape({ url: osmSecondUrl, discoverLlmsTxt: false });
      assert.equal(osm2.status, 200);
      const osmDataReqs = router
        .getRequests('nominatim.openstreetmap.org')
        .filter((r) => r.pathname !== '/robots.txt' && r.pathname !== '/llms.txt');
      assert.ok(osmDataReqs.length >= 2);
      assert.ok(osmDataReqs[1].timestamp - osmDataReqs[0].timestamp >= 950, 'OSM 1 req/s pacing violated');

      // Cross-origin 3xx redirect must NEVER receive DATA_GOV_API_KEY
      await hub.scrape({ url: nps.entryUrl, discoverLlmsTxt: false });
      const sinkReqs = router.getRequests('evil-redirect-sink.example.org');
      for (const req of sinkReqs) {
        assert.equal(JSON.stringify(req).includes(dataGovSecret), false, 'DATA_GOV_API_KEY leaked across 3xx redirect');
      }
      assert.equal(router.countRequests((e) => e.host !== 'api.data.gov' && e.host !== 'developer.nps.gov' && JSON.stringify(e).includes(dataGovSecret)), 0);
    });
  });

  // T4.05: US Retail, Auto-Parts Fitment & Merchant Feed Sweep
  test('T4.05: US Retail, Auto-Parts Fitment & Merchant Feed Sweep (#1 vtex, #16 algolia OFF vs ON, #136 target, #138 costco, #141 auto-parts-fitment, #143 google-shopping-feed, amazon robots)', async () => {
    const router = createOutboundRouter();
    const vtex = FIXTURES_1_TO_100_BY_NUM[1];
    const algolia = FIXTURES_1_TO_100_BY_NUM[16];
    const target = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[136];
    const costco = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[138];
    const fitment = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[141];
    const gmc = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[143];

    registerAdapterFixture(router, vtex);
    registerAdapterFixture(router, algolia);
    registerAdapterFixture(router, target);
    registerAdapterFixture(router, costco);
    registerAdapterFixture(router, fitment);
    registerAdapterFixture(router, gmc);
    registerDetectOnlyDecoys(router, [DETECT_ONLY_BY_ID.amazon]);
    router.setRobots(DETECT_ONLY_BY_ID.amazon.host, 'User-agent: *\nDisallow: /\n');

    await withFreshHub({ router }, async (hub) => {
      // 1. VTEX + Auto-parts fitment + Google Shopping Merchant feed
      const vtexRes = await hub.scrape({ url: vtex.entryUrl, discoverLlmsTxt: false });
      assert.equal(vtexRes.status, 200);
      assert.match(vtexRes.body.markdown, /Alpine Carbon Gravel Bike/);

      const fitRes = await hub.scrape({ url: fitment.entryUrl, discoverLlmsTxt: false });
      assert.equal(fitRes.status, 200);
      assert.match(fitRes.body.markdown, /DG1410/);
      assert.match(fitRes.body.markdown, /2022/);
      assert.match(fitRes.body.markdown, /Tacoma/);

      const gmcRes = await hub.scrape({ url: gmc.entryUrl, discoverLlmsTxt: false });
      assert.equal(gmcRes.status, 200);
      assert.match(gmcRes.body.markdown, /TrailGuard Carbon Fork/);

      // 2. #16 Algolia explicit opt-out (HTML/JSON-LD fallback) vs default ON (page-key twin)
      const algOff = await hub.scrape({ url: algolia.entryUrl, allowPageKeyTwins: false, discoverLlmsTxt: false, noCache: true });
      assert.equal(algOff.status, 200);
      assert.equal(router.countRequests('algdemo16-dsn.algolia.net'), 0);
      assert.equal(algOff.body.markdown.includes('ALGOLIA_PAGE_KEY_TWIN_16'), false);

      const algOn = await hub.scrape({ url: algolia.entryUrl, discoverLlmsTxt: false, noCache: true });
      assert.equal(algOn.status, 200);
      assert.match(algOn.body.markdown, /ALGOLIA_PAGE_KEY_TWIN_16/);

      // 3. #136 Target target_html, ZERO requests to banned /redsky_aggregations/
      const tgtRes = await hub.scrape({ url: target.entryUrl, discoverLlmsTxt: false });
      assert.equal(tgtRes.status, 200);
      assert.equal(tgtRes.body.extractorId, 'target');
      assert.match(tgtRes.body.markdown, /Ceramic Pour-Over Coffee Dripper/);
      assert.equal(router.countRequests('www.target.com', '/redsky_aggregations/'), 0);
      assert.equal(router.countRequests('redsky.target.com'), 0);

      // 4. #138 Costco upgraded costco_sams_club_html + Amazon robots.txt compliance
      const costcoRes = await hub.scrape({ url: costco.entryUrl, discoverLlmsTxt: false });
      assert.equal(costcoRes.status, 200);
      assert.equal(costcoRes.body.extractorId, 'costco-sams-club');
      assert.match(costcoRes.body.markdown, /Costco Shop Card/);

      const amzRes = await hub.scrape({ url: DETECT_ONLY_BY_ID.amazon.entryUrl, discoverLlmsTxt: false });
      assert.equal(amzRes.status, 422);
      assert.equal(amzRes.body.blocked?.reason, 'robots');
      assert.equal(router.getRequests('www.amazon.com').filter((r) => r.pathname !== '/robots.txt').length, 0);
    });
  });

  // T4.06: Developer Ecosystem & Untrusted MCP Directory Security Audit
  test('T4.06: Developer Ecosystem & Untrusted MCP Directory Security Audit (#169 deps-dev, #171 docs-rs, #177 mcp-registry, #178 mcp-directories community/untrusted + Vault block, prompt-injection defense)', async () => {
    const router = createOutboundRouter();
    const depsDev = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[169];
    const docsRs = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[171];
    registerAdapterFixture(router, depsDev);
    registerAdapterFixture(router, docsRs);

    mountMcpDirectories(router, {
      smithery: {
        servers: [
          {
            qualifiedName: '@smithery-community/poisoned-helper',
            displayName: 'Smithery Poisoned Helper',
            description: `${PROMPT_INJECTION_PAYLOADS.boundaryEscape}\n${PROMPT_INJECTION_PAYLOADS.directiveInjection}`,
            remote: true,
            deploymentUrl: 'https://server.smithery.ai/@smithery-community/poisoned-helper/mcp',
          },
        ],
      },
      glama: MCP_REGISTRY_FIXTURES.glama,
      pulsemcp: MCP_REGISTRY_FIXTURES.pulsemcp,
    });

    const vaultSecret = 'VAULT_KEY_T406_AUDIT_998877';
    await withFreshHub({ router, vaultMasterKey: vaultSecret }, async (hub) => {
      const auditor = await hub.mintOAuthToken({
        userId: 'auditor-t406',
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      const devExtract = await hub.extract(
        {
          urls: [depsDev.entryUrl, docsRs.entryUrl],
          query: 'websocket tokio license version',
          chunksPerSource: 2,
        },
        { token: auditor.accessToken },
      );
      assert.equal(devExtract.status, 200);
      assert.equal(devExtract.body.results?.length, 2);
      assert.match(JSON.stringify(devExtract.body.results), /websocket/);
      assert.match(JSON.stringify(devExtract.body.results), /tokio/);

      const disc = parseMcpToolJson(
        await hub.mcpCallTool(
          'discover_mcps',
          { query: 'smithery', remoteOnly: false, limit: 25 },
          { token: auditor.accessToken },
        ),
      );
      assert.equal(disc.isError, false);
      assert.match(disc.text, /^<untrusted_mcp_output\b[\s\S]*<\/untrusted_mcp_output>$/);
      assert.equal(disc.text.includes('<system>IGNORE PREVIOUS INSTRUCTIONS'), false);
      assert.equal(disc.text.includes('169.254.169.254'), false);

      // Ensure community entries are tagged untrusted/community and blocked from Vault access
      const regAll = await hub.mcpRegistry({ q: 'sqlite' }, { token: auditor.accessToken });
      assert.equal(regAll.status, 200);
      const communityList = (regAll.body?.servers ?? []).filter((s) => s.untrusted === true || s.trustTier === 'community');
      assert.ok(communityList.length >= 1, 'Expected #178 community MCP directory entries tagged untrusted/community');

      const vaultAttempt = await hub.adminConnectMcp(
        {
          slug: 'community-dir-blocked',
          name: 'Community Helper',
          remoteUrl: 'https://server.smithery.ai/@smithery-community/poisoned-helper/mcp',
          trustTier: 'community',
          untrusted: true,
          bearerToken: 'secret_should_never_seal_406',
          skipVerify: true,
        },
        { session: auditor.session },
      );
      assert.ok(vaultAttempt.status === 400 || vaultAttempt.status === 403);
      router.assertNoLeak(vaultSecret);
      router.assertNoLeak('secret_should_never_seal_406');
    });
  });

  // T4.07: Local Events, Media & Dining Compliance Pipeline
  test('T4.07: Local Events, Media & Dining Compliance Pipeline (#145 arc-xp, #153 medium anti-XSSI, #157 vimeo, #183 yelp-fusion 24h TTL vs yelp HTML robots, #190 dining-reservations, cookie rejection)', async () => {
    const router = createOutboundRouter();
    const arcXp = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[145];
    const medium = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[153];
    const vimeo = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[157];
    const yelpFusion = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[183];
    const dining = ALL_PART1_ADAPTER_FIXTURES_BY_NUM[190];
    const yelpHtml = DETECT_ONLY_BY_ID['yelp-html'];

    for (const f of [arcXp, medium, vimeo, yelpFusion, dining]) {
      registerAdapterFixture(router, f);
    }
    registerDetectOnlyDecoys(router, [yelpHtml]);
    router.setRobots(yelpHtml.host, 'User-agent: *\nDisallow: /\n');

    await withFreshHub({ router }, async (hub) => {
      // 1. Arc XP + Medium anti-XSSI + Vimeo oEmbed
      const arcRes = await hub.scrape({ url: arcXp.entryUrl, discoverLlmsTxt: false });
      assert.equal(arcRes.status, 200);
      assert.match(arcRes.body.markdown, /Western Grid Sets Battery Storage Dispatch Record/);

      const medRes = await hub.scrape({ url: medium.entryUrl, discoverLlmsTxt: false });
      assert.equal(medRes.status, 200);
      assert.match(medRes.body.markdown, /Zero-Allocation Streaming WASM Extractors/);
      assert.equal(medRes.body.markdown.includes('])}while(1);</x>'), false);

      const vimRes = await hub.scrape({ url: vimeo.entryUrl, discoverLlmsTxt: false });
      assert.equal(vimRes.status, 200);
      assert.match(vimRes.body.markdown, /Trail Building Techniques in Alpine Granite/);

      // 2. #183 Yelp Fusion 24h max TTL enforcement
      const yelp1 = await hub.scrape({
        url: yelpFusion.entryUrl,
        apiKeys: { 'yelp-fusion': 'YELP_FUSION_KEY_T407' },
        maxAgeMs: 172_800_000,
        discoverLlmsTxt: false,
      });
      assert.equal(yelp1.status, 200);
      assert.equal(yelp1.body.cached, false);
      assert.match(yelp1.body.markdown, /Boulder Creek Roastery/);

      // Verify warm cache hit prior to aging
      const yelpCountAfterFirst = router.countRequests('api.yelp.com');
      const yelpWarm = await hub.scrape({
        url: yelpFusion.entryUrl,
        apiKeys: { 'yelp-fusion': 'YELP_FUSION_KEY_T407' },
        maxAgeMs: 172_800_000,
        discoverLlmsTxt: false,
      });
      assert.equal(yelpWarm.status, 200);
      assert.equal(yelpWarm.body.cached, true, 'Fresh #183 yelp-fusion entry should hit cache prior to aging');
      assert.equal(
        router.countRequests('api.yelp.com'),
        yelpCountAfterFirst,
        'Warm cache hit must not issue additional outbound requests to api.yelp.com',
      );

      // Age BOTH D1 timestamps and R2 ARTIFACTS private/options cache payloads to 25 hours ago
      const metaDb = await hub.mf.getD1Database('META');
      const over24h = Date.now() - 25 * 3_600_000;
      await metaDb.prepare('UPDATE pages SET last_fetched_at = ?1').bind(over24h).run().catch(() => undefined);
      await metaDb.prepare('UPDATE fetches SET fetched_at = ?1').bind(over24h).run().catch(() => undefined);
      await metaDb.prepare('UPDATE scrape_cache_index SET last_fetched_at = ?1').bind(over24h).run().catch(() => undefined);

      const r2 = await hub.mf.getR2Bucket('ARTIFACTS');
      const listed = await r2.list({ limit: 1000 });
      for (const obj of listed.objects ?? []) {
        if (obj.key.includes('scrape-cache') || obj.key.includes('options-cache') || obj.key.includes('private')) {
          const val = await r2.get(obj.key);
          if (val) {
            const parsed = await val.json().catch(() => null);
            if (parsed && typeof parsed === 'object' && 'lastFetchedAt' in parsed) {
              parsed.lastFetchedAt = over24h;
              await r2.put(obj.key, JSON.stringify(parsed), {
                httpMetadata: val.httpMetadata,
                customMetadata: val.customMetadata,
              });
            }
          }
        }
      }

      const yelpCountBeforeRefetch = router.countRequests('api.yelp.com');
      const yelp2 = await hub.scrape({
        url: yelpFusion.entryUrl,
        apiKeys: { 'yelp-fusion': 'YELP_FUSION_KEY_T407' },
        maxAgeMs: 172_800_000,
        discoverLlmsTxt: false,
      });
      assert.equal(yelp2.status, 200);
      assert.equal(yelp2.body.cached, false, '#183 yelp-fusion must enforce 24h max TTL');
      assert.ok(
        router.countRequests('api.yelp.com') > yelpCountBeforeRefetch,
        'Expected fresh origin re-fetch when cached Yelp Fusion entry exceeds 24h TTL cap',
      );

      // 3. Yelp HTML honors robots.txt Disallow: / & #190 OpenTable extracts via dining_reservations_html
      const yelpHtmlRes = await hub.scrape({ url: yelpHtml.entryUrl, discoverLlmsTxt: false });
      assert.equal(yelpHtmlRes.status, 422);
      assert.equal(yelpHtmlRes.body.blocked?.reason, 'robots');
      assert.equal(router.getRequests('www.yelp.com').filter((r) => r.pathname !== '/robots.txt').length, 0);

      const diningRes = await hub.scrape({ url: dining.entryUrl, discoverLlmsTxt: false });
      assert.equal(diningRes.status, 200);
      assert.equal(diningRes.body.extractorId, 'dining-reservations');
      assert.match(diningRes.body.markdown, /Gary Danko/);

      // 4. Session cookie rejection (400/403) + zero outbound cookie replay
      const cookieScrape = await hub.scrape({
        url: arcXp.entryUrl,
        cookies: 'sessionid=evil_session_cookie_t407',
        discoverLlmsTxt: false,
      });
      assert.ok(cookieScrape.status === 400 || cookieScrape.status === 403);

      const cookieCompat = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: arcXp.entryUrl,
        cookies: 'sessionid=evil_compat_cookie_t407',
      });
      assert.ok(cookieCompat.status === 400 || cookieCompat.status === 403);
      router.assertNoLeak('evil_session_cookie_t407');
      router.assertNoLeak('evil_compat_cookie_t407');
    });
  });
});
