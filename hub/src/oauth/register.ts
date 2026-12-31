import { sha256Base64Url } from '../bytes';
import { clientRateLimitKey, readBodyTextCapped } from '../safe-input';
import { type OAuthEndpointContext, oauthJson, oauthRefuse, withOAuthAuditSpan } from './context';
import { randomUrlToken } from './encoding';
import { oauthLimits, oauthRefusal, readRegistration, rejectedRegistrationDiag } from './rules';

/** `POST /oauth/register`: RFC 7591 Dynamic Client Registration, open to anyone and limited per IP. */
export async function handleRegister(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors, deps, now, site } = c;
  const logRejected = Boolean(deps.logRegisterRejections);
  const userAgent = request.headers.get('user-agent') ?? '';
  const logRejection = (refusal: ReturnType<typeof oauthRefusal>, body = '') => {
    if (!logRejected) return;
    const diag = rejectedRegistrationDiag({ body, userAgent, refusal });
    console.warn(JSON.stringify({ msg: 'edgefetch.oauth_register_rejected', ...diag }));
  };

  return withOAuthAuditSpan('register', async (span) => {
    if (request.method !== 'POST') {
      const refusal = oauthRefusal('method_not_allowed');
      logRejection(refusal);
      return oauthRefuse(span, refusal, cors);
    }
    const bucket = `reg:${clientRateLimitKey(request.headers.get('cf-connecting-ip'))}`;
    const {
      attemptWindowMs,
      maxRegistrations,
      globalRegistrationWindowMs,
      maxGlobalRegistrationsPerMinute,
      maxRegistrationBodyBytes,
    } = oauthLimits();
    const lock = await deps.store.recordAuthFailure(bucket, now, attemptWindowMs, maxRegistrations);
    if (!lock.allowed) {
      await request.body?.cancel().catch(() => undefined);
      const refusal = oauthRefusal('registration_limit');
      logRejection(refusal);
      return oauthRefuse(span, refusal, { ...cors, 'retry-after': String(lock.retryAfterSec) });
    }
    const body = await readBodyTextCapped(request, maxRegistrationBodyBytes);
    if (!body.ok) {
      const refusal = oauthRefusal('registration_too_large');
      logRejection(refusal);
      return oauthRefuse(span, refusal, cors);
    }
    const clientId = `mcp_${randomUrlToken(18)}`;
    let wantsSecret = false;
    try {
      const parsed = JSON.parse(body.text) as { token_endpoint_auth_method?: unknown };
      const method = typeof parsed?.token_endpoint_auth_method === 'string' ? parsed.token_endpoint_auth_method.trim().toLowerCase() : '';
      wantsSecret = method === 'client_secret_post' || method === 'client_secret_basic';
    } catch {
      // Invalid JSON is rejected by readRegistration below.
    }
    const clientSecret = wantsSecret ? `efs_${randomUrlToken(32)}` : undefined;
    const clientSecretHash = clientSecret ? await sha256Base64Url(clientSecret) : undefined;
    const { client, refusal, reply, diagnostic } = readRegistration(site, body.text, {
      logRejected,
      userAgent,
      clientId,
      ...(clientSecret && clientSecretHash ? { clientSecret, clientSecretHash } : {}),
      now,
    });
    if (refusal) {
      if (logRejected && diagnostic) {
        console.warn(JSON.stringify({ msg: 'edgefetch.oauth_register_rejected', ...diagnostic }));
      }
      return oauthRefuse(span, refusal, cors);
    }

    const globalLock = await deps.store.recordAuthFailure(
      'reg:__global__',
      now,
      globalRegistrationWindowMs,
      maxGlobalRegistrationsPerMinute,
    );
    if (!globalLock.allowed) {
      const limitRefusal = oauthRefusal('registration_limit');
      logRejection(limitRefusal, body.text);
      return oauthRefuse(span, limitRefusal, { ...cors, 'retry-after': String(globalLock.retryAfterSec) });
    }

    const { clientName, redirectUris, applicationType, tokenEndpointAuthMethod, clientSecretHash: storedHash } = client;
    // Anyone can get here, so this writes no hub event: it could push out all others.
    await deps.store.putClient({
      clientId,
      clientName,
      redirectUris,
      ...(tokenEndpointAuthMethod && tokenEndpointAuthMethod !== 'none' ? { tokenEndpointAuthMethod } : {}),
      ...(tokenEndpointAuthMethod && tokenEndpointAuthMethod !== 'none' && storedHash ? { clientSecretHash: storedHash } : {}),
      createdAt: now,
    });
    span.setAttributes({
      'oauth.client_id': clientId,
      'oauth.redirect_uri_count': redirectUris.length,
      ...(applicationType ? { 'oauth.application_type': applicationType } : {}),
      'oauth.outcome': 'registered',
      'http.response.status_code': 201,
    });
    return oauthJson(reply!, 201, cors);
  });
}
