import { sameBytes } from '../auth';
import { sha256Base64Url } from '../bytes';
import { checkLiveUser } from '../github-auth';
import { type OAuthEndpointContext, oauthJson, oauthRefuse, withOAuthAuditSpan } from './context';
import { hmacSha256Base64Url, randomUrlToken } from './encoding';
import { formatRefreshMint, oauthLimits, oauthRefusal, planRefreshRotation, quotaRefusal, tokenReply, writeAudit } from './rules';

/** A refresh token names its grant and generation under a signature, so a used one is recognised when its row is gone. */
export async function mintRefreshToken(secret: string, grantId: string, generation: number, clientId: string): Promise<string> {
  const { signed, prefix, sigLen } = formatRefreshMint({ grantId, generation, clientId, random: randomUrlToken(24) });
  return `${prefix}${await signLineage(secret, signed, sigLen)}`;
}

async function signLineage(secret: string, signed: string, sigLen = 22): Promise<string> {
  return (await hmacSha256Base64Url(`efr-v2:${secret}`, signed)).slice(0, sigLen);
}

/** `refresh_token`: checks the user, then swaps the pair. A used refresh token that comes back ends the grant. */
export async function rotateTokens(c: OAuthEndpointContext, params: Record<string, string>): Promise<Response> {
  const { cors, signingSecret, deps, now } = c;

  return withOAuthAuditSpan('refresh', async (span) => {
    span.setAttribute('oauth.grant_type', 'refresh_token');
    const presented = params.refresh_token ?? '';
    const rawClientId = params.client_id ?? '';
    const refreshHash = presented ? await sha256Base64Url(presented) : '';
    const active = refreshHash && rawClientId.trim() ? await deps.store.getRefreshTokenLineageHint(refreshHash, now) : null;
    const plan = planRefreshRotation({
      presented,
      clientId: rawClientId,
      active,
      randomGrant: randomUrlToken(12),
      randomRefresh: randomUrlToken(24),
      now,
    });
    if (plan.clientId) span.setAttribute('oauth.client_id', plan.clientId);
    if (plan.refusal) return oauthRefuse(span, plan.refusal, cors);
    const clientId = plan.clientId!;

    // Before the swap: if GitHub does not answer now, the client can try again with the same token.
    if (plan.checkLiveUser && active) {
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

    const mint = plan.mint!;
    const nextRefresh = `${mint.prefix}${await signLineage(signingSecret, mint.signed, mint.sigLen)}`;
    const nextAccess = `efa_${randomUrlToken(32)}`;
    const lineageClaim = plan.lineage?.signed && plan.lineage.signature && sameBytes(plan.lineage.signature, await signLineage(signingSecret, plan.lineage.signed))
      ? { claimedGrantId: plan.lineage.grantId, claimedGeneration: plan.lineage.generation }
      : {};
    const rotated = await deps.store.rotateRefreshToken({
      refreshHash,
      clientId,
      nextAccessHash: await sha256Base64Url(nextAccess),
      nextRefreshHash: await sha256Base64Url(nextRefresh),
      now,
      accessExpiresAt: plan.accessExpiresAt!,
      refreshExpiresAt: plan.refreshExpiresAt!,
      ...(plan.expectedRotationCounter !== undefined ? { expectedRotationCounter: plan.expectedRotationCounter } : {}),
      ...(plan.upgradeLegacyGrantId ? { upgradeLegacyGrantId: plan.upgradeLegacyGrantId } : {}),
      ...lineageClaim,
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
      return oauthRefuse(span, oauthRefusal('slow_down'), { ...cors, 'retry-after': String(rotated.retryAfterSec) });
    }
    if (rotated.error === 'user_quota_exceeded') {
      return oauthRefuse(span, quotaRefusal(rotated.message), { ...cors, 'retry-after': oauthLimits().callerLimits.defaultRetryAfterSec });
    }
    if (rotated.replayDetected) {
      span.setAttribute('oauth.replay_detected', true);
      const { grantId = '', clientId: holder = clientId } = rotated;
      await writeAudit(deps.onEvent, 'oauth_refresh_replay_revoked', { grantId, clientId: holder });
    }
    return oauthRefuse(span, oauthRefusal(rotated.replayDetected ? 'replay_detected' : 'invalid_grant'), cors);
  });
}
