import { clientRateLimitKey, readBodyTextCapped } from '../safe-input';
import { callCoreWasm } from '../wasm-bridge';
import { type OAuthEndpointContext, oauthJson, oauthRefuse, withOAuthAuditSpan } from './context';
import { randomUrlToken } from './encoding';
import { oauthLimits, oauthRefusal, readRegistration } from './rules';

/** `POST /oauth/register`: RFC 7591 Dynamic Client Registration, open to anyone and limited per IP. */
export async function handleRegister(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors, deps, now, site } = c;

  return withOAuthAuditSpan('register', async (span) => {
    if (request.method !== 'POST') return oauthRefuse(span, oauthRefusal('method_not_allowed'), cors);
    const bucket = `reg:${clientRateLimitKey(request.headers.get('cf-connecting-ip'))}`;
    const { attemptWindowMs, maxRegistrations } = oauthLimits();
    const lock = await deps.store.recordAuthFailure(bucket, now, attemptWindowMs, maxRegistrations);
    if (!lock.allowed) {
      await request.body?.cancel().catch(() => undefined);
      return oauthRefuse(span, oauthRefusal('registration_limit'), { ...cors, 'retry-after': String(lock.retryAfterSec) });
    }
    const body = await readBodyTextCapped(request, 16_384);
    if (!body.ok) return oauthRefuse(span, oauthRefusal('registration_too_large'), cors);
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
    const reply = callCoreWasm('oauth_registration_reply', { client: { ...client, clientId }, now });
    return oauthJson(reply, 201, cors);
  });
}
