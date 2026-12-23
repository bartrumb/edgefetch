import { sha256Base64Url } from '../bytes';
import { checkLiveUser } from '../github-auth';
import {
  type OAuthEndpointContext,
  oauthJson,
  oauthRefuse,
  readForm,
  withOAuthAuditSpan,
} from './context';
import { randomUrlToken } from './encoding';
import { mintRefreshToken, rotateTokens } from './refresh';
import { checkCode, oauthLimits, oauthRefusal, quotaRefusal, readCodeRequest, tokenReply, writeAudit } from './rules';
import { OAuthQuotaExceededError, type UserRole } from './types';

/** `POST /oauth/token`: reads the form once, then hands over to the grant type. */
export async function handleToken(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors } = c;

  const form =
    request.method === 'POST' ? await readForm(request, { acceptBasicAuth: true }) : { refusal: oauthRefusal('method_not_allowed') };
  if (form.refusal) return withOAuthAuditSpan('token', async (span) => oauthRefuse(span, form.refusal, cors));
  const grantType = form.params.grant_type ?? '';
  if (grantType === 'authorization_code') return exchangeAuthorizationCode(c, form.params);
  if (grantType === 'refresh_token') return rotateTokens(c, form.params);
  return withOAuthAuditSpan('token', async (span) => {
    if (grantType) span.setAttribute('oauth.grant_type', grantType.slice(0, 64));
    return oauthRefuse(span, oauthRefusal('unsupported_grant_type'), cors);
  });
}

/** `authorization_code`: uses up the code, checks the request and the user, then issues the token pair. */
async function exchangeAuthorizationCode(c: OAuthEndpointContext, params: Record<string, string>): Promise<Response> {
  const { cors, deps, now, signingSecret, origin } = c;

  return withOAuthAuditSpan('token', async (span) => {
    span.setAttribute('oauth.grant_type', 'authorization_code');
    const { request, refusal } = readCodeRequest(params);
    if (request.clientId) span.setAttribute('oauth.client_id', request.clientId);
    if (refusal) return oauthRefuse(span, refusal, cors);

    const issued = await deps.store.consumeCode(await sha256Base64Url(request.code), now);
    const refused = checkCode(params, issued, await sha256Base64Url(request.verifier), origin);
    if (refused || !issued) return oauthRefuse(span, refused!, cors);

    const userId = issued.userId ?? 'owner';
    let userRole: UserRole = issued.userRole ?? 'owner';
    if (userId !== 'owner') {
      const live = await checkLiveUser({ store: deps.store, env: deps.githubAuthEnv, userId, signingSecret, now });
      if (live.status !== 'ok') return oauthRefuse(span, live.refusal, cors);
      userRole = live.role;
    }
    const { clientId, clientName, scopes, resource } = issued;
    const { accessTokenTtlMs, refreshTokenTtlMs } = oauthLimits();
    const grantId = `grant_${randomUrlToken(12)}`;
    const accessToken = `efa_${randomUrlToken(32)}`;
    const refreshToken = await mintRefreshToken(signingSecret, grantId, 0, clientId);
    try {
      await deps.store.putTokenPair({
        grantId,
        accessHash: await sha256Base64Url(accessToken),
        refreshHash: await sha256Base64Url(refreshToken),
        clientId,
        clientName,
        scopes,
        resource,
        userId,
        userRole,
        createdAt: now,
        accessExpiresAt: now + accessTokenTtlMs,
        refreshExpiresAt: now + refreshTokenTtlMs,
      });
    } catch (err) {
      if (!(err instanceof OAuthQuotaExceededError)) throw err;
      return oauthRefuse(span, quotaRefusal(err.message), { ...cors, 'retry-after': '2' });
    }
    await writeAudit(deps.onEvent, 'oauth_token_issued', { grantId, clientId, clientName, userId, scopes });
    span.setAttributes({
      'oauth.grant_id': grantId,
      'oauth.user_id': userId,
      'oauth.scopes': scopes.join(' '),
      'oauth.outcome': 'issued',
      'http.response.status_code': 200,
    });
    return oauthJson(tokenReply(accessToken, refreshToken, scopes, resource), 200, cors);
  });
}
