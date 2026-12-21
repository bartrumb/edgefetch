import { sha256Base64Url } from '../bytes';
import { checkLiveUser } from '../github-auth';
import {
  METHOD_NOT_ALLOWED,
  type OAuthEndpointContext,
  oauthJson,
  oauthRefuse,
  quotaRefusal,
  readForm,
  withOAuthAuditSpan,
} from './context';
import { randomUrlToken } from './encoding';
import { mintRefreshToken, rotateTokens } from './refresh';
import { checkCode, oauthLimits, readCodeRequest } from './rules';
import { OAuthQuotaExceededError, type UserRole } from './types';

/** `POST /oauth/token`: reads the form once, then hands over to the grant type. */
export async function handleToken(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors } = c;

  const form = request.method === 'POST' ? await readForm(request) : { refusal: METHOD_NOT_ALLOWED };
  if (form.refusal) return withOAuthAuditSpan('token', async (span) => oauthRefuse(span, form.refusal, cors));
  const grantType = form.params.grant_type ?? '';
  if (grantType === 'authorization_code') return exchangeAuthorizationCode(c, form.params);
  if (grantType === 'refresh_token') return rotateTokens(c, form.params);
  return withOAuthAuditSpan('token', async (span) => {
    if (grantType) span.setAttribute('oauth.grant_type', grantType.slice(0, 64));
    return oauthRefuse(span, { status: 400, outcome: 'unsupported_grant_type', code: 'unsupported_grant_type' }, cors);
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
    await deps.onEvent?.({
      level: 'info',
      category: 'oauth',
      event: 'oauth_token_issued',
      summary: `Issued OAuth 2.1 access + refresh tokens for "${clientName}" (${grantId})`,
      details: { grantId, clientId, clientName, userId, scopes },
    });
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

export function tokenReply(accessToken: string, refreshToken: string, scopes: string[], resource: string) {
  return {
    access_token: accessToken,
    token_type: 'Bearer',
    expires_in: Math.floor(oauthLimits().accessTokenTtlMs / 1_000),
    refresh_token: refreshToken,
    scope: scopes.join(' '),
    resource,
  };
}
