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
    const authHeaders = form.hasBasicAuth ? { ...cors, 'www-authenticate': 'Basic realm="oauth"' } : cors;
    if (clientId) {
      const registeredClient = await deps.store.getClient(clientId);
      if (registeredClient?.clientSecretHash) {
        const secretHash = form.params.client_secret ? await sha256Base64Url(form.params.client_secret) : '';
        const clientErr = verifyClientAuth(registeredClient, clientId, secretHash);
        if (clientErr) return oauthRefuse(span, clientErr, authHeaders);
      }
    }
    const { token } = form.params;
    let outcome = 'noop';
    if (token) {
      const tokenHash = await sha256Base64Url(token);
      const found = deps.store.findTokenClient ? await deps.store.findTokenClient(tokenHash) : undefined;
      if (found === undefined) {
        await deps.store.revokeByTokenHash(tokenHash);
        outcome = 'revoked';
      } else if (found) {
        if (clientId && found.clientId && clientId !== found.clientId) {
          // RFC 7009 §2.1: a client must not revoke tokens belonging to another client; return 200 no-op.
          outcome = 'noop';
        } else if (!clientId && found.clientId) {
          const ownerClient = await deps.store.getClient(found.clientId);
          if (ownerClient?.clientSecretHash) {
            const clientErr = verifyClientAuth(ownerClient, found.clientId, '');
            if (clientErr) return oauthRefuse(span, clientErr, authHeaders);
          }
          await deps.store.revokeByTokenHash(tokenHash);
          outcome = 'revoked';
        } else {
          await deps.store.revokeByTokenHash(tokenHash);
          outcome = 'revoked';
        }
      }
    }
    span.setAttributes({
      'oauth.token_present': Boolean(token),
      'oauth.outcome': outcome,
      'http.response.status_code': 200,
    });
    return oauthJson({ ok: true }, 200, cors);
  });
}
