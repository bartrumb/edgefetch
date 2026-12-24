import { sameBytes } from '../auth';
import { sha256Base64Url } from '../bytes';
import { checkLiveUser } from '../github-auth';
import { type OAuthEndpointContext, oauthJson, oauthRefuse, withOAuthAuditSpan } from './context';
import { hmacSha256Base64Url, randomUrlToken } from './encoding';
import {
  formatRefreshMint,
  oauthLimits,
  oauthRefusal,
  planRefreshRotation,
  quotaRefusal,
  rejectedTokenDiag,
  tokenReply,
  verifyClientAuth,
  writeAudit,
} from './rules';

/** A refresh token names its grant and generation under a signature, so a used one is recognised when its row is gone. */
export async function mintRefreshToken(secret: string, grantId: string, generation: number, clientId: string): Promise<string> {
  const { signed, prefix, sigLen } = formatRefreshMint({ grantId, generation, clientId, random: randomUrlToken(24) });
  return `${prefix}${await signLineage(secret, signed, sigLen)}`;
}

async function signLineage(secret: string, signed: string, sigLen = 22): Promise<string> {
  return (await hmacSha256Base64Url(`efr-v2:${secret}`, signed)).slice(0, sigLen);
}

function logRejectedRefresh(c: OAuthEndpointContext, clientId: string, authMethod: string, refusal: ReturnType<typeof oauthRefusal>): void {
  if (!c.deps.logRegisterRejections) return;
  const diag = rejectedTokenDiag({
    grantType: 'refresh_token',
    clientId,
    authMethod,
    userAgent: c.request.headers.get('user-agent') ?? '',
    refusal,
  });
  console.warn(JSON.stringify(diag));
}

/** `refresh_token`: authenticates confidential clients, checks the user, then swaps the pair (idempotent inside 30s grace for confidential clients). */
export async function rotateTokens(c: OAuthEndpointContext, params: Record<string, string>, hasBasicAuth = false): Promise<Response> {
  const { cors, signingSecret, deps, now } = c;

  return withOAuthAuditSpan('refresh', async (span) => {
    span.setAttribute('oauth.grant_type', 'refresh_token');
    const presented = params.refresh_token ?? '';
    const rawClientId = params.client_id ?? '';
    const trimmedClientId = rawClientId.trim();
    const registeredClient = trimmedClientId ? await deps.store.getClient(trimmedClientId) : null;
    const authMethod = registeredClient?.tokenEndpointAuthMethod ?? (hasBasicAuth ? 'client_secret_basic' : 'none');
    const confidentialClient = Boolean(registeredClient?.clientSecretHash);
    if (confidentialClient) {
      const secretHash = params.client_secret ? await sha256Base64Url(params.client_secret) : '';
      const clientErr = verifyClientAuth(registeredClient, trimmedClientId, secretHash);
      if (clientErr) {
        logRejectedRefresh(c, trimmedClientId, authMethod, clientErr);
        const headers = hasBasicAuth ? { ...cors, 'www-authenticate': 'Basic realm="oauth"' } : cors;
        return oauthRefuse(span, clientErr, headers);
      }
    }
    const refreshHash = presented ? await sha256Base64Url(presented) : '';
    const active = refreshHash && trimmedClientId ? await deps.store.getRefreshTokenLineageHint(refreshHash, now, confidentialClient) : null;
    const prfInput = `${refreshHash}.${trimmedClientId}`;
    const detRefreshRand = refreshHash && trimmedClientId
      ? (await hmacSha256Base64Url(`efr-rot-r:${signingSecret}`, prfInput)).slice(0, 24)
      : randomUrlToken(24);
    const detAccessRand = refreshHash && trimmedClientId
      ? (await hmacSha256Base64Url(`efr-rot-a:${signingSecret}`, prfInput)).slice(0, 32)
      : randomUrlToken(32);
    const plan = planRefreshRotation({
      presented,
      clientId: rawClientId,
      active,
      randomGrant: randomUrlToken(12),
      randomRefresh: detRefreshRand,
      now,
    });
    if (plan.clientId) span.setAttribute('oauth.client_id', plan.clientId);
    if (plan.refusal) {
      logRejectedRefresh(c, trimmedClientId, authMethod, plan.refusal);
      return oauthRefuse(span, plan.refusal, cors);
    }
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
        logRejectedRefresh(c, clientId, authMethod, live.refusal);
        return oauthRefuse(span, live.refusal, cors);
      }
    }

    const mint = plan.mint!;
    const nextRefresh = `${mint.prefix}${await signLineage(signingSecret, mint.signed, mint.sigLen)}`;
    const nextAccess = `efa_${detAccessRand}`;
    const lineageClaim = plan.lineage?.signed && plan.lineage.signature && sameBytes(plan.lineage.signature, await signLineage(signingSecret, plan.lineage.signed))
      ? { claimedGrantId: plan.lineage.grantId, claimedGeneration: plan.lineage.generation }
      : {};
    const rotated = await deps.store.rotateRefreshToken({
      refreshHash,
      clientId,
      confidentialClient,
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
        'oauth.outcome': rotated.graceHit ? 'rotated_grace' : 'rotated',
        'http.response.status_code': 200,
      });
      return oauthJson(tokenReply(nextAccess, nextRefresh, rotated.scopes, rotated.resource), 200, cors);
    }
    if (rotated.error === 'slow_down') {
      const refusal = oauthRefusal('slow_down');
      logRejectedRefresh(c, clientId, authMethod, refusal);
      return oauthRefuse(span, refusal, { ...cors, 'retry-after': String(rotated.retryAfterSec) });
    }
    if (rotated.error === 'user_quota_exceeded') {
      const refusal = quotaRefusal(rotated.message);
      logRejectedRefresh(c, clientId, authMethod, refusal);
      return oauthRefuse(span, refusal, { ...cors, 'retry-after': oauthLimits().callerLimits.defaultRetryAfterSec });
    }
    if (rotated.replayDetected) {
      span.setAttribute('oauth.replay_detected', true);
      const { grantId = '', clientId: holder = clientId } = rotated;
      await writeAudit(deps.onEvent, 'oauth_refresh_replay_revoked', { grantId, clientId: holder });
    }
    const refusal = oauthRefusal(rotated.replayDetected ? 'replay_detected' : 'invalid_grant');
    logRejectedRefresh(c, clientId, authMethod, refusal);
    return oauthRefuse(span, refusal, cors);
  });
}
