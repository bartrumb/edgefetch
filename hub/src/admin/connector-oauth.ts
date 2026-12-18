/** OAuth 2.1 (PKCE) connection to a downstream MCP server: start (link or dashboard button) and callback. */
import { sameBytes } from '../auth';
import { classifyClosedApiMcpTarget, isInternalOnlyDealerPortalTarget } from '../mcp-catalog';
import { testAndListRemoteMcpTools } from '../mcp-federation';
import { isCommunityMcpBlocked } from '../mcp-registry';
import {
  completeDownstreamMcpOAuthCallback,
  startDownstreamMcpOAuth,
  toPublicMcpServerSummary,
  unsealVaultCredentials,
} from '../mcp-vault';
import { formatCookie } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
import type { AdminSessionContext } from './context';
import { ADMIN_JSON_HEADERS, adminJson, readCookieFromHeader, withAdminAuditSpan } from './http';

/** The link form of start. A GET cannot carry the CSRF header, so the token is in the query. */
export async function handleConnectorOAuthStartLink(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, url, session, deps, userId, safeFetch, selfHost, mcpBindCookieName, cookieAttrs } = c;

  if (path === '/admin/mcp/oauth/start' && request.method === 'GET') {
    return withAdminAuditSpan('mcp_oauth', async () => {
      const qCsrf = url.searchParams.get('csrf') ?? '';
      if (!qCsrf || !sameBytes(qCsrf, session.csrf)) {
        return adminJson({ error: 'invalid_csrf' }, 403);
      }
      if (!deps.vaultStore) return adminJson({ error: 'vault_not_configured' }, 503);
      const qSlug = url.searchParams.get('slug') ?? undefined;
      const qName = url.searchParams.get('name') ?? undefined;
      const qRemoteUrl = url.searchParams.get('remoteUrl') ?? '';
      const qTrustTier = url.searchParams.get('trustTier') ?? undefined;
      const qUntrusted = url.searchParams.get('untrusted') ?? undefined;
      const qSource = url.searchParams.get('source') ?? undefined;
      const closedGet = classifyClosedApiMcpTarget({ slug: qSlug, name: qName, remoteUrl: qRemoteUrl });
      if (closedGet.refused) {
        return adminJson(
          { ok: false, status: 'closed_api_refusal', error: closedGet.error, target: closedGet.target, guidance: closedGet.guidance, message: closedGet.guidance },
          closedGet.status,
        );
      }
      if (isInternalOnlyDealerPortalTarget({ slug: qSlug, name: qName, remoteUrl: qRemoteUrl })) {
        return adminJson(
          { ok: false, error: 'internal_dealer_portal_forbidden', message: 'Internal dealer portal connectors are not exposed on public MCP endpoints.' },
          403,
        );
      }
      if (
        isCommunityMcpBlocked({
          slug: qSlug,
          name: qName,
          remoteUrl: qRemoteUrl,
          trustTier: qTrustTier,
          untrusted: qUntrusted,
          source: qSource,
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
      const rawDomainsParam = url.searchParams.get('domains');
      const parsedDomains = rawDomainsParam
        ? rawDomainsParam
            .split(/[\s,]+/)
            .map((d) => d.trim())
            .filter(Boolean)
        : undefined;
      const started = await startDownstreamMcpOAuth({
        userId,
        sessionCsrf: session.csrf,
        hubOrigin: deps.publicOrigin ?? url.origin,
        remoteUrl: qRemoteUrl,
        slug: qSlug,
        name: qName,
        ...(parsedDomains && parsedDomains.length > 0 ? { domains: parsedDomains } : {}),
        autoRouteScrape: url.searchParams.get('autoRouteScrape') === 'true',
        clientId: url.searchParams.get('clientId') ?? undefined,
        scope: url.searchParams.get('scope') ?? undefined,
        confirmedAuthOrigin: url.searchParams.get('confirmedAuthOrigin') ?? undefined,
        trustTier: qTrustTier,
        untrusted: qUntrusted,
        source: qSource,
        vaultMasterKey: deps.vaultMasterKey,
        vaultStore: deps.vaultStore,
        fetchFn: safeFetch,
        selfHost,
      });
      if (!started.ok) return adminJson(started, started.status);
      const headers = new Headers({
        location: started.authorizationUrl,
        ...ADMIN_JSON_HEADERS,
      });
      headers.append(
        'set-cookie',
        formatCookie(mcpBindCookieName, started.bindCookieValue, {
          maxAge: 600,
          path: '/',
          sameSite: 'Lax',
          secure: cookieAttrs.secure,
        }),
      );
      return new Response(null, { status: 302, headers });
    });
  }

  return null;
}

export async function handleConnectorOAuthCallback(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps, mcpBindCookieName, userId, session, url, safeFetch, selfHost, cookieAttrs } = c;

  if (path === '/admin/mcp/oauth/callback' && request.method === 'GET') {
    return withAdminAuditSpan('mcp_oauth', async () => {
      if (!deps.vaultStore) return adminJson({ error: 'vault_not_configured' }, 503);
      const bindCookie = readCookieFromHeader(request.headers.get('cookie'), mcpBindCookieName);
      const completed = await completeDownstreamMcpOAuthCallback({
        userId,
        sessionCsrf: session.csrf,
        bindCookieHeader: bindCookie,
        code: url.searchParams.get('code') ?? '',
        state: url.searchParams.get('state') ?? '',
        iss: url.searchParams.get('iss'),
        vaultMasterKey: deps.vaultMasterKey,
        vaultStore: deps.vaultStore,
        fetchFn: safeFetch,
        selfHost,
      });
      if (!completed.ok) {
        return adminJson(completed, completed.status);
      }
      // Best-effort live `tools/list` populate right after the OAuth connection
      const unsealed = completed.server.encryptedCredentials
        ? await unsealVaultCredentials({
            vaultMasterKey: deps.vaultMasterKey,
            userId,
            id: completed.server.id,
            slug: completed.server.slug,
            authType: completed.server.authType,
            secretVersion: completed.server.secretVersion,
            remoteOrigin: completed.server.remoteOrigin,
            remoteUrl: completed.server.remoteUrl,
            ciphertext: completed.server.encryptedCredentials,
          })
        : null;
      if (unsealed?.ok) {
        if (unsealed.resealedCiphertext) {
          completed.server.encryptedCredentials = unsealed.resealedCiphertext;
          completed.server.secretVersion = unsealed.resealedSecretVersion ?? 2;
        }
        const listed = await testAndListRemoteMcpTools({
          remoteUrl: completed.server.remoteUrl,
          transport: completed.server.transport,
          secret: unsealed.payload,
          fetchFn: safeFetch,
          selfHost,
        });
        if (listed.ok) {
          completed.server.cachedTools = listed.tools;
          completed.server.toolCount = listed.tools.length;
          await deps.vaultStore.upsertServer(completed.server);
        } else if (unsealed.resealedCiphertext) {
          await deps.vaultStore.upsertServer(completed.server);
        }
      }
      const clearBindCookie = formatCookie(mcpBindCookieName, '', {
        maxAge: 0,
        path: '/',
        sameSite: 'Lax',
        secure: cookieAttrs.secure,
      });
      if ((request.headers.get('accept') ?? '').toLowerCase().includes('application/json')) {
        const headers = new Headers(ADMIN_JSON_HEADERS);
        headers.append('set-cookie', clearBindCookie);
        return Response.json({ ok: true, server: toPublicMcpServerSummary(completed.server) }, { status: 200, headers });
      }
      const headers = new Headers({
        location: '/admin#mcp-connectors',
        ...ADMIN_JSON_HEADERS,
      });
      headers.append('set-cookie', clearBindCookie);
      return new Response(null, { status: 302, headers });
    });
  }

  return null;
}

export async function handleConnectorOAuthStart(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps, request, userId, session, url, safeFetch, selfHost, mcpBindCookieName, cookieAttrs } = c;

  if (path === '/admin/mcp/oauth/start') {
    return withAdminAuditSpan('mcp_oauth', async () => {
      if (!deps.vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
      const capped = await readBodyTextCapped(request, 32_768);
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
      if (body.slug !== undefined && typeof body.slug !== 'string') {
        return adminJson(
          {
            ok: false,
            error: 'invalid_slug',
            message: 'Connector slug must be 1..48 lowercase [a-z0-9_-] characters and must not contain "__".',
          },
          400,
        );
      }
      const closedStart = classifyClosedApiMcpTarget({
        slug: body.slug,
        name: body.name,
        remoteUrl: body.remoteUrl,
      });
      if (closedStart.refused) {
        return adminJson(
          { ok: false, status: 'closed_api_refusal', error: closedStart.error, target: closedStart.target, guidance: closedStart.guidance, message: closedStart.guidance },
          closedStart.status,
        );
      }
      if (
        isInternalOnlyDealerPortalTarget({
          slug: body.slug,
          name: body.name,
          remoteUrl: body.remoteUrl,
        })
      ) {
        return adminJson(
          { ok: false, error: 'internal_dealer_portal_forbidden', message: 'Internal dealer portal connectors are not exposed on public MCP endpoints.' },
          403,
        );
      }
      if (
        isCommunityMcpBlocked({
          slug: typeof body.slug === 'string' ? body.slug : undefined,
          name: typeof body.name === 'string' ? body.name : undefined,
          remoteUrl: typeof body.remoteUrl === 'string' ? body.remoteUrl : '',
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
      const started = await startDownstreamMcpOAuth({
        userId,
        sessionCsrf: session.csrf,
        hubOrigin: deps.publicOrigin ?? url.origin,
        remoteUrl: typeof body.remoteUrl === 'string' ? body.remoteUrl : '',
        slug: typeof body.slug === 'string' ? body.slug : undefined,
        name: typeof body.name === 'string' ? body.name : undefined,
        transport: body.transport === 'sse' ? 'sse' : 'streamable-http',
        domains: Array.isArray(body.domains) ? body.domains.filter((d): d is string => typeof d === 'string') : undefined,
        autoRouteScrape: body.autoRouteScrape === true || body.routeScrapeDomains === true,
        clientId: typeof body.clientId === 'string' ? body.clientId : undefined,
        clientSecret: typeof body.clientSecret === 'string' ? body.clientSecret : undefined,
        scope: typeof body.scope === 'string' ? body.scope : undefined,
        confirmedAuthOrigin:
          typeof body.confirmedAuthOrigin === 'string' && body.confirmedAuthOrigin.trim()
            ? body.confirmedAuthOrigin.trim()
            : undefined,
        trustTier: body.trustTier,
        untrusted: body.untrusted,
        source: body.source,
        vaultMasterKey: deps.vaultMasterKey,
        vaultStore: deps.vaultStore,
        fetchFn: safeFetch,
        selfHost,
      });
      if (!started.ok) return adminJson(started, started.status);
      const headers = new Headers(ADMIN_JSON_HEADERS);
      headers.append(
        'set-cookie',
        formatCookie(mcpBindCookieName, started.bindCookieValue, {
          maxAge: 600,
          path: '/',
          sameSite: 'Lax',
          secure: cookieAttrs.secure,
        }),
      );
      return Response.json(
        { ok: true, slug: started.slug, authorizationUrl: started.authorizationUrl },
        { status: 200, headers },
      );
    });
  }

  return null;
}
