import { sha256Base64Url } from '../bytes';
import { type OAuthEndpointContext, oauthJson, oauthRefuse, readForm, withOAuthAuditSpan } from './context';
import { oauthRefusal } from './rules';

/** `POST /oauth/revoke`: RFC 7009 token revocation. */
export async function handleRevoke(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors, deps } = c;

  return withOAuthAuditSpan('revoke', async (span) => {
    if (request.method !== 'POST') return oauthRefuse(span, oauthRefusal('method_not_allowed'), cors);
    const form = await readForm(request);
    if (form.refusal) return oauthRefuse(span, form.refusal, cors);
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
