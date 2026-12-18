import { sha256Base64Url } from '../bytes';
import { sameBytes } from '../auth';
import {
  GITHUB_ORG_REVERIFY_TTL_MS,
  isGitHubAuthConfigured,
  isGitHubUserDeAllowlisted,
  isPinnedGitHubFounder,
  reconcileUpgradedFounderOwners,
  reverifyGitHubOrgAdmission,
} from '../github-auth';
import { type OAuthEndpointContext, oauthJson, parseFormOrJson, withOAuthAuditSpan } from './context';
import { hmacSha256Base64Url, randomUrlToken } from './encoding';
import { ACCESS_TOKEN_TTL_MS, REFRESH_TOKEN_TTL_MS } from './limits';
import { rotateTokens } from './refresh';
import { normalizeResource } from './request-params';
import { normalizeRoleForUser } from './store/schema';
import { OAuthQuotaExceededError } from './types';

/** `POST /oauth/token`: reads the form once, then hands over to the grant type. */
export async function handleToken(c: OAuthEndpointContext): Promise<Response> {
  const { request, cors } = c;

  if (request.method !== 'POST') {
    return withOAuthAuditSpan('token', async (span) => {
      span.setAttributes({ 'oauth.outcome': 'method_not_allowed', 'http.response.status_code': 405 });
      span.setStatus(false, 'method_not_allowed');
      return oauthJson({ error: 'method_not_allowed' }, 405, cors);
    });
  }
  const params = await parseFormOrJson(request);
  if (!params) {
    return withOAuthAuditSpan('token', async (span) => {
      span.setAttributes({ 'oauth.outcome': 'payload_too_large', 'http.response.status_code': 413 });
      span.setStatus(false, 'payload_too_large');
      return oauthJson({ error: 'invalid_request', error_description: 'Request payload too large' }, 413, cors);
    });
  }
  const grantType = params.grant_type ?? '';

  if (grantType === 'authorization_code') return exchangeAuthorizationCode(c, params);
  if (grantType === 'refresh_token') return rotateTokens(c, params);

  return withOAuthAuditSpan('token', async (span) => {
    span.setAttributes({
      ...(grantType ? { 'oauth.grant_type': grantType.slice(0, 64) } : {}),
      'oauth.outcome': 'unsupported_grant_type',
      'http.response.status_code': 400,
    });
    span.setStatus(false, 'unsupported_grant_type');
    return oauthJson({ error: 'unsupported_grant_type' }, 400, cors);
  });
}

/** `authorization_code`: burns the code, checks client, redirect, PKCE and the live user, then issues the token pair. */
async function exchangeAuthorizationCode(c: OAuthEndpointContext, params: Record<string, string>): Promise<Response> {
  const { cors, deps, now, signingSecret, origin } = c;

  return withOAuthAuditSpan('token', async (span) => {
    span.setAttribute('oauth.grant_type', 'authorization_code');
    const code = params.code ?? '';
    const verifier = params.code_verifier ?? '';
    const clientId = (params.client_id ?? '').trim();
    const redirectUri = (params.redirect_uri ?? '').trim();
    if (clientId) span.setAttribute('oauth.client_id', clientId);
    if (!code || !clientId || !redirectUri || !/^[A-Za-z0-9._~-]{43,128}$/.test(verifier)) {
      span.setAttributes({ 'oauth.outcome': 'invalid_request', 'http.response.status_code': 400 });
      span.setStatus(false, 'invalid_request');
      return oauthJson(
        { error: 'invalid_request', error_description: 'code, client_id, redirect_uri, and PKCE code_verifier are required' },
        400,
        cors,
      );
    }

    const codeHash = await sha256Base64Url(code);
    const record = await deps.store.consumeCode(codeHash, now);
    if (!record) {
      span.setAttributes({ 'oauth.outcome': 'invalid_grant', 'http.response.status_code': 400 });
      span.setStatus(false, 'invalid_grant');
      return oauthJson({ error: 'invalid_grant', error_description: 'Authorization code is invalid, expired, or already used' }, 400, cors);
    }
    if (clientId !== record.clientId || redirectUri !== record.redirectUri) {
      span.setAttributes({ 'oauth.outcome': 'client_mismatch', 'http.response.status_code': 400 });
      span.setStatus(false, 'client_mismatch');
      return oauthJson({ error: 'invalid_grant', error_description: 'client_id or redirect_uri mismatch' }, 400, cors);
    }
    const computedChallenge = await sha256Base64Url(verifier);
    if (!sameBytes(computedChallenge, record.codeChallenge)) {
      span.setAttributes({ 'oauth.outcome': 'pkce_failed', 'http.response.status_code': 400 });
      span.setStatus(false, 'pkce_failed');
      return oauthJson({ error: 'invalid_grant', error_description: 'PKCE S256 verification failed' }, 400, cors);
    }
    if (params.resource) {
      const resCheck = normalizeResource(params.resource, origin);
      if (!resCheck.ok || resCheck.resource !== record.resource) {
        span.setAttributes({ 'oauth.outcome': 'invalid_target', 'http.response.status_code': 400 });
        span.setStatus(false, 'invalid_target');
        return oauthJson({ error: 'invalid_target', error_description: 'Resource mismatch' }, 400, cors);
      }
    }

    const grantUserId = record.userId ?? 'owner';
    let grantUserRole = normalizeRoleForUser(grantUserId, record.userRole);
    if (grantUserId !== 'owner') {
      await reconcileUpgradedFounderOwners({ store: deps.store, env: deps.githubAuthEnv });
      let liveUser = await deps.store.getUser(grantUserId);
      if (!liveUser || liveUser.disabled || isGitHubUserDeAllowlisted(liveUser, deps.githubAuthEnv)) {
        span.setAttributes({ 'oauth.outcome': 'user_revoked', 'http.response.status_code': 400 });
        span.setStatus(false, 'user_revoked');
        return oauthJson({ error: 'invalid_grant', error_description: 'Authorized user account is disabled or no longer permitted' }, 400, cors);
      }
      if (
        liveUser.admittedVia === 'org' &&
        !isPinnedGitHubFounder(liveUser, deps.githubAuthEnv) &&
        deps.githubAuthEnv &&
        isGitHubAuthConfigured(deps.githubAuthEnv) &&
        (!liveUser.orgVerifiedAt || now - liveUser.orgVerifiedAt > GITHUB_ORG_REVERIFY_TTL_MS)
      ) {
        const initialEpoch = liveUser.sessionEpoch ?? 1;
        const orgCheck = await reverifyGitHubOrgAdmission({
          user: liveUser,
          env: deps.githubAuthEnv,
          sessionSecret: signingSecret,
          store: deps.store,
          now,
        });
        if (!orgCheck.ok) {
          span.setAttributes({ 'oauth.outcome': 'org_membership_revoked', 'http.response.status_code': 400 });
          span.setStatus(false, 'org_membership_revoked');
          return oauthJson({ error: 'invalid_grant', error_description: 'GitHub organization membership is no longer active' }, 400, cors);
        }
        liveUser = await deps.store.getUser(grantUserId);
        if (!liveUser || liveUser.disabled || (liveUser.sessionEpoch ?? 1) !== initialEpoch) {
          span.setAttributes({ 'oauth.outcome': 'user_revoked', 'http.response.status_code': 400 });
          span.setStatus(false, 'user_revoked');
          return oauthJson({ error: 'invalid_grant', error_description: 'Authorized user account state changed during verification' }, 400, cors);
        }
      }
      grantUserRole = liveUser.role;
    }
    const grantId = `grant_${randomUrlToken(12)}`;
    const refreshRand = randomUrlToken(24);
    const refreshSig = (
      await hmacSha256Base64Url(`efr-v2:${signingSecret}`, `${grantId}.0.${record.clientId}.${refreshRand}`)
    ).slice(0, 22);
    const accessToken = `efa_${randomUrlToken(32)}`;
    const refreshToken = `efr_${grantId}.0.${refreshRand}.${refreshSig}`;
    try {
      await deps.store.putTokenPair({
        grantId,
        accessHash: await sha256Base64Url(accessToken),
        refreshHash: await sha256Base64Url(refreshToken),
        clientId: record.clientId,
        clientName: record.clientName,
        scopes: record.scopes,
        resource: record.resource,
        userId: grantUserId,
        userRole: grantUserRole,
        createdAt: now,
        accessExpiresAt: now + ACCESS_TOKEN_TTL_MS,
        refreshExpiresAt: now + REFRESH_TOKEN_TTL_MS,
      });
    } catch (err) {
      if (err instanceof OAuthQuotaExceededError) {
        span.setAttributes({ 'oauth.outcome': 'quota_exceeded', 'http.response.status_code': 429 });
        span.setStatus(false, 'user_quota_exceeded');
        return oauthJson(
          { error: 'user_quota_exceeded', error_description: err.message },
          429,
          { ...cors, 'retry-after': '2' },
        );
      }
      throw err;
    }
    await deps.onEvent?.({
      level: 'info',
      category: 'oauth',
      event: 'oauth_token_issued',
      summary: `Issued OAuth 2.1 access + refresh tokens for "${record.clientName}" (${grantId})`,
      details: { grantId, clientId: record.clientId, clientName: record.clientName, userId: grantUserId, scopes: record.scopes },
    });
    span.setAttributes({
      'oauth.client_id': record.clientId,
      'oauth.grant_id': grantId,
      'oauth.user_id': grantUserId,
      'oauth.scopes': record.scopes.join(' '),
      'oauth.outcome': 'issued',
      'http.response.status_code': 200,
    });

    return oauthJson(
      {
        access_token: accessToken,
        token_type: 'Bearer',
        expires_in: Math.floor(ACCESS_TOKEN_TTL_MS / 1_000),
        refresh_token: refreshToken,
        scope: record.scopes.join(' '),
        resource: record.resource,
      },
      200,
      cors,
    );
  });
}
