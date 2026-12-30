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
import {
  checkCode,
  oauthLimits,
  oauthRefusal,
  quotaRefusal,
  readCodeRequest,
  rejectedTokenDiag,
  tokenReply,
  verifyClientAuth,
  writeAudit,
} from './rules';
import { isOAuthQuotaExceededError, parseOAuthQuotaExceededError, type UserRole } from './types';

function logRejectedToken(c: OAuthEndpointContext, grantType: string, clientId: string, authMethod: string, refusal: ReturnType<typeof oauthRefusal>): void {
  if (!c.deps.logRegisterRejections) return;
  const diag = rejectedTokenDiag({
    grantType,
    clientId,
    authMethod,
    userAgent: c.request.headers.get('user-agent') ?? '',
    refusal,
  });
  console.warn(JSON.stringify(diag));
}

/** `POST /oauth/token`: reads the form once, then hands over to the grant type. */
export async function handleToken(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors } = c;

  const form =
    request.method === 'POST' ? await readForm(request, { acceptBasicAuth: true }) : { refusal: oauthRefusal('method_not_allowed') };
  if (form.refusal) {
    logRejectedToken(c, '', '', form.hasBasicAuth ? 'client_secret_basic' : '', form.refusal);
    return withOAuthAuditSpan('token', async (span) => oauthRefuse(span, form.refusal, cors));
  }
  const grantType = form.params.grant_type ?? '';
  if (grantType === 'authorization_code') return exchangeAuthorizationCode(c, form.params, form.hasBasicAuth);
  if (grantType === 'refresh_token') return rotateTokens(c, form.params, form.hasBasicAuth);
  return withOAuthAuditSpan('token', async (span) => {
    if (grantType) span.setAttribute('oauth.grant_type', grantType.slice(0, 64));
    const refusal = oauthRefusal('unsupported_grant_type');
    logRejectedToken(c, grantType, form.params.client_id ?? '', form.hasBasicAuth ? 'client_secret_basic' : '', refusal);
    return oauthRefuse(span, refusal, cors);
  });
}

/** `authorization_code`: authenticates confidential clients, uses up the code, checks the request and the user, then issues the token pair. */
async function exchangeAuthorizationCode(c: OAuthEndpointContext, params: Record<string, string>, hasBasicAuth: boolean): Promise<Response> {
  const { cors, deps, now, signingSecret, origin } = c;

  return withOAuthAuditSpan('token', async (span) => {
    span.setAttribute('oauth.grant_type', 'authorization_code');
    const { request, refusal } = readCodeRequest(params);
    if (request.clientId) span.setAttribute('oauth.client_id', request.clientId);
    if (refusal) {
      logRejectedToken(c, 'authorization_code', request.clientId, hasBasicAuth ? 'client_secret_basic' : '', refusal);
      return oauthRefuse(span, refusal, cors);
    }

    // Authenticate confidential clients BEFORE consuming the single-use authorization code.
    const registeredClient = await deps.store.getClient(request.clientId);
    const authMethod = registeredClient?.tokenEndpointAuthMethod ?? (hasBasicAuth ? 'client_secret_basic' : 'none');
    if (registeredClient?.clientSecretHash) {
      const secretHash = params.client_secret ? await sha256Base64Url(params.client_secret) : '';
      const clientErr = verifyClientAuth(registeredClient, request.clientId, secretHash);
      if (clientErr) {
        logRejectedToken(c, 'authorization_code', request.clientId, authMethod, clientErr);
        const headers = hasBasicAuth ? { ...cors, 'www-authenticate': 'Basic realm="oauth"' } : cors;
        return oauthRefuse(span, clientErr, headers);
      }
    }

    const issued = await deps.store.consumeCode(await sha256Base64Url(request.code), now);
    const refused = checkCode(params, issued, await sha256Base64Url(request.verifier), origin);
    if (refused || !issued) {
      logRejectedToken(c, 'authorization_code', request.clientId, authMethod, refused!);
      return oauthRefuse(span, refused!, cors);
    }

    const userId = issued.userId ?? 'owner';
    let userRole: UserRole = issued.userRole ?? 'owner';
    if (userId !== 'owner') {
      const live = await checkLiveUser({ store: deps.store, env: deps.githubAuthEnv, userId, signingSecret, now });
      if (live.status !== 'ok') {
        logRejectedToken(c, 'authorization_code', request.clientId, authMethod, live.refusal);
        return oauthRefuse(span, live.refusal, cors);
      }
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
      if (!isOAuthQuotaExceededError(err)) throw err;
      const details = parseOAuthQuotaExceededError(err);
      const quotaErr = quotaRefusal(details.message);
      logRejectedToken(c, 'authorization_code', clientId, authMethod, quotaErr);
      return oauthRefuse(span, quotaErr, { ...cors, 'retry-after': String(details.retryAfterSec) });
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
