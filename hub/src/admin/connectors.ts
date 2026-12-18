/**
 * Per-user MCP registry and encrypted vault connectors. Every row is scoped to the signed-in user, so members and
 * owners both have access.
 */
import { classifyClosedApiMcpTarget, isInternalOnlyDealerPortalTarget } from '../mcp-catalog';
import { discoverMcps, isCommunityMcpBlocked, isSafePublicHttpsUrl } from '../mcp-registry';
import { probeRemoteMcpOAuthMetadata, toPublicMcpServerSummary, validateVaultMasterKey } from '../mcp-vault';
import { readBodyTextCapped } from '../safe-input';
import type { AdminSessionContext } from './context';
import { adminJson, withAdminAuditSpan } from './http';

export async function handleConnectorRegistry(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, url, safeFetch, selfHost, deps } = c;

  if (path === '/admin/api/mcp/registry' && request.method === 'GET') {
    const q = url.searchParams.get('q') ?? url.searchParams.get('query') ?? '';
    const remoteOnly = url.searchParams.get('remoteOnly') === 'true' || url.searchParams.get('remoteOnly') === '1';
    const rawLim = Number(url.searchParams.get('limit') ?? 20);
    const out = await discoverMcps({
      query: q,
      remoteOnly,
      ...(Number.isFinite(rawLim) ? { limit: rawLim } : {}),
      fetchFn: safeFetch,
      selfHost,
      ...(deps.glamaApiKey ? { glamaApiKey: deps.glamaApiKey } : {}),
    });
    return adminJson(out, out.status);
  }

  return null;
}

export async function handleConnectorList(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps, userId } = c;

  if (path === '/admin/api/mcp/servers' && request.method === 'GET') {
    if (!deps.vaultStore) {
      return adminJson({ ok: true, userId, servers: [] }, 200);
    }
    const rows = await deps.vaultStore.listServers(userId);
    return adminJson(
      {
        ok: true,
        userId,
        vaultConfigured: validateVaultMasterKey(deps.vaultMasterKey).ok,
        servers: rows.map(toPublicMcpServerSummary),
      },
      200,
    );
  }

  return null;
}

export async function handleConnectorProbe(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, selfHost, safeFetch } = c;

  if (path === '/admin/api/mcp/probe') {
    const capped = await readBodyTextCapped(request, 16_384);
    if (!capped.ok) return adminJson({ error: 'payload_too_large' }, capped.error === 'too_large' ? 413 : 400);
    let body: Record<string, unknown> = {};
    try {
      const parsed = JSON.parse(capped.text || '{}') as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        return adminJson({ ok: false, error: 'bad_json' }, 400);
      }
      body = parsed as Record<string, unknown>;
    } catch {
      return adminJson({ error: 'invalid_json' }, 400);
    }
    const check = isSafePublicHttpsUrl(body.remoteUrl, selfHost);
    if (!check.ok) return adminJson({ ok: false, supported: false, error: 'invalid_remote_url', message: check.reason }, 400);
    const closedProbe = classifyClosedApiMcpTarget({
      slug: body.slug,
      name: body.name,
      remoteUrl: check.normalized,
      remoteOrigin: check.origin,
    });
    if (closedProbe.refused) {
      return adminJson(
        { ok: false, supported: false, status: 'closed_api_refusal', error: closedProbe.error, target: closedProbe.target, guidance: closedProbe.guidance, message: closedProbe.guidance },
        closedProbe.status,
      );
    }
    if (
      isInternalOnlyDealerPortalTarget({
        slug: body.slug,
        name: body.name,
        remoteUrl: check.normalized,
        remoteOrigin: check.origin,
      })
    ) {
      return adminJson(
        { ok: false, supported: false, error: 'internal_dealer_portal_forbidden', message: 'Internal dealer portal connectors are not exposed on public MCP endpoints.' },
        403,
      );
    }
    if (
      isCommunityMcpBlocked({
        slug: typeof body.slug === 'string' ? body.slug : undefined,
        name: typeof body.name === 'string' ? body.name : undefined,
        remoteUrl: check.normalized,
        remoteOrigin: check.origin,
        trustTier: body.trustTier,
        untrusted: body.untrusted,
        source: body.source,
      })
    ) {
      return adminJson(
        {
          ok: false,
          supported: false,
          error: 'community_mcp_vault_blocked',
          message: 'Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.',
        },
        403,
      );
    }
    const confirmedAuthOrigin =
      typeof body.confirmedAuthOrigin === 'string' && body.confirmedAuthOrigin.trim()
        ? body.confirmedAuthOrigin.trim()
        : undefined;
    if (
      confirmedAuthOrigin &&
      isCommunityMcpBlocked({ remoteUrl: confirmedAuthOrigin, remoteOrigin: confirmedAuthOrigin })
    ) {
      return adminJson(
        {
          ok: false,
          supported: false,
          error: 'community_mcp_vault_blocked',
          message: 'Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.',
        },
        403,
      );
    }
    const probe = await probeRemoteMcpOAuthMetadata({
      remoteUrl: check.normalized,
      confirmedAuthOrigin,
      fetchFn: safeFetch,
      selfHost,
    });
    if (probe.error === 'community_mcp_vault_blocked') {
      return adminJson(
        {
          ok: false,
          supported: false,
          error: 'community_mcp_vault_blocked',
          message: 'Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.',
        },
        403,
      );
    }
    return adminJson({ ok: true, ...probe }, 200);
  }

  return null;
}

export async function handleConnectorDisconnect(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps, request, userId } = c;

  if (path === '/admin/api/mcp/disconnect') {
    return withAdminAuditSpan('mcp_disconnect', async () => {
      if (!deps.vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
      const capped = await readBodyTextCapped(request, 16_384);
      if (!capped.ok) return adminJson({ ok: false, error: 'payload_too_large' }, capped.error === 'too_large' ? 413 : 400);
      let body: { slug?: unknown } = {};
      try {
        const parsed = JSON.parse(capped.text || '{}') as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return adminJson({ ok: false, error: 'bad_json' }, 400);
        }
        body = parsed as { slug?: unknown };
      } catch {
        return adminJson({ error: 'invalid_json' }, 400);
      }
      const slug = typeof body.slug === 'string' ? body.slug.trim() : '';
      if (!slug) return adminJson({ ok: false, error: 'missing_slug' }, 400);
      const deleted = await deps.vaultStore.deleteServer(userId, slug);
      return adminJson({ ok: true, deleted }, 200);
    });
  }

  return null;
}
