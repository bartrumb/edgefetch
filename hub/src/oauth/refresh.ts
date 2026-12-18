import { sameBytes } from '../auth';
import {
  isGitHubAuthConfigured,
  isGitHubUserDeAllowlisted,
  isPinnedGitHubFounder,
  reconcileUpgradedFounderOwners,
  reverifyGitHubOrgAdmission,
} from '../github-auth';
import { type OAuthEndpointContext, oauthJson, withOAuthAuditSpan } from './context';
import { hmacSha256Base64Url, randomUrlToken, sha256Base64Url } from './encoding';
import { ACCESS_TOKEN_TTL_MS, REFRESH_TOKEN_TTL_MS } from './limits';

/**
 * `refresh_token`: rotates the pair. The refresh token carries its grant and generation under an HMAC, so replaying an
 * old one is recognised and revokes the grant.
 */
export async function rotateTokens(c: OAuthEndpointContext, params: Record<string, string>): Promise<Response> {
  const { cors, signingSecret, deps, now } = c;

  return withOAuthAuditSpan('refresh', async (span) => {
    span.setAttribute('oauth.grant_type', 'refresh_token');
    const refreshToken = params.refresh_token ?? '';
    const clientId = (params.client_id ?? '').trim();
    if (clientId) span.setAttribute('oauth.client_id', clientId);
    if (!refreshToken || !clientId) {
      span.setAttributes({ 'oauth.outcome': 'invalid_request', 'http.response.status_code': 400 });
      span.setStatus(false, 'invalid_request');
      return oauthJson({ error: 'invalid_request', error_description: 'refresh_token and client_id are required' }, 400, cors);
    }

    // Parse & verify HMAC-authenticated lineage (`efr_<grantId>.<gen>.<rand>.<sig22>`) if present
    let claimedGrantId: string | undefined;
    let claimedGeneration: number | undefined;
    const lineageMatch = /^efr_(grant_[A-Za-z0-9_-]{8,40})\.([0-9]{1,12})\.([A-Za-z0-9_-]{16,64})\.([A-Za-z0-9_-]{22})$/.exec(
      refreshToken,
    );
    if (lineageMatch) {
      const [, parsedGrantId, parsedGenStr, parsedRand, parsedSig] = lineageMatch;
      const expectedSig = (
        await hmacSha256Base64Url(`efr-v2:${signingSecret}`, `${parsedGrantId}.${parsedGenStr}.${clientId}.${parsedRand}`)
      ).slice(0, 22);
      const parsedGen = Number(parsedGenStr);
      if (sameBytes(parsedSig!, expectedSig) && Number.isSafeInteger(parsedGen) && parsedGen >= 0) {
        claimedGrantId = parsedGrantId;
        claimedGeneration = parsedGen;
      }
    }

    const refreshHash = await sha256Base64Url(refreshToken);
    const nextAccess = `efa_${randomUrlToken(32)}`;
    let nextRefresh: string;
    let expectedRotationCounter: number | undefined;
    let upgradeLegacyGrantId: string | undefined;

    if (claimedGrantId !== undefined && claimedGeneration !== undefined) {
      const nextGen = claimedGeneration + 1;
      const nextRand = randomUrlToken(24);
      const nextSig = (
        await hmacSha256Base64Url(`efr-v2:${signingSecret}`, `${claimedGrantId}.${nextGen}.${clientId}.${nextRand}`)
      ).slice(0, 22);
      nextRefresh = `efr_${claimedGrantId}.${nextGen}.${nextRand}.${nextSig}`;
    } else if (lineageMatch) {
      // Malformed/forged lineage signature: never upgrade or burn legitimate grant
      nextRefresh = `efr_${randomUrlToken(32)}`;
    } else {
      // Legacy opaque refresh token (`efr_<opaque>`): upgrade to full HMAC-authenticated
      // `efr_<grantId>.<gen>.<rand>.<sig22>` lineage on its VERY FIRST rotation!
      const hint =
        typeof deps.store.getRefreshTokenLineageHint === 'function'
          ? await deps.store.getRefreshTokenLineageHint(refreshHash, now)
          : null;
      let targetGrantId: string;
      let nextGen: number;
      if (hint && /^grant_[A-Za-z0-9_-]{8,40}$/.test(hint.grantId)) {
        targetGrantId = hint.grantId;
        expectedRotationCounter = hint.rotationCounter;
        nextGen = hint.rotationCounter + 1;
      } else {
        targetGrantId = `grant_${randomUrlToken(12)}`;
        upgradeLegacyGrantId = targetGrantId;
        if (hint) {
          expectedRotationCounter = hint.rotationCounter;
        }
        nextGen = 1;
      }
      const nextRand = randomUrlToken(24);
      const nextSig = (
        await hmacSha256Base64Url(`efr-v2:${signingSecret}`, `${targetGrantId}.${nextGen}.${clientId}.${nextRand}`)
      ).slice(0, 22);
      nextRefresh = `efr_${targetGrantId}.${nextGen}.${nextRand}.${nextSig}`;
    }

    const rotated = await deps.store.rotateRefreshToken({
      refreshHash,
      clientId,
      nextAccessHash: await sha256Base64Url(nextAccess),
      nextRefreshHash: await sha256Base64Url(nextRefresh),
      now,
      accessExpiresAt: now + ACCESS_TOKEN_TTL_MS,
      refreshExpiresAt: now + REFRESH_TOKEN_TTL_MS,
      ...(claimedGrantId !== undefined ? { claimedGrantId, claimedGeneration } : {}),
      ...(expectedRotationCounter !== undefined ? { expectedRotationCounter } : {}),
      ...(upgradeLegacyGrantId !== undefined ? { upgradeLegacyGrantId } : {}),
    });
    if (!rotated.ok) {
      if (rotated.error === 'slow_down') {
        span.setAttributes({
          ...(rotated.grantId ? { 'oauth.grant_id': rotated.grantId } : {}),
          'oauth.outcome': 'rate_limited',
          'http.response.status_code': 429,
        });
        span.setStatus(false, 'slow_down');
        return oauthJson(
          { error: 'slow_down', error_description: 'Refresh rate limit exceeded for grant' },
          429,
          { ...cors, 'retry-after': String(rotated.retryAfterSec) },
        );
      }
      if (rotated.error === 'user_quota_exceeded') {
        span.setAttributes({
          ...(rotated.grantId ? { 'oauth.grant_id': rotated.grantId } : {}),
          'oauth.outcome': 'quota_exceeded',
          'http.response.status_code': 429,
        });
        span.setStatus(false, 'user_quota_exceeded');
        return oauthJson(
          { error: 'user_quota_exceeded', error_description: rotated.message },
          429,
          { ...cors, 'retry-after': '2' },
        );
      }
      if (rotated.replayDetected) {
        await deps.onEvent?.({
          level: 'warn',
          category: 'oauth',
          event: 'oauth_refresh_replay_revoked',
          summary: `Detected replay of rotated refresh token; revoked entire grant ${rotated.grantId ?? ''}`,
          details: { grantId: rotated.grantId ?? '', clientId: rotated.clientId ?? clientId },
        });
      }
      span.setAttributes({
        ...(rotated.grantId ? { 'oauth.grant_id': rotated.grantId } : {}),
        ...(rotated.replayDetected ? { 'oauth.replay_detected': true } : {}),
        'oauth.outcome': rotated.replayDetected ? 'replay_detected' : 'invalid_grant',
        'http.response.status_code': 400,
      });
      span.setStatus(false, rotated.replayDetected ? 'replay_detected' : 'invalid_grant');
      return oauthJson({ error: 'invalid_grant', error_description: 'Refresh token is invalid, expired, or revoked' }, 400, cors);
    }

    if (rotated.userId !== 'owner') {
      await reconcileUpgradedFounderOwners({ store: deps.store, env: deps.githubAuthEnv });
      const liveUser = (await deps.store.getUser?.(rotated.userId)) ?? null;
      if (!liveUser || liveUser.disabled || isGitHubUserDeAllowlisted(liveUser, deps.githubAuthEnv)) {
        await deps.store.revokeGrant(rotated.grantId);
        span.setAttributes({
          'oauth.grant_id': rotated.grantId,
          'oauth.outcome': 'user_revoked',
          'http.response.status_code': 400,
        });
        span.setStatus(false, 'user_revoked');
        return oauthJson({ error: 'invalid_grant', error_description: 'Account access has been revoked' }, 400, cors);
      }
      if (
        liveUser.admittedVia === 'org' &&
        !isPinnedGitHubFounder(liveUser, deps.githubAuthEnv) &&
        deps.githubAuthEnv &&
        isGitHubAuthConfigured(deps.githubAuthEnv)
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
          await deps.store.revokeGrant(rotated.grantId);
          span.setAttributes({
            'oauth.grant_id': rotated.grantId,
            'oauth.outcome': 'org_membership_revoked',
            'http.response.status_code': 400,
          });
          span.setStatus(false, 'org_membership_revoked');
          return oauthJson({ error: 'invalid_grant', error_description: 'GitHub organization membership is no longer active' }, 400, cors);
        }
        const afterUser = (await deps.store.getUser?.(rotated.userId)) ?? null;
        if (!afterUser || afterUser.disabled || (afterUser.sessionEpoch ?? 1) !== initialEpoch) {
          await deps.store.revokeGrant(rotated.grantId);
          span.setAttributes({
            'oauth.grant_id': rotated.grantId,
            'oauth.outcome': 'user_revoked',
            'http.response.status_code': 400,
          });
          span.setStatus(false, 'user_revoked');
          return oauthJson({ error: 'invalid_grant', error_description: 'Account state changed during verification' }, 400, cors);
        }
      }
    }

    span.setAttributes({
      'oauth.grant_id': rotated.grantId,
      'oauth.scopes': rotated.scopes.join(' '),
      'oauth.outcome': 'rotated',
      'http.response.status_code': 200,
    });
    return oauthJson(
      {
        access_token: nextAccess,
        token_type: 'Bearer',
        expires_in: Math.floor(ACCESS_TOKEN_TTL_MS / 1_000),
        refresh_token: nextRefresh,
        scope: rotated.scopes.join(' '),
        resource: rotated.resource,
      },
      200,
      cors,
    );
  });
}
