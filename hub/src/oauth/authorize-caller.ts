/** Authenticates callers of `/mcp`, `/v1/*` and the raw owner routes. */
import { sha256Base64Url } from '../bytes';
import { inspectCallerToken, type PresentedToken } from '../auth';
import { type CallerKeyScope, claimRequestUseCount, noteLegacyCallerTokenUse } from '../caller-keys';
import { checkLiveUser, type GitHubAuthEnv, signInSettings } from '../github-auth';
import { callerAuthAls, noteCallerAuthFailure, setActiveCallerAuthContext } from './caller-context';
import { callerKeyOAuthScopes, isTokenFor, oauthLimits } from './rules';
import type { OAuthStore, UserRole } from './types';

export type McpAuthResult =
  | { ok: true; scopes: string[]; principal: string; userId: string; role: UserRole }
  | { ok: false; status: number; wwwAuthenticate: string; error?: 'insufficient_scope' };

/** Looks a caller key up by its public prefix; the DO compares SHA-256(key) in constant time and records the use. */
async function resolveCallerKeyForRequest(params: {
  request: Request;
  presented: PresentedToken;
  store: OAuthStore;
  scope: CallerKeyScope;
  now: number;
}): Promise<{ status: 'ok'; id: string; scopes: CallerKeyScope[] } | { status: 'scope_denied' } | { status: 'invalid' }> {
  const { token, keyPrefix: prefix, route } = params.presented;
  if (!prefix) return { status: 'invalid' };
  const keyHash = await sha256Base64Url(token);
  const countUse = claimRequestUseCount(params.request);
  const r = await params.store.resolveCallerKey({
    prefix,
    keyHash,
    scope: params.scope,
    route,
    now: params.now,
    countUse,
  });
  if (r.status === 'ok') return { status: 'ok', id: r.key.id, scopes: r.key.scopes };
  if (r.status === 'scope_denied') {
    console.warn(JSON.stringify({ event: 'caller_key_scope_denied', prefix, scope: params.scope, route }));
    return { status: 'scope_denied' };
  }
  return { status: 'invalid' };
}

export type RawCallerAuthResult =
  | { ok: true; principal: string }
  | { ok: false; status: 401 | 403; error: 'unauthorized' | 'insufficient_scope' };

/**
 * Authenticates the raw owner routes (`POST /fetch`, `/fetch/batch`, `GET /agents`): the shared `CALLER_TOKEN` /
 * `CALLER_TOKEN_PREVIOUS`, or a named caller key holding `scope`. OAuth user tokens are never accepted here.
 */
export async function authorizeRawCallerRequest(params: {
  request: Request;
  callerToken?: string;
  callerTokenPrevious?: string;
  store: OAuthStore;
  scope: CallerKeyScope;
  now?: number;
}): Promise<RawCallerAuthResult> {
  const presented = inspectCallerToken(params.request, [params.callerToken, params.callerTokenPrevious], {
    scopeOverride: params.scope,
  });
  const { token, route, legacyKind, principal, previousUsed } = presented;
  if (!token) return { ok: false, status: 401, error: 'unauthorized' };
  const now = params.now ?? Date.now();
  if (legacyKind && principal) {
    if (previousUsed) {
      console.warn(JSON.stringify({ event: 'caller_token_previous_used', route }));
    }
    await noteLegacyCallerTokenUse({ store: params.store, request: params.request, route, kind: legacyKind, now });
    return { ok: true, principal };
  }
  const key = await resolveCallerKeyForRequest({ request: params.request, presented, store: params.store, scope: presented.keyScope, now });
  if (key.status === 'ok') return { ok: true, principal: `key:${key.id}` };
  if (key.status === 'scope_denied') return { ok: false, status: 403, error: 'insufficient_scope' };
  return { ok: false, status: 401, error: 'unauthorized' };
}

/**
 * The response for a failed `authorizeMcpRequest`: 403 `insufficient_scope` for a caller key used outside its
 * scopes, otherwise 401 with the OAuth discovery challenge.
 */
export function mcpAuthFailureResponse(
  auth: { status: number; wwwAuthenticate: string; error?: 'insufficient_scope' },
  extraHeaders: Record<string, string> = {},
): Response {
  const scopeDenied = auth.error === 'insufficient_scope';
  return Response.json(
    { error: scopeDenied ? 'insufficient_scope' : 'unauthorized' },
    {
      status: scopeDenied ? 403 : 401,
      headers: { 'cache-control': 'no-store', 'www-authenticate': auth.wwwAuthenticate, ...extraHeaders },
    },
  );
}

/**
 * Authenticates a `/mcp` or `/v1/*` request via EITHER a direct `Bearer <MCP_TOKEN|CALLER_TOKEN>`, `x-api-key: <MCP_TOKEN>`,
 * OR a self-hosted OAuth 2.1 access token, returning canonical `userId` (`'owner'` or `'gh_<id>'`) and `role` (`'owner' | 'member'`).
 */
export async function authorizeMcpRequest(params: {
  request: Request;
  origin: string;
  ownerSecret?: string;
  mcpToken?: string;
  githubAuthEnv?: GitHubAuthEnv;
  store: OAuthStore;
  now?: number;
  /** Scope a caller key needs here; derived from the request path when omitted. */
  callerKeyScope?: CallerKeyScope;
}): Promise<McpAuthResult> {
  const { request, store } = params;
  const { supportedScopes } = oauthLimits();
  const env = callerAuthAls.getStore()?.githubAuthEnv;
  const now = params.now ?? Date.now();
  // While CALLER_TOKEN_PREVIOUS is set, the old owner token works beside the new one, so callers can switch one by one.
  const previousSecret = params.ownerSecret ? (env as { CALLER_TOKEN_PREVIOUS?: string } | undefined)?.CALLER_TOKEN_PREVIOUS : undefined;
  const presented = inspectCallerToken(request, [params.ownerSecret, previousSecret, params.mcpToken], {
    origin: params.origin,
    ...(params.callerKeyScope ? { scopeOverride: params.callerKeyScope } : {}),
  });
  const { token, route, legacyKind, principal, previousUsed } = presented;
  const wwwAuthenticate = presented.wwwAuthenticate ?? '';
  if (!token) {
    noteCallerAuthFailure('missing_token');
    return { ok: false, status: 401, wwwAuthenticate };
  }
  const asOwner = (who: string, grantedScopes: string[] = [...supportedScopes]): McpAuthResult => {
    const res: McpAuthResult = { ok: true, scopes: grantedScopes, principal: who, userId: 'owner', role: 'owner' };
    setActiveCallerAuthContext(res);
    return res;
  };
  const tokenHash = await sha256Base64Url(token);
  if (legacyKind && principal) {
    if (previousUsed) console.warn(JSON.stringify({ event: 'caller_token_previous_used', tokenFp: tokenHash.slice(0, 10) }));
    const res = asOwner(principal);
    await noteLegacyCallerTokenUse({ store, request, route, kind: legacyKind, now });
    return res;
  }

  const rejected = (reason: 'token_rejected' | 'grant_revoked'): McpAuthResult => {
    noteCallerAuthFailure(reason, tokenHash);
    return { ok: false, status: 401, wwwAuthenticate };
  };
  // What looks like a caller key is never tried as an OAuth token. A key without the scope gets 403.
  if (presented.keyPrefix) {
    const key = await resolveCallerKeyForRequest({ request, presented, store, scope: presented.keyScope, now });
    if (key.status === 'ok') return asOwner(`key:${key.id}`, callerKeyOAuthScopes(key.scopes));
    if (key.status === 'invalid') return rejected('token_rejected');
    return {
      ok: false,
      status: 403,
      error: 'insufficient_scope',
      wwwAuthenticate: presented.scopeDeniedAuthenticate!,
    };
  }

  const githubAuthEnv = params.githubAuthEnv ?? env;
  const pinnedOwnerId = signInSettings(githubAuthEnv).ownerId || null;
  const { token: grant, user } = await store.resolveMcpAccessToken({ tokenHash, now, pinnedOwnerId });
  if (!grant || !isTokenFor(grant.resource, params.origin)) return rejected('token_rejected');
  const userId = grant.userId ?? 'owner';
  let role: UserRole = grant.userRole ?? 'owner';
  if (userId !== 'owner') {
    const live = await checkLiveUser({ store, env: githubAuthEnv, userId, user, now });
    if (live.status !== 'ok') {
      // If GitHub does not answer, the grant stays: the same token works again later.
      if (live.status === 'unavailable') return rejected('token_rejected');
      await store.revokeGrant(grant.grantId);
      return rejected('grant_revoked');
    }
    role = live.role;
  }
  const res: McpAuthResult = { ok: true, scopes: grant.scopes, principal: `oauth:${grant.clientId}`, userId, role };
  setActiveCallerAuthContext(res);
  return res;
}
