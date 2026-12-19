import { clientRateLimitKey, readBodyTextCapped } from '../safe-input';
import { METHOD_NOT_ALLOWED, type OAuthEndpointContext, oauthJson, oauthRefuse, withOAuthAuditSpan } from './context';
import { randomUrlToken } from './encoding';
import { oauthLimits, readRegistration } from './rules';

/** `POST /oauth/register`: RFC 7591 Dynamic Client Registration, open to anyone and limited per IP. */
export async function handleRegister(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors, deps, now, site } = c;

  return withOAuthAuditSpan('register', async (span) => {
    if (request.method !== 'POST') return oauthRefuse(span, METHOD_NOT_ALLOWED, cors);
    const bucket = `reg:${clientRateLimitKey(request.headers.get('cf-connecting-ip'))}`;
    const { attemptWindowMs, maxRegistrations } = oauthLimits();
    let lock = await deps.store.checkAuthLockout(bucket, now, maxRegistrations);
    if (lock.allowed) lock = await deps.store.recordAuthFailure(bucket, now, attemptWindowMs, maxRegistrations);
    if (!lock.allowed) {
      await request.body?.cancel().catch(() => undefined);
      return oauthRefuse(
        span,
        { status: 429, outcome: 'rate_limited', code: 'too_many_requests', description: 'Too many client registrations from this IP' },
        { ...cors, 'retry-after': String(lock.retryAfterSec) },
      );
    }
    const body = await readBodyTextCapped(request, 16_384);
    if (!body.ok) return oauthRefuse(span, { status: 413, outcome: 'payload_too_large', code: 'invalid_client_metadata' }, cors);
    const { client, refusal } = readRegistration(site, body.text);
    if (refusal) return oauthRefuse(span, refusal, cors);

    const { clientName, redirectUris, applicationType } = client;
    const clientId = `mcp_${randomUrlToken(18)}`;
    // Anyone can get here, so this writes no hub event: it could push out all others.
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
