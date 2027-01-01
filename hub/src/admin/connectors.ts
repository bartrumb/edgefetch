/**
 * Per-user MCP registry and encrypted vault connectors. Every row is scoped to the signed-in user, so members and
 * owners both have access.
 */
import { probeRemoteMcpOAuthMetadata } from '../mcp-oauth';
import { asciiUrl, discoverMcps } from '../mcp-registry';
import { toPublicMcpServerSummary, validateVaultMasterKey } from '../mcp-vault';
import { purgeMcpServerShares } from '../access-policy';
import { callCoreWasm } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

export async function handleConnectorRegistry(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, url, safeFetch, selfHost, deps } = c;

  if (path === '/admin/api/mcp/registry' && request.method === 'GET') {
    const out = await discoverMcps({
      q: url.searchParams.get('q') ?? undefined,
      query: url.searchParams.get('query') ?? undefined,
      remoteOnly: url.searchParams.get('remoteOnly') ?? undefined,
      limit: url.searchParams.get('limit') ?? undefined,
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
  const { path, request, selfHost, safeFetch, session } = c;

  if (path === '/admin/api/mcp/probe') {
    if (session.role !== 'owner') {
      return adminJson({ ok: false, error: 'forbidden_role', message: 'Only the hub owner can probe arbitrary MCP URLs.' }, 403);
    }
    const read = await readAdminJsonObject(request, 16_384);
    if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
    const body = read.value;
    const form = {
      ...body,
      ...(typeof body.remoteUrl === 'string' ? { remoteUrl: asciiUrl(body.remoteUrl.trim()) } : {}),
      ...(typeof body.confirmedAuthOrigin === 'string'
        ? { confirmedAuthOrigin: asciiUrl(body.confirmedAuthOrigin.trim()) }
        : {}),
    };
    const checked = callCoreWasm<{
      remoteUrl: string;
      confirmedAuthOrigin: string;
      refusal: { status: number; body: object } | null;
    }>('mcp_connector_probe', { form, selfHost });
    if (checked.refusal) return adminJson(checked.refusal.body, checked.refusal.status);
    const probe = await probeRemoteMcpOAuthMetadata({
      remoteUrl: checked.remoteUrl,
      ...(checked.confirmedAuthOrigin ? { confirmedAuthOrigin: checked.confirmedAuthOrigin } : {}),
      fetchFn: safeFetch,
      selfHost,
    });
    const reply = callCoreWasm<{ status: number; body: object }>('mcp_connector_probe', { probe });
    return adminJson(reply.body, reply.status);
  }

  return null;
}

export async function handleConnectorDisconnect(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps, request, userId } = c;

  if (path === '/admin/api/mcp/disconnect') {
    return withAdminAuditSpan('mcp_disconnect', async (span) => {
      span.setAttribute('admin.user_id', userId);
      if (!deps.vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
      const read = await readAdminJsonObject(request, 16_384);
      if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
      const parsed = callCoreWasm<{ slug: string; refusal: { status: number; body: object } | null }>(
        'mcp_connector_disconnect',
        { form: read.value },
      );
      if (parsed.refusal) return adminJson(parsed.refusal.body, parsed.refusal.status);
      const deleted = await deps.vaultStore.deleteServer(userId, parsed.slug);
      if (deleted && deps.accessPolicyStore) {
        await purgeMcpServerShares(deps.accessPolicyStore, { ownerUserId: userId, slug: parsed.slug });
      }
      return adminJson({ ok: true, deleted }, 200);
    });
  }

  return null;
}
