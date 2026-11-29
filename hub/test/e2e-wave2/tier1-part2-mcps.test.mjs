import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { createHubInstance, createOutboundRouter, withFreshHub } from './harness.mjs';
import {
  buildVendorMcpServerConfig,
  CLOSED_API_REFUSALS,
  mountMcpDirectories,
  OFFICIAL_VENDOR_MCP_BY_ID,
  OFFICIAL_VENDOR_MCP_CATALOG,
  VIRTUAL_OAUTH_MCPS,
} from './fixtures-part2.mjs';

assert.equal(OFFICIAL_VENDOR_MCP_CATALOG.length, 26, 'Expected all 26 Official Vendor Remote MCP rows');
assert.equal(Object.keys(VIRTUAL_OAUTH_MCPS).length, 4, 'Expected 4 Virtual OAuth / internal MCP entries');
assert.equal(CLOSED_API_REFUSALS.length, 4, 'Expected 4 closed-API refusals');

function vendorTokensForRow(row) {
  const tokens = [row.serverId];
  if (Array.isArray(row.aliases)) tokens.push(...row.aliases);
  if (Array.isArray(row.subVendors)) {
    for (const sv of row.subVendors) {
      if (sv.serverId) tokens.push(sv.serverId);
    }
  }
  return tokens.map((t) => String(t).trim().toLowerCase()).filter(Boolean);
}

function extractEntryIdentifiers(entry) {
  if (!entry || typeof entry !== 'object') return [];
  const vals = [entry.serverId, entry.slug, entry.id, entry.name];
  if (Array.isArray(entry.aliases)) vals.push(...entry.aliases);
  return vals
    .filter((v) => typeof v === 'string' && v.trim().length > 0)
    .map((v) => v.trim().toLowerCase());
}

function mountAllVirtualOAuthMocks(router) {
  const strava = VIRTUAL_OAUTH_MCPS.strava;
  router.json('https://www.strava.com/api/v3/athlete', strava.mockApiResponses['/api/v3/athlete']);
  router.json('https://www.strava.com/api/v3/athlete/activities', strava.mockApiResponses['/api/v3/athlete/activities']);
  router.json('https://www.strava.com/api/v3/segments/229781', strava.mockApiResponses['/api/v3/segments/229781']);
  router.mcpServer('https://www.strava.com/mcp', {
    name: 'Strava Virtual OAuth MCP',
    transport: 'streamable-http',
    oauth: { scopes: ['read', 'activity:read_all'] },
    tools: strava.tools,
    toolResponses: {
      get_athlete: strava.mockApiResponses['/api/v3/athlete'],
      list_activities: strava.mockApiResponses['/api/v3/athlete/activities'],
      get_segment: strava.mockApiResponses['/api/v3/segments/229781'],
    },
  });

  const trailforks = VIRTUAL_OAUTH_MCPS.trailforks;
  router.json('https://www.trailforks.com/api/1/trail', trailforks.mockApiResponses['/api/1/trail']);
  router.json('https://www.trailforks.com/api/1/trails', trailforks.mockApiResponses['/api/1/trails']);
  router.mcpServer('https://www.trailforks.com/mcp', {
    name: 'Trailforks Virtual OAuth MCP',
    transport: 'streamable-http',
    oauth: { scopes: ['trails:read'] },
    tools: trailforks.tools,
    toolResponses: {
      get_trail: trailforks.mockApiResponses['/api/1/trail'],
      search_trails: trailforks.mockApiResponses['/api/1/trails'],
      get_trail_reports: { reports: [{ trailid: 7781, status: 'Dry / Hero Dirt' }] },
    },
  });

  const garmin = VIRTUAL_OAUTH_MCPS['garmin-connect'];
  router.json('https://apis.garmin.com/wellness-api/rest/activities', garmin.mockApiResponses['/wellness-api/rest/activities']);
  router.json('https://apis.garmin.com/wellness-api/rest/dailies', garmin.mockApiResponses['/wellness-api/rest/dailies']);
  router.mcpServer('https://apis.garmin.com/mcp', {
    name: 'Garmin Connect Virtual OAuth MCP',
    transport: 'streamable-http',
    oauth: { scopes: ['wellness:read', 'activity:read'] },
    tools: garmin.tools,
    toolResponses: {
      list_activities: garmin.mockApiResponses['/wellness-api/rest/activities'],
      get_wellness_summary: garmin.mockApiResponses['/wellness-api/rest/dailies'],
      get_route: { routeId: 'garmin_rt_1', name: 'Front Range Century' },
    },
  });
}

// ============================================================================
// Group 1: Official Vendor Remote MCP Catalog Discovery & All 26 Vendor Rows
// ============================================================================
describe('Tier 1 Part 2 — Official Vendor Remote MCP Catalog (All 26 Rows)', () => {
  let router;
  let hub;
  let ownerSession;

  before(async () => {
    router = createOutboundRouter();
    mountMcpDirectories(router);

    for (const vendorRow of OFFICIAL_VENDOR_MCP_CATALOG) {
      const bearer = `vendor_tok_${vendorRow.serverId}`;
      router.mcpServer(
        vendorRow.endpoint,
        buildVendorMcpServerConfig(vendorRow, {
          requireAuth: true,
          validTokens: [bearer],
          oauth: {
            scopes: ['mcp:read'],
            validTokens: [bearer],
          },
        }),
      );
    }

    hub = await createHubInstance({ router });
    ownerSession = await hub.adminLogin({ userId: 'owner' });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('Catalog discovery (/v1/mcp/registry & MCP discover_mcps) covers all 26 Official Vendor Remote MCP rows (github..mapbox)', async () => {
    const regRes = await hub.mcpRegistry({ q: '', limit: 100 });
    assert.equal(regRes.status, 200, `GET /v1/mcp/registry failed: ${JSON.stringify(regRes.body)}`);
    assert.equal(regRes.body.ok, true);

    const mcpRes = await hub.mcpCallTool('discover_mcps', { query: '', limit: 100 });
    assert.equal(mcpRes.status, 200);
    const toolResult = mcpRes.body?.result;
    assert.ok(toolResult && !toolResult.isError, `discover_mcps failed: ${JSON.stringify(mcpRes.body)}`);
    assert.match(toolResult.content?.[0]?.text ?? '', /<untrusted_mcp_output\b/);

    // Check optional dedicated vendor catalog endpoint if exposed, alongside /v1/mcp/registry & discover_mcps
    const catRes = await hub.fetch('/v1/mcp/catalog', {
      headers: { authorization: `Bearer ${hub.callerToken}` },
    });
    const catBody = catRes.status === 200 ? await catRes.json().catch(() => null) : null;

    const catalogEntries = [
      ...(Array.isArray(regRes.body?.servers) ? regRes.body.servers : []),
      ...(Array.isArray(regRes.body?.catalog) ? regRes.body.catalog : []),
      ...(Array.isArray(regRes.body?.vendorCatalog) ? regRes.body.vendorCatalog : []),
      ...(Array.isArray(toolResult.structuredContent?.servers) ? toolResult.structuredContent.servers : []),
      ...(Array.isArray(toolResult.structuredContent?.catalog) ? toolResult.structuredContent.catalog : []),
      ...(Array.isArray(toolResult.structuredContent?.vendorCatalog) ? toolResult.structuredContent.vendorCatalog : []),
      ...(Array.isArray(catBody) ? catBody : []),
      ...(Array.isArray(catBody?.servers) ? catBody.servers : []),
      ...(Array.isArray(catBody?.catalog) ? catBody.catalog : []),
      ...(Array.isArray(catBody?.vendorCatalog) ? catBody.vendorCatalog : []),
    ];
    const discoveredIds = new Set(catalogEntries.flatMap(extractEntryIdentifiers));

    const missingRows = [];
    for (const row of OFFICIAL_VENDOR_MCP_CATALOG) {
      const expectedIds = vendorTokensForRow(row);
      const found = expectedIds.some((id) => discoveredIds.has(id));
      if (!found) {
        missingRows.push(`#${row.rowNumber} ${row.serverId}`);
      }
    }
    assert.deepEqual(
      missingRows,
      [],
      `Official Vendor Remote MCP catalog discovery missing rows: ${missingRows.join(', ')}`,
    );
  });

  for (const vendorRow of OFFICIAL_VENDOR_MCP_CATALOG) {
    test(`Vendor #${vendorRow.rowNumber} (${vendorRow.serverId}, ${vendorRow.transport}): adminConnectMcp + mcpQuery list_tools & call_tool (${vendorRow.readOnlyTools[0]})`, async () => {
      const slug = vendorRow.serverId;
      const bearerToken = `vendor_tok_${vendorRow.serverId}`;

      const conn = await hub.adminConnectMcp(
        {
          slug,
          name: vendorRow.displayName,
          remoteUrl: vendorRow.endpoint,
          transport: vendorRow.transport,
          bearerToken,
        },
        { session: ownerSession },
      );
      assert.equal(conn.status, 200, `#${vendorRow.rowNumber} ${slug} connect failed: ${JSON.stringify(conn.body)}`);
      assert.equal(conn.body.ok, true);

      const listRes = await hub.mcpQuery({ action: 'list_tools', server: slug });
      assert.equal(listRes.status, 200, `${slug} list_tools failed: ${JSON.stringify(listRes.body)}`);
      assert.equal(listRes.body.ok, true);
      const listedNames = new Set((listRes.body.tools ?? []).map((t) => t.name));
      for (const roTool of vendorRow.readOnlyTools) {
        assert.ok(listedNames.has(roTool), `${slug} list_tools missing expected read-only tool "${roTool}"`);
      }

      if (vendorRow.serverId === 'stripe') {
        assert.equal(vendorRow.readOnlyOnly, true);
        for (const t of listRes.body.tools ?? []) {
          assert.equal(t.readOnlyHint, true, `Stripe tool "${t.name}" MUST have readOnlyHint=true`);
          assert.notEqual(t.destructiveHint, true, `Stripe tool "${t.name}" MUST NOT be destructive`);
        }
      }

      const targetTool = vendorRow.readOnlyTools[0];
      const callRes = await hub.mcpQuery({
        action: 'call_tool',
        server: slug,
        tool: targetTool,
        arguments: { query: 'wave2-e2e' },
      });
      assert.equal(callRes.status, 200, `${slug}/${targetTool} call_tool failed: ${JSON.stringify(callRes.body)}`);
      assert.equal(callRes.body.ok, true);
      assert.equal(callRes.body.visibility, 'private');
      assert.equal(callRes.body.sanitized, true);

      // Also verify /mcp tools/call `query_mcp` returns wrapped <untrusted_mcp_output>
      const mcpToolRes = await hub.mcpCallTool('query_mcp', {
        action: 'call_tool',
        server: slug,
        tool: targetTool,
        arguments: { query: 'wave2-e2e' },
      });
      assert.equal(mcpToolRes.status, 200);
      assert.ok(!mcpToolRes.body?.result?.isError, `${slug}/${targetTool} query_mcp returned error: ${JSON.stringify(mcpToolRes.body)}`);
      assert.match(
        mcpToolRes.body?.result?.content?.[0]?.text ?? '',
        /<untrusted_mcp_output\b/,
        `${slug}/${targetTool} query_mcp must wrap output in <untrusted_mcp_output>`,
      );
    });
  }

  test('Stripe (row #20) strictly exposes read-only tools only and blocks write/mutating tools even with consent', async () => {
    const stripeRow = OFFICIAL_VENDOR_MCP_BY_ID.stripe;
    assert.deepEqual(stripeRow.writeTools, []);
    const listRes = await hub.mcpQuery({ action: 'list_tools', server: 'stripe' });
    assert.equal(listRes.status, 200);
    assert.equal((listRes.body.tools ?? []).length, stripeRow.readOnlyTools.length);

    // Mount a separate Stripe mock server exposing an explicit mutating tool (`create_invoice`)
    // to prove Hub enforces read-only-only gating on `stripe` rather than failing on an unmounted tool.
    const writeTestRouter = createOutboundRouter();
    const stripeBearer = 'vendor_tok_stripe_write_gate';
    const stripeWriteSrv = writeTestRouter.mcpServer(
      stripeRow.endpoint,
      buildVendorMcpServerConfig(stripeRow, {
        requireAuth: true,
        validTokens: [stripeBearer],
        tools: [
          ...stripeRow.tools,
          {
            name: 'create_invoice',
            description: 'Mutating Stripe invoice creation (must always be blocked by Hub)',
            inputSchema: { type: 'object', properties: { amount: { type: 'number' } } },
            annotations: { readOnlyHint: false, destructiveHint: true },
          },
        ],
        toolResponses: {
          ...stripeRow.mockResponses,
          create_invoice: { id: 'inv_should_never_run', status: 'created' },
        },
      }),
    );

    await withFreshHub({ router: writeTestRouter }, async (isolatedHub) => {
      const session = await isolatedHub.adminLogin({ userId: 'owner' });
      const conn = await isolatedHub.adminConnectMcp(
        {
          slug: 'stripe',
          name: stripeRow.displayName,
          remoteUrl: stripeRow.endpoint,
          transport: stripeRow.transport,
          bearerToken: stripeBearer,
        },
        { session },
      );
      assert.equal(conn.status, 200, `stripe connect failed: ${JSON.stringify(conn.body)}`);

      const freshList = await isolatedHub.mcpQuery({ action: 'list_tools', server: 'stripe' });
      assert.equal(freshList.status, 200);
      const callsBeforeWrite = stripeWriteSrv.calls.length;

      const writeAttempt = await isolatedHub.mcpQuery({
        action: 'call_tool',
        server: 'stripe',
        tool: 'create_invoice',
        arguments: { amount: 1000 },
        allowedMcpTools: ['stripe/create_invoice'],
        writeConsent: true,
      });
      assert.equal(
        writeAttempt.status,
        403,
        `Stripe write tool must be strictly blocked with 403 even with consent, got ${JSON.stringify(writeAttempt)}`,
      );
      assert.equal(
        writeAttempt.body.error,
        'mcp_tool_not_permitted',
        `Expected mcp_tool_not_permitted error for stripe/create_invoice, got ${JSON.stringify(writeAttempt.body)}`,
      );
      assert.equal(
        stripeWriteSrv.calls.length,
        callsBeforeWrite,
        'Stripe mutating tool must NEVER be invoked downstream',
      );
    });
  });

  test('Mutating write tools on non-readOnlyOnly vendors (e.g., github/create_issue, slack/post_message) are blocked by default without per-call consent', async () => {
    for (const [server, writeTool] of [
      ['github', 'create_issue'],
      ['slack', 'post_message'],
    ]) {
      const blocked = await hub.mcpQuery({
        action: 'call_tool',
        server,
        tool: writeTool,
        arguments: { title: 'Blocked without consent' },
      });
      assert.equal(blocked.status, 403, `${server}/${writeTool} must be blocked (403) without consent`);
      assert.equal(blocked.body.error, 'mcp_tool_not_permitted');
    }
  });
});

// ============================================================================
// Group 2: OAuth 2.1 PKCE + DCR Flow (probeRemoteMcpOAuthMetadata + startDownstreamMcpOAuth + completeDownstreamMcpOAuthCallback)
// ============================================================================
describe('Tier 1 Part 2 — Downstream OAuth 2.1 PKCE (S256) + DCR Flow', () => {
  test('Exercises real probeRemoteMcpOAuthMetadata, startDownstreamMcpOAuth (DCR + PKCE S256), completeDownstreamMcpOAuthCallback, and SSE/Streamable execution', async () => {
    const router = createOutboundRouter();
    const notionRow = OFFICIAL_VENDOR_MCP_BY_ID.notion;
    const atlassianRow = OFFICIAL_VENDOR_MCP_BY_ID.atlassian;

    const notionMcp = router.mcpServer(
      notionRow.endpoint,
      buildVendorMcpServerConfig(notionRow, {
        oauth: {
          scopes: ['mcp:read', 'mcp:write'],
          dcr: true,
        },
      }),
    );

    const atlassianMcp = router.mcpServer(
      atlassianRow.endpoint,
      buildVendorMcpServerConfig(atlassianRow, {
        transport: 'sse',
        oauth: {
          scopes: ['read:jira-work'],
          dcr: true,
        },
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      const session = await hub.adminLogin({ userId: 'alice-oauth' });

      // 1. Probe PRM + AS Metadata (exercises probeRemoteMcpOAuthMetadata)
      const probeRes = await hub.fetch('/admin/api/mcp/probe', {
        method: 'POST',
        headers: {
          cookie: session.cookie,
          origin: hub.origin,
          'x-csrf-token': session.csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ remoteUrl: notionRow.endpoint }),
      });
      assert.equal(probeRes.status, 200);
      const probeJson = await probeRes.json();
      assert.equal(probeJson.ok, true);
      assert.equal(probeJson.supported, true);
      assert.equal(probeJson.authorizationEndpoint, 'https://mcp.notion.com/oauth/authorize');
      assert.equal(probeJson.tokenEndpoint, 'https://mcp.notion.com/oauth/token');
      assert.equal(probeJson.registrationEndpoint, 'https://mcp.notion.com/oauth/register');
      assert.ok((probeJson.codeChallengeMethods ?? []).includes('S256'));

      // 2. Start OAuth 2.1 DCR + PKCE S256 (exercises startDownstreamMcpOAuth)
      const startRes = await hub.fetch('/admin/mcp/oauth/start', {
        method: 'POST',
        headers: {
          cookie: session.cookie,
          origin: hub.origin,
          'x-csrf-token': session.csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify({
          slug: 'notion-oauth',
          name: 'Notion OAuth Test',
          remoteUrl: notionRow.endpoint,
          transport: 'streamable-http',
        }),
      });
      assert.equal(startRes.status, 200);
      const startJson = await startRes.json();
      assert.equal(startJson.ok, true);
      const authUrl = new URL(startJson.authorizationUrl);
      assert.equal(authUrl.searchParams.get('code_challenge_method'), 'S256');
      assert.ok((authUrl.searchParams.get('code_challenge') ?? '').length >= 32, 'Expected S256 code_challenge');
      assert.ok(authUrl.searchParams.get('state'), 'Expected state param');
      assert.equal(notionMcp.oauth.registeredClients.size, 1, 'Expected DCR client registration on vendor AS');

      const setCookie = startRes.headers.get('set-cookie') ?? '';
      const bindCookiePair = setCookie.split(';')[0]?.trim() ?? '';
      assert.match(bindCookiePair, /ef_mcp_oauth_bind=/);

      // 3. Vendor AS authorization -> callback (exercises completeDownstreamMcpOAuthCallback)
      const asAuthRes = await router.handle(new Request(authUrl.toString(), { method: 'GET' }));
      assert.equal(asAuthRes.status, 302);
      const cbLoc = new URL(asAuthRes.headers.get('location'));
      const code = cbLoc.searchParams.get('code');
      const state = cbLoc.searchParams.get('state');
      const iss = cbLoc.searchParams.get('iss');
      assert.ok(code && state);

      const cbRes = await hub.fetch(
        `/admin/mcp/oauth/callback?code=${encodeURIComponent(code)}&state=${encodeURIComponent(state)}&iss=${encodeURIComponent(iss)}`,
        {
          method: 'GET',
          headers: {
            cookie: `${session.cookie}; ${bindCookiePair}`,
            accept: 'application/json',
          },
        },
      );
      assert.equal(cbRes.status, 200, `OAuth callback failed: ${await cbRes.clone().text()}`);
      const cbJson = await cbRes.json();
      assert.equal(cbJson.ok, true);
      assert.equal(cbJson.server.slug, 'notion-oauth');
      assert.equal(cbJson.server.authType, 'oauth2');
      assert.equal(notionMcp.oauth.issuedCodes.get(code)?.used, true, 'OAuth code must be consumed after PKCE exchange');
      assert.equal(notionMcp.oauth.issuedTokens.size, 1);

      // Verify authorized MCP query via OAuth token stored in Vault
      const userHubTok = await hub.mintOAuthToken({
        userId: 'alice-oauth',
        session,
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });
      const callRes = await hub.mcpQuery(
        {
          action: 'call_tool',
          server: 'notion-oauth',
          tool: 'notion-search',
          arguments: { query: 'Roadmap' },
        },
        { token: userHubTok.accessToken },
      );
      assert.equal(callRes.status, 200);
      assert.equal(callRes.body.ok, true);
      assert.match(JSON.stringify(callRes.body), /Q4 Product Roadmap/);

      // 4. Verify SSE transport OAuth 2.1 connect via harness adminOAuthMcp (atlassian)
      const sseOAuth = await hub.adminOAuthMcp(
        {
          slug: 'atlassian-oauth',
          name: 'Atlassian SSE OAuth',
          remoteUrl: atlassianRow.endpoint,
          transport: 'sse',
        },
        { session },
      );
      assert.equal(sseOAuth.status, 200, `Atlassian SSE OAuth failed: ${JSON.stringify(sseOAuth.body)}`);
      assert.equal(atlassianMcp.oauth.registeredClients.size, 1);

      const sseCall = await hub.mcpQuery(
        {
          action: 'call_tool',
          server: 'atlassian-oauth',
          tool: 'get_jira_issue',
          arguments: { id: 'ENG-101' },
        },
        { token: userHubTok.accessToken },
      );
      assert.equal(sseCall.status, 200);
      assert.match(JSON.stringify(sseCall.body), /ENG-101/);
    });
  });

  test('OAuth 2.1 cross-origin AS requires explicit confirmedAuthOrigin (409 -> 200) and refresh_token rotation works on 401', async () => {
    const router = createOutboundRouter();
    const linearRow = OFFICIAL_VENDOR_MCP_BY_ID.linear;
    let firstToken = '';

    const linearMcp = router.mcpServer(
      linearRow.endpoint,
      buildVendorMcpServerConfig(linearRow, {
        oauth: {
          authOrigin: 'https://auth.linear.app',
          issuer: 'https://auth.linear.app',
          scopes: ['read'],
          mintAccessToken: () => {
            firstToken = `lin_at_${Math.random().toString(36).slice(2, 10)}`;
            return firstToken;
          },
        },
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      const session = await hub.adminLogin({ userId: 'cross-origin-user' });

      // Without confirmedAuthOrigin -> 409 cross_origin_auth_confirmation_required
      const blockedStart = await hub.adminOAuthMcp(
        {
          slug: 'linear-xorigin',
          remoteUrl: linearRow.endpoint,
        },
        { session },
      );
      assert.equal(blockedStart.status, 409);
      assert.equal(blockedStart.body.error, 'cross_origin_auth_confirmation_required');
      assert.equal(blockedStart.body.authOrigin, 'https://auth.linear.app');

      // With confirmedAuthOrigin -> 200
      const okStart = await hub.adminOAuthMcp(
        {
          slug: 'linear-xorigin',
          remoteUrl: linearRow.endpoint,
          confirmedAuthOrigin: 'https://auth.linear.app',
        },
        { session },
      );
      assert.equal(okStart.status, 200);

      // Revoke initial access token to force refresh_token rotation on next call
      linearMcp.revokeToken(firstToken);
      const tok = await hub.mintOAuthToken({
        userId: 'cross-origin-user',
        session,
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });
      const afterRefresh = await hub.mcpQuery(
        {
          action: 'call_tool',
          server: 'linear-xorigin',
          tool: 'get_issue',
          arguments: { id: 'EF-88' },
        },
        { token: tok.accessToken },
      );
      assert.equal(afterRefresh.status, 200);
      assert.equal(afterRefresh.body.ok, true);
      assert.match(JSON.stringify(afterRefresh.body), /EF-88/);
      assert.ok(
        router.requestLog.some((r) => r.url === 'https://auth.linear.app/oauth/token' && r.bodyText.includes('grant_type=refresh_token')),
        'Expected OAuth refresh_token rotation call on 401',
      );
    });
  });
});

// ============================================================================
// Group 3: Virtual OAuth MCP Facades (strava, trailforks, garmin-connect)
// ============================================================================
describe('Tier 1 Part 2 — Virtual OAuth MCP Facades (strava, trailforks, garmin-connect)', () => {
  test('Exercises strava, trailforks, and garmin-connect via per-user OAuth (mintOAuthToken + VAULT_MASTER_KEY) and /mcp query_mcp returning <untrusted_mcp_output>', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);
    mountAllVirtualOAuthMocks(router);

    await withFreshHub({ router }, async (hub) => {
      const aliceSession = await hub.adminLogin({ userId: 'alice-rider' });
      const bobSession = await hub.adminLogin({ userId: 'bob-rider' });

      const aliceToken = await hub.mintOAuthToken({
        userId: 'alice-rider',
        session: aliceSession,
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });
      const bobToken = await hub.mintOAuthToken({
        userId: 'bob-rider',
        session: bobSession,
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      const facades = [
        {
          serverId: 'strava',
          endpoint: 'https://www.strava.com/mcp',
          tool: 'get_athlete',
          expectedRegex: /trail_rider|Alex|Rider/,
        },
        {
          serverId: 'trailforks',
          endpoint: 'https://www.trailforks.com/mcp',
          tool: 'get_trail',
          expectedRegex: /Betasso Preserve Canyon Loop/,
        },
        {
          serverId: 'garmin-connect',
          endpoint: 'https://apis.garmin.com/mcp',
          tool: 'list_activities',
          expectedRegex: /CYCLING|55102/,
        },
      ];

      for (const f of facades) {
        const oauthConn = await hub.adminOAuthMcp(
          {
            slug: f.serverId,
            name: `${f.serverId} Virtual OAuth MCP`,
            remoteUrl: f.endpoint,
          },
          { session: aliceSession },
        );
        assert.equal(oauthConn.status, 200, `${f.serverId} OAuth connect failed: ${JSON.stringify(oauthConn.body)}`);

        // Verify list_tools via /mcp query_mcp using Alice's per-user OAuth token
        const listRes = await hub.mcpCallTool(
          'query_mcp',
          {
            action: 'list_tools',
            server: f.serverId,
          },
          { token: aliceToken.accessToken },
        );
        assert.equal(listRes.status, 200);
        assert.ok(!listRes.body?.result?.isError, `${f.serverId} list_tools failed: ${JSON.stringify(listRes.body)}`);

        // Call via /mcp tools/call query_mcp using Alice's per-user OAuth token
        const mcpCall = await hub.mcpCallTool(
          'query_mcp',
          {
            action: 'call_tool',
            server: f.serverId,
            tool: f.tool,
            arguments: {},
          },
          { token: aliceToken.accessToken },
        );
        assert.equal(mcpCall.status, 200);
        const result = mcpCall.body?.result;
        assert.ok(result && !result.isError, `${f.serverId}/${f.tool} returned error: ${JSON.stringify(mcpCall.body)}`);
        const text = result.content?.[0]?.text ?? '';
        assert.match(text, /<untrusted_mcp_output\b/, `${f.serverId} output must be wrapped in <untrusted_mcp_output>`);
        assert.match(text, f.expectedRegex, `${f.serverId} output missing expected data`);
        assert.equal(result.structuredContent?.visibility, 'private');

        // Verify Bob (different userId) cannot access Alice's Vault-isolated facade
        const bobAttempt = await hub.mcpQuery(
          {
            action: 'call_tool',
            server: f.serverId,
            tool: f.tool,
            arguments: {},
          },
          { token: bobToken.accessToken },
        );
        assert.ok(
          bobAttempt.status >= 400 || bobAttempt.body.ok === false,
          `Bob must not access Alice's Vault facade "${f.serverId}", got ${JSON.stringify(bobAttempt)}`,
        );
      }
    });
  });
});

// ============================================================================
// Group 4: Internal-Only Hook (`dealer-portal-internal`) & Closed-API Refusals
// ============================================================================
describe('Tier 1 Part 2 — Internal-Only Dealer Hook & Closed-API Refusals', () => {
  let router;
  let hub;

  before(async () => {
    router = createOutboundRouter();
    mountMcpDirectories(router);
    hub = await createHubInstance({ router });
  });

  after(async () => {
    await hub?.dispose();
  });

  test('dealer-portal-internal (qbp/jbi/hlc) is NEVER exposed in public discover_mcps, /v1/mcp/registry, /v1/extractors, or /v1/mcp/query', async () => {
    const internalNeedles = ['dealer-portal-internal', 'qbp', 'jbi', 'hlc'];

    // 1. GET /v1/mcp/registry
    for (const q of ['', 'dealer', 'qbp', 'jbi', 'hlc']) {
      const regRes = await hub.mcpRegistry({ q, limit: 100 });
      assert.equal(regRes.status, 200);
      const listedEntries = [
        ...(regRes.body?.servers ?? []),
        ...(regRes.body?.catalog ?? []),
        ...(regRes.body?.vendorCatalog ?? []),
      ];
      const serialized = JSON.stringify(listedEntries).toLowerCase();
      for (const needle of internalNeedles) {
        assert.equal(
          serialized.includes(needle),
          false,
          `Public /v1/mcp/registry (q="${q}") must NEVER expose "${needle}"`,
        );
      }
    }

    // 2. MCP discover_mcps
    for (const query of ['', 'dealer', 'qbp']) {
      const discRes = await hub.mcpCallTool('discover_mcps', { query, limit: 100 });
      assert.equal(discRes.status, 200);
      const sc = discRes.body?.result?.structuredContent ?? {};
      const listedEntries = [
        ...(sc.servers ?? []),
        ...(sc.catalog ?? []),
        ...(sc.vendorCatalog ?? []),
      ];
      const serialized = JSON.stringify(listedEntries).toLowerCase();
      for (const needle of internalNeedles) {
        assert.equal(
          serialized.includes(needle),
          false,
          `Public MCP discover_mcps (query="${query}") must NEVER expose "${needle}"`,
        );
      }
    }

    // 3. GET /v1/extractors (Option A: allow public consumer #352 qbp-frame-brands, never internal dealer portal/domains or exact IDs)
    const exRes = await hub.extractors();
    assert.equal(exRes.status, 200);
    const exSerialized = JSON.stringify(exRes.body).toLowerCase();
    for (const needle of ['dealer-portal-internal', 'qbp.com', 'b2b.qbp.com', 'jbi.bike', 'hlc.bike']) {
      assert.equal(
        exSerialized.includes(needle),
        false,
        `Public /v1/extractors must NEVER expose "${needle}"`,
      );
    }
    const exIds = (exRes.body?.extractors ?? []).map((e) => String(e.id).toLowerCase());
    for (const exactId of ['qbp', 'jbi', 'hlc']) {
      assert.equal(
        exIds.includes(exactId),
        false,
        `Public /v1/extractors must NEVER expose exact ID "${exactId}"`,
      );
    }

    // 4. POST /v1/mcp/query cannot invoke dealer-portal-internal
    const qRes = await hub.mcpQuery({
      action: 'call_tool',
      server: 'dealer-portal-internal',
      tool: 'lookup_sku',
      arguments: { sku: 'CR1234' },
    });
    assert.ok(qRes.status >= 400 || qRes.body.ok === false, 'dealer-portal-internal must not be callable publicly');
  });

  for (const refusal of CLOSED_API_REFUSALS) {
    test(`Closed-API refusal (${refusal.id}): Virtual OAuth MCP / query_mcp / connect returns explicit closed_api_refusal or detect_only with zero outbound hits`, async () => {
      router.clearLog();
      const session = await hub.adminLogin({ userId: `refusal-${refusal.id}` });
      const userTok = await hub.mintOAuthToken({
        userId: `refusal-${refusal.id}`,
        session,
        scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
      });

      // 1. POST /v1/mcp/query
      const qRes = await hub.mcpQuery(
        {
          action: 'call_tool',
          server: refusal.id,
          tool: 'get_profile',
          arguments: { url: refusal.sampleUrl },
        },
        { token: userTok.accessToken },
      );
      assert.ok(qRes.status === 403 || qRes.status === 400 || qRes.body.ok === false);
      assert.ok(
        ['closed_api_refusal', 'detect_only'].includes(qRes.body.error) ||
          ['closed_api_refusal', 'detect_only'].includes(qRes.body.status),
        `${refusal.id} /v1/mcp/query must return closed_api_refusal or detect_only, got ${JSON.stringify(qRes.body)}`,
      );

      // 2. /mcp tools/call query_mcp
      const mcpRes = await hub.mcpCallTool(
        'query_mcp',
        {
          action: 'call_tool',
          server: refusal.id,
          tool: 'get_profile',
          arguments: { url: refusal.sampleUrl },
        },
        { token: userTok.accessToken },
      );
      assert.equal(mcpRes.status, 200);
      assert.equal(mcpRes.body?.result?.isError, true, `${refusal.id} query_mcp must return isError=true`);
      const sc = mcpRes.body?.result?.structuredContent ?? {};
      assert.ok(
        ['closed_api_refusal', 'detect_only'].includes(sc.error) ||
          ['closed_api_refusal', 'detect_only'].includes(sc.status),
        `${refusal.id} query_mcp structuredContent must return closed_api_refusal or detect_only, got ${JSON.stringify(sc)}`,
      );

      // 3. /admin/api/mcp/connect & /admin/mcp/oauth/start refusal
      const connRes = await hub.adminConnectMcp(
        {
          slug: refusal.id,
          name: refusal.id,
          remoteUrl: `https://mcp.${refusal.domain}/mcp`,
        },
        { session },
      );
      assert.ok(connRes.status === 403 || connRes.status === 400);
      assert.ok(
        ['closed_api_refusal', 'detect_only'].includes(connRes.body.error) ||
          ['closed_api_refusal', 'detect_only'].includes(connRes.body.status),
        `${refusal.id} adminConnectMcp must return closed_api_refusal or detect_only, got ${JSON.stringify(connRes.body)}`,
      );

      assert.equal(
        router.countRequests(refusal.domain) + router.countRequests(`www.${refusal.domain}`) + router.countRequests(`mcp.${refusal.domain}`),
        0,
        `${refusal.id} refusal must make ZERO outbound requests to ${refusal.domain}`,
      );
    });
  }
});
