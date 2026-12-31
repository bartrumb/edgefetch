/** OAuth 2.1 (PKCE) connection to a downstream MCP server: start (link or dashboard button) and callback. */
import { sameBytes } from '../auth';
import { completeDownstreamMcpOAuthCallback, startDownstreamMcpOAuth } from '../mcp-oauth';
import { asciiUrl } from '../mcp-registry';
import { toPublicMcpServerSummary } from '../mcp-vault';
import { formatCookie, readCookie } from '../oauth';
import { callCoreWasm } from '../wasm-bridge';
import { testStoredConnector } from './connector-test';
import type { AdminSessionContext } from './context';
import { ADMIN_JSON_HEADERS, adminJson, readAdminJsonObject, withAdminAuditSpan } from './http';

const BIND_COOKIE_MAX_AGE_S = 600;

/** Reply headers that set the cookie which ties a sign-in to this browser. An empty value clears it. */
function withBindCookie(c: AdminSessionContext, value: string, headers: Record<string, string> = {}): Headers {
  const cookie = formatCookie(c.mcpBindCookieName, value, {
    maxAge: value ? BIND_COOKIE_MAX_AGE_S : 0,
    path: '/',
    sameSite: 'Lax',
    secure: c.cookieAttrs.secure,
  });
  return new Headers({ ...headers, ...ADMIN_JSON_HEADERS, 'set-cookie': cookie });
}

interface ParsedOAuthStartForm {
  remoteUrl: string;
  slug?: string;
  name?: string;
  transport: 'streamable-http' | 'sse';
  domains: string[];
  autoRouteScrape: boolean;
  clientId?: string;
  clientSecret?: string;
  scope?: string;
  confirmedAuthOrigin?: string;
  trustTier?: string;
  untrusted?: boolean;
  source?: string;
}

/** Begins a sign-in to the server in `rawForm`. `reply` answers with the address to send the member to. */
async function start(
  c: AdminSessionContext,
  rawForm: Record<string, unknown>,
  fromQuery: boolean,
  reply: (started: { slug: string; authorizationUrl: string; bindCookieValue: string }) => Response,
): Promise<Response> {
  const { deps, userId, session, url, safeFetch, selfHost } = c;
  if (!deps.vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
  const form = typeof rawForm.remoteUrl === 'string' ? { ...rawForm, remoteUrl: asciiUrl(rawForm.remoteUrl.trim()) } : rawForm;
  const parsed = callCoreWasm<{ input: ParsedOAuthStartForm; refusal: { status: number; body: object } | null }>(
    'mcp_oauth_start_form',
    { form, fromQuery },
  );
  if (parsed.refusal) return adminJson(parsed.refusal.body, parsed.refusal.status);
  const started = await startDownstreamMcpOAuth({
    userId,
    sessionCsrf: session.csrf,
    hubOrigin: deps.publicOrigin ?? url.origin,
    ...parsed.input,
    vaultMasterKey: deps.vaultMasterKey,
    vaultStore: deps.vaultStore,
    fetchFn: safeFetch,
    selfHost,
  });
  return started.ok ? reply(started) : adminJson(started, started.status);
}

/** The link form of start. A GET cannot carry the CSRF header, so the token is in the query. */
export async function handleConnectorOAuthStartLink(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, url, session } = c;
  if (path !== '/admin/mcp/oauth/start' || request.method !== 'GET') return null;

  return withAdminAuditSpan('mcp_oauth', async () => {
    const secFetchSite = (request.headers.get('sec-fetch-site') ?? '').trim().toLowerCase();
    if (secFetchSite === 'cross-site' || secFetchSite === 'same-site') {
      return adminJson({ error: 'cross_site_forbidden' }, 403);
    }
    const { csrf = '', ...query } = Object.fromEntries(url.searchParams);
    if (!csrf || !sameBytes(csrf, session.csrf)) return adminJson({ error: 'invalid_csrf' }, 403);
    return start(c, query, true, ({ authorizationUrl, bindCookieValue }) =>
      new Response(null, { status: 302, headers: withBindCookie(c, bindCookieValue, { location: authorizationUrl }) }),
    );
  });
}

export async function handleConnectorOAuthStart(c: AdminSessionContext): Promise<Response | null> {
  if (c.path !== '/admin/mcp/oauth/start') return null;

  return withAdminAuditSpan('mcp_oauth', async () => {
    const read = await readAdminJsonObject(c.request, 32_768);
    if (!read.ok) return adminJson({ ok: false, error: read.error }, read.status);
    return start(c, read.value, false, ({ slug, authorizationUrl, bindCookieValue }) =>
      Response.json({ ok: true, slug, authorizationUrl }, { headers: withBindCookie(c, bindCookieValue) }),
    );
  });
}

export async function handleConnectorOAuthCallback(c: AdminSessionContext): Promise<Response | null> {
  const { path, request, deps, userId, session, url, safeFetch, selfHost } = c;
  if (path !== '/admin/mcp/oauth/callback' || request.method !== 'GET') return null;

  return withAdminAuditSpan('mcp_oauth', async () => {
    if (!deps.vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
    const completed = await completeDownstreamMcpOAuthCallback({
      userId,
      sessionCsrf: session.csrf,
      bindCookieHeader: readCookie(request.headers.get('cookie'), c.mcpBindCookieName),
      code: url.searchParams.get('code') ?? '',
      state: url.searchParams.get('state') ?? '',
      iss: url.searchParams.get('iss'),
      vaultMasterKey: deps.vaultMasterKey,
      vaultStore: deps.vaultStore,
      fetchFn: safeFetch,
      selfHost,
    });
    if (!completed.ok) return adminJson(completed, completed.status);
    // The connector is stored by now. A server that does not list its tools yet does not undo that.
    const { server = toPublicMcpServerSummary(completed.server) } = await testStoredConnector(c, completed.server);
    if ((request.headers.get('accept') ?? '').toLowerCase().includes('application/json')) {
      return Response.json({ ok: true, server }, { headers: withBindCookie(c, '') });
    }
    return new Response(null, { status: 302, headers: withBindCookie(c, '', { location: '/admin#connectors' }) });
  });
}
