import { type OAuthEndpointContext, oauthJson, parseFormOrJson, withOAuthAuditSpan } from './context';
import { sha256Base64Url } from './encoding';

/** `POST /oauth/revoke`: RFC 7009 token revocation. */
export async function handleRevoke(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors, deps } = c;

  return withOAuthAuditSpan('revoke', async (span) => {
    if (request.method !== 'POST') {
      span.setAttributes({ 'oauth.outcome': 'method_not_allowed', 'http.response.status_code': 405 });
      span.setStatus(false, 'method_not_allowed');
      return oauthJson({ error: 'method_not_allowed' }, 405, cors);
    }
    const params = await parseFormOrJson(request);
    if (!params) {
      span.setAttributes({ 'oauth.outcome': 'payload_too_large', 'http.response.status_code': 413 });
      span.setStatus(false, 'payload_too_large');
      return oauthJson({ error: 'invalid_request' }, 413, cors);
    }
    const hasToken = Boolean(params.token);
    if (params.token) {
      await deps.store.revokeByTokenHash(await sha256Base64Url(params.token));
    }
    span.setAttributes({
      'oauth.token_present': hasToken,
      'oauth.outcome': hasToken ? 'revoked' : 'noop',
      'http.response.status_code': 200,
    });
    return oauthJson({ ok: true }, 200, cors);
  });
}
