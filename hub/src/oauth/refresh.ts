import { sameBytes } from '../auth';
import { sha256Base64Url } from '../bytes';
import { checkLiveUser } from '../github-auth';
import { type OAuthEndpointContext, oauthJson, oauthRefuse, quotaRefusal, withOAuthAuditSpan } from './context';
import { hmacSha256Base64Url, randomUrlToken } from './encoding';
import { oauthLimits, readLineage } from './rules';
import { tokenReply } from './token';

/** A refresh token names its grant and generation under a signature, so a used one is recognised when its row is gone. */
export async function mintRefreshToken(secret: string, grantId: string, generation: number, clientId: string): Promise<string> {
  const random = randomUrlToken(24);
  const signature = await signLineage(secret, `${grantId}.${generation}.${clientId}.${random}`);
  return `efr_${grantId}.${generation}.${random}.${signature}`;
}

async function signLineage(secret: string, signed: string): Promise<string> {
  return (await hmacSha256Base64Url(`efr-v2:${secret}`, signed)).slice(0, 22);
}

/** `refresh_token`: checks the user, then swaps the pair. A used refresh token that comes back ends the grant. */
export async function rotateTokens(c: OAuthEndpointContext, params: Record<string, string>): Promise<Response> {
  const { cors, signingSecret, deps, now } = c;

  return withOAuthAuditSpan('refresh', async (span) => {
    span.setAttribute('oauth.grant_type', 'refresh_token');
    const presented = params.refresh_token ?? '';
    const clientId = (params.client_id ?? '').trim();
    if (clientId) span.setAttribute('oauth.client_id', clientId);
    if (!presented || !clientId) {
      const description = 'refresh_token and client_id are required';
      return oauthRefuse(span, { status: 400, outcome: 'invalid_request', code: 'invalid_request', description }, cors);
    }
    const refreshHash = await sha256Base64Url(presented);
    const active = await deps.store.getRefreshTokenLineageHint(refreshHash, now);
    // Before the swap: if GitHub does not answer now, the client can try again with the same token.
    if (active && active.userId !== 'owner' && active.clientId === clientId && !active.limited) {
      const live = await checkLiveUser({
        store: deps.store,
        env: deps.githubAuthEnv,
        userId: active.userId,
        always: true,
        signingSecret,
        now,
      });
      if (live.status !== 'ok') {
        span.setAttribute('oauth.grant_id', active.grantId);
        if (live.status === 'refused') await deps.store.revokeGrant(active.grantId);
        return oauthRefuse(span, live.refusal, cors);
      }
    }

    // Grants from before the signed tokens have other names; they get a new one.
    const keepsName = active && /^grant_[A-Za-z0-9_-]{8,40}$/.test(active.grantId);
    const nextGrantId = keepsName ? active.grantId : `grant_${randomUrlToken(12)}`;
    const nextRefresh = await mintRefreshToken(signingSecret, nextGrantId, keepsName ? active.rotationCounter + 1 : 1, clientId);
    const nextAccess = `efa_${randomUrlToken(32)}`;
    const { accessTokenTtlMs, refreshTokenTtlMs } = oauthLimits();
    const rotated = await deps.store.rotateRefreshToken({
      refreshHash,
      clientId,
      nextAccessHash: await sha256Base64Url(nextAccess),
      nextRefreshHash: await sha256Base64Url(nextRefresh),
      now,
      accessExpiresAt: now + accessTokenTtlMs,
      refreshExpiresAt: now + refreshTokenTtlMs,
      ...(active
        ? { expectedRotationCounter: active.rotationCounter, ...(keepsName ? {} : { upgradeLegacyGrantId: nextGrantId }) }
        : await signedLineage(signingSecret, presented, clientId)),
    });
    if (rotated.grantId) span.setAttribute('oauth.grant_id', rotated.grantId);
    if (rotated.ok) {
      span.setAttributes({
        'oauth.scopes': rotated.scopes.join(' '),
        'oauth.outcome': 'rotated',
        'http.response.status_code': 200,
      });
      return oauthJson(tokenReply(nextAccess, nextRefresh, rotated.scopes, rotated.resource), 200, cors);
    }
    if (rotated.error === 'slow_down') {
      const description = 'Refresh rate limit exceeded for grant';
      return oauthRefuse(
        span,
        { status: 429, outcome: 'rate_limited', code: 'slow_down', description },
        { ...cors, 'retry-after': String(rotated.retryAfterSec) },
      );
    }
    if (rotated.error === 'user_quota_exceeded') {
      return oauthRefuse(span, quotaRefusal(rotated.message), { ...cors, 'retry-after': '2' });
    }
    if (rotated.replayDetected) {
      span.setAttribute('oauth.replay_detected', true);
      await deps.onEvent?.({
        level: 'warn',
        category: 'oauth',
        event: 'oauth_refresh_replay_revoked',
        summary: `Detected replay of rotated refresh token; revoked entire grant ${rotated.grantId ?? ''}`,
        details: { grantId: rotated.grantId ?? '', clientId: rotated.clientId ?? clientId },
      });
    }
    const description = 'Refresh token is invalid, expired, or revoked';
    const outcome = rotated.replayDetected ? 'replay_detected' : 'invalid_grant';
    return oauthRefuse(span, { status: 400, outcome, code: 'invalid_grant', description }, cors);
  });
}

/** The grant and generation in the token, if this hub signed them for this client. */
async function signedLineage(
  secret: string,
  token: string,
  clientId: string,
): Promise<{ claimedGrantId?: string; claimedGeneration?: number }> {
  const { signed, signature, grantId, generation } = readLineage(token, clientId);
  if (!signed || !signature || !sameBytes(signature, await signLineage(secret, signed))) return {};
  return { claimedGrantId: grantId, claimedGeneration: generation };
}
