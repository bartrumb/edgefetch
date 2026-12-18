import { normalizeClientRateLimitIp, readBodyTextCapped } from '../safe-input';
import { type OAuthEndpointContext, oauthJson, withOAuthAuditSpan } from './context';
import { randomUrlToken } from './encoding';
import { RATE_LIMIT_WINDOW_MS, REGISTER_RATE_LIMIT_MAX } from './limits';
import { isValidRedirectUri } from './redirects';

/** `POST /oauth/register`: RFC 7591 Dynamic Client Registration, open to anyone and limited per IP. */
export async function handleRegister(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors, deps, now, origin } = c;

  return withOAuthAuditSpan('register', async (span) => {
    if (request.method !== 'POST') {
      span.setAttributes({ 'oauth.outcome': 'method_not_allowed', 'http.response.status_code': 405 });
      span.setStatus(false, 'method_not_allowed');
      return oauthJson({ error: 'method_not_allowed' }, 405, cors);
    }
    const clientIp = normalizeClientRateLimitIp(request.headers.get('cf-connecting-ip'));
    const regLock = await deps.store.checkAuthLockout(`reg:${clientIp}`, now, REGISTER_RATE_LIMIT_MAX);
    if (!regLock.allowed) {
      await request.body?.cancel().catch(() => undefined);
      span.setAttributes({ 'oauth.outcome': 'rate_limited', 'http.response.status_code': 429 });
      span.setStatus(false, 'rate_limited');
      return oauthJson(
        { error: 'too_many_requests', error_description: 'Too many client registrations from this IP' },
        429,
        { ...cors, 'retry-after': String(regLock.retryAfterSec) },
      );
    }
    const regCount = await deps.store.recordAuthFailure(`reg:${clientIp}`, now, RATE_LIMIT_WINDOW_MS, REGISTER_RATE_LIMIT_MAX);
    if (!regCount.allowed) {
      await request.body?.cancel().catch(() => undefined);
      span.setAttributes({ 'oauth.outcome': 'rate_limited', 'http.response.status_code': 429 });
      span.setStatus(false, 'rate_limited');
      return oauthJson(
        { error: 'too_many_requests', error_description: 'Too many client registrations from this IP' },
        429,
        { ...cors, 'retry-after': String(regCount.retryAfterSec) },
      );
    }
    const cappedBody = await readBodyTextCapped(request, 16_384);
    if (!cappedBody.ok) {
      span.setAttributes({ 'oauth.outcome': 'payload_too_large', 'http.response.status_code': 413 });
      span.setStatus(false, 'payload_too_large');
      return oauthJson({ error: 'invalid_client_metadata' }, 413, cors);
    }
    const bodyText = cappedBody.text;
    let body: { client_name?: unknown; redirect_uris?: unknown; application_type?: unknown };
    try {
      const parsed = JSON.parse(bodyText) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        span.setAttributes({ 'oauth.outcome': 'invalid_client_metadata', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_client_metadata');
        return oauthJson(
          { error: 'invalid_client_metadata', error_description: 'Request body must be a JSON object' },
          400,
          cors,
        );
      }
      body = parsed as { client_name?: unknown; redirect_uris?: unknown; application_type?: unknown };
    } catch {
      span.setAttributes({ 'oauth.outcome': 'invalid_client_metadata', 'http.response.status_code': 400 });
      span.setStatus(false, 'invalid_client_metadata');
      return oauthJson({ error: 'invalid_client_metadata', error_description: 'Invalid JSON' }, 400, cors);
    }
    if (!Array.isArray(body.redirect_uris) || body.redirect_uris.length === 0 || body.redirect_uris.length > 10) {
      span.setAttributes({ 'oauth.outcome': 'invalid_redirect_uri', 'http.response.status_code': 400 });
      span.setStatus(false, 'invalid_redirect_uri');
      return oauthJson({ error: 'invalid_redirect_uri', error_description: 'redirect_uris must be a 1-10 item array' }, 400, cors);
    }
    const redirectUris: string[] = [];
    for (const u of body.redirect_uris) {
      if (typeof u !== 'string' || !isValidRedirectUri(u, origin, deps.redirectAllowlist)) {
        span.setAttributes({ 'oauth.outcome': 'invalid_redirect_uri', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_redirect_uri');
        return oauthJson(
          {
            error: 'invalid_redirect_uri',
            error_description: 'Only loopback http:// or owner-allowlisted external https:// redirect URIs are allowed',
          },
          400,
          cors,
        );
      }
      redirectUris.push(u);
    }
    const clientName =
      typeof body.client_name === 'string' && body.client_name.trim()
        ? body.client_name.trim().slice(0, 80)
        : 'MCP Client';
    const applicationType = body.application_type === 'native' || body.application_type === 'web' ? body.application_type : undefined;
    const clientId = `mcp_${randomUrlToken(18)}`;
    // Do NOT write an info ring event on anonymous /oauth/register so attackers cannot flush hub_events.
    await deps.store.putClient({ clientId, clientName, redirectUris, createdAt: now });
    span.setAttributes({
      'oauth.client_id': clientId,
      'oauth.redirect_uri_count': redirectUris.length,
      ...(applicationType ? { 'oauth.application_type': applicationType } : {}),
      'oauth.outcome': 'registered',
      'http.response.status_code': 201,
    });
    return oauthJson(
      {
        client_id: clientId,
        client_id_issued_at: Math.floor(now / 1_000),
        client_name: clientName,
        redirect_uris: redirectUris,
        grant_types: ['authorization_code', 'refresh_token'],
        response_types: ['code'],
        token_endpoint_auth_method: 'none',
        ...(applicationType ? { application_type: applicationType } : {}),
      },
      201,
      cors,
    );
  });
}
