/** OAuth 2.1 (PKCE) connection to a downstream MCP server: start (link or dashboard button) and callback. */
import { sameBytes } from '../auth';
import { completeDownstreamMcpOAuthCallback, startDownstreamMcpOAuth } from '../mcp-oauth';
import { testAndListRemoteMcpTools } from '../mcp-remote';
import { toPublicMcpServerSummary, unsealVaultCredentials } from '../mcp-vault';
import { formatCookie } from '../oauth';
import { readCookie } from '../oauth';
import type { AdminSessionContext } from './context';
import { ADMIN_JSON_HEADERS, adminJson, readAdminJsonObject, refuseConnector, withAdminAuditSpan } from './http';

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
      const refused = refuseConnector({
        slug: qSlug,
        name: qName,
        remoteUrl: qRemoteUrl,
        trustTier: qTrustTier,
        untrusted: qUntrusted,
        source: qSource,
      });
      if (refused) return refused;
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
      const bindCookie = readCookie(request.headers.get('cookie'), mcpBindCookieName);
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
      const read = await readAdminJsonObject(request, 32_768);
      if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
      const body = read.value;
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
      const refused = refuseConnector(body);
      if (refused) return refused;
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
