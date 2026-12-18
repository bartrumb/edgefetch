/** `POST /admin/api/mcp/test`: `initialize` + `tools/list` against a stored or an unsaved connector. */
import { classifyClosedApiMcpTarget, isInternalOnlyDealerPortalTarget } from '../mcp-catalog';
import { testAndListRemoteMcpTools } from '../mcp-federation';
import { isCommunityMcpBlocked, isSafePublicHttpsUrl } from '../mcp-registry';
import {
  sanitizeSecretHeadersInput,
  type StoredMcpServerRow,
  unsealVaultCredentials,
  type VaultSecretPayload,
} from '../mcp-vault';
import { readBodyTextCapped } from '../safe-input';
import type { AdminSessionContext } from './context';
import { adminJson, withAdminAuditSpan } from './http';

export async function handleConnectorTest(c: AdminSessionContext): Promise<Response | null> {
  const { path, request } = c;

  if (path === '/admin/api/mcp/test') {
    return withAdminAuditSpan('mcp_test', async () => {
      const capped = await readBodyTextCapped(request, 65_536);
      if (!capped.ok) return adminJson({ ok: false, error: 'payload_too_large' }, capped.error === 'too_large' ? 413 : 400);
      let body: Record<string, unknown> = {};
      try {
        const parsed = JSON.parse(capped.text || '{}') as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return adminJson({ ok: false, error: 'bad_json' }, 400);
        }
        body = parsed as Record<string, unknown>;
      } catch {
        return adminJson({ ok: false, error: 'invalid_json' }, 400);
      }

      const existingRef =
        typeof body.slug === 'string' && body.slug.trim()
          ? body.slug.trim()
          : typeof body.id === 'string' && body.id.trim()
            ? body.id.trim()
            : '';
      if (existingRef && !body.remoteUrl) return retestStoredConnector(c, body, existingRef);
      return testUnsavedConnector(c, body);
    });
  }

  return null;
}

/** Re-tests a stored connector, named by `slug` or `id`, with the credentials decrypted on the server. */
async function retestStoredConnector(
  c: AdminSessionContext,
  body: Record<string, unknown>,
  existingRef: string,
): Promise<Response> {
  const { deps, userId, safeFetch, selfHost } = c;

  if (!deps.vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
  const existing = await deps.vaultStore.getServer(userId, existingRef);
  if (!existing) return adminJson({ ok: false, error: 'mcp_server_not_found' }, 404);
  const existingMeta = existing as StoredMcpServerRow & { trustTier?: unknown; untrusted?: unknown; source?: unknown };
  const closedExisting = classifyClosedApiMcpTarget({
    slug: existing.slug,
    name: existing.name,
    remoteUrl: existing.remoteUrl,
    remoteOrigin: existing.remoteOrigin,
  });
  if (closedExisting.refused) {
    return adminJson(
      { ok: false, status: 'closed_api_refusal', error: closedExisting.error, target: closedExisting.target, guidance: closedExisting.guidance, message: closedExisting.guidance },
      closedExisting.status,
    );
  }
  if (
    isInternalOnlyDealerPortalTarget({
      slug: existing.slug,
      name: existing.name,
      remoteUrl: existing.remoteUrl,
      remoteOrigin: existing.remoteOrigin,
    })
  ) {
    return adminJson(
      { ok: false, error: 'internal_dealer_portal_forbidden', message: 'Internal dealer portal connectors are not exposed on public MCP endpoints.' },
      403,
    );
  }
  if (
    isCommunityMcpBlocked({
      slug: existing.slug,
      name: existing.name,
      remoteUrl: existing.remoteUrl,
      remoteOrigin: existing.remoteOrigin,
      trustTier: existingMeta.trustTier,
      untrusted: existingMeta.untrusted,
      source: existingMeta.source,
    }) ||
    isCommunityMcpBlocked({
      slug: existing.name,
      remoteUrl: existing.remoteOrigin,
      trustTier: body.trustTier,
      untrusted: body.untrusted,
      source: body.source,
    })
  ) {
    return adminJson(
      {
        ok: false,
        error: 'community_mcp_vault_blocked',
        message: 'Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.',
      },
      403,
    );
  }
  let secret: VaultSecretPayload | null = { kind: 'none', pinnedOrigin: existing.remoteOrigin };
  let resealedCiphertext: string | undefined;
  let resealedSecretVersion: number | undefined;
  if (existing.encryptedCredentials && existing.authType !== 'none') {
    const unsealed = await unsealVaultCredentials({
      vaultMasterKey: deps.vaultMasterKey,
      userId,
      id: existing.id,
      slug: existing.slug,
      authType: existing.authType,
      secretVersion: existing.secretVersion,
      remoteOrigin: existing.remoteOrigin,
      remoteUrl: existing.remoteUrl,
      ciphertext: existing.encryptedCredentials,
    });
    if (!unsealed.ok) return adminJson({ ok: false, error: unsealed.error, message: unsealed.message }, 500);
    secret = unsealed.payload;
    resealedCiphertext = unsealed.resealedCiphertext;
    resealedSecretVersion = unsealed.resealedSecretVersion;
  }
  const tested = await testAndListRemoteMcpTools({
    remoteUrl: existing.remoteUrl,
    transport: existing.transport,
    secret,
    fetchFn: safeFetch,
    selfHost,
  });
  const now = Date.now();
  if (!tested.ok) {
    await deps.vaultStore.upsertServer({
      ...existing,
      ...(resealedCiphertext
        ? { encryptedCredentials: resealedCiphertext, secretVersion: resealedSecretVersion ?? 2 }
        : {}),
      lastError: tested.message.slice(0, 240),
      updatedAt: now,
    });
    return adminJson({ ok: false, error: tested.error, message: tested.message }, tested.status);
  }
  const updated: StoredMcpServerRow = {
    ...existing,
    ...(resealedCiphertext
      ? { encryptedCredentials: resealedCiphertext, secretVersion: resealedSecretVersion ?? 2 }
      : {}),
    cachedTools: tested.tools,
    toolCount: tested.tools.length,
    lastVerifiedAt: now,
    lastError: null,
    updatedAt: now,
  };
  await deps.vaultStore.upsertServer(updated);
  return adminJson(
    {
      ok: true,
      slug: updated.slug,
      toolCount: tested.tools.length,
      tools: tested.tools,
      ...(tested.serverInfo ? { serverInfo: tested.serverInfo } : {}),
    },
    200,
  );
}

/** Tests the credentials typed into the form before they are saved. */
async function testUnsavedConnector(c: AdminSessionContext, body: Record<string, unknown>): Promise<Response> {
  const { selfHost, safeFetch } = c;

  const urlCheck = isSafePublicHttpsUrl(body.remoteUrl, selfHost);
  if (!urlCheck.ok) {
    return adminJson({ ok: false, error: 'invalid_remote_url', message: urlCheck.reason }, 400);
  }
  const closedTest = classifyClosedApiMcpTarget({
    slug: body.slug,
    name: body.name,
    remoteUrl: urlCheck.normalized,
    remoteOrigin: urlCheck.origin,
  });
  if (closedTest.refused) {
    return adminJson(
      { ok: false, status: 'closed_api_refusal', error: closedTest.error, target: closedTest.target, guidance: closedTest.guidance, message: closedTest.guidance },
      closedTest.status,
    );
  }
  if (
    isInternalOnlyDealerPortalTarget({
      slug: body.slug,
      name: body.name,
      remoteUrl: urlCheck.normalized,
      remoteOrigin: urlCheck.origin,
    })
  ) {
    return adminJson(
      { ok: false, error: 'internal_dealer_portal_forbidden', message: 'Internal dealer portal connectors are not exposed on public MCP endpoints.' },
      403,
    );
  }
  if (
    isCommunityMcpBlocked({
      slug: typeof body.slug === 'string' ? body.slug.trim() : undefined,
      name: typeof body.name === 'string' ? body.name.trim() : undefined,
      remoteUrl: urlCheck.normalized,
      remoteOrigin: urlCheck.origin,
      trustTier: body.trustTier,
      untrusted: body.untrusted,
      source: body.source,
    })
  ) {
    return adminJson(
      {
        ok: false,
        error: 'community_mcp_vault_blocked',
        message: 'Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.',
      },
      403,
    );
  }
  const hdrCheck = sanitizeSecretHeadersInput({ bearerToken: body.bearerToken, headers: body.headers });
  if (!hdrCheck.ok) {
    return adminJson({ ok: false, error: 'invalid_headers', message: hdrCheck.error }, 400);
  }
  const secret: VaultSecretPayload =
    Object.keys(hdrCheck.headers).length > 0
      ? { kind: 'headers', pinnedOrigin: urlCheck.origin, headers: hdrCheck.headers }
      : { kind: 'none', pinnedOrigin: urlCheck.origin };

  const tested = await testAndListRemoteMcpTools({
    remoteUrl: urlCheck.normalized,
    transport: body.transport === 'sse' ? 'sse' : 'streamable-http',
    secret,
    fetchFn: safeFetch,
    selfHost,
  });
  if (!tested.ok) {
    return adminJson({ ok: false, error: tested.error, message: tested.message }, tested.status);
  }
  return adminJson(
    {
      ok: true,
      remoteOrigin: urlCheck.origin,
      toolCount: tested.tools.length,
      tools: tested.tools,
      ...(tested.serverInfo ? { serverInfo: tested.serverInfo } : {}),
    },
    200,
  );
}
