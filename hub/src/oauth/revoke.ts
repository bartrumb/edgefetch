import { sha256Base64Url } from '../bytes';
import { type OAuthEndpointContext, oauthJson, oauthRefuse, readForm, withOAuthAuditSpan } from './context';
import { oauthRefusal, verifyClientAuth } from './rules';

/** `POST /oauth/revoke`: RFC 7009 token revocation. */
export async function handleRevoke(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors, deps } = c;

  return withOAuthAuditSpan('revoke', async (span) => {
    if (request.method !== 'POST') return oauthRefuse(span, oauthRefusal('method_not_allowed'), cors);
    const form = await readForm(request, { acceptBasicAuth: true });
    if (form.refusal) return oauthRefuse(span, form.refusal, cors);
    const clientId = (form.params.client_id ?? '').trim();
    if (clientId) {
      const registeredClient = await deps.store.getClient(clientId);
      if (registeredClient?.clientSecretHash) {
        const secretHash = form.params.client_secret ? await sha256Base64Url(form.params.client_secret) : '';
        const clientErr = verifyClientAuth(registeredClient, clientId, secretHash);
        if (clientErr) {
          const headers = form.hasBasicAuth ? { ...cors, 'www-authenticate': 'Basic realm="oauth"' } : cors;
          return oauthRefuse(span, clientErr, headers);
        }
      }
    }
    const { token } = form.params;
    if (token) await deps.store.revokeByTokenHash(await sha256Base64Url(token));
    span.setAttributes({
      'oauth.token_present': Boolean(token),
      'oauth.outcome': token ? 'revoked' : 'noop',
      'http.response.status_code': 200,
    });
    return oauthJson({ ok: true }, 200, cors);
  });
}
