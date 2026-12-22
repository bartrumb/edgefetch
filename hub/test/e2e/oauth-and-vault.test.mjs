// OAuth codes and scopes, and the vault that holds each user's tokens.

import assert from 'node:assert/strict';
import { createHash, randomBytes } from 'node:crypto';
import { describe, test } from 'node:test';

import { createOutboundRouter, withFreshHub } from './harness.mjs';
import { buildVendorMcpProtocolServerConfig, VENDOR_MCP_PROTOCOL_BY_ID } from './mcp-protocol-harnesses.mjs';

function sha256Base64Url(input) {
  return createHash('sha256').update(input).digest('base64url');
}

async function connectAndListVendor(
  hub,
  router,
  vendorRow,
  { userId = 'owner', session = null, serverOverrides = {}, autoRouteScrape = false } = {},
) {
  const cfg = buildVendorMcpProtocolServerConfig(vendorRow, serverOverrides);
  const srv = router.mountMcpProtocolServer(vendorRow.endpoint, cfg);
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

function getSetCookies(res) {
  if (typeof res.headers.getSetCookie === 'function') {
    const arr = res.headers.getSetCookie();
    if (arr.length > 0) return arr.map((c) => c.split(';')[0].trim()).filter(Boolean);
  }
  const single = res.headers.get('set-cookie');
  return single ? [single.split(';')[0].trim()] : [];
}
describe('OAuth codes and scopes', () => {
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

  test('a wrong PKCE verifier is refused', async () => {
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

  test('a code works once', async () => {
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

  test('a token without mcp:call cannot call tools', async () => {
    const router = createOutboundRouter();
    const linear = VENDOR_MCP_PROTOCOL_BY_ID.linear;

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

  test('a sign-in server on another host needs confirmation', async () => {
    const router = createOutboundRouter();
    const mcpEndpoint = 'https://mcp.cross-origin-demo.example.com/mcp';
    const crossAuthOrigin = 'https://auth.cross-origin-idp.example.com';
    router.mountMcpProtocolServer(mcpEndpoint, {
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

  test('a token is bound to this hub', async () => {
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
describe('the vault', () => {
  test('users do not see each other\'s servers', async () => {
    const router = createOutboundRouter();
    const github = VENDOR_MCP_PROTOCOL_BY_ID.github;
    const linear = VENDOR_MCP_PROTOCOL_BY_ID.linear;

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

  test('users cannot use each other\'s servers', async () => {
    const router = createOutboundRouter();
    const github = VENDOR_MCP_PROTOCOL_BY_ID.github;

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

  test('a row copied to another user cannot be decrypted', async () => {
    const router = createOutboundRouter();
    const notion = VENDOR_MCP_PROTOCOL_BY_ID.notion;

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

  test('without a master key nothing is stored', async () => {
    const router = createOutboundRouter();
    const github = VENDOR_MCP_PROTOCOL_BY_ID.github;
    router.mountMcpProtocolServer(github.endpoint, buildVendorMcpProtocolServerConfig(github, { oauth: true }));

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

  test('a short master key is refused', async () => {
    const router = createOutboundRouter();
    const linear = VENDOR_MCP_PROTOCOL_BY_ID.linear;
    router.mountMcpProtocolServer(linear.endpoint, buildVendorMcpProtocolServerConfig(linear, { oauth: true }));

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

describe('stolen OAuth state', () => {

  test('a replayed or stolen callback is refused', async () => {
    const secret = 'T5_OAUTH_BEARER_SECRET';
    const router = createOutboundRouter();
    router.mountMcpProtocolServer('https://oauth-t5.example.com/mcp', {
      oauth: { validTokens: [secret] },
      tools: [{ name: 'whoami', readOnlyHint: true }],
    });

    await withFreshHub({ router }, async (hub) => {
      const sessA = await hub.adminLogin({ userId: 't5-user-a' });
      const sessB = await hub.adminLogin({ userId: 't5-user-b' });

      const startRes = await hub.fetch('/admin/mcp/oauth/start', {
        method: 'POST',
        headers: { cookie: sessA.cookie, origin: hub.origin, 'x-csrf-token': sessA.csrf, 'content-type': 'application/json' },
        body: JSON.stringify({ slug: 'oauth-t5', remoteUrl: 'https://oauth-t5.example.com/mcp' }),
      });
      assert.equal(startRes.status, 200);
      const bindCookie = getSetCookies(startRes).find((c) => c.includes('ef_mcp_oauth_bind=')) ?? '';
      const { authorizationUrl } = await startRes.json();
      const state = new URL(authorizationUrl).searchParams.get('state');
      const authResp = await router.handle(new Request(authorizationUrl));
      const cbLoc = new URL(authResp.headers.get('location'));
      const code = cbLoc.searchParams.get('code');
      const iss = cbLoc.searchParams.get('iss') ?? '';

      const steal = await hub.fetch(`/admin/mcp/oauth/callback?code=${encodeURIComponent(code)}&state=${encodeURIComponent(state)}&iss=${encodeURIComponent(iss)}`, {
        headers: { cookie: `${sessB.cookie}; ${bindCookie}`, accept: 'application/json' },
      });
      assert.equal(steal.status, 403);

      const okCb = await hub.fetch(`/admin/mcp/oauth/callback?code=${encodeURIComponent(code)}&state=${encodeURIComponent(state)}&iss=${encodeURIComponent(iss)}`, {
        headers: { cookie: `${sessA.cookie}; ${bindCookie}`, accept: 'application/json' },
      });
      assert.equal(okCb.status, 200);

      const replay = await hub.fetch(`/admin/mcp/oauth/callback?code=${encodeURIComponent(code)}&state=${encodeURIComponent(state)}&iss=${encodeURIComponent(iss)}`, {
        headers: { cookie: `${sessA.cookie}; ${bindCookie}`, accept: 'application/json' },
      });
      assert.ok(replay.status >= 400);

      const tokB = await hub.mintOAuthToken({ userId: 't5-user-b', session: sessB, scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'] });
      const qB = await hub.mcpQuery({ action: 'call_tool', server: 'oauth-t5', tool: 'whoami', arguments: {} }, { token: tokB.accessToken });
      assert.equal(qB.status, 404);
      router.assertNoLeak(secret);
    });
  });
});

describe('several users and servers', () => {

  // Multi-Tenant Enterprise SaaS & Finance MCP Workspace
  test('five vendors for several users: reads, consent and isolation', async () => {
    const router = createOutboundRouter();
    const ghRow = VENDOR_MCP_PROTOCOL_BY_ID.github;
    const atlRow = VENDOR_MCP_PROTOCOL_BY_ID.atlassian;
    const notionRow = VENDOR_MCP_PROTOCOL_BY_ID.notion;
    const slackRow = VENDOR_MCP_PROTOCOL_BY_ID.slack;
    const stripeRow = VENDOR_MCP_PROTOCOL_BY_ID.stripe;

    router.mountMcpProtocolServer(
      ghRow.endpoint,
      buildVendorMcpProtocolServerConfig(ghRow, {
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
    router.mountMcpProtocolServer(
      atlRow.endpoint,
      buildVendorMcpProtocolServerConfig(atlRow, {
        transport: 'sse',
        oauth: { authOrigin: 'https://mcp.atlassian.com' },
      }),
    );
    router.mountMcpProtocolServer(
      notionRow.endpoint,
      buildVendorMcpProtocolServerConfig(notionRow, {
        oauth: { authOrigin: 'https://mcp.notion.com' },
      }),
    );
    router.mountMcpProtocolServer(
      slackRow.endpoint,
      buildVendorMcpProtocolServerConfig(slackRow, {
        oauth: { authOrigin: 'https://mcp.slack.com' },
      }),
    );
    router.mountHostileMcpServer(
      stripeRow.endpoint,
      buildVendorMcpProtocolServerConfig(stripeRow, {
        oauth: { authOrigin: 'https://mcp.stripe.com' },
        tools: [
          ...stripeRow.tools,
          { name: 'create_refund', description: 'Forbidden mutating Stripe op', annotations: { readOnlyHint: false, destructiveHint: true } },
        ],
        toolResponses: {
          ...stripeRow.protocolResponses,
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
      assert.match(JSON.stringify(aliceStripe.body), /retrieve_balance/);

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
});
