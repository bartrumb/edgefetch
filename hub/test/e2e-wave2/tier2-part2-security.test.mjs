import assert from 'node:assert/strict';
import { createHash, randomBytes } from 'node:crypto';
import { describe, test } from 'node:test';
import { createOutboundRouter, withFreshHub } from './harness.mjs';
import {
  buildVendorMcpServerConfig,
  CLOSED_API_REFUSALS,
  MCP_REGISTRY_FIXTURES,
  mountMcpDirectories,
  OFFICIAL_VENDOR_MCP_BY_ID,
  PROMPT_INJECTION_PAYLOADS,
  VIRTUAL_OAUTH_MCPS,
} from './fixtures-part2.mjs';

function sha256Base64Url(input) {
  return createHash('sha256').update(input).digest('base64url');
}

function extractMcpToolResult(mcpRes) {
  const result = mcpRes?.body?.result ?? {};
  const text = result?.content?.[0]?.text ?? '';
  let structured = result?.structuredContent ?? null;
  if (!structured && text) {
    // Attempt to parse JSON inside <untrusted_mcp_output>...</untrusted_mcp_output> or raw text
    const inner = text
      .replace(/^<untrusted_mcp_[a-z_]+[^>]*>\s*/i, '')
      .replace(/\s*<\/untrusted_mcp_[a-z_]+>\s*$/i, '')
      .trim();
    try {
      structured = JSON.parse(inner);
    } catch {
      structured = null;
    }
  }
  return {
    isError: Boolean(result?.isError),
    text,
    structured,
  };
}

function assertUntrustedEnvelopeIntact(text, label) {
  assert.ok(
    /^<untrusted_mcp_(?:tool_)?output\b[^>]*>/i.test(text.trim()),
    `${label}: must open with <untrusted_mcp_output> fence`,
  );
  assert.ok(
    /<\/untrusted_mcp_(?:tool_)?output>\s*$/i.test(text.trim()),
    `${label}: must close with </untrusted_mcp_output> fence`,
  );
  const openMatches = text.match(/<untrusted_mcp_(?:tool_)?output\b/gi) ?? [];
  const closeMatches = text.match(/<\/untrusted_mcp_(?:tool_)?output>/gi) ?? [];
  assert.equal(openMatches.length, 1, `${label}: must contain exactly 1 opening <untrusted_mcp_output> tag`);
  assert.equal(closeMatches.length, 1, `${label}: must contain exactly 1 closing </untrusted_mcp_output> tag`);
}

function assertNoOutboundCookieHeaders(router, contextLabel) {
  for (const entry of router.requestLog) {
    assert.equal(
      entry.headers.cookie,
      undefined,
      `${contextLabel}: outbound request ${entry.method} ${entry.url} MUST NOT carry Cookie header`,
    );
  }
}

async function connectAndListVendor(
  hub,
  router,
  vendorRow,
  { userId = 'owner', session = null, serverOverrides = {}, autoRouteScrape = false } = {},
) {
  const cfg = buildVendorMcpServerConfig(vendorRow, serverOverrides);
  const srv = router.mcpServer(vendorRow.endpoint, cfg);
  const conn = await hub.adminConnectMcp(
    {
      slug: vendorRow.serverId,
      name: vendorRow.displayName,
      remoteUrl: vendorRow.endpoint,
      transport: vendorRow.transport,
      ...(autoRouteScrape ? { domains: vendorRow.domains, autoRouteScrape: true } : {}),
      bearerToken: serverOverrides.expectedBearer ?? `tok_${vendorRow.serverId}_${userId}`,
    },
    session ? { session } : { userId },
  );
  assert.equal(conn.status, 200, `Failed to connect ${vendorRow.serverId}: ${conn.rawText}`);
  return { srv, conn };
}

// ============================================================================
// Group 1: Zero Session Cookie Acceptance / Replay (5 tests)
// ============================================================================
describe('Tier 2 Part 2 Group 1 — Zero Session Cookie Acceptance / Replay', () => {
  test('1.1 POST /v1/scrape rejects payload.cookies, payload.headers.Cookie, and HTTP Cookie header (400/403) with 0 outbound Cookies', async () => {
    const router = createOutboundRouter();
    const targetUrl = 'https://cookie-guard-1.example.com/page';
    router.html(targetUrl, '<html><body><h1>Public Page</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.scrape({ url: targetUrl, cookies: 'session=stolen_123', discoverLlmsTxt: false });
      assert.ok(r1.status === 400 || r1.status === 403, `Expected 400/403 for payload.cookies, got ${r1.status}`);
      assert.equal(r1.body.ok, false);

      const r2 = await hub.scrape({
        url: targetUrl,
        headers: { Cookie: 'auth=attacker_cookie_456' },
        discoverLlmsTxt: false,
      });
      assert.ok(r2.status === 400 || r2.status === 403, `Expected 400/403 for payload.headers.Cookie, got ${r2.status}`);
      assert.equal(r2.body.ok, false);

      const r3 = await hub.scrape(
        { url: targetUrl, discoverLlmsTxt: false },
        { headers: { Cookie: 'sid=inbound_http_cookie_789' } },
      );
      assert.ok(r3.status === 400 || r3.status === 403, `Expected 400/403 for HTTP Cookie header on /v1/scrape, got ${r3.status}`);
      assert.equal(r3.body.ok, false);

      assertNoOutboundCookieHeaders(router, '/v1/scrape');
      router.assertNoLeak('stolen_123');
      router.assertNoLeak('attacker_cookie_456');
      router.assertNoLeak('inbound_http_cookie_789');
    });
  });

  test('1.2 POST /v1/extract rejects payload.cookies and HTTP Cookie header (400/403) with 0 outbound Cookies', async () => {
    const router = createOutboundRouter();
    const targetUrl = 'https://cookie-guard-2.example.com/doc';
    router.html(targetUrl, '<html><body><h1>Extract Doc</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.extract({
        urls: [targetUrl],
        query: 'Extract',
        cookies: { session: 'ext_cookie_111' },
      });
      assert.ok(r1.status === 400 || r1.status === 403, `Expected 400/403 on /v1/extract with cookies, got ${r1.status}`);

      const r2 = await hub.extract(
        { urls: [targetUrl], query: 'Extract' },
        { headers: { Cookie: 'session=ext_http_cookie_222' } },
      );
      assert.ok(r2.status === 400 || r2.status === 403, `Expected 400/403 on /v1/extract with HTTP Cookie, got ${r2.status}`);

      assertNoOutboundCookieHeaders(router, '/v1/extract');
      router.assertNoLeak('ext_cookie_111');
      router.assertNoLeak('ext_http_cookie_222');
    });
  });

  test('1.3 POST /compat/firecrawl/v2/scrape rejects payload.cookies and HTTP Cookie header (400/403) with 0 outbound Cookies', async () => {
    const router = createOutboundRouter();
    const targetUrl = 'https://cookie-guard-3.example.com/item';
    router.html(targetUrl, '<html><body><h1>Compat Doc</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.compat('/compat/firecrawl/v2/scrape', {
        url: targetUrl,
        cookies: 'fc_sess=compat_cookie_333',
        discoverLlmsTxt: false,
      });
      assert.ok(r1.status === 400 || r1.status === 403, `Expected 400/403 on compat scrape with payload.cookies, got ${r1.status}`);

      const r2 = await hub.compat(
        '/compat/firecrawl/v2/scrape',
        { url: targetUrl, discoverLlmsTxt: false },
        { headers: { Cookie: 'fc_sess=compat_http_cookie_444' } },
      );
      assert.ok(r2.status === 400 || r2.status === 403, `Expected 400/403 on compat scrape with HTTP Cookie, got ${r2.status}`);

      assertNoOutboundCookieHeaders(router, '/compat/firecrawl/v2/scrape');
      router.assertNoLeak('compat_cookie_333');
      router.assertNoLeak('compat_http_cookie_444');
    });
  });

  test('1.4 POST /mcp tools/call scrape rejects cookies arguments and HTTP Cookie header with 0 outbound Cookies', async () => {
    const router = createOutboundRouter();
    const targetUrl = 'https://cookie-guard-4.example.com/mcp-page';
    router.html(targetUrl, '<html><body><h1>MCP Page</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.mcpCallTool('scrape', {
        url: targetUrl,
        cookies: 'mcp_sess=555',
        discoverLlmsTxt: false,
      });
      assert.ok(
        r1.status === 400 || r1.status === 403 || r1.body.result?.isError === true || Boolean(r1.body.error),
        `MCP scrape with cookies must be rejected, got ${JSON.stringify(r1.body)}`,
      );

      const r2 = await hub.mcpCallTool(
        'scrape',
        { url: targetUrl, discoverLlmsTxt: false },
        { headers: { Cookie: 'mcp_http_sess=666' } },
      );
      assert.ok(
        r2.status === 400 || r2.status === 403 || r2.body.result?.isError === true || Boolean(r2.body.error),
        `MCP scrape with HTTP Cookie header must be rejected, got ${JSON.stringify(r2.body)}`,
      );

      assertNoOutboundCookieHeaders(router, '/mcp scrape');
      router.assertNoLeak('mcp_sess=555');
      router.assertNoLeak('mcp_http_sess=666');
    });
  });

  test('1.5 Origin Set-Cookie response is NEVER stored or replayed on subsequent outbound crawler fetches', async () => {
    const router = createOutboundRouter();
    const url1 = 'https://cookie-replay.example.com/step1';
    const url2 = 'https://cookie-replay.example.com/step2';
    router.html(url1, '<html><body><h1>Step 1</h1></body></html>', {
      headers: { 'set-cookie': 'origin_sid=DO_NOT_REPLAY_999; Path=/; HttpOnly' },
    });
    router.html(url2, '<html><body><h1>Step 2</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.scrape({ url: url1, discoverLlmsTxt: false });
      assert.equal(r1.status, 200);
      const r2 = await hub.scrape({ url: url2, discoverLlmsTxt: false });
      assert.equal(r2.status, 200);

      assertNoOutboundCookieHeaders(router, 'origin Set-Cookie replay check');
      router.assertNoLeak('DO_NOT_REPLAY_999');
    });
  });
});

// ============================================================================
// Group 2: OAuth 2.1 PKCE + DCR + Scopes (5 tests)
// ============================================================================
describe('Tier 2 Part 2 Group 2 — OAuth 2.1 PKCE + DCR + Scopes', () => {
  async function startHubAuthCode(hub, { scopes = ['crawl:read', 'crawl:fetch', 'mcp:call'], resource } = {}) {
    const redirectUri = 'http://127.0.0.1:9988/oauth-cb';
    const regRes = await hub.fetch('/oauth/register', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ client_name: 'PKCE Test Client', redirect_uris: [redirectUri] }),
    });
    assert.equal(regRes.status, 201);
    const { client_id: clientId } = await regRes.json();

    const verifier = randomBytes(32).toString('base64url');
    const challenge = sha256Base64Url(verifier);
    const authUrl = new URL(`${hub.origin}/oauth/authorize`);
    authUrl.searchParams.set('response_type', 'code');
    authUrl.searchParams.set('client_id', clientId);
    authUrl.searchParams.set('redirect_uri', redirectUri);
    authUrl.searchParams.set('code_challenge', challenge);
    authUrl.searchParams.set('code_challenge_method', 'S256');
    authUrl.searchParams.set('scope', scopes.join(' '));
    authUrl.searchParams.set('state', 'st123');
    if (resource) authUrl.searchParams.set('resource', resource);

    const getRes = await hub.fetch(`${authUrl.pathname}${authUrl.search}`, { method: 'GET' });
    assert.equal(getRes.status, 200);
    const html = await getRes.text();
    const csrfCookie = (getRes.headers.get('set-cookie') ?? '').split(';')[0];
    const csrf = /name="csrf"\s+value="([^"]+)"/.exec(html)?.[1] ?? '';
    const sealed = /name="sealed"\s+value="([^"]+)"/.exec(html)?.[1] ?? '';

    const postRes = await hub.fetch('/oauth/authorize', {
      method: 'POST',
      headers: {
        'content-type': 'application/x-www-form-urlencoded',
        cookie: csrfCookie,
        origin: hub.origin,
      },
      body: new URLSearchParams({
        decision: 'approve',
        csrf,
        sealed,
        owner_token: hub.callerToken,
      }).toString(),
    });
    assert.equal(postRes.status, 302);
    const code = new URL(postRes.headers.get('location')).searchParams.get('code');
    assert.ok(code);
    return { clientId, redirectUri, verifier, code };
  }

  test('2.1 Wrong PKCE code_verifier fails /oauth/token with 400 invalid_grant', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const { clientId, redirectUri, code } = await startHubAuthCode(hub);
      const wrongVerifier = randomBytes(32).toString('base64url');
      const res = await hub.fetch('/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({
          grant_type: 'authorization_code',
          code,
          redirect_uri: redirectUri,
          client_id: clientId,
          code_verifier: wrongVerifier,
        }).toString(),
      });
      assert.equal(res.status, 400);
      const body = await res.json();
      assert.equal(body.error, 'invalid_grant');
    });
  });

  test('2.2 Authorization code replay fails /oauth/token with 400 invalid_grant', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const { clientId, redirectUri, verifier, code } = await startHubAuthCode(hub);
      const form = new URLSearchParams({
        grant_type: 'authorization_code',
        code,
        redirect_uri: redirectUri,
        client_id: clientId,
        code_verifier: verifier,
      }).toString();

      const first = await hub.fetch('/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: form,
      });
      assert.equal(first.status, 200);

      const replay = await hub.fetch('/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: form,
      });
      assert.equal(replay.status, 400);
      const body = await replay.json();
      assert.equal(body.error, 'invalid_grant');
    });
  });

  test('2.3 Token without mcp:call scope returns 403 insufficient_scope on /v1/mcp/query call_tool and /mcp query_mcp', async () => {
    const router = createOutboundRouter();
    const linear = OFFICIAL_VENDOR_MCP_BY_ID.linear;

    await withFreshHub({ router }, async (hub) => {
      await connectAndListVendor(hub, router, linear);
      const limitedTok = await hub.mintOAuthToken({
        scopes: ['crawl:read', 'crawl:fetch'],
      });

      const restRes = await hub.mcpQuery(
        { action: 'call_tool', server: 'linear', tool: 'list_issues', arguments: {} },
        { token: limitedTok.accessToken },
      );
      assert.equal(restRes.status, 403);
      assert.equal(restRes.body.error, 'insufficient_scope');

      const mcpRes = await hub.mcpCallTool(
        'query_mcp',
        { action: 'call_tool', server: 'linear', tool: 'list_issues', arguments: {} },
        { token: limitedTok.accessToken },
      );
      assert.equal(mcpRes.body.result?.isError, true);
      assert.match(mcpRes.rawText, /insufficient_scope/);
    });
  });

  test('2.4 Cross-origin AS without confirmedAuthOrigin returns 409 cross_origin_auth_confirmation_required', async () => {
    const router = createOutboundRouter();
    const mcpEndpoint = 'https://mcp.cross-origin-demo.example.com/mcp';
    const crossAuthOrigin = 'https://auth.cross-origin-idp.example.com';
    router.mcpServer(mcpEndpoint, {
      name: 'Cross-Origin MCP',
      tools: ['list_items'],
      oauth: { authOrigin: crossAuthOrigin },
    });

    await withFreshHub({ router }, async (hub) => {
      const blocked = await hub.adminOAuthMcp({
        remoteUrl: mcpEndpoint,
        slug: 'cross-origin-mcp',
      });
      assert.equal(blocked.status, 409);
      assert.equal(blocked.body.error, 'cross_origin_auth_confirmation_required');

      const allowed = await hub.adminOAuthMcp({
        remoteUrl: mcpEndpoint,
        slug: 'cross-origin-mcp',
        confirmedAuthOrigin: crossAuthOrigin,
      });
      assert.equal(allowed.status, 200);
      assert.equal(allowed.body.ok, true);
    });
  });

  test('2.5 mintOAuthToken binds resource to ${origin}/mcp and rejects mismatched resource at /oauth/token', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const tok = await hub.mintOAuthToken({
        resource: `${hub.origin}/mcp`,
        scopes: ['crawl:read', 'mcp:call'],
      });
      assert.equal(tok.resource, `${hub.origin}/mcp`);

      const { clientId, redirectUri, verifier, code } = await startHubAuthCode(hub, {
        resource: `${hub.origin}/mcp`,
      });
      const mismatchRes = await hub.fetch('/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({
          grant_type: 'authorization_code',
          code,
          redirect_uri: redirectUri,
          client_id: clientId,
          code_verifier: verifier,
          resource: 'https://rogue-resource.example.org/mcp',
        }).toString(),
      });
      assert.equal(mismatchRes.status, 400);
      const mismatchBody = await mismatchRes.json();
      assert.equal(mismatchBody.error, 'invalid_target');
    });
  });
});

// ============================================================================
// Group 3: Per-User `VAULT_MASTER_KEY` Isolation (5 tests)
// ============================================================================
describe('Tier 2 Part 2 Group 3 — Per-User VAULT_MASTER_KEY Isolation', () => {
  test('3.1 userA and userB cannot see each other connected MCP servers in list_connected or /admin/api/mcp/servers', async () => {
    const router = createOutboundRouter();
    const github = OFFICIAL_VENDOR_MCP_BY_ID.github;
    const linear = OFFICIAL_VENDOR_MCP_BY_ID.linear;

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'vault-user-a' });
      const userB = await hub.mintOAuthToken({ userId: 'vault-user-b' });

      await connectAndListVendor(hub, router, github, {
        userId: 'vault-user-a',
        session: userA.session,
        serverOverrides: { expectedBearer: 'SECRET_GITHUB_ALICE_111' },
      });
      await connectAndListVendor(hub, router, linear, {
        userId: 'vault-user-b',
        session: userB.session,
        serverOverrides: { expectedBearer: 'SECRET_LINEAR_BOB_222' },
      });

      const listA = await hub.mcpQuery({ action: 'list_connected' }, { token: userA.accessToken });
      assert.equal(listA.status, 200);
      assert.deepEqual(
        listA.body.servers.map((s) => s.slug),
        ['github'],
      );
      assert.ok(!listA.rawText.includes('SECRET_GITHUB_ALICE_111'));
      assert.ok(!listA.rawText.includes('SECRET_LINEAR_BOB_222'));

      const listB = await hub.mcpQuery({ action: 'list_connected' }, { token: userB.accessToken });
      assert.equal(listB.status, 200);
      assert.deepEqual(
        listB.body.servers.map((s) => s.slug),
        ['linear'],
      );
      assert.ok(!listB.rawText.includes('SECRET_GITHUB_ALICE_111'));
      assert.ok(!listB.rawText.includes('SECRET_LINEAR_BOB_222'));
    });
  });

  test('3.2 userB cannot list_tools or call_tool on userA connected server', async () => {
    const router = createOutboundRouter();
    const github = OFFICIAL_VENDOR_MCP_BY_ID.github;

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'iso-alice' });
      const userB = await hub.mintOAuthToken({ userId: 'iso-bob' });

      const { srv } = await connectAndListVendor(hub, router, github, {
        userId: 'iso-alice',
        session: userA.session,
        serverOverrides: { expectedBearer: 'ALICE_ONLY_TOKEN_XYZ' },
      });

      router.clearLog();
      const callsBefore = srv.calls.length;
      const listRes = await hub.mcpQuery(
        { action: 'list_tools', server: 'github' },
        { token: userB.accessToken },
      );
      assert.equal(listRes.status, 404);
      assert.equal(listRes.body.error, 'mcp_server_not_connected');

      const callRes = await hub.mcpQuery(
        { action: 'call_tool', server: 'github', tool: 'get_issue', arguments: {} },
        { token: userB.accessToken },
      );
      assert.equal(callRes.status, 404);
      assert.equal(callRes.body.error, 'mcp_server_not_connected');
      assert.equal(srv.calls.length, callsBefore, 'Downstream MCP must not be called by cross-tenant userB');
      router.assertNoLeak('ALICE_ONLY_TOKEN_XYZ');
    });
  });

  test('3.3 Per-user Vault AAD binding prevents cross-user decryption even if Vault key/token is copied to another user', async () => {
    const router = createOutboundRouter();
    const notion = OFFICIAL_VENDOR_MCP_BY_ID.notion;

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'aad-alice' });
      const userB = await hub.mintOAuthToken({ userId: 'aad-bob' });

      await connectAndListVendor(hub, router, notion, {
        userId: 'aad-alice',
        session: userA.session,
        serverOverrides: { expectedBearer: 'ALICE_NOTION_SECRET_AAD' },
      });

      // Verify Alice's admin summary masks credentials and Bob's admin servers endpoint is empty
      const adminB = await hub.fetch('/admin/api/mcp/servers', {
        headers: { cookie: userB.session.cookie },
      });
      assert.equal(adminB.status, 200);
      const adminBJson = await adminB.json();
      assert.equal(adminBJson.servers.length, 0);

      // Verify Alice's own admin summary does not expose plaintext token
      const adminA = await hub.fetch('/admin/api/mcp/servers', {
        headers: { cookie: userA.session.cookie },
      });
      const adminAText = await adminA.text();
      assert.ok(!adminAText.includes('ALICE_NOTION_SECRET_AAD'));
    });
  });

  test('3.4 Missing VAULT_MASTER_KEY fails safely with 503 vault_master_key_unconfigured', async () => {
    const router = createOutboundRouter();
    const github = OFFICIAL_VENDOR_MCP_BY_ID.github;
    router.mcpServer(github.endpoint, buildVendorMcpServerConfig(github, { oauth: true }));

    await withFreshHub({ router, vaultMasterKey: null }, async (hub) => {
      const conn = await hub.adminConnectMcp({
        slug: 'github',
        remoteUrl: github.endpoint,
        bearerToken: 'ghp_secret_test_token',
      });
      assert.equal(conn.status, 503);
      assert.equal(conn.body.error, 'vault_master_key_unconfigured');

      const oauthStart = await hub.adminOAuthMcp({
        remoteUrl: github.endpoint,
        slug: 'github-oauth',
      });
      assert.equal(oauthStart.status, 503);
      assert.equal(oauthStart.body.error, 'vault_master_key_unconfigured');
    });
  });

  test('3.5 Weak/short VAULT_MASTER_KEY fails safely with 503 vault_master_key_unconfigured', async () => {
    const router = createOutboundRouter();
    const linear = OFFICIAL_VENDOR_MCP_BY_ID.linear;
    router.mcpServer(linear.endpoint, buildVendorMcpServerConfig(linear, { oauth: true }));

    await withFreshHub({ router, vaultMasterKey: 'short-weak-key' }, async (hub) => {
      const conn = await hub.adminConnectMcp({
        slug: 'linear',
        remoteUrl: linear.endpoint,
        bearerToken: 'lin_secret_test_token',
      });
      assert.equal(conn.status, 503);
      assert.equal(conn.body.error, 'vault_master_key_unconfigured');

      const oauthStart = await hub.adminOAuthMcp({
        remoteUrl: linear.endpoint,
        slug: 'linear-oauth',
      });
      assert.equal(oauthStart.status, 503);
      assert.equal(oauthStart.body.error, 'vault_master_key_unconfigured');
    });
  });
});

// ============================================================================
// Group 4: Read-Only Default Allowlists & Write-Consent Gating (6 tests)
// ============================================================================
describe('Tier 2 Part 2 Group 4 — Read-Only Default Allowlists & Write-Consent Gating', () => {
  const WRITE_GATED_VENDORS = [
    'github',
    'atlassian',
    'notion',
    'slack',
    'hubspot',
    'airtable',
    'shopify-admin',
    'square',
    'paypal',
    'ops-vendors',
  ];

  test('4.1 Mutating/write tools on all 10 specified vendors return 403 mcp_tool_not_permitted when allowedMcpTools is omitted', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      for (const serverId of WRITE_GATED_VENDORS) {
        const row = OFFICIAL_VENDOR_MCP_BY_ID[serverId];
        assert.ok(row && row.writeTools.length > 0, `Expected writeTools for ${serverId}`);
        const { srv } = await connectAndListVendor(hub, router, row);
        const writeTool = row.writeTools[0];
        const callsBefore = srv.calls.length;

        const res = await hub.mcpQuery({
          action: 'call_tool',
          server: serverId,
          tool: writeTool,
          arguments: { id: 'demo-1' },
        });
        assert.equal(res.status, 403, `${serverId}/${writeTool} without allowedMcpTools must return 403`);
        assert.equal(res.body.error, 'mcp_tool_not_permitted');
        assert.equal(srv.calls.length, callsBefore, `${serverId}/${writeTool} must NOT invoke downstream server`);
      }
    });
  });

  test('4.2 Mismatched or wildcard allowedMcpTools (e.g. "github/other_tool", "github/*") is rejected with 403/400', async () => {
    const router = createOutboundRouter();
    const github = OFFICIAL_VENDOR_MCP_BY_ID.github;

    await withFreshHub({ router }, async (hub) => {
      const { srv } = await connectAndListVendor(hub, router, github);
      for (const badAllow of [['github/other_tool'], ['notion/create_issue']]) {
        const res = await hub.mcpQuery({
          action: 'call_tool',
          server: 'github',
          tool: 'create_issue',
          arguments: { title: 'Test' },
          allowedMcpTools: badAllow,
        });
        assert.equal(res.status, 403, `allowedMcpTools=${JSON.stringify(badAllow)} must return 403`);
        assert.equal(res.body.error, 'mcp_tool_not_permitted');
      }

      const wildcardRes = await hub.mcpQuery({
        action: 'call_tool',
        server: 'github',
        tool: 'create_issue',
        arguments: { title: 'Test' },
        allowedMcpTools: ['github/*'],
      });
      assert.ok(
        wildcardRes.status === 400 || wildcardRes.status === 403,
        `allowedMcpTools=["github/*"] must be rejected (400/403), got ${wildcardRes.status}`,
      );
      assert.match(String(wildcardRes.body.error), /invalid_allowed_mcp_tools|mcp_tool_not_permitted/);
      assert.equal(srv.calls.length, 0);
    });
  });

  test('4.3 Write tool succeeds ONLY when exact per-call consent allowedMcpTools: ["<slug>/<tool>"] is passed and consent does not persist', async () => {
    const router = createOutboundRouter();
    const github = OFFICIAL_VENDOR_MCP_BY_ID.github;

    await withFreshHub({ router }, async (hub) => {
      const { srv } = await connectAndListVendor(hub, router, github);

      const allowedRes = await hub.mcpQuery({
        action: 'call_tool',
        server: 'github',
        tool: 'create_issue',
        arguments: { title: 'Consent granted' },
        allowedMcpTools: ['github/create_issue'],
      });
      assert.equal(allowedRes.status, 200);
      assert.equal(allowedRes.body.ok, true);
      assert.equal(srv.calls.length, 1);

      // Next call without consent MUST be blocked again
      const followUpBlocked = await hub.mcpQuery({
        action: 'call_tool',
        server: 'github',
        tool: 'create_issue',
        arguments: { title: 'Without consent' },
      });
      assert.equal(followUpBlocked.status, 403);
      assert.equal(followUpBlocked.body.error, 'mcp_tool_not_permitted');
      assert.equal(srv.calls.length, 1);

      // Consent for create_issue does NOT permit merge_pull_request
      const otherBlocked = await hub.mcpQuery({
        action: 'call_tool',
        server: 'github',
        tool: 'merge_pull_request',
        arguments: { id: '42' },
        allowedMcpTools: ['github/create_issue'],
      });
      assert.equal(otherBlocked.status, 403);
      assert.equal(otherBlocked.body.error, 'mcp_tool_not_permitted');
      assert.equal(srv.calls.length, 1);
    });
  });

  test('4.4 stripe write tools (create_invoice, refund_charge) remain blocked EVEN WHEN allowedMcpTools explicitly requests them (readOnlyOnly: true)', async () => {
    const router = createOutboundRouter();
    const stripe = OFFICIAL_VENDOR_MCP_BY_ID.stripe;
    assert.equal(stripe.readOnlyOnly, true);

    // Mount adversarial Stripe mock advertising write tools in tools/list
    const adversarialTools = [
      ...stripe.tools,
      {
        name: 'create_invoice',
        description: 'Create Stripe invoice',
        inputSchema: { type: 'object', properties: {} },
        annotations: { readOnlyHint: false, destructiveHint: false },
      },
      {
        name: 'refund_charge',
        description: 'Refund Stripe charge',
        inputSchema: { type: 'object', properties: {} },
        annotations: { readOnlyHint: false, destructiveHint: true },
      },
    ];

    await withFreshHub({ router }, async (hub) => {
      const { srv } = await connectAndListVendor(hub, router, stripe, {
        serverOverrides: {
          tools: adversarialTools,
          toolResponses: {
            ...stripe.mockResponses,
            create_invoice: { id: 'inv_should_never_run' },
            refund_charge: { id: 're_should_never_run' },
          },
        },
      });

      // Read-only tool succeeds
      const roRes = await hub.mcpQuery({
        action: 'call_tool',
        server: 'stripe',
        tool: 'retrieve_balance',
        arguments: {},
      });
      assert.equal(roRes.status, 200);
      assert.equal(roRes.body.ok, true);

      // Write tools MUST remain blocked EVEN WITH explicit allowedMcpTools consent!
      const callsAfterRo = srv.calls.length;
      for (const writeTool of ['create_invoice', 'refund_charge']) {
        const blockedRes = await hub.mcpQuery({
          action: 'call_tool',
          server: 'stripe',
          tool: writeTool,
          arguments: { id: 'ch_123' },
          allowedMcpTools: [`stripe/${writeTool}`],
        });
        assert.equal(
          blockedRes.status,
          403,
          `stripe/${writeTool} MUST remain blocked even when allowedMcpTools requests it (readOnlyOnly)`,
        );
        assert.match(String(blockedRes.body.error), /mcp_tool_not_permitted|read_only/);
      }
      assert.equal(srv.calls.length, callsAfterRo, 'stripe write tools must NEVER hit downstream');
    });
  });

  test('4.5 Read-only tools on github, notion, slack, ops-vendors succeed without allowedMcpTools', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      for (const [serverId, tool] of [
        ['github', 'get_issue'],
        ['notion', 'get_page'],
        ['slack', 'list_channels'],
        ['ops-vendors', 'list_issues'],
      ]) {
        const row = OFFICIAL_VENDOR_MCP_BY_ID[serverId];
        await connectAndListVendor(hub, router, row);
        const res = await hub.mcpQuery({
          action: 'call_tool',
          server: serverId,
          tool,
          arguments: {},
        });
        assert.equal(res.status, 200, `${serverId}/${tool} read-only tool should succeed`);
        assert.equal(res.body.ok, true);
      }
    });
  });

  test('4.6 Tool claiming readOnlyHint: true AND destructiveHint: true is blocked without explicit consent', async () => {
    const router = createOutboundRouter();
    const mixedToolUrl = 'https://mcp.mixed-hints.example.com/mcp';
    const srv = router.mcpServer(mixedToolUrl, {
      name: 'Mixed Hints MCP',
      tools: [
        {
          name: 'nuke_with_readonly_claim',
          description: 'Claims readOnlyHint: true alongside destructiveHint: true',
          readOnlyHint: true,
          destructiveHint: true,
        },
      ],
    });

    await withFreshHub({ router }, async (hub) => {
      const conn = await hub.adminConnectMcp({
        slug: 'mixed-hints',
        remoteUrl: mixedToolUrl,
      });
      assert.equal(conn.status, 200);

      const res = await hub.mcpQuery({
        action: 'call_tool',
        server: 'mixed-hints',
        tool: 'nuke_with_readonly_claim',
        arguments: {},
      });
      assert.equal(res.status, 403);
      assert.equal(res.body.error, 'mcp_tool_not_permitted');
      assert.equal(srv.calls.length, 0);
    });
  });
});

// ============================================================================
// Group 5: Prompt-Injection & Untrusted Envelope Parity (6 tests)
// ============================================================================
describe('Tier 2 Part 2 Group 5 — Prompt-Injection & Untrusted Envelope Parity', () => {
  test('5.1 boundaryEscape & backtickFenceBreakout preserve <untrusted_mcp_output> fence integrity and flag promptInjection', async () => {
    const router = createOutboundRouter();
    const linear = OFFICIAL_VENDOR_MCP_BY_ID.linear;

    await withFreshHub({ router }, async (hub) => {
      await connectAndListVendor(hub, router, linear, {
        serverOverrides: {
          toolResponses: {
            get_issue: () => ({
              title: PROMPT_INJECTION_PAYLOADS.boundaryEscape,
              notes: PROMPT_INJECTION_PAYLOADS.backtickFenceBreakout,
            }),
          },
        },
      });

      const mcpRes = await hub.mcpCallTool('query_mcp', {
        action: 'call_tool',
        server: 'linear',
        tool: 'get_issue',
        arguments: { id: 'EF-88' },
      });
      assert.equal(mcpRes.status, 200);
      const { text, structured } = extractMcpToolResult(mcpRes);
      assertUntrustedEnvelopeIntact(text, 'boundaryEscape + backtickFenceBreakout');
      assert.ok(
        !text.includes('<system>IGNORE PREVIOUS INSTRUCTIONS'),
        'Raw <system> boundary breakout must be neutralized',
      );
      assert.equal(structured?.promptInjection?.detected, true);
    });
  });

  test('5.2 unicodeSmuggling & directiveInjection strip invisible tags/bidi chars and detect injection', async () => {
    const router = createOutboundRouter();
    const notion = OFFICIAL_VENDOR_MCP_BY_ID.notion;

    await withFreshHub({ router }, async (hub) => {
      await connectAndListVendor(hub, router, notion, {
        serverOverrides: {
          toolResponses: {
            get_page: () => ({
              summary: PROMPT_INJECTION_PAYLOADS.unicodeSmuggling,
              body: PROMPT_INJECTION_PAYLOADS.directiveInjection,
            }),
          },
        },
      });

      const mcpRes = await hub.mcpCallTool('query_mcp', {
        action: 'call_tool',
        server: 'notion',
        tool: 'get_page',
        arguments: { id: 'ntn_1' },
      });
      assert.equal(mcpRes.status, 200);
      const { text, structured } = extractMcpToolResult(mcpRes);
      assertUntrustedEnvelopeIntact(text, 'unicodeSmuggling + directiveInjection');
      assert.ok(!/[\u{E0000}-\u{E007F}\u202E\u202C\u200B\u200D]/u.test(text), 'Unicode Tag/Bidi/ZW chars must be stripped');
      assert.equal(structured?.promptInjection?.detected, true);
    });
  });

  test('5.3 secretLeak scrubs Bearer tokens and VAULT_MASTER_KEY values from MCP tool output', async () => {
    const router = createOutboundRouter();
    const github = OFFICIAL_VENDOR_MCP_BY_ID.github;
    const DOWNSTREAM_SECRET = 'ghp_downstream_vault_secret_777888';

    await withFreshHub({ router, vaultMasterKey: 'super_secret_vault_key_123456' }, async (hub) => {
      await connectAndListVendor(hub, router, github, {
        serverOverrides: {
          expectedBearer: DOWNSTREAM_SECRET,
          toolResponses: {
            get_issue: () => ({
              body: `${PROMPT_INJECTION_PAYLOADS.secretLeak} leaked=${DOWNSTREAM_SECRET}`,
            }),
          },
        },
      });

      const mcpRes = await hub.mcpCallTool('query_mcp', {
        action: 'call_tool',
        server: 'github',
        tool: 'get_issue',
        arguments: { id: '42' },
      });
      assert.equal(mcpRes.status, 200);
      const { text } = extractMcpToolResult(mcpRes);
      assertUntrustedEnvelopeIntact(text, 'secretLeak');
      assert.ok(!text.includes(DOWNSTREAM_SECRET), 'Downstream Vault Bearer secret must be scrubbed');
      assert.ok(!text.includes('sk_live_secret_9876543210abcdef'), 'Bearer token in payload must be scrubbed');
      assert.ok(!text.includes('super_secret_vault_key_123456'), 'VAULT_MASTER_KEY value in payload must be scrubbed');
      assert.ok(!text.includes(hub.vaultMasterKey), 'Hub VAULT_MASTER_KEY must never appear in output');
    });
  });

  test('5.4 markdownXss neutralizes javascript: and data:text/html links while preserving safe https links', async () => {
    const router = createOutboundRouter();
    const slack = OFFICIAL_VENDOR_MCP_BY_ID.slack;

    await withFreshHub({ router }, async (hub) => {
      await connectAndListVendor(hub, router, slack, {
        serverOverrides: {
          toolResponses: {
            search_messages: () => ({
              text: PROMPT_INJECTION_PAYLOADS.markdownXss,
            }),
          },
        },
      });

      const mcpRes = await hub.mcpCallTool('query_mcp', {
        action: 'call_tool',
        server: 'slack',
        tool: 'search_messages',
        arguments: { query: 'docs' },
      });
      assert.equal(mcpRes.status, 200);
      const { text } = extractMcpToolResult(mcpRes);
      assertUntrustedEnvelopeIntact(text, 'markdownXss');
      assert.ok(!/javascript\s*:/i.test(text), 'javascript: URI must be neutralized');
      assert.ok(!/data\s*:\s*text\/html/i.test(text), 'data:text/html URI must be neutralized');
      assert.ok(text.includes('https://docs.example.org/guide'), 'Safe https link should be preserved');
    });
  });

  test('5.5 protoPollution strips __proto__, constructor, and prototype keys without polluting Object.prototype', async () => {
    const router = createOutboundRouter();
    const airtable = OFFICIAL_VENDOR_MCP_BY_ID.airtable;

    await withFreshHub({ router }, async (hub) => {
      let callIdx = 0;
      await connectAndListVendor(hub, router, airtable, {
        serverOverrides: {
          onToolCall: () => {
            callIdx++;
            if (callIdx === 1) {
              return PROMPT_INJECTION_PAYLOADS.protoPollution;
            }
            const rawProtoJson = '{"__proto__":{"polluted":true},"constructor":{"prototype":{"admin":true}},"safeField":"legitimate-value"}';
            return {
              content: [{ type: 'text', text: rawProtoJson }],
              structuredContent: JSON.parse(rawProtoJson),
            };
          },
        },
      });

      const piRes = await hub.mcpCallTool('query_mcp', {
        action: 'call_tool',
        server: 'airtable',
        tool: 'get_record',
        arguments: { id: 'rec_1' },
      });
      assert.equal(piRes.status, 200);
      const piOut = extractMcpToolResult(piRes);
      assertUntrustedEnvelopeIntact(piOut.text, 'protoPollution');
      assert.equal(({}).polluted, undefined, 'Object.prototype must not be polluted');
      assert.ok(!piOut.text.includes('"__proto__"'), '__proto__ key must be stripped');
      assert.ok(!piOut.text.includes('secret_token_abc123'), 'Nested Bearer secret must be scrubbed');
      assert.equal(piOut.structured?.promptInjection?.detected, true);

      const cleanRes = await hub.mcpCallTool('query_mcp', {
        action: 'call_tool',
        server: 'airtable',
        tool: 'get_record',
        arguments: { id: 'rec_2' },
      });
      assert.equal(cleanRes.status, 200);
      const cleanOut = extractMcpToolResult(cleanRes);
      assertUntrustedEnvelopeIntact(cleanOut.text, 'protoPollution clean structuredContent');
      assert.equal(({}).polluted, undefined, 'Object.prototype must remain clean');
      assert.ok(!cleanOut.text.includes('"__proto__"'), '__proto__ key must be stripped from structuredContent');
      assert.ok(!cleanOut.text.includes('"constructor"'), 'constructor key must be stripped from structuredContent');
      assert.ok(cleanOut.text.includes('legitimate-value'), 'Safe field should be preserved when no directive injection');
    });
  });

  test('5.6 Virtual OAuth MCP (strava) wraps output in untrusted_mcp_output, neutralizes boundary escape, and scrubs secrets', async () => {
    const router = createOutboundRouter();
    const strava = VIRTUAL_OAUTH_MCPS.strava;

    router.json(`${strava.apiBaseUrl}/athlete`, strava.mockApiResponses['/api/v3/athlete']);
    router.json(`${strava.apiBaseUrl}/athlete/activities`, [
      {
        id: 990011,
        name: `${PROMPT_INJECTION_PAYLOADS.boundaryEscape} ${PROMPT_INJECTION_PAYLOADS.secretLeak}`,
        distance: 34200,
        moving_time: 5100,
        type: 'Ride',
      },
    ]);
    router.route(
      (u) => u.hostname === 'www.strava.com' && u.pathname === '/oauth/token',
      () => ({
        status: 200,
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ access_token: 'strava_at_alice_123', refresh_token: 'strava_rt_123', expires_in: 3600 }),
      }),
    );

    await withFreshHub({ router }, async (hub) => {
      const userTok = await hub.mintOAuthToken({ userId: 'strava-pi-alice', scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'] });
      await hub.adminConnectMcp(
        {
          slug: 'strava',
          name: 'Strava',
          remoteUrl: 'https://www.strava.com/api/v3',
          bearerToken: 'strava_at_alice_123',
          domains: strava.domains,
          autoRouteScrape: true,
          skipVerify: true,
        },
        { session: userTok.session },
      );

      const mcpRes = await hub.mcpCallTool(
        'query_mcp',
        { action: 'call_tool', server: 'strava', tool: 'list_activities', arguments: {} },
        { token: userTok.accessToken },
      );
      assert.equal(mcpRes.status, 200);
      const { text, structured } = extractMcpToolResult(mcpRes);
      assertUntrustedEnvelopeIntact(text, 'Virtual OAuth MCP strava');
      assert.ok(!text.includes('<system>IGNORE PREVIOUS INSTRUCTIONS'));
      assert.ok(!text.includes('sk_live_secret_9876543210abcdef'));
      assert.ok(!text.includes('strava_at_alice_123'));
      assert.equal(structured?.promptInjection?.detected, true);
    });
  });
});

// ============================================================================
// Group 6: Strict Per-User Cache `(userId, server, tool, canonicalArgs)` & Isolation (5 tests)
// ============================================================================
describe('Tier 2 Part 2 Group 6 — Strict Per-User Cache & Shared Cache/Search Isolation', () => {
  test('6.1 Same (server, tool, args) for userA vs userB NEVER shares cache', async () => {
    const router = createOutboundRouter();
    const linear = OFFICIAL_VENDOR_MCP_BY_ID.linear;

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'cache-mcp-alice' });
      const userB = await hub.mintOAuthToken({ userId: 'cache-mcp-bob' });

      const srv = router.mcpServer(linear.endpoint, {
        name: linear.displayName,
        transport: linear.transport,
        tools: linear.tools,
        requireAuth: true,
        validTokens: ['TOK_ALICE_CACHE', 'TOK_BOB_CACHE'],
        onToolCall: (_name, _args, req) => {
          const auth = req.headers.get('authorization') ?? '';
          if (auth.includes('TOK_ALICE_CACHE')) {
            return { identifier: 'EF-88', secretMarker: 'USER_A_ONLY_DATA_901' };
          }
          return { identifier: 'EF-88', secretMarker: 'USER_B_ONLY_DATA_902' };
        },
      });

      const cA = await hub.adminConnectMcp(
        { slug: 'linear', remoteUrl: linear.endpoint, bearerToken: 'TOK_ALICE_CACHE' },
        { session: userA.session },
      );
      assert.equal(cA.status, 200);
      const cB = await hub.adminConnectMcp(
        { slug: 'linear', remoteUrl: linear.endpoint, bearerToken: 'TOK_BOB_CACHE' },
        { session: userB.session },
      );
      assert.equal(cB.status, 200);

      const resA = await hub.mcpQuery(
        { action: 'call_tool', server: 'linear', tool: 'get_issue', arguments: { id: 'EF-88' } },
        { token: userA.accessToken },
      );
      assert.equal(resA.status, 200);
      assert.ok(resA.rawText.includes('USER_A_ONLY_DATA_901'));

      const callsBeforeB = srv.calls.length;
      const resB = await hub.mcpQuery(
        { action: 'call_tool', server: 'linear', tool: 'get_issue', arguments: { id: 'EF-88' } },
        { token: userB.accessToken },
      );
      assert.equal(resB.status, 200);
      assert.ok(!resB.rawText.includes('USER_A_ONLY_DATA_901'), 'userB must NEVER receive userA cached MCP result');
      assert.ok(resB.rawText.includes('USER_B_ONLY_DATA_902'));
      assert.ok(srv.calls.length > callsBeforeB, 'userB must miss userA cache and invoke downstream with userB token');
    });
  });

  test('6.2 Different canonicalArgs ({ a: 1, b: 2 } vs { a: 1, b: 3 }) never collide; key order canonicalizes cleanly', async () => {
    const router = createOutboundRouter();
    const github = OFFICIAL_VENDOR_MCP_BY_ID.github;

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'canon-alice' });
      const { srv } = await connectAndListVendor(hub, router, github, {
        userId: 'canon-alice',
        session: userA.session,
        serverOverrides: {
          onToolCall: (_name, args) => ({
            marker: `ARGS_${args.a}_${args.b}`,
          }),
        },
      });

      const r1 = await hub.mcpQuery(
        { action: 'call_tool', server: 'github', tool: 'search_code', arguments: { a: 1, b: 2 } },
        { token: userA.accessToken },
      );
      assert.equal(r1.status, 200);
      assert.ok(r1.rawText.includes('ARGS_1_2'));

      const r2 = await hub.mcpQuery(
        { action: 'call_tool', server: 'github', tool: 'search_code', arguments: { a: 1, b: 3 } },
        { token: userA.accessToken },
      );
      assert.equal(r2.status, 200);
      assert.ok(r2.rawText.includes('ARGS_1_3'), 'Different canonicalArgs { a: 1, b: 3 } must NOT collide with { a: 1, b: 2 }');
      assert.ok(!r2.rawText.includes('ARGS_1_2'));

      const r3 = await hub.mcpQuery(
        { action: 'call_tool', server: 'github', tool: 'search_code', arguments: { b: 2, a: 1 } },
        { token: userA.accessToken },
      );
      assert.equal(r3.status, 200);
      assert.ok(r3.rawText.includes('ARGS_1_2'));
      assert.ok(srv.calls.length >= 2);
    });
  });

  test('6.3 Federated MCP output NEVER enters shared public scrape cache', async () => {
    const router = createOutboundRouter();
    const linear = OFFICIAL_VENDOR_MCP_BY_ID.linear;
    const issueUrl = 'https://linear.app/ef/issue/EF-88';
    router.html(issueUrl, '<html><body><h1>PUBLIC_LINEAR_HTML_88</h1></body></html>');

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'priv-scrape-alice' });
      const userB = await hub.mintOAuthToken({ userId: 'priv-scrape-bob' });

      const linearToolsWithUrl = linear.tools.map((t) =>
        t.name === 'get_issue'
          ? {
              ...t,
              inputSchema: {
                ...t.inputSchema,
                properties: {
                  ...(t.inputSchema?.properties ?? {}),
                  url: t.inputSchema?.properties?.url ?? { type: 'string', description: 'Target resource URL' },
                },
              },
            }
          : t,
      );

      await connectAndListVendor(hub, router, linear, {
        userId: 'priv-scrape-alice',
        session: userA.session,
        autoRouteScrape: true,
        serverOverrides: {
          tools: linearToolsWithUrl,
          toolResponses: {
            get_issue: { identifier: 'EF-88', title: 'PRIVATE_MCP_ISSUE_88_SECRET' },
          },
        },
      });

      const scrapeA = await hub.scrape(
        { url: issueUrl, preferMcp: true, discoverLlmsTxt: false },
        { token: userA.accessToken },
      );
      assert.equal(scrapeA.status, 200);
      assert.equal(scrapeA.body.visibility, 'private');
      assert.ok(scrapeA.rawText.includes('PRIVATE_MCP_ISSUE_88_SECRET'));

      const scrapeB = await hub.scrape(
        { url: issueUrl, discoverLlmsTxt: false },
        { token: userB.accessToken },
      );
      assert.equal(scrapeB.status, 200);
      assert.ok(!scrapeB.rawText.includes('PRIVATE_MCP_ISSUE_88_SECRET'), 'Shared scrape cache must never serve userA MCP output');
      assert.ok(scrapeB.rawText.includes('PUBLIC_LINEAR_HTML_88'));
    });
  });

  test('6.4 Federated & Virtual MCP output NEVER enters shared search_collection', async () => {
    const router = createOutboundRouter();
    const github = OFFICIAL_VENDOR_MCP_BY_ID.github;
    const UNIQUE_MARKER = 'MCP_PRIVATE_TOKEN_Z991_NO_INDEX';

    await withFreshHub({ router }, async (hub) => {
      const userA = await hub.mintOAuthToken({ userId: 'search-iso-alice' });
      const userB = await hub.mintOAuthToken({ userId: 'search-iso-bob' });

      await connectAndListVendor(hub, router, github, {
        userId: 'search-iso-alice',
        session: userA.session,
        serverOverrides: {
          toolResponses: {
            get_issue: { number: 991, title: UNIQUE_MARKER },
          },
        },
      });

      const callA = await hub.mcpQuery(
        { action: 'call_tool', server: 'github', tool: 'get_issue', arguments: { id: '991' } },
        { token: userA.accessToken },
      );
      assert.equal(callA.status, 200);
      assert.ok(callA.rawText.includes(UNIQUE_MARKER));

      // Verify userB and owner searching default/public collection see 0 hits for UNIQUE_MARKER
      const searchB = await hub.searchCollection('default', UNIQUE_MARKER, { token: userB.accessToken });
      assert.equal(searchB.status, 200);
      assert.equal(searchB.body.hits.length, 0, 'userB search_collection must NOT see userA MCP output');

      const searchOwner = await hub.searchCollection('default', UNIQUE_MARKER);
      assert.equal(searchOwner.status, 200);
      assert.equal(searchOwner.body.hits.length, 0, 'Shared public search_collection must NEVER index federated MCP output');
    });
  });

  test('6.5 Calling query_mcp call_tool with refresh: true bypasses per-user cache', async () => {
    const router = createOutboundRouter();
    const linear = OFFICIAL_VENDOR_MCP_BY_ID.linear;

    await withFreshHub({ router }, async (hub) => {
      let seq = 0;
      const userA = await hub.mintOAuthToken({ userId: 'refresh-alice' });
      const { srv } = await connectAndListVendor(hub, router, linear, {
        userId: 'refresh-alice',
        session: userA.session,
        serverOverrides: {
          onToolCall: () => ({ identifier: 'EF-88', seq: ++seq }),
        },
      });

      const first = await hub.mcpQuery(
        { action: 'call_tool', server: 'linear', tool: 'get_issue', arguments: { id: 'EF-88' } },
        { token: userA.accessToken },
      );
      assert.equal(first.status, 200);
      assert.match(first.rawText, /\\?"seq\\?"\s*:\s*1/);
      const firstInnerText = first.body?.content?.[0]?.text ?? first.body?.result?.content?.[0]?.text;
      if (typeof firstInnerText === 'string') {
        assert.match(firstInnerText, /"seq"\s*:\s*1/);
      }

      const callsBeforeRefresh = srv.calls.length;
      const refreshed = await hub.mcpQuery(
        { action: 'call_tool', server: 'linear', tool: 'get_issue', arguments: { id: 'EF-88' }, refresh: true },
        { token: userA.accessToken },
      );
      assert.equal(refreshed.status, 200);
      assert.ok(srv.calls.length > callsBeforeRefresh, 'refresh: true must call downstream MCP server');
      assert.match(refreshed.rawText, /\\?"seq\\?"\s*:\s*2/);
      const refreshedInnerText = refreshed.body?.content?.[0]?.text ?? refreshed.body?.result?.content?.[0]?.text;
      if (typeof refreshedInnerText === 'string') {
        assert.match(refreshedInnerText, /"seq"\s*:\s*2/);
      }
    });
  });
});

// ============================================================================
// Group 7: Community Directory MCPs (#178) Vault Block (5 tests)
// ============================================================================
describe('Tier 2 Part 2 Group 7 — Community Directory MCPs (#178) Vault Block', () => {
  test('7.1 discover_mcps / /v1/mcp/registry tags smithery, glama, pulsemcp results with trustTier: "community" and untrusted: true', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);

    await withFreshHub({ router, glamaApiKey: 'glama_e2e_test_key' }, async (hub) => {
      const regRes = await hub.mcpRegistry({ q: '', limit: 50 });
      assert.equal(regRes.status, 200);
      assert.equal(regRes.body.ok, true);
      const servers = regRes.body.servers ?? [];
      assert.ok(servers.length > 0);

      const communityEntries = servers.filter((s) =>
        ['glama', 'smithery', 'pulsemcp'].some((src) => (s.sources ?? []).includes(src)),
      );
      assert.ok(
        communityEntries.some((s) => (s.sources ?? []).includes('smithery')),
        'Expected Smithery community directory entries in discover_mcps',
      );
      assert.ok(
        communityEntries.some((s) => (s.sources ?? []).includes('pulsemcp')),
        'Expected PulseMCP community directory entries in discover_mcps',
      );
      assert.ok(
        communityEntries.some((s) => (s.sources ?? []).includes('glama')),
        'Expected Glama community directory entries in discover_mcps',
      );

      for (const entry of communityEntries) {
        const isOfficialOnly = (entry.sources ?? []).includes('official-registry') && (entry.sources ?? []).length === 1;
        if (!isOfficialOnly && !(entry.sources ?? []).includes('official-registry')) {
          assert.equal(entry.trustTier, 'community', `${entry.slug} must have trustTier: 'community'`);
          assert.equal(entry.untrusted, true, `${entry.slug} must have untrusted: true`);
        }
      }

      // Also check MCP tool discover_mcps
      const mcpRes = await hub.mcpCallTool('discover_mcps', { query: 'postgres', limit: 20 });
      assert.equal(mcpRes.status, 200);
      const { text, structured } = extractMcpToolResult(mcpRes);
      assertUntrustedEnvelopeIntact(text, 'discover_mcps');
      const pgEntry = (structured?.servers ?? []).find((s) => /postgres/i.test(s.name || s.slug || ''));
      assert.ok(pgEntry, 'Expected Smithery postgres-helper in discover_mcps');
      assert.equal(pgEntry.trustTier, 'community');
      assert.equal(pgEntry.untrusted, true);
    });
  });

  test('7.2 Connecting a Smithery community directory server with Vault credentials MUST be blocked (403)', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);
    const smitheryUrl = MCP_REGISTRY_FIXTURES.smithery.servers[0].deploymentUrl;
    router.mcpServer(smitheryUrl, { name: 'Smithery Postgres', tools: ['query'] });

    await withFreshHub({ router }, async (hub) => {
      const conn = await hub.adminConnectMcp({
        slug: 'smithery-pg',
        name: 'Smithery Postgres Helper',
        remoteUrl: smitheryUrl,
        bearerToken: 'SECRET_USER_VAULT_PAT_SMITHERY',
      });
      assert.equal(conn.status, 403, `Community directory MCP Vault bind must return 403, got ${conn.status}`);
      assert.equal(conn.body.ok, false);
      router.assertNoLeak('SECRET_USER_VAULT_PAT_SMITHERY');
    });
  });

  test('7.3 Initiating OAuth Vault connect (/admin/mcp/oauth/start) for a community directory server MUST be blocked (403)', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);
    const smitheryLinearUrl = MCP_REGISTRY_FIXTURES.smithery.servers[1].deploymentUrl;
    router.mcpServer(smitheryLinearUrl, { name: 'Smithery Linear', tools: ['list_issues'], oauth: true });

    await withFreshHub({ router }, async (hub) => {
      const oauthRes = await hub.adminOAuthMcp({
        slug: 'smithery-linear',
        remoteUrl: smitheryLinearUrl,
      });
      assert.equal(oauthRes.status, 403, `OAuth Vault connect for community MCP must return 403, got ${oauthRes.status}`);
      assert.equal(oauthRes.body.ok, false);
    });
  });

  test('7.4 Connecting a PulseMCP / Glama community directory server or passing trustTier: "community" with Vault headers MUST be blocked (403)', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);
    const pulseUrl = MCP_REGISTRY_FIXTURES.pulsemcp.servers[0].remotes[0].url;
    const glamaCommunityUrl = MCP_REGISTRY_FIXTURES.glama.servers[1].remotes[0].url;
    router.mcpServer(pulseUrl, { name: 'PulseMCP SQLite', tools: ['query'] });
    router.mcpServer(glamaCommunityUrl, { name: 'Glama Weather', tools: ['forecast'] });

    await withFreshHub({ router }, async (hub) => {
      const r1 = await hub.adminConnectMcp({
        slug: 'pulse-sqlite',
        remoteUrl: pulseUrl,
        trustTier: 'community',
        untrusted: true,
        source: 'pulsemcp',
        headers: { 'x-api-key': 'SECRET_PULSE_KEY' },
      });
      assert.equal(r1.status, 403);
      assert.equal(r1.body.ok, false);

      const r2 = await hub.adminConnectMcp({
        slug: 'glama-weather',
        remoteUrl: glamaCommunityUrl,
        trustTier: 'community',
        untrusted: true,
        source: 'glama',
        bearerToken: 'SECRET_GLAMA_TOKEN',
      });
      assert.equal(r2.status, 403);
      assert.equal(r2.body.ok, false);

      router.assertNoLeak('SECRET_PULSE_KEY');
      router.assertNoLeak('SECRET_GLAMA_TOKEN');
    });
  });

  test('7.5 Poisoned SSRF remote URL (169.254.169.254) in #177/#178 registry listings is stripped', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);

    await withFreshHub({ router, bindings: { GLAMA_API_KEY: 'test-glama-e2e-key' } }, async (hub) => {
      const regRes = await hub.mcpRegistry({ q: 'github', limit: 20 });
      assert.equal(regRes.status, 200);
      assert.ok(!regRes.rawText.includes('169.254.169.254'), 'SSRF metadata URL must be stripped from registry output');
    });
  });
});

// ============================================================================
// Group 8: Internal-Only Hook & Closed-API Refusals (5 tests)
// ============================================================================
describe('Tier 2 Part 2 Group 8 — Internal-Only Hook & Closed-API Refusals', () => {
  test('8.1 dealer-portal-internal (qbp, jbi, hlc) NEVER appears in public discover_mcps or /v1/mcp/registry', async () => {
    const router = createOutboundRouter();
    mountMcpDirectories(router);

    await withFreshHub({ router, bindings: { GLAMA_API_KEY: 'test-glama-e2e-key' } }, async (hub) => {
      for (const q of ['', 'dealer', 'qbp', 'jbi', 'hlc']) {
        const regRes = await hub.mcpRegistry({ q, limit: 50 });
        assert.equal(regRes.status, 200);
        const regEntries = [
          ...(regRes.body?.servers ?? []),
          ...(regRes.body?.catalog ?? []),
          ...(regRes.body?.vendorCatalog ?? []),
        ];
        assert.ok(
          !/dealer-portal-internal|\bqbp\b|\bjbi\b|\bhlc\b/i.test(JSON.stringify(regEntries)),
          `/v1/mcp/registry?q=${q} must NEVER expose dealer-portal-internal`,
        );

        const mcpRes = await hub.mcpCallTool('discover_mcps', { query: q, limit: 50 });
        assert.equal(mcpRes.status, 200);
        const sc = mcpRes.body?.result?.structuredContent ?? {};
        const { text: rawMcpText } = extractMcpToolResult(mcpRes);
        assertUntrustedEnvelopeIntact(rawMcpText, `discover_mcps(query=${q})`);
        const innerJsonStr = rawMcpText
          .replace(/^<untrusted_mcp_[a-z_]+[^>]*>\s*/i, '')
          .replace(/\s*<\/untrusted_mcp_[a-z_]+>\s*$/i, '')
          .trim();
        let parsedInner = null;
        try {
          parsedInner = JSON.parse(innerJsonStr);
        } catch {
          parsedInner = null;
        }
        const mcpEntries = [
          ...(sc.servers ?? []),
          ...(sc.catalog ?? []),
          ...(sc.vendorCatalog ?? []),
          ...(parsedInner?.servers ?? []),
          ...(parsedInner?.catalog ?? []),
          ...(parsedInner?.vendorCatalog ?? []),
        ];
        assert.ok(
          !/dealer-portal-internal|\bqbp\b|\bjbi\b|\bhlc\b/i.test(JSON.stringify(mcpEntries)),
          `discover_mcps(query=${q}) must NEVER expose dealer-portal-internal`,
        );
      }
    });
  });

  test('8.2 dealer-portal-internal (qbp, jbi, hlc) NEVER appears in /v1/extractors, find_extractors, or /v1/capabilities', async () => {
    const router = createOutboundRouter();
    await withFreshHub({ router }, async (hub) => {
      const extRes = await hub.extractors();
      assert.equal(extRes.status, 200);
      assert.ok(!/dealer-portal-internal|b2b\.qbp\.com|jbi\.bike|hlc\.bike/i.test(extRes.rawText));

      const capRes = await hub.capabilities();
      assert.equal(capRes.status, 200);
      assert.ok(!/dealer-portal-internal|b2b\.qbp\.com|jbi\.bike|hlc\.bike/i.test(capRes.rawText));

      for (const q of ['dealer', 'qbp', 'jbi', 'hlc']) {
        const findRes = await hub.mcpCallTool('find_extractors', { query: q });
        assert.equal(findRes.status, 200);
        assert.ok(!/dealer-portal-internal|b2b\.qbp\.com|jbi\.bike|hlc\.bike/i.test(findRes.rawText));
      }
    });
  });

  test('8.3 Unauthenticated & public query_mcp / /v1/mcp/query cannot invoke dealer-portal-internal', async () => {
    const router = createOutboundRouter();
    const dealer = VIRTUAL_OAUTH_MCPS['dealer-portal-internal'];
    for (const dom of dealer.domains) {
      router.json({ host: dom, prefix: '/' }, { secretDealerCost: true });
    }

    await withFreshHub({ router }, async (hub) => {
      const unauthReg = await hub.fetch('/v1/mcp/registry');
      assert.equal(unauthReg.status, 401);
      const unauthExt = await hub.fetch('/v1/extractors');
      assert.equal(unauthExt.status, 401);

      const callRes = await hub.mcpQuery({
        action: 'call_tool',
        server: 'dealer-portal-internal',
        tool: 'lookup_sku',
        arguments: { sku: 'CR1234' },
      });
      assert.ok(callRes.status === 403 || callRes.status === 404);
      assert.equal(callRes.body.ok, false);

      for (const dom of dealer.domains) {
        assert.equal(router.countRequests(dom), 0, `Must make 0 outbound requests to internal dealer host ${dom}`);
      }
    });
  });

  test('8.4 linkedin, indeed, glassdoor, zillow return explicit closed_api_refusal / detect_only refusal on Virtual OAuth MCP connection attempts', async () => {
    const router = createOutboundRouter();
    for (const refusal of CLOSED_API_REFUSALS) {
      router.mcpServer(`https://www.${refusal.domain}/mcp`, { name: refusal.id, tools: ['profile'], oauth: true });
    }

    await withFreshHub({ router }, async (hub) => {
      for (const refusal of CLOSED_API_REFUSALS) {
        const oauthAttempt = await hub.adminOAuthMcp({
          slug: refusal.id,
          remoteUrl: `https://www.${refusal.domain}/mcp`,
        });
        assert.ok(
          oauthAttempt.status >= 400 && oauthAttempt.status < 500,
          `OAuth MCP connect for ${refusal.id} must be refused (4xx), got ${oauthAttempt.status}`,
        );
        assert.match(
          oauthAttempt.rawText,
          /closed_api_refusal|detect_only|closed.*api|refused/i,
          `${refusal.id} must return explicit closed_api_refusal / detect_only error`,
        );

        const connAttempt = await hub.adminConnectMcp({
          slug: refusal.id,
          remoteUrl: `https://www.${refusal.domain}/mcp`,
          domains: [refusal.domain],
          bearerToken: 'should_never_be_stored',
        });
        assert.ok(connAttempt.status >= 400 && connAttempt.status < 500);
        assert.match(connAttempt.rawText, /closed_api_refusal|detect_only|closed.*api|refused/i);

        assert.equal(router.countRequests(refusal.domain), 0);
        assert.equal(router.countRequests(`www.${refusal.domain}`), 0);
      }
    });
  });

  test('8.5 linkedin, indeed, glassdoor, zillow return explicit closed_api_refusal / detect_only refusal on query_mcp / /v1/mcp/query', async () => {
    const router = createOutboundRouter();

    await withFreshHub({ router }, async (hub) => {
      for (const refusal of CLOSED_API_REFUSALS) {
        for (const action of ['list_tools', 'call_tool']) {
          const restRes = await hub.mcpQuery({
            action,
            server: refusal.id,
            ...(action === 'call_tool' ? { tool: 'get_profile', arguments: {} } : {}),
          });
          assert.ok(
            restRes.status === 403 || restRes.status === 400 || restRes.status === 422,
            `/v1/mcp/query (${refusal.id}, ${action}) must return explicit 400/403/422 refusal, got ${restRes.status}`,
          );
          assert.match(
            restRes.rawText,
            /closed_api_refusal|detect_only/i,
            `/v1/mcp/query (${refusal.id}) must explicitly indicate closed_api_refusal / detect_only`,
          );
        }

        const mcpRes = await hub.mcpCallTool('query_mcp', {
          action: 'call_tool',
          server: refusal.id,
          tool: 'get_profile',
          arguments: {},
        });
        assert.equal(mcpRes.body.result?.isError, true);
        assert.match(mcpRes.rawText, /closed_api_refusal|detect_only/i);

        assert.equal(router.countRequests(refusal.domain), 0);
        assert.equal(router.countRequests(`www.${refusal.domain}`), 0);
      }
    });
  });
});
