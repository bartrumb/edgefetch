/** Authenticates callers of `/mcp`, `/v1/*` and the raw owner routes. */
import { callerToken, isValidSecretMatch } from '../auth';
import {
  type CallerKeyScope,
  callerRouteLabel,
  claimRequestUseCount,
  type LegacyCallerTokenKind,
  noteLegacyCallerTokenUse,
  parseCallerKeyPrefix,
  requiredCallerKeyScope,
  sha256Base64UrlOf,
} from '../caller-keys';
import {
  GITHUB_ORG_REVERIFY_TTL_MS,
  type GitHubAuthEnv,
  isGitHubAuthConfigured,
  isGitHubUserDeAllowlisted,
  isPinnedGitHubFounder,
  reconcileUpgradedFounderOwners,
  resolvePinnedGitHubOwnerId,
  reverifyGitHubOrgAdmission,
} from '../github-auth';
import { callerAuthAls, noteCallerAuthFailure, setActiveCallerAuthContext } from './caller-context';
import { sha256Base64Url } from './encoding';
import { normalizeRoleForUser } from './store/schema';
import {
  type HubUserRecord,
  MCP_SCOPES,
  type OAuthStore,
  type OAuthTokenRecord,
  SUPPORTED_MCP_SCOPES,
  type UserRole,
} from './types';

export type McpAuthResult =
  | { ok: true; scopes: string[]; principal: string; userId: string; role: UserRole }
  | { ok: false; status: number; wwwAuthenticate: string; error?: 'insufficient_scope' };

function requiredCallerKeyScopeForRequest(request: Request): CallerKeyScope {
  try {
    return requiredCallerKeyScope(new URL(request.url).pathname);
  } catch {
    return 'fetch';
  }
}

/** Looks a caller key up by its public prefix; the DO compares SHA-256(key) in constant time and records the use. */
async function resolveCallerKeyForRequest(params: {
  request: Request;
  token: string;
  store: OAuthStore;
  scope: CallerKeyScope;
  now: number;
}): Promise<{ status: 'ok'; id: string; prefix: string } | { status: 'scope_denied'; prefix: string } | { status: 'invalid' }> {
  const prefix = parseCallerKeyPrefix(params.token);
  if (!prefix || typeof params.store?.resolveCallerKey !== 'function') return { status: 'invalid' };
  const keyHash = await sha256Base64UrlOf(params.token);
  const countUse = claimRequestUseCount(params.request);
  const r = await params.store.resolveCallerKey({
    prefix,
    keyHash,
    scope: params.scope,
    route: callerRouteLabel(params.request),
    now: params.now,
    countUse,
  });
  if (r.status === 'ok') return { status: 'ok', id: r.key.id, prefix };
  if (r.status === 'scope_denied') {
    console.warn(JSON.stringify({ event: 'caller_key_scope_denied', prefix, scope: params.scope, route: callerRouteLabel(params.request) }));
    return { status: 'scope_denied', prefix };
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
  const tok = callerToken(params.request);
  if (!tok) return { ok: false, status: 401, error: 'unauthorized' };
  const now = params.now ?? Date.now();
  const legacy: Array<[string | undefined, LegacyCallerTokenKind, string]> = [
    [params.callerToken, 'caller_token', 'owner_token'],
    [params.callerTokenPrevious, 'caller_token_previous', 'owner_token_previous'],
  ];
  for (const [secret, kind, principal] of legacy) {
    if (secret && isValidSecretMatch(tok, secret)) {
      if (kind === 'caller_token_previous') {
        console.warn(JSON.stringify({ event: 'caller_token_previous_used', route: callerRouteLabel(params.request) }));
      }
      await noteLegacyCallerTokenUse({ store: params.store, request: params.request, kind, now });
      return { ok: true, principal };
    }
  }
  const key = await resolveCallerKeyForRequest({ request: params.request, token: tok, store: params.store, scope: params.scope, now });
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
  const wwwAuthenticate = `Bearer resource_metadata="${params.origin}/.well-known/oauth-protected-resource", scope="${MCP_SCOPES.join(' ')}"`;
  const tok = callerToken(params.request);
  if (!tok) {
    noteCallerAuthFailure('missing_token');
    return { ok: false, status: 401, wwwAuthenticate };
  }

  if (isValidSecretMatch(tok, params.ownerSecret)) {
    const res: McpAuthResult = {
      ok: true,
      scopes: [...SUPPORTED_MCP_SCOPES],
      principal: 'owner_token',
      userId: 'owner',
      role: 'owner',
    };
    setActiveCallerAuthContext(res);
    await noteLegacyCallerTokenUse({ store: params.store, request: params.request, kind: 'caller_token', now: params.now ?? Date.now() });
    return res;
  }
  // Rotation overlap: while `CALLER_TOKEN_PREVIOUS` is set, the old owner token keeps working beside the new
  // `CALLER_TOKEN`, so callers can switch without a hard cut-over. Each use is logged so you can see who still sends it.
  const previousOwnerSecret = params.ownerSecret
    ? (callerAuthAls.getStore()?.githubAuthEnv as { CALLER_TOKEN_PREVIOUS?: string } | undefined)?.CALLER_TOKEN_PREVIOUS
    : undefined;
  if (previousOwnerSecret && isValidSecretMatch(tok, previousOwnerSecret)) {
    console.warn(JSON.stringify({ event: 'caller_token_previous_used', tokenFp: (await sha256Base64Url(tok)).slice(0, 10) }));
    const res: McpAuthResult = {
      ok: true,
      scopes: [...SUPPORTED_MCP_SCOPES],
      principal: 'owner_token_previous',
      userId: 'owner',
      role: 'owner',
    };
    setActiveCallerAuthContext(res);
    await noteLegacyCallerTokenUse({ store: params.store, request: params.request, kind: 'caller_token_previous', now: params.now ?? Date.now() });
    return res;
  }
  if (isValidSecretMatch(tok, params.mcpToken)) {
    const res: McpAuthResult = {
      ok: true,
      scopes: [...SUPPORTED_MCP_SCOPES],
      principal: 'mcp_token',
      userId: 'owner',
      role: 'owner',
    };
    setActiveCallerAuthContext(res);
    await noteLegacyCallerTokenUse({ store: params.store, request: params.request, kind: 'mcp_token', now: params.now ?? Date.now() });
    return res;
  }

  const nowMs = params.now ?? Date.now();
  const effectiveGhEnv = params.githubAuthEnv ?? callerAuthAls.getStore()?.githubAuthEnv;
  const pinnedOwnerId = resolvePinnedGitHubOwnerId(effectiveGhEnv);
  const isUnapprovedPinnedOwner = (u: HubUserRecord | null | undefined): boolean =>
    Boolean(
      pinnedOwnerId &&
        u &&
        u.userId !== 'owner' &&
        u.role === 'owner' &&
        String(u.githubId ?? '') !== pinnedOwnerId &&
        u.promotedByOwnerId !== pinnedOwnerId &&
        u.promotedByOwnerId !== 'owner',
    );
  const tokenHash = await sha256Base64Url(tok);
  // Named caller keys (admin Access tab): `ef_<prefix>_<secret>`, one per caller, scoped. Checked after the shared
  // tokens and before OAuth access tokens. A key outside its scopes gets 403 (never the owner's full access), and a
  // caller-key-shaped token that does not match is rejected here rather than tried as an OAuth token.
  if (parseCallerKeyPrefix(tok)) {
    const scope = params.callerKeyScope ?? requiredCallerKeyScopeForRequest(params.request);
    const key = await resolveCallerKeyForRequest({ request: params.request, token: tok, store: params.store, scope, now: nowMs });
    if (key.status === 'ok') {
      const res: McpAuthResult = {
        ok: true,
        scopes: [...SUPPORTED_MCP_SCOPES],
        principal: `key:${key.id}`,
        userId: 'owner',
        role: 'owner',
      };
      setActiveCallerAuthContext(res);
      return res;
    }
    if (key.status === 'scope_denied') {
      return {
        ok: false,
        status: 403,
        error: 'insufficient_scope',
        wwwAuthenticate: `Bearer error="insufficient_scope", error_description="caller key lacks the ${scope} scope"`,
      };
    }
    noteCallerAuthFailure('token_rejected', tokenHash);
    return { ok: false, status: 401, wwwAuthenticate };
  }
  let record: OAuthTokenRecord | null;
  let preloadedUser: HubUserRecord | null | undefined;
  if (typeof params.store.resolveMcpAccessToken === 'function') {
    const resolved = await params.store.resolveMcpAccessToken({
      tokenHash,
      now: nowMs,
      pinnedOwnerId,
    });
    record = resolved.token;
    preloadedUser = resolved.user;
  } else {
    record = await params.store.getAccessToken(tokenHash, nowMs);
  }
  if (!record || record.resource.toLowerCase() !== `${params.origin.toLowerCase()}/mcp`) {
    noteCallerAuthFailure('token_rejected', tokenHash);
    return { ok: false, status: 401, wwwAuthenticate };
  }
  const userId = record.userId ?? 'owner';
  let role = normalizeRoleForUser(userId, record.userRole);
  if (userId !== 'owner') {
    if (preloadedUser === undefined || isUnapprovedPinnedOwner(preloadedUser)) {
      await reconcileUpgradedFounderOwners({ store: params.store, env: effectiveGhEnv });
      preloadedUser = undefined;
    }
    let liveUser = preloadedUser !== undefined ? preloadedUser : ((await params.store.getUser?.(userId)) ?? null);
    if (!liveUser || liveUser.disabled || isGitHubUserDeAllowlisted(liveUser, effectiveGhEnv)) {
      await params.store.revokeGrant(record.grantId);
      noteCallerAuthFailure('grant_revoked', tokenHash);
      return { ok: false, status: 401, wwwAuthenticate };
    }
    if (
      liveUser.admittedVia === 'org' &&
      !isPinnedGitHubFounder(liveUser, effectiveGhEnv) &&
      effectiveGhEnv &&
      isGitHubAuthConfigured(effectiveGhEnv) &&
      (!liveUser.orgVerifiedAt || nowMs - liveUser.orgVerifiedAt > GITHUB_ORG_REVERIFY_TTL_MS)
    ) {
      const initialEpoch = liveUser.sessionEpoch ?? 1;
      const orgCheck = await reverifyGitHubOrgAdmission({
        user: liveUser,
        env: effectiveGhEnv,
        store: params.store,
        now: nowMs,
      });
      if (!orgCheck.ok) {
        await params.store.revokeGrant(record.grantId);
        noteCallerAuthFailure('grant_revoked', tokenHash);
        return { ok: false, status: 401, wwwAuthenticate };
      }
      liveUser = (await params.store.getUser?.(userId)) ?? null;
      if (!liveUser || liveUser.disabled || (liveUser.sessionEpoch ?? 1) !== initialEpoch) {
        await params.store.revokeGrant(record.grantId);
        noteCallerAuthFailure('grant_revoked', tokenHash);
        return { ok: false, status: 401, wwwAuthenticate };
      }
    }
    role = isUnapprovedPinnedOwner(liveUser) ? 'member' : liveUser.role;
  }
  const res: McpAuthResult = { ok: true, scopes: record.scopes, principal: `oauth:${record.clientId}`, userId, role };
  setActiveCallerAuthContext(res);
  return res;
}
