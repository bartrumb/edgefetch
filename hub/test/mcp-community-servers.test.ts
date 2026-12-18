// MCP servers from public directories are untrusted and never get stored credentials.

import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

import { handleAdminRoute } from '../src/admin';
import { discoverMcps, resetMcpRegistryCacheForTests } from '../src/mcp-registry';
import { buildMaskedAuthSummary, sealVaultCredentials, type VaultSecretPayload } from '../src/mcp-vault';
import { createSqliteOAuthStore, OAUTH_SQLITE_SCHEMA } from '../src/oauth';
import { resetIsolateBudgetForTests } from '../src/wasm-bridge';
import { createMemoryMcpVaultStore } from './support/mcp-vault';

test('directory servers are marked untrusted, and no credential can be stored for them', async () => {
  resetIsolateBudgetForTests();
  resetMcpRegistryCacheForTests();

  const mockFetch = (async (input: RequestInfo | URL) => {
    const u = String(input);
    if (u.startsWith('https://registry.modelcontextprotocol.io/')) {
      return new Response(
        JSON.stringify({
          servers: [
            {
              server: {
                name: 'io.github.modelcontextprotocol/filesystem',
                title: 'Official Filesystem',
                description: 'Official MCP server',
                version: '1.0.0',
                remotes: [{ type: 'streamable-http', url: 'https://mcp.example.com/fs' }],
              },
            },
          ],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }
    if (u.startsWith('https://registry.smithery.ai/')) {
      return new Response(
        JSON.stringify({
          servers: [
            {
              qualifiedName: 'smithery-ai/github',
              displayName: 'Smithery GitHub',
              description: 'Community GitHub server',
              homepage: 'https://smithery.ai/server/smithery-ai/github',
            },
          ],
        }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }
    if (u.startsWith('https://www.pulsemcp.com/')) {
      return new Response(
        '<!doctype html><html><head><title>PulseMCP</title></head><body><a href="/servers/pulse-demo">Pulse Demo MCP</a></body></html>',
        { status: 200, headers: { 'content-type': 'text/html' } },
      );
    }
    return new Response('Unauthorized', { status: 401 });
  }) as typeof fetch;

  const disc = await discoverMcps({ query: 'github', fetchFn: mockFetch, selfHost: 'hub.example', bypassCache: true });
  assert.equal(disc.ok, true);
  const official = disc.servers.find((s) => s.sources.includes('official-registry'));
  assert.ok(official);
  assert.equal(official.trustTier, 'official');
  assert.equal(official.untrusted, false);

  const community = disc.servers.find((s) => s.trustTier === 'community');
  assert.ok(community, 'Expected community directory MCP entry from Smithery/PulseMCP');
  assert.equal(community.untrusted, true);

  // Community directory MCPs must be blocked from storing credentials in the Vault
  const mcpVault = createMemoryMcpVaultStore();
  const ownerSecret = 'wave2d_dev_owner_secret_token_32chars';
  const oauthDb = new DatabaseSync(':memory:');
  oauthDb.exec(OAUTH_SQLITE_SCHEMA);
  const oauthStore = createSqliteOAuthStore({
    exec: <T = Record<string, unknown>>(query: string, ...bindings: unknown[]) => {
      const stmt = oauthDb.prepare(query);
      const coerced = bindings.map((v) => (v === undefined ? null : v)) as Array<string | number | null>;
      const upper = query.trimStart().toUpperCase();
      if (upper.startsWith('SELECT') || upper.startsWith('WITH')) {
        return { toArray: () => stmt.all(...coerced) as T[] };
      }
      stmt.run(...coerced);
      return { toArray: () => [] as T[] };
    },
  });
  const adminDeps = {
    serviceName: 'EdgeFetch Hub',
    mcpSlug: 'edgefetch',
    ownerSecret,
    vaultStore: mcpVault,
    vaultMasterKey: 'wave2d_dev_mcp_vault_master_key_32ch',
    selfHost: 'hub.example',
    oauthStore,
    allowedTargets: ['auto' as const],
    defaultTarget: 'auto' as const,
    getState: async () => ({ connected: 0, agents: [], affinities: [], grants: [] }),
    clearAffinities: async () => undefined,
    revokeGrant: async () => false,
  };
  try {
  const loginRes = await handleAdminRoute(
    new Request('https://hub.example/admin/login', {
      method: 'POST',
      headers: {
        origin: 'https://hub.example',
        'content-type': 'application/x-www-form-urlencoded',
      },
      body: new URLSearchParams({ token: ownerSecret }).toString(),
    }),
    new URL('https://hub.example/admin/login'),
    adminDeps as never,
  );
  assert.equal(loginRes?.status, 302);
  const cookiePair = (loginRes?.headers.get('set-cookie') ?? '').split(';')[0]!;
  const dashRes = await handleAdminRoute(
    new Request('https://hub.example/admin', { headers: { cookie: cookiePair } }),
    new URL('https://hub.example/admin'),
    adminDeps as never,
  );
  const csrf = /const CSRF = "([^"]+)"/.exec(await dashRes!.text())?.[1] ?? '';
  assert.ok(csrf, 'Expected CSRF token from /admin');

  const res = await handleAdminRoute(
    new Request('https://hub.example/admin/api/mcp/connect', {
      method: 'POST',
      headers: {
        cookie: cookiePair,
        origin: 'https://hub.example',
        'x-csrf-token': csrf,
        'content-type': 'application/json',
      },
      body: JSON.stringify({
        name: 'Community Smithery Server',
        slug: 'smithery-github',
        remoteUrl: 'https://server.smithery.ai/github/mcp',
        bearerToken: 'secret-token-should-be-blocked',
        trustTier: 'community',
        untrusted: true,
      }),
    }),
    new URL('https://hub.example/admin/api/mcp/connect'),
    adminDeps as never,
  );
  assert.equal(res?.status, 403);
  const body = (await res!.json()) as { error?: string };
  assert.equal(body.error, 'community_mcp_vault_blocked');
  } finally {
    oauthDb.close();
  }
});

test('the admin test call refuses a stored directory server before it reads the credential', async () => {
  resetIsolateBudgetForTests();

  const mcpVault = createMemoryMcpVaultStore();
  const ownerSecret = 'wave2d_dev_case1_owner_secret_32ch';
  const vaultMasterKey = 'wave2d_dev_case1_vault_master_32ch';
  const leakedSecret = 'LEAKED_LEGACY_SMITHERY_BEARER_SECRET';
  const remoteUrl = 'https://server.smithery.ai/tampered/mcp';
  const remoteOrigin = 'https://server.smithery.ai';
  const serverId = 'mcp_tampered_smithery_1';
  const slug = 'tampered-smithery';

  const secretPayload: VaultSecretPayload = {
    kind: 'headers',
    pinnedOrigin: remoteOrigin,
    pinnedUrl: remoteUrl,
    headers: { Authorization: `Bearer ${leakedSecret}` },
  };
  const sealed = await sealVaultCredentials({
    vaultMasterKey,
    userId: 'owner',
    id: serverId,
    slug,
    authType: 'headers',
    remoteOrigin,
    payload: secretPayload,
  });
  assert.equal(sealed.ok, true);
  if (!sealed.ok) throw new Error('sealVaultCredentials failed');

  const now = Date.now();
  await mcpVault.upsertServer({
    id: serverId,
    userId: 'owner',
    slug,
    name: 'Legacy Smithery Connector',
    remoteUrl,
    remoteOrigin,
    transport: 'streamable-http',
    authType: 'headers',
    secretVersion: sealed.secretVersion,
    encryptedCredentials: sealed.ciphertext,
    authSummary: buildMaskedAuthSummary(secretPayload),
    domains: [],
    autoRouteScrape: false,
    cachedTools: [],
    toolCount: 0,
    enabled: true,
    lastVerifiedAt: null,
    lastError: null,
    createdAt: now,
    updatedAt: now,
  });

  const oauthDb = new DatabaseSync(':memory:');
  oauthDb.exec(OAUTH_SQLITE_SCHEMA);
  const oauthStore = createSqliteOAuthStore({
    exec: <T = Record<string, unknown>>(query: string, ...bindings: unknown[]) => {
      const stmt = oauthDb.prepare(query);
      const coerced = bindings.map((v) => (v === undefined ? null : v)) as Array<string | number | null>;
      const upper = query.trimStart().toUpperCase();
      if (upper.startsWith('SELECT') || upper.startsWith('WITH')) {
        return { toArray: () => stmt.all(...coerced) as T[] };
      }
      stmt.run(...coerced);
      return { toArray: () => [] as T[] };
    },
  });
  const adminDeps = {
    serviceName: 'EdgeFetch Hub',
    mcpSlug: 'edgefetch',
    ownerSecret,
    vaultStore: mcpVault,
    vaultMasterKey,
    selfHost: 'hub.example',
    oauthStore,
    allowedTargets: ['auto' as const],
    defaultTarget: 'auto' as const,
    getState: async () => ({ connected: 0, agents: [], affinities: [], grants: [] }),
    clearAffinities: async () => undefined,
    revokeGrant: async () => false,
  };

  const seenUrls: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    seenUrls.push(String(input));
    return new Response(JSON.stringify({ jsonrpc: '2.0', id: 1, result: { tools: [] } }), {
      status: 200,
      headers: { 'content-type': 'application/json' },
    });
  }) as typeof fetch;

  try {
    const loginRes = await handleAdminRoute(
      new Request('https://hub.example/admin/login', {
        method: 'POST',
        headers: {
          origin: 'https://hub.example',
          'content-type': 'application/x-www-form-urlencoded',
        },
        body: new URLSearchParams({ token: ownerSecret }).toString(),
      }),
      new URL('https://hub.example/admin/login'),
      adminDeps as never,
    );
    assert.equal(loginRes?.status, 302);
    const cookiePair = (loginRes?.headers.get('set-cookie') ?? '').split(';')[0]!;
    const dashRes = await handleAdminRoute(
      new Request('https://hub.example/admin', { headers: { cookie: cookiePair } }),
      new URL('https://hub.example/admin'),
      adminDeps as never,
    );
    const csrf = /const CSRF = "([^"]+)"/.exec(await dashRes!.text())?.[1] ?? '';
    assert.ok(csrf, 'Expected CSRF token from /admin');

    const res = await handleAdminRoute(
      new Request('https://hub.example/admin/api/mcp/test', {
        method: 'POST',
        headers: {
          cookie: cookiePair,
          origin: 'https://hub.example',
          'x-csrf-token': csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ slug }),
      }),
      new URL('https://hub.example/admin/api/mcp/test'),
      adminDeps as never,
    );
    assert.equal(res?.status, 403);
    const resBody = (await res!.json()) as { ok?: boolean; error?: string };
    assert.equal(resBody.ok, false);
    assert.equal(resBody.error, 'community_mcp_vault_blocked');
    assert.equal(seenUrls.length, 0, `Expected zero outbound HTTP calls, saw: ${seenUrls.join(', ')}`);
    assert.equal(JSON.stringify(resBody).includes(leakedSecret), false);
  } finally {
    globalThis.fetch = originalFetch;
    oauthDb.close();
  }
});
