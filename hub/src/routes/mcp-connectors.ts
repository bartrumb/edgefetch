/** Federated MCP servers over REST: the catalog, registry search, shared servers and tool calls. */
import { listSharedServersFor } from '../access-policy';
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { OFFICIAL_VENDOR_REMOTE_MCPS, toOfficialVendorCatalogDiscoveryEntry } from '../mcp-catalog';
import { executeFederatedMcpQuery, type QueryMcpCallInput, sanitizeConnectorStructuredValue } from '../mcp-federation';
import { discoverMcps } from '../mcp-registry';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
import { sanitizeStorageUserId } from '../storage';
import type { RouteContext } from './context';

export async function handleMcpCatalog(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'GET' && url.pathname === '/v1/mcp/catalog') {
    return withRouteSpan('edgefetch.mcp_catalog', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        mcpToken: env.MCP_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      const isPriv = sanitizeStorageUserId(resolveCallerUserId(auth as { userId?: string; principal?: string })) !== 'owner';
      if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
        return Response.json(
          { error: 'insufficient_scope', ...(isPriv ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: { 'cache-control': isPriv ? 'private, no-store' : 'no-store' } },
        );
      }
      const catalog = OFFICIAL_VENDOR_REMOTE_MCPS.map(toOfficialVendorCatalogDiscoveryEntry);
      return Response.json(
        {
          ok: true,
          count: catalog.length,
          catalog,
        },
        { status: 200, headers: { 'cache-control': isPriv ? 'private, no-store' : 'no-store' } },
      );
    });
  }

  return null;
}

export async function handleMcpRegistry(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, safePublicFetch } = c;

  if (request.method === 'GET' && url.pathname === '/v1/mcp/registry') {
    return withRouteSpan('edgefetch.mcp_registry', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        mcpToken: env.MCP_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      const isPrivReg = sanitizeStorageUserId(resolveCallerUserId(auth as { userId?: string; principal?: string })) !== 'owner';
      if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
        return Response.json(
          { error: 'insufficient_scope', ...(isPrivReg ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: { 'cache-control': isPrivReg ? 'private, no-store' : 'no-store' } },
        );
      }
      const q = url.searchParams.get('q') ?? url.searchParams.get('query') ?? '';
      const remoteOnly = url.searchParams.get('remoteOnly') === 'true' || url.searchParams.get('remoteOnly') === '1';
      const rawLimit = Number(url.searchParams.get('limit') ?? 20);
      const out = await discoverMcps({
        query: q,
        remoteOnly,
        ...(Number.isFinite(rawLimit) ? { limit: rawLimit } : {}),
        fetchFn: safePublicFetch,
        selfHost: url.hostname,
        ...(env.GLAMA_API_KEY ? { glamaApiKey: env.GLAMA_API_KEY } : {}),
      });
      return Response.json(out, { status: out.status, headers: { 'cache-control': isPrivReg ? 'private, no-store' : 'no-store' } });
    });
  }

  return null;
}

export async function handleMcpShared(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, accessPolicyStore, vaultStore,
    accessPolicyCacheKey,
  } = c;

  if (request.method === 'GET' && url.pathname === '/v1/mcp/shared') {
    return withRouteSpan('edgefetch.mcp_shared', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        mcpToken: env.MCP_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch') && !auth.scopes.includes('mcp:call')) {
        return Response.json({ error: 'insufficient_scope', visibility: 'private' as const }, { status: 403, headers: { 'cache-control': 'private, no-store' } });
      }
      const userId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const store = accessPolicyStore();
      // Members see only name/slug/tools of servers shared with them: never URLs, auth summaries, or credentials.
      const shared = store
        ? await listSharedServersFor(userId, { store, vaultStore, cacheKey: accessPolicyCacheKey })
        : [];
      const san = sanitizeConnectorStructuredValue(shared);
      return Response.json(
        { ok: true, visibility: 'private', userId, count: shared.length, sanitized: san.sanitized, fullySanitized: san.fullySanitized, servers: san.value },
        { status: 200, headers: { 'cache-control': 'private, no-store' } },
      );
    });
  }

  return null;
}

export async function handleMcpQuery(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, vaultStore, federationPolicyOpts,
    apiKeyVaultStore, safePublicFetch,
  } = c;

  if (request.method === 'POST' && url.pathname === '/v1/mcp/query') {
    return withRouteSpan('edgefetch.mcp_query', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        mcpToken: env.MCP_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      const userId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const isCallerPrivate = sanitizeStorageUserId(userId) !== 'owner';
      const privHdrs = { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' };
      const cappedMcpQuery = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedMcpQuery.ok) {
        return Response.json(
          {
            error: cappedMcpQuery.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedMcpQuery.error === 'too_large' ? 413 : 400, headers: privHdrs },
        );
      }
      let payload: QueryMcpCallInput;
      try {
        const parsed = JSON.parse(cappedMcpQuery.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: privHdrs },
          );
        }
        payload = parsed as QueryMcpCallInput;
      } catch {
        return Response.json(
          { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 400, headers: privHdrs },
        );
      }
      const action = payload.action ?? 'list_connected';
      if (action === 'call_tool' || action === 'list_tools') {
        if (!auth.scopes.includes('mcp:call')) {
          return Response.json(
            { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 403, headers: privHdrs },
          );
        }
      } else if (
        !auth.scopes.includes('crawl:read') &&
        !auth.scopes.includes('crawl:fetch') &&
        !auth.scopes.includes('mcp:call')
      ) {
        return Response.json(
          { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: privHdrs },
        );
      }
      const out = await executeFederatedMcpQuery({
        userId,
        input: payload,
        vaultStore,
        ...federationPolicyOpts(),
        vaultMasterKey: env.VAULT_MASTER_KEY,
        apiKeyVaultStore,
        fetchFn: safePublicFetch,
        selfHost: url.hostname,
      });
      return Response.json(
        { ...out.body, visibility: 'private' as const },
        {
          status: out.status,
          headers: { 'cache-control': 'private, no-store' },
        },
      );
    });
  }

  return null;
}
